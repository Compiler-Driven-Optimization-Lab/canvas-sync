package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/syncer"
)

func (a *app) mvCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mv <path> <new-path>",
		Short: "Rename or move synced files or a module, keeping their links to Canvas",
		Long: `Move a file, or a directory such as a module, and move the sync state of
every file in it, so the next push updates the same Canvas objects instead
of deleting them and creating others. Module files that list moved content,
moved modules' own references, the Include: lines of quizzes that include
moved question files, and Markdown links to moved files (and the ./ links
of moved Markdown files) are rewritten to match. Uses git mv when the path
is tracked.

Moving content to another module's directory does not change which module
lists it in Canvas; edit the module.yml files for that.`,
		Example: `  canvas-sync mv unfiled/untitled.page.html unfiled/week-1-overview.page.html
  canvas-sync mv modules/week-1/notes.page.html modules/week-1/notes.page.md   # then rewrite it as Markdown
  canvas-sync mv modules/week-1 modules/caches`,
		Args: args(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(args[1]); err == nil {
				return fmt.Errorf("%s already exists", args[1])
			}
			moves, err := a.moves(args[0], args[1])
			if err != nil {
				return err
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
			if err := a.relink(cmd, moves); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "moved %s to %s\n", args[0], args[1])
			return nil
		},
	}
}

// moves maps the repository path of each file under from, a file or a
// directory, to its path under to.
func (a *app) moves(from, to string) (map[string]string, error) {
	paths, err := a.relPaths([]string{from, to})
	if err != nil {
		return nil, err
	}
	relFrom, relTo := paths[0], paths[1]
	moves := map[string]string{}
	err = filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		suffix := ""
		if rel != "." {
			suffix = "/" + filepath.ToSlash(rel)
		}
		moves[relFrom+suffix] = relTo + suffix
		return nil
	})
	return moves, err
}

// relink moves files' sync state to their new paths and rewrites the
// module files that refer to them, including moved module files, whose
// relative references change with their directory, and the text quizzes
// that include moved question files. moves maps old repository paths to
// new ones, for files already moved.
func (a *app) relink(cmd *cobra.Command, moves map[string]string) error {
	statePath := filepath.Join(a.dir, syncer.StateFile)
	state, err := syncer.LoadState(statePath)
	if err != nil {
		return err
	}
	changed := false
	for from, to := range moves {
		if e, ok := state.Entries[from]; ok {
			delete(state.Entries, from)
			state.Entries[to] = e
			changed = true
		}
	}
	if changed {
		if err := state.Save(statePath); err != nil {
			return err
		}
	}

	s, err := a.offlineSyncer()
	if err != nil {
		return err
	}
	files, err := s.Files()
	if err != nil {
		return err
	}
	origin := map[string]string{} // new path of a moved module file -> old path
	for from, to := range moves {
		origin[to] = from
	}
	moved := func(p string) string {
		if to, ok := moves[p]; ok {
			return to
		}
		return p
	}
	for _, p := range files["modules"] {
		oldPath := p
		if o, ok := origin[p]; ok {
			oldPath = o
		}
		file := filepath.Join(a.dir, filepath.FromSlash(p))
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		before, err1 := modules.Relocate(data, dirOf(oldPath), "", nil)
		after, err2 := modules.Relocate(data, dirOf(oldPath), "", moved)
		if err1 != nil || err2 != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: not updated: %v\n", p, err1)
			continue
		}
		if bytes.Equal(before, after) && dirOf(oldPath) == dirOf(p) {
			continue
		}
		updated, err := modules.Relocate(data, dirOf(oldPath), dirOf(p), moved)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if err := os.WriteFile(file, updated, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "updated %s\n", p)
	}
	if err := a.moveLinks(cmd, files, origin, moved); err != nil {
		return err
	}
	for _, p := range files["quizzes"] {
		if !strings.HasSuffix(p, ".md") {
			continue
		}
		file := filepath.Join(a.dir, filepath.FromSlash(p))
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		updated, changed := quiztext.MoveIncludes(data, moved)
		if !changed {
			continue
		}
		if err := os.WriteFile(file, updated, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "updated %s\n", p)
	}
	return nil
}

// moveLinks rewrites the links of every Markdown file, content and
// question files alike, to files that moved, and the ./ links of Markdown
// files that moved themselves. origin maps a moved file's new path to its
// old one.
func (a *app) moveLinks(cmd *cobra.Command, files map[string][]string, origin map[string]string, moved func(string) string) error {
	var markdown []string
	for _, paths := range files {
		for _, p := range paths {
			if strings.HasSuffix(p, ".md") {
				markdown = append(markdown, p)
			}
		}
	}
	err := filepath.WalkDir(a.dir, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && abs != a.dir && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), quiztext.QuestionSuffix) {
			rel, err := filepath.Rel(a.dir, abs)
			if err != nil {
				return err
			}
			markdown = append(markdown, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(markdown)
	for _, p := range markdown {
		oldPath := p
		if o, ok := origin[p]; ok {
			oldPath = o
		}
		file := filepath.Join(a.dir, filepath.FromSlash(p))
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		updated, changed := render.MoveLinks(data, dirOf(oldPath), dirOf(p), moved)
		if !changed {
			continue
		}
		if err := os.WriteFile(file, updated, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(cmd.ErrOrStderr(), "updated links in %s\n", p)
	}
	return nil
}

// dirOf returns a repository path's directory, "" for the root.
func dirOf(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}
