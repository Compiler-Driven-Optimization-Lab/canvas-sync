package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/syncer"
)

func (a *app) quizCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quiz",
		Short: "Build, convert, check and export text quizzes",
		Long: `Work with text quizzes: New Quizzes written as quizzes/name.md in the
plain-text format of text2qti (https://github.com/gpoore/text2qti), with
canvas-sync's extensions for fill in multiple blanks, formula questions and
more. status, pull and push handle text quizzes like any other file; these
commands work offline and need no token.

-C points at the course repository so that course.yml's file aliases and
vars apply.`,
	}
	cmd.AddCommand(a.quizBuildCmd(), a.quizConvertCmd(), a.quizCheckCmd(), a.quizExportCmd())
	return cmd
}

func (a *app) quizBuildCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "build <quiz.md>",
		Short: "Print the structured quiz (.yml) a text quiz compiles to",
		Long: `Compile a text quiz and print the New Quizzes file it stands for: the
quiz's settings and its items as the API describes them, without item IDs,
which push matches to the quiz in Canvas.`,
		Example: `  canvas-sync quiz build quizzes/quiz-1.md
  canvas-sync quiz build -o /tmp/quiz-1.yml quizzes/quiz-1.md`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := a.quizRenderer()
			if err != nil {
				return err
			}
			src, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			data, err := quiztext.Compile(src, r)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			return writeOut(cmd.OutOrStdout(), out, data)
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to `file` instead of standard output")
	return cmd
}

func (a *app) quizConvertCmd() *cobra.Command {
	var out string
	var inPlace bool
	cmd := &cobra.Command{
		Use:   "convert <quiz.yml>...",
		Short: "Rewrite structured quizzes as text quizzes",
		Long: `Convert pulled New Quizzes files to text quizzes. HTML becomes Markdown
(styling is dropped), Canvas's default "Question N" titles become titles
taken from the question text, and questions the text format cannot
express (and item-bank entries) become ` + "```item" + ` blocks, so nothing is lost.
The result is checked to compile.

With --write, quizzes/name.md replaces quizzes/name.yml and the quiz's sync
state moves with it, so the next push updates the same quiz in Canvas. That
first push rewrites each item's HTML once.`,
		Example: `  canvas-sync quiz convert quizzes/quiz-1.yml
  canvas-sync quiz convert --write quizzes/*.yml`,
		Args: args(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if out != "" && (inPlace || len(args) > 1) {
				return usagef("--output takes a single quiz and cannot be combined with --write")
			}
			r, err := a.quizRenderer()
			if err != nil {
				return err
			}
			for _, file := range args {
				src, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				f, err := newquiz.Parse(src)
				if err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				text, err := quiztext.Convert(f)
				if err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				if _, err := quiztext.Compile(text, r); err != nil {
					return fmt.Errorf("%s: the converted quiz does not compile (please report this): %w", file, err)
				}
				if inPlace {
					if err := a.replaceQuiz(cmd, file, text); err != nil {
						return err
					}
					continue
				}
				if err := writeOut(cmd.OutOrStdout(), out, text); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to `file` instead of standard output")
	cmd.Flags().BoolVarP(&inPlace, "write", "w", false, "replace each .yml with the .md and move its sync state")
	return cmd
}

func (a *app) quizCheckCmd() *cobra.Command {
	var strict bool
	cmd := &cobra.Command{
		Use:   "check <quiz.md>...",
		Short: "Check that text quizzes compile",
		Long: `Parse and compile text quizzes, reporting the first error in each. With
--text2qti, also report every use of syntax that text2qti itself does not
read, so that the quiz can be exported for other tools.`,
		Example: `  canvas-sync quiz check quizzes/*.md
  canvas-sync quiz check --text2qti quizzes/quiz-1.md`,
		Args: args(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := a.quizRenderer()
			if err != nil {
				return err
			}
			var failed []error
			for _, file := range args {
				src, err := os.ReadFile(file)
				if err != nil {
					return err
				}
				q, err := quiztext.Parse(src)
				if err == nil {
					_, err = quiztext.Build(q, r)
				}
				if err == nil && strict {
					err = quiztext.Strict(q)
				}
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", file, err))
					continue
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: ok (%d questions)\n", file, len(q.Questions))
			}
			return errors.Join(failed...)
		},
	}
	cmd.Flags().BoolVar(&strict, "text2qti", false, "also reject syntax text2qti does not read")
	return cmd
}

func (a *app) quizExportCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "export <quiz.md>",
		Short: "Print a text quiz as text2qti reads it",
		Long: `Print a text quiz in plain text2qti syntax, turning front matter into
Quiz title: and Quiz description: lines, for building QTI packages with
text2qti. Fails, listing them, if the quiz uses canvas-sync's extensions.`,
		Example: `  canvas-sync quiz export quizzes/quiz-1.md -o quiz-1.txt && text2qti quiz-1.txt`,
		Args:    args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			src, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			data, err := quiztext.Text2qti(src)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			return writeOut(cmd.OutOrStdout(), out, data)
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to `file` instead of standard output")
	return cmd
}

func writeOut(stdout io.Writer, file string, data []byte) error {
	if file != "" {
		return os.WriteFile(file, data, 0o644)
	}
	_, err := stdout.Write(data)
	return err
}

// quizRenderer uses the course's render settings when -C has a course.yml,
// and plain rendering otherwise.
func (a *app) quizRenderer() (kind.Renderer, error) {
	cfg, err := course.Load(filepath.Join(a.dir, course.File))
	if errors.Is(err, os.ErrNotExist) {
		return render.New(a.dir, render.Config{}, render.Course{})
	}
	if err != nil {
		return nil, err
	}
	return cfg.Renderer(a.dir)
}

// replaceQuiz writes name.md beside name.yml, removes the .yml, and moves
// the quiz's sync state to the .md so that it stays linked to its quiz.
func (a *app) replaceQuiz(cmd *cobra.Command, file string, text []byte) error {
	if !strings.HasSuffix(file, ".yml") {
		return fmt.Errorf("%s: --write converts .yml files", file)
	}
	md := strings.TrimSuffix(file, ".yml") + ".md"
	if _, err := os.Stat(md); err == nil {
		return fmt.Errorf("%s already exists", md)
	}
	if err := os.WriteFile(md, text, 0o644); err != nil {
		return err
	}
	paths, err := a.relPaths([]string{file, md})
	if err != nil {
		return err
	}
	statePath := filepath.Join(a.dir, syncer.StateFile)
	state, err := syncer.LoadState(statePath)
	if err != nil {
		return err
	}
	if e, ok := state.Entries[paths[0]]; ok {
		delete(state.Entries, paths[0])
		state.Entries[paths[1]] = e
		if err := state.Save(statePath); err != nil {
			return err
		}
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "converted %s to %s\n", file, md)
	return nil
}
