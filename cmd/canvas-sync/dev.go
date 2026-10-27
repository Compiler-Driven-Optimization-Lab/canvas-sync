package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/syncer"
)

func (a *app) checkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "Check every file offline: headers, Markdown, quizzes and modules",
		Long: `Validate the course repository without contacting Canvas: course.yml,
every file's header, Markdown rendering and layouts, text quizzes, and
that modules list files that exist. Needs no token, so it suits a git
pre-commit hook (see scripts/pre-commit) and CI.`,
		Args: args(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			targets, err := cfg.Targets()
			if err != nil {
				return err
			}
			r, err := cfg.Renderer(a.dir)
			if err != nil {
				return err
			}
			s, err := syncer.New(nil, cfg.Canvas.CourseID, a.dir, targets, cmd.OutOrStdout())
			if err != nil {
				return err
			}
			s.Render, s.Warn = r, cmd.ErrOrStderr()
			problems := s.Check()
			for _, p := range problems {
				fmt.Fprintln(cmd.ErrOrStderr(), p)
			}
			if len(problems) > 0 {
				return fmt.Errorf("%d problem(s)", len(problems))
			}
			fmt.Fprintln(cmd.OutOrStdout(), "ok")
			return nil
		},
	}
}

// templates for new files, by kind name. %s is the title.
var templates = map[string]string{
	"page": `---
title: %s
published: false
---
Write the page here, in Markdown.
`,
	"assignment": `---
title: %s
published: false
points_possible: 10
submission_types: [online_upload]
due_at:
---
Describe the assignment here, in Markdown.
`,
	"discussion": `---
title: %s
published: false
---
Write the prompt here, in Markdown. Add points_possible and due_at to the
front matter to grade the discussion.
`,
	"quiz": `---
title: %s
published: false
---
Quiz description: What this quiz covers.

Title: An example question
Points: 1
1.  Which of these is a cache?
*a) L1D
b)  DRAM
...  General feedback for the question.
`,
	"question": `Title: %s
Points: 1
1.  Which of these is a cache?
*a) L1D
b)  DRAM
...  General feedback for the question.
`,
	"module": `name: %s
published: false
# Items, in order: content files by path from this directory (or from the
# repository root with a leading /), headers and links.
#
#   - intro.page.md
#   - content: lab-1.assignment.md
#     indent: 1
#   - header: Readings
#   - url: https://example.com
#     title: A link
items:
  - header: Overview
`,
}

// bank is the directory new question files go in.
const bank = "bank"

func (a *app) newCmd() *cobra.Command {
	var module, bankDir string
	keys := make([]string, 0, len(templates))
	for k := range templates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	cmd := &cobra.Command{
		Use:   "new <" + strings.Join(keys, "|") + "> <title>",
		Short: "Create a module, page, assignment, discussion, quiz or question from a template",
		Long: `Create a file named after the title, with a header to fill in.
Everything starts unpublished, and is created in Canvas by the next push.

A module is a new directory under modules/ holding its module.yml. Other
content goes in the module given by --module, which lists it as its last
item, or in unfiled/ without one.

A question is a question file for quizzes to include (Include: followed by
its path), in bank/ or the directory given by --bank. Question files are
not synced themselves.`,
		Example: `  canvas-sync new module "Week 3"
  canvas-sync new page "Week 3 overview" -m modules/week-3
  canvas-sync new quiz "Caches quiz" -m modules/week-3
  canvas-sync new question "AMAT" -b bank/caches   # bank/caches/amat.question.md
  canvas-sync new page "Syllabus"          # unfiled/syllabus.page.md`,
		Args: args(cobra.ExactArgs(2)),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return keys, cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			tmpl, ok := templates[args[0]]
			if !ok {
				return usagef("unknown content type %q; one of %s", args[0], strings.Join(keys, ", "))
			}
			if args[0] == "module" && module != "" {
				return usagef("--module is for content; modules go under modules/")
			}
			if args[0] == "question" {
				if module != "" {
					return usagef("--module is for synced content; quizzes include question files with Include: lines")
				}
				return a.newQuestion(cmd, bankDir, args[1])
			}
			if bankDir != "" {
				return usagef("--bank is for questions; other content goes in a module (--module) or in unfiled/")
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			targets, err := cfg.Targets()
			if err != nil {
				return err
			}
			var spec *kind.Spec
			for _, t := range targets {
				if sp := t.Kind.Spec(); sp.Name == args[0] {
					spec = &sp
				}
			}
			if spec == nil {
				return fmt.Errorf("%ss are not synced in this course (see content: in course.yml)", args[0])
			}
			dir, moduleFile := syncer.Unfiled, ""
			switch {
			case args[0] == "module":
				dir = "modules"
			case module != "":
				paths, err := a.relPaths([]string{module})
				if err != nil {
					return err
				}
				dir = strings.TrimSuffix(paths[0], "/"+modules.File)
				moduleFile = filepath.Join(a.dir, filepath.FromSlash(dir), modules.File)
				if _, err := os.Stat(moduleFile); err != nil {
					return fmt.Errorf("%s is not a module directory: %w", module, err)
				}
			}
			ext := spec.Ext
			if spec.Markdown {
				ext = ".md"
			}
			name := strings.TrimSuffix(spec.File(dir, kind.Slugify(args[1])), spec.Ext) + ext
			path := filepath.Join(a.dir, filepath.FromSlash(name))
			if _, err := os.Stat(path); err == nil {
				return fmt.Errorf("%s already exists", path)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			title := args[1]
			if strings.ContainsAny(title, ":#'\"") {
				title = fmt.Sprintf("%q", title) // keep YAML from misreading it
			}
			if err := os.WriteFile(path, []byte(fmt.Sprintf(tmpl, title)), 0o644); err != nil {
				return err
			}
			if moduleFile != "" {
				data, err := os.ReadFile(moduleFile)
				if err != nil {
					return err
				}
				if data, err = modules.Append(data, filepath.Base(path)); err != nil {
					return fmt.Errorf("%s: %w", moduleFile, err)
				}
				if err := os.WriteFile(moduleFile, data, 0o644); err != nil {
					return err
				}
			}
			fmt.Fprintln(cmd.OutOrStdout(), path)
			return nil
		},
	}
	cmd.Flags().StringVarP(&module, "module", "m", "", "module `directory` to add the content to")
	cmd.Flags().StringVarP(&bankDir, "bank", "b", "", "`directory` for a question file (default bank)")
	return cmd
}

// newQuestion writes a question file in dir, bank/ when empty.
func (a *app) newQuestion(cmd *cobra.Command, dir, title string) error {
	if _, err := a.config(); err != nil {
		return err
	}
	if dir == "" {
		dir = bank
	} else {
		paths, err := a.relPaths([]string{dir})
		if err != nil {
			return err
		}
		dir = paths[0]
	}
	name := path.Join(dir, kind.Slugify(title)+quiztext.QuestionSuffix)
	file := filepath.Join(a.dir, filepath.FromSlash(name))
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("%s already exists", file)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, []byte(fmt.Sprintf(templates["question"], title)), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), file)
	fmt.Fprintf(cmd.ErrOrStderr(), "include it in a quiz with: Include: %s\n", name)
	return nil
}

func (a *app) urlCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "url <file>...",
		Short: "Print the Canvas address of synced files",
		Example: `  canvas-sync url unfiled/syllabus.page.md
  xdg-open "$(canvas-sync url modules/week-1/caches.quiz.md)"`,
		Args: args(cobra.MinimumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			state, err := syncer.LoadState(filepath.Join(a.dir, syncer.StateFile))
			if err != nil {
				return err
			}
			paths, err := a.relPaths(args)
			if err != nil {
				return err
			}
			courseURL := cfg.Canvas.BaseURL + "/courses/" + cfg.Canvas.CourseID
			for i, p := range paths {
				e, ok := state.Entries[p]
				if !ok {
					return fmt.Errorf("%s is not synced yet; push it first", args[i])
				}
				var u string
				switch e.Kind {
				case "assignments", "quizzes":
					u = courseURL + "/assignments/" + e.ID
				case "discussions":
					u = courseURL + "/discussion_topics/" + e.ID
				case "modules":
					u = courseURL + "/modules#module_" + e.ID
				case "pages":
					// Page addresses use the page's URL slug, which only
					// Canvas knows for certain.
					c, err := a.client(cfg)
					if err != nil {
						return err
					}
					page, err := c.Get(cmd.Context(), "/api/v1/courses/"+url.PathEscape(cfg.Canvas.CourseID)+"/pages/"+url.PathEscape(e.ID))
					if err != nil {
						return err
					}
					u, _ = page["html_url"].(string)
				}
				if u == "" {
					return errors.New("no address for " + args[i])
				}
				fmt.Fprintln(cmd.OutOrStdout(), u)
			}
			return nil
		},
	}
}
