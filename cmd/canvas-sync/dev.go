package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/kind"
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

// templates for new files, by kind key. %s is the title.
var templates = map[string]struct{ ext, text string }{
	"pages": {".md", `---
title: %s
published: false
---
Write the page here, in Markdown.
`},
	"assignments": {".md", `---
title: %s
published: false
points_possible: 10
submission_types: [online_upload]
due_at:
---
Describe the assignment here, in Markdown.
`},
	"discussions": {".md", `---
title: %s
published: false
---
Write the prompt here, in Markdown. Add points_possible and due_at to the
front matter to grade the discussion.
`},
	"quizzes": {".md", `---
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
`},
	"modules": {".yml", `name: %s
published: false
items:
  - header: Overview
  # - content: pages/some-page.md
`},
}

func (a *app) newCmd() *cobra.Command {
	keys := make([]string, 0, len(templates))
	for k := range templates {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return &cobra.Command{
		Use:   "new <" + strings.Join(keys, "|") + "> <title>",
		Short: "Create a page, assignment, discussion, quiz or module from a template",
		Long: `Create a new file in the content type's directory, named after the title,
with a header to fill in. Everything starts unpublished. The file is
created in Canvas by the next push.`,
		Example: `  canvas-sync new pages "Week 3 overview"
  canvas-sync new quizzes "Caches quiz"
  canvas-sync new modules "Week 3"`,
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
			cfg, err := a.config()
			if err != nil {
				return err
			}
			targets, err := cfg.Targets()
			if err != nil {
				return err
			}
			var target *kind.Target
			for i := range targets {
				if targets[i].Kind.Spec().Key == args[0] {
					target = &targets[i]
				}
			}
			if target == nil {
				return fmt.Errorf("%s are not synced in this course (see content: in course.yml)", args[0])
			}
			path := filepath.Join(a.dir, filepath.FromSlash(target.Dir), kind.Slugify(args[1])+tmpl.ext)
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
			if err := os.WriteFile(path, []byte(fmt.Sprintf(tmpl.text, title)), 0o644); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), path)
			return nil
		},
	}
}

func (a *app) urlCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "url <file>...",
		Short: "Print the Canvas address of synced files",
		Example: `  canvas-sync url pages/syllabus.md
  xdg-open "$(canvas-sync url quizzes/quiz-1.md)"`,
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
				case "classic_quizzes":
					u = courseURL + "/quizzes/" + e.ID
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
