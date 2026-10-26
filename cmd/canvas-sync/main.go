// Command canvas-sync keeps a Canvas course's pages and assignment
// descriptions in sync with HTML files in a git repository.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/dupes"
	"cdol-infra-canvas/internal/syncer"
)

const usage = `usage: canvas-sync <command> [flags] [paths...]
       canvas-sync init [-C dir] [-f] [course-url]

commands:
  init     scaffold a course repository; with a course URL and a token,
           also pull the course's existing content
  status   show how local files differ from Canvas
  pull     write Canvas changes into local files
  push     upload local changes to Canvas
  dupes    report Canvas objects that share a title, and which copy to keep
  quiz     build, convert, check and export text quizzes (canvas-sync quiz)

flags (before paths):
  -n, -dry-run  show what would happen without changing anything
  -f, -force    overwrite on conflicts and adopt same-titled Canvas content
  -prune        (push) delete Canvas objects whose files were deleted
  -C dir        course repository root containing course.yml (default ".")

environment:
  CANVAS_TOKEN  Canvas API access token (required)
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "canvas-sync:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(os.Stderr, usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if cmd == "init" {
		return runInit(ctx, args, os.Stdout)
	}
	if cmd == "quiz" {
		return runQuiz(args, os.Stdout)
	}
	if cmd != "status" && cmd != "pull" && cmd != "push" && cmd != "dupes" {
		return fmt.Errorf("unknown command %q (try canvas-sync help)", cmd)
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	var dryRun, force, prune bool
	var root string
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&dryRun, "n", false, "")
	fs.BoolVar(&force, "force", false, "")
	fs.BoolVar(&force, "f", false, "")
	fs.StringVar(&root, "C", ".", "")
	if cmd == "push" {
		fs.BoolVar(&prune, "prune", false, "")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := course.Load(filepath.Join(root, course.File))
	if err != nil {
		return err
	}
	targets, err := cfg.Targets()
	if err != nil {
		return err
	}
	renderer, err := cfg.Renderer(root)
	if err != nil {
		return err
	}
	token := os.Getenv("CANVAS_TOKEN")
	if token == "" {
		return errors.New("CANVAS_TOKEN is not set")
	}
	paths, err := relPaths(root, fs.Args())
	if err != nil {
		return err
	}

	client := canvas.New(cfg.Canvas.BaseURL, token)
	s, err := syncer.New(client, cfg.Canvas.CourseID, root, targets, os.Stdout)
	if err != nil {
		return err
	}
	s.Render, s.DryRun, s.Force, s.Prune = renderer, dryRun, force, prune

	defer warnUncommitted(root)
	switch cmd {
	case "status":
		items, err := s.Status(ctx, paths)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("everything is in sync")
		}
		for _, it := range items {
			fmt.Printf("%-20s %s\n", it.Change, it.Path)
		}
		return nil
	case "pull":
		return s.Pull(ctx, paths)
	case "dupes":
		return dupes.Report(ctx, client, cfg.Canvas.CourseID, root, targets, s.Tracked, os.Stdout)
	default:
		return s.Push(ctx, paths)
	}
}

// warnUncommitted reminds the user to commit the state file. Without it
// committed, other clones and CI do not know which Canvas object each file
// is, and push can create duplicates.
func warnUncommitted(root string) {
	out, err := exec.Command("git", "-C", root, "status", "--porcelain", "--", syncer.StateFile).Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return // not a git repository, or nothing to commit
	}
	fmt.Fprintf(os.Stderr, "warning: %s has uncommitted changes; commit it so that other clones and CI know what is synced\n", syncer.StateFile)
}

// relPaths makes command-line paths relative to the repository root, which
// is how items are keyed.
func relPaths(root string, args []string) ([]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range args {
		abs, err := filepath.Abs(a)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(absRoot, abs)
		if err != nil {
			return nil, err
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out, nil
}
