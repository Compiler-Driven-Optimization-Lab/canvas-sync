package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/syncer"
)

const quizUsage = `usage: canvas-sync quiz <command> [flags] files...

commands:
  build     print the structured quiz (.yml) a text quiz (.md) compiles to
  convert   print a structured quiz as a text quiz; -w replaces the .yml
            with the .md and moves its sync state, so the next push updates
            the same quiz
  check     check text quizzes; -text2qti also rejects syntax text2qti lacks
  export    print a text quiz as text2qti reads it (fails on extensions)

flags:
  -C dir    course repository root, for course.yml's files and vars
  -o file   write to file instead of standard output (one input only)
  -w        (convert) write quizzes/name.md in place of quizzes/name.yml
  -text2qti (check) require plain text2qti syntax
`

func runQuiz(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, quizUsage)
		return errors.New("missing quiz command")
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("quiz "+cmd, flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, quizUsage) }
	var root, out string
	var inPlace, strict bool
	fs.StringVar(&root, "C", ".", "")
	fs.StringVar(&out, "o", "", "")
	if cmd == "convert" {
		fs.BoolVar(&inPlace, "w", false, "")
	}
	if cmd == "check" {
		fs.BoolVar(&strict, "text2qti", false, "")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	files := fs.Args()
	if len(files) == 0 {
		return errors.New("no files given")
	}
	if out != "" && len(files) > 1 {
		return errors.New("-o takes a single input file")
	}
	r, err := quizRenderer(root)
	if err != nil {
		return err
	}

	write := func(data []byte) error {
		if out != "" {
			return os.WriteFile(out, data, 0o644)
		}
		_, err := stdout.Write(data)
		return err
	}
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		switch cmd {
		case "build":
			data, err := quiztext.Compile(src, r)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if err := write(data); err != nil {
				return err
			}
		case "convert":
			f, err := newquiz.Parse(src)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			text, err := quiztext.Convert(f)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			// The text must compile, or the conversion lost something.
			if _, err := quiztext.Compile(text, r); err != nil {
				return fmt.Errorf("%s: the converted quiz does not compile (please report this): %w", file, err)
			}
			if inPlace {
				if err := replaceQuiz(root, file, text); err != nil {
					return err
				}
				continue
			}
			if err := write(text); err != nil {
				return err
			}
		case "check":
			q, err := quiztext.Parse(src)
			if err == nil {
				_, err = quiztext.Build(q, r)
			}
			if err == nil && strict {
				err = quiztext.Strict(q)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			fmt.Fprintf(stdout, "%s: ok (%d questions)\n", file, len(q.Questions))
		case "export":
			data, err := quiztext.Text2qti(src)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if err := write(data); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown quiz command %q (try canvas-sync quiz)", cmd)
		}
	}
	return nil
}

// quizRenderer uses the course's render settings when root has a
// course.yml, and plain rendering otherwise.
func quizRenderer(root string) (kind.Renderer, error) {
	cfg, err := course.Load(filepath.Join(root, course.File))
	if errors.Is(err, os.ErrNotExist) {
		return render.New(root, render.Config{}, render.Course{})
	}
	if err != nil {
		return nil, err
	}
	return cfg.Renderer(root)
}

// replaceQuiz writes name.md beside name.yml, removes the .yml, and moves
// the quiz's sync state to the .md so that it stays linked to its quiz.
func replaceQuiz(root, file string, text []byte) error {
	if !strings.HasSuffix(file, ".yml") {
		return fmt.Errorf("%s: -w converts .yml files", file)
	}
	md := strings.TrimSuffix(file, ".yml") + ".md"
	if _, err := os.Stat(md); err == nil {
		return fmt.Errorf("%s already exists", md)
	}
	if err := os.WriteFile(md, text, 0o644); err != nil {
		return err
	}
	if err := moveState(root, file, md); err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "converted %s to %s\n", file, md)
	return nil
}

func moveState(root, from, to string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	rel := func(p string) (string, error) {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", err
		}
		r, err := filepath.Rel(absRoot, abs)
		return filepath.ToSlash(r), err
	}
	fromRel, err := rel(from)
	if err != nil {
		return err
	}
	toRel, err := rel(to)
	if err != nil {
		return err
	}
	statePath := filepath.Join(root, syncer.StateFile)
	state, err := syncer.LoadState(statePath)
	if err != nil {
		return err
	}
	e, ok := state.Entries[fromRel]
	if !ok {
		return nil // not synced yet
	}
	delete(state.Entries, fromRel)
	state.Entries[toRel] = e
	return state.Save(statePath)
}
