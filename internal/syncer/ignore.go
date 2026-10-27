package syncer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IgnoreFile lists, in gitignore syntax, files canvas-sync leaves alone
// even though git tracks them: drafts, notes, files for another tool.
// Patterns are relative to the top of the git repository.
const IgnoreFile = ".canvasignore"

// ignored reports which of paths are ignored by git (.gitignore files and
// the repository's excludes) or by IgnoreFile. Outside a git repository
// nothing is ignored.
func (s *Syncer) ignored(paths []string) (map[string]bool, error) {
	if len(paths) == 0 || s.noGit {
		return nil, nil
	}
	args := []string{"-C", s.Root}
	if _, err := os.Stat(filepath.Join(s.Root, IgnoreFile)); err == nil {
		abs, err := filepath.Abs(filepath.Join(s.Root, IgnoreFile))
		if err != nil {
			return nil, err
		}
		args = append(args, "-c", "core.excludesFile="+abs)
	}
	// --no-index so that IgnoreFile covers tracked files too.
	args = append(args, "check-ignore", "--no-index", "--stdin", "-z")
	cmd := exec.Command("git", args...)
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return nil, nil // nothing is ignored
	case err != nil:
		// Not a git repository, or no git: nothing can be ignored.
		s.noGit = true
		if _, statErr := os.Stat(filepath.Join(s.Root, IgnoreFile)); statErr == nil {
			s.warn("%s needs git and a git repository; it is not applied", IgnoreFile)
		}
		return nil, nil
	}
	set := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			set[p] = true
		}
	}
	return set, nil
}

// attributes returns the values of git attributes (see gitattributes) set
// for each of paths: by path, the attributes that are set to a value or
// set bare ("set"). Outside a git repository it returns nothing.
func (s *Syncer) attributes(paths, names []string) (map[string]map[string]string, error) {
	if len(paths) == 0 || len(names) == 0 || s.noGit {
		return nil, nil
	}
	cmd := exec.Command("git", append([]string{"-C", s.Root, "check-attr", "-z", "--stdin"}, names...)...)
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	out, err := cmd.Output()
	if err != nil {
		return nil, nil // no git repository: no attributes
	}
	fields := strings.Split(string(out), "\x00")
	attrs := map[string]map[string]string{}
	for i := 0; i+2 < len(fields); i += 3 {
		p, name, value := fields[i], fields[i+1], fields[i+2]
		if value == "unspecified" || value == "unset" {
			continue
		}
		if attrs[p] == nil {
			attrs[p] = map[string]string{}
		}
		attrs[p][name] = value
	}
	return attrs, nil
}
