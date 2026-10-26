// Command canvas-sync keeps a Canvas course's pages and assignment
// descriptions in sync with HTML files in a git repository.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/syncer"
)

const usage = `usage: canvas-sync <command> [flags] [paths...]

commands:
  status   show how local files differ from Canvas
  pull     write Canvas changes into local files
  push     upload local changes to Canvas

flags (before paths):
  -n, -dry-run  show what would happen without changing anything
  -f, -force    overwrite on conflicts and adopt same-titled Canvas content
  -C dir        repository root containing canvas.json (default ".")

environment:
  CANVAS_TOKEN  Canvas API access token (required)
`

type config struct {
	BaseURL  string `json:"base_url"`
	CourseID string `json:"course_id"`
}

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

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	var dryRun, force bool
	var root string
	fs.BoolVar(&dryRun, "dry-run", false, "")
	fs.BoolVar(&dryRun, "n", false, "")
	fs.BoolVar(&force, "force", false, "")
	fs.BoolVar(&force, "f", false, "")
	fs.StringVar(&root, "C", ".", "")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, err := loadConfig(filepath.Join(root, "canvas.json"))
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

	s, err := syncer.New(canvas.New(cfg.BaseURL, token), cfg.CourseID, root, os.Stdout)
	if err != nil {
		return err
	}
	s.DryRun, s.Force = dryRun, force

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
	case "push":
		return s.Push(ctx, paths)
	default:
		return fmt.Errorf("unknown command %q (try canvas-sync help)", cmd)
	}
}

func loadConfig(path string) (config, error) {
	var cfg config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.BaseURL == "" || cfg.CourseID == "" {
		return cfg, fmt.Errorf("%s: base_url and course_id are required", path)
	}
	return cfg, nil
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
