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
	"cdol-infra-canvas/internal/qti"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
)

func (a *app) quizCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "quiz",
		Short: "Build, convert, check and export quizzes as QTI",
		Long: `Work with text quizzes: New Quizzes written as name.quiz.md in the
plain-text format of text2qti (https://github.com/gpoore/text2qti), with
canvas-sync's extensions for fill in multiple blanks, formula, matching,
categorization and ordering questions and more. Include: lines bring in the
questions of question files (name.question.md), by their path from the
repository root. status, pull and push handle text quizzes like any other
file; these commands work offline and need no token. quiz qti exports a
quiz of either form as a QTI package: QTI 1.2 as Canvas writes it, or IMS
QTI 2.1.

-C points at the course repository so that course.yml's file aliases and
vars apply, and included question files are found.`,
	}
	cmd.AddCommand(a.quizBuildCmd(), a.quizConvertCmd(), a.quizCheckCmd(), a.quizQTICmd())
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
		Example: `  canvas-sync quiz build modules/week-1/quiz-1.quiz.md
  canvas-sync quiz build -o /tmp/quiz-1.quiz.yml modules/week-1/quiz-1.quiz.md`,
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

With --write, name.quiz.md replaces name.quiz.yml and the quiz's sync
state moves with it, so the next push updates the same quiz in Canvas. That
first push rewrites each item's HTML once.`,
		Example: `  canvas-sync quiz convert modules/week-1/quiz-1.quiz.yml
  canvas-sync quiz convert --write modules/*/*.quiz.yml`,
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
	cmd := &cobra.Command{
		Use:     "check <quiz.md>...",
		Short:   "Check that text quizzes compile",
		Long:    `Parse and compile text quizzes, reporting the first error in each.`,
		Example: `  canvas-sync quiz check modules/*/*.quiz.md`,
		Args:    args(cobra.MinimumNArgs(1)),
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
				if err != nil {
					failed = append(failed, fmt.Errorf("%s: %w", file, err))
					continue
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: ok (%d questions)\n", file, len(q.Questions))
			}
			return errors.Join(failed...)
		},
	}
	return cmd
}

func (a *app) quizQTICmd() *cobra.Command {
	var out, version string
	cmd := &cobra.Command{
		Use:   "qti <quiz> --output <file.zip>",
		Short: "Write a quiz as a QTI package, for Canvas or other systems",
		Long: `Write a quiz, a text quiz (.quiz.md) or a structured one (.quiz.yml), as
a QTI content package.

By default the package is QTI 1.2 as Canvas writes it when exporting a New
Quiz, which Canvas imports back as a New Quiz with every question type
intact: formulas, blanks, matching, categorization and ordering included,
with per-question shuffling and essay options. Text regions become
stimuli. Upload type and count limits and hot spot questions do not
survive, and item-bank entries are left out; each is listed as a warning.

--version 2.1 writes IMS QTI 2.1 instead, for other assessment systems:
an assessmentTest and an assessmentItem per question, keeping scoring as
response processing and formula questions as template variables. What QTI
2.1 cannot express is approximated or left out, with warnings. Canvas
imports QTI 2.1 poorly; use 1.2 for Canvas.

Images and links keep pointing at Canvas, made absolute with the course's
base_url when -C has a course.yml.`,
		Example: `  canvas-sync quiz qti modules/week-1/caches.quiz.md -o caches.zip
  canvas-sync quiz qti --version 2.1 modules/week-1/quiz-1.quiz.yml -o quiz-1.zip`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				return usagef("--output is required")
			}
			export := map[string]func(newquiz.File, qti.Options) (*qti.Package, error){"1.2": qti.Export12, "2.1": qti.Export}[version]
			if export == nil {
				return usagef("--version is 1.2 or 2.1, not %q", version)
			}
			r, err := a.quizRenderer()
			if err != nil {
				return err
			}
			src, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			if strings.HasSuffix(args[0], ".md") {
				if src, err = quiztext.Compile(src, r); err != nil {
					return fmt.Errorf("%s: %w", args[0], err)
				}
			}
			f, err := newquiz.Parse(src)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			var opts qti.Options
			if cfg, err := course.Load(filepath.Join(a.dir, course.File)); err == nil {
				opts.BaseURL = cfg.Canvas.BaseURL
			}
			pkg, err := export(f, opts)
			if err != nil {
				return fmt.Errorf("%s: %w", args[0], err)
			}
			for _, w := range pkg.Warnings {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s: %s\n", args[0], w)
			}
			file, err := os.Create(out)
			if err != nil {
				return err
			}
			if err := pkg.Zip(file); err != nil {
				file.Close()
				return err
			}
			return file.Close()
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "`file` to write the zip to (required)")
	cmd.Flags().StringVar(&version, "version", "1.2", "QTI `version`: 1.2 (Canvas) or 2.1")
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
// the quiz's sync state and module items to the .md so that it stays
// linked to its quiz.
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
	if err := a.relink(cmd, map[string]string{paths[0]: paths[1]}); err != nil {
		return err
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "converted %s to %s\n", file, md)
	return nil
}
