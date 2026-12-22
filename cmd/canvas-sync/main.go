// Command canvas-sync keeps a Canvas course's pages, assignments,
// discussions, quizzes and modules in sync with files in a git repository.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/syncer"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "canvas-sync:", err)
		os.Exit(1)
	}
}

// run executes a command line, for main and tests.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	root := newRoot()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cmd, err := root.ExecuteContextC(ctx)
	var u usageError
	if errors.As(err, &u) {
		return fmt.Errorf("%w\nSee '%s --help'.", err, cmd.CommandPath())
	}
	return err
}

// usageError is a mistake in the command line, as opposed to a failure
// while running; run points the user at the command's help for it.
type usageError struct{ error }

func usagef(format string, args ...any) error {
	return usageError{fmt.Errorf(format, args...)}
}

// args marks argument errors as usage errors.
func args(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, a []string) error {
		if err := check(cmd, a); err != nil {
			return usageError{err}
		}
		return nil
	}
}

// app holds the global flags shared by every command.
type app struct {
	dir string
}

func newRoot() *cobra.Command {
	cobra.EnableCommandSorting = false // keep workflow order: init, status, pull, push
	a := &app{}
	root := &cobra.Command{
		Use:   "canvas-sync",
		Short: "Keep a Canvas course in sync with a git repository",
		Long: `canvas-sync keeps a Canvas course's pages, assignments, discussions,
quizzes and modules in sync with files in a course repository: a git
repository with a course.yml at its root.

The repository is organized by module: each module is a directory holding
a module.yml, which lists the module's items in order, and the module's
content, in files named by kind:

  modules/week-1/module.yml
  modules/week-1/overview.page.md          pages: .page.md or .page.html
  modules/week-1/lab-1.assignment.md       assignments
  modules/week-1/check-in.discussion.md    discussions
  modules/week-1/caches.quiz.md            New Quizzes: .quiz.md or .quiz.yml
  unfiled/syllabus.page.md                 content in no module

Content files may be anywhere, though; the name, not the directory, says
what a file is. Markdown and HTML files have a metadata header; text
quizzes use text2qti's syntax. course.yml holds the course's settings,
including its assignment groups. .canvas-state.json records what was last
synced and should be committed. Files ignored by git, or listed in a
.canvasignore file, are left out.

Commands that talk to Canvas read an API access token from CANVAS_TOKEN
(in Canvas: Account > Settings > New access token).`,
		Example: `  canvas-sync init -C my-course https://canvas.example.edu/courses/123
  canvas-sync status
  canvas-sync push --dry-run
  canvas-sync new page "Week 3 overview" -m modules/week-3
  canvas-sync push modules/week-3`,
		Version:       versionString(),
		SilenceUsage:  true, // runtime errors are not usage errors
		SilenceErrors: true, // main prints them once
	}
	root.SetVersionTemplate("canvas-sync {{.Version}}\n")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	root.PersistentFlags().StringVarP(&a.dir, "dir", "C", ".", "course repository `root`, which holds course.yml")
	root.AddGroup(
		&cobra.Group{ID: "sync", Title: "Syncing:"},
		&cobra.Group{ID: "tools", Title: "Tools:"},
	)
	for _, c := range []*cobra.Command{a.initCmd(), a.statusCmd(), a.pullCmd(), a.pushCmd()} {
		c.GroupID = "sync"
		root.AddCommand(c)
	}
	for _, c := range []*cobra.Command{a.checkCmd(), a.newCmd(), a.mvCmd(), a.urlCmd(), a.quizCmd(), a.outcomesCmd(), a.submissionsCmd(), a.gradesCmd(), a.dupesCmd()} {
		c.GroupID = "tools"
		root.AddCommand(c)
	}
	root.SetHelpCommandGroupID("tools")
	root.SetCompletionCommandGroupID("tools")
	return root
}

// session is an opened course repository.
type session struct {
	cfg     *course.Config
	targets []kind.Target
	client  *canvas.Client
	syncer  *syncer.Syncer
}

// open loads course.yml and connects to Canvas.
func (a *app) open(cmd *cobra.Command) (*session, error) {
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	targets, err := cfg.Targets()
	if err != nil {
		return nil, err
	}
	renderer, err := cfg.Renderer(a.dir)
	if err != nil {
		return nil, err
	}
	client, err := a.client(cfg)
	if err != nil {
		return nil, err
	}
	s, err := syncer.New(client, cfg.Canvas.CourseID, a.dir, targets, cmd.OutOrStdout())
	if err != nil {
		return nil, err
	}
	s.Render = renderer
	s.Warn = cmd.ErrOrStderr()
	return &session{cfg: cfg, targets: targets, client: client, syncer: s}, nil
}

// offlineSyncer opens the course repository without connecting to Canvas,
// for commands that only look at local files.
func (a *app) offlineSyncer() (*syncer.Syncer, error) {
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	targets, err := cfg.Targets()
	if err != nil {
		return nil, err
	}
	return syncer.New(nil, cfg.Canvas.CourseID, a.dir, targets, io.Discard)
}

func (a *app) config() (*course.Config, error) {
	cfg, err := course.Load(filepath.Join(a.dir, course.File))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no %s in %s; run canvas-sync init, or point -C at the course repository", course.File, a.dir)
	}
	if err == nil {
		cfg.OutcomesIndex(a.dir) // reads the outcomes file from the repository
	}
	return cfg, err
}

func (a *app) client(cfg *course.Config) (*canvas.Client, error) {
	token := os.Getenv("CANVAS_TOKEN")
	if token == "" {
		return nil, errors.New("CANVAS_TOKEN is not set (create a token in Canvas under Account > Settings)")
	}
	return canvas.New(cfg.Canvas.BaseURL, token), nil
}

// warnUncommitted reminds the user to commit the state file. Without it
// committed, other clones and CI do not know which Canvas object each file
// is, and push can create duplicates.
func (a *app) warnUncommitted(cmd *cobra.Command) {
	out, err := exec.Command("git", "-C", a.dir, "status", "--porcelain", "--", syncer.StateFile).Output()
	if err != nil || len(bytes.TrimSpace(out)) == 0 {
		return // not a git repository, or nothing to commit
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s has uncommitted changes; commit it so that other clones and CI know what is synced\n", syncer.StateFile)
}

// relPaths makes command-line paths relative to the repository root, which
// is how items are keyed. A relative path is taken from the working
// directory when that is inside the repository, and from the repository
// root otherwise, so "-C course push unfiled/x.page.md" works from outside it.
func (a *app) relPaths(args []string) ([]string, error) {
	absRoot, err := filepath.Abs(a.dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, arg := range args {
		abs, err := filepath.Abs(arg)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(absRoot, abs)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(arg) && (rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			rel = filepath.Clean(arg)
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out, nil
}
