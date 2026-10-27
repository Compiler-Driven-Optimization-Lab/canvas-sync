package main

import (
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/syncer"
)

// ciFiles are the CI configurations init --ci writes, by provider: the
// file's path in the course repository and its contents.
var ciFiles = map[string]struct{ path, file string }{
	"gitlab": {".gitlab-ci.yml", "ci/gitlab-ci.yml"},
	"github": {".github/workflows/canvas.yml", "ci/github-workflow.yml"},
}

//go:embed ci
var ciTemplates embed.FS

func (a *app) initCmd() *cobra.Command {
	var force bool
	var ci string
	cmd := &cobra.Command{
		Use:   "init [course-url]",
		Short: "Create a course repository, importing an existing course",
		Long: `Write course.yml into the repository given by -C (default: the current
directory).

The course URL may be any URL inside the course, such as its home page or
one of its pages. When CANVAS_TOKEN can read the course, init also records
the course's name and assignment groups and pulls all of its content, so a
course built in Canvas becomes a repository in one step: each module
becomes a directory under modules/ holding its module.yml and its content,
and content in no module goes in unfiled/. Files (PDFs, images) are not
downloaded; run "canvas-sync pull --files" for them. Without a URL, or
without access, init writes a template to fill in.

init also writes a .gitattributes, unless there is one, that keeps large
files such as PDFs, slides and videos in Git LFS. With --ci gitlab or
--ci github, it writes the CI configuration that checks, previews and
publishes the course (.gitlab-ci.yml, or .github/workflows/canvas.yml);
its comments say which variables to set. init does not run git init.`,
		Example: `  canvas-sync init -C my-course https://canvas.example.edu/courses/123
  canvas-sync init -C my-course --ci gitlab https://canvas.example.edu/courses/123
  canvas-sync init -C my-course   # template only`,
		Args: args(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			ciFile, ok := ciFiles[ci]
			if ci != "" && !ok {
				return usagef("--ci is gitlab or github, not %q", ci)
			}
			cfgFile := filepath.Join(a.dir, course.File)
			if _, err := os.Stat(cfgFile); err == nil && !force {
				return fmt.Errorf("%s already exists (use --force to overwrite it)", cfgFile)
			}

			baseURL, courseID := "https://canvas.example.edu", "REPLACE-with-course-id"
			var client *canvas.Client
			var name string
			var groups grading.Config
			if len(args) == 1 {
				var err error
				if baseURL, courseID, err = course.ParseURL(args[0]); err != nil {
					return err
				}
				if token := os.Getenv("CANVAS_TOKEN"); token == "" {
					fmt.Fprintln(cmd.ErrOrStderr(), "CANVAS_TOKEN is not set; not importing existing content")
				} else {
					c := canvas.New(baseURL, token)
					obj, err := c.Get(cmd.Context(), "/api/v1/courses/"+url.PathEscape(courseID))
					if err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "cannot read course %s, not importing existing content: %v\n", courseID, err)
					} else {
						client = c
						name, _ = obj["name"].(string)
						if groups, err = grading.Current(cmd.Context(), c, courseID); err != nil {
							return err
						}
						if groups.Validate() != nil {
							fmt.Fprintln(cmd.ErrOrStderr(), "warning: the course has assignment groups with the same name; rename them in Canvas, then list them under grading: in course.yml")
							groups = grading.Config{}
						}
					}
				}
			}

			if err := os.MkdirAll(a.dir, 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(cfgFile, course.Template(baseURL, courseID, name, groups), 0o644); err != nil {
				return err
			}
			fmt.Fprintln(out, "wrote", cfgFile)
			attrs := filepath.Join(a.dir, course.GitAttributesFile)
			if _, err := os.Stat(attrs); errors.Is(err, os.ErrNotExist) {
				if err := os.WriteFile(attrs, []byte(course.GitAttributes), 0o644); err != nil {
					return err
				}
				fmt.Fprintln(out, "wrote", attrs)
			}
			if ci != "" {
				dest := filepath.Join(a.dir, filepath.FromSlash(ciFile.path))
				if _, err := os.Stat(dest); err == nil && !force {
					return fmt.Errorf("%s already exists (use --force to overwrite it)", dest)
				}
				data, err := ciTemplates.ReadFile(ciFile.file)
				if err != nil {
					return err
				}
				if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(dest, data, 0o644); err != nil {
					return err
				}
				fmt.Fprintln(out, "wrote", dest)
			}

			cfg, err := course.Load(cfgFile)
			if err != nil {
				return err
			}
			cfg.OutcomesIndex(a.dir)
			targets, err := cfg.Targets()
			if err != nil {
				return err
			}
			if client == nil {
				return nil
			}
			s, err := syncer.New(client, courseID, a.dir, targets, out)
			if err != nil {
				return err
			}
			s.Warn = cmd.ErrOrStderr()
			return s.Pull(cmd.Context(), nil)
		},
	}
	cmd.Flags().BoolVarP(&force, "force", "f", false, "overwrite an existing course.yml (and CI configuration)")
	cmd.Flags().StringVar(&ci, "ci", "", "also write the CI configuration for `provider`: gitlab or github")
	return cmd
}
