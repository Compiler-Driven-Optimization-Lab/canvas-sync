package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/syncer"
)

func (a *app) mvCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mv <file> <new-file>",
		Short: "Rename a synced file, keeping its link to Canvas",
		Long: `Rename a file and move its sync state with it, so the next push updates
the same Canvas object instead of deleting one and creating another, and
update the modules that list it. Uses git mv when the file is tracked.`,
		Example: `  canvas-sync mv pages/untitled.html pages/week-1-overview.html
  canvas-sync mv pages/syllabus.html pages/syllabus.md   # then rewrite it as Markdown`,
		Args: args(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(args[1]); err == nil {
				return fmt.Errorf("%s already exists", args[1])
			}
			if err := os.MkdirAll(filepath.Dir(args[1]), 0o755); err != nil {
				return err
			}
			if exec.Command("git", "ls-files", "--error-unmatch", args[0]).Run() == nil {
				if out, err := exec.Command("git", "mv", args[0], args[1]).CombinedOutput(); err != nil {
					return fmt.Errorf("git mv: %v: %s", err, out)
				}
			} else if err := os.Rename(args[0], args[1]); err != nil {
				return err
			}
			return a.relink(cmd, args[0], args[1])
		},
	}
}

// relink moves a file's sync state from one path to another and rewrites
// the module items that list it.
func (a *app) relink(cmd *cobra.Command, from, to string) error {
	paths, err := a.relPaths([]string{from, to})
	if err != nil {
		return err
	}
	from, to = paths[0], paths[1]
	statePath := filepath.Join(a.dir, syncer.StateFile)
	state, err := syncer.LoadState(statePath)
	if err != nil {
		return err
	}
	if e, ok := state.Entries[from]; ok {
		delete(state.Entries, from)
		state.Entries[to] = e
		if err := state.Save(statePath); err != nil {
			return err
		}
	}
	cfg, err := a.config()
	if err != nil {
		return err
	}
	targets, err := cfg.Targets()
	if err != nil {
		return err
	}
	item := regexp.MustCompile(`(?m)^(\s*(?:- )?(?:content:\s*|-\s+))` + regexp.QuoteMeta(from) + `(\s*)$`)
	for _, t := range targets {
		if t.Kind.Spec().Key != "modules" {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(a.dir, filepath.FromSlash(t.Dir), "*.yml"))
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				return err
			}
			updated := item.ReplaceAll(data, []byte("${1}"+to+"${2}"))
			if string(updated) == string(data) {
				continue
			}
			if err := os.WriteFile(f, updated, 0o644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "updated %s\n", f)
		}
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "moved %s to %s\n", from, to)
	return nil
}
