package main

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/submissions"
	"cdol-infra-canvas/internal/syncer"
)

func (a *app) submissionsCmd() *cobra.Command {
	var out string
	var all, attempts bool
	cmd := &cobra.Command{
		Use:   "submissions (<assignment>... | --all) --output <dir>",
		Short: "Download students' submissions to assignments",
		Long: `Download the submissions to assignments into a directory: a folder per
assignment holding a folder per student, with their uploaded files, text
entries and links, and a submissions.csv index with each student's
attempt, submission time, lateness and score.

An assignment is a synced file (an assignment, a graded discussion or a
quiz) or a Canvas assignment ID. Files already downloaded are skipped, so
running it again fetches only new submissions.

Submissions are students' data: keep them out of the course repository,
or make sure git ignores the directory.`,
		Example: `  canvas-sync submissions modules/week-1/lab-1.assignment.md -o ~/grading
  canvas-sync submissions 814923 814924 -o ~/grading --attempts
  canvas-sync submissions --all -o ~/grading`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if out == "" {
				return usagef("--output is required")
			}
			if all == (len(args) > 0) {
				return usagef("give assignments or --all, not both or neither")
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			c, err := a.client(cfg)
			if err != nil {
				return err
			}
			course := cfg.Canvas.CourseID
			var ids []string
			if all {
				list, err := c.List(cmd.Context(), "/api/v1/courses/"+url.PathEscape(course)+"/assignments")
				if err != nil {
					return err
				}
				for _, asg := range list {
					ids = append(ids, fmt.Sprint(asg["id"]))
				}
			}
			for _, arg := range args {
				id, err := a.assignmentID(cmd, c, course, arg)
				if err != nil {
					return err
				}
				ids = append(ids, id)
			}
			warnIfTracked(cmd, out)
			for _, id := range ids {
				sum, err := submissions.Download(cmd.Context(), c, course, id, submissions.Options{Dir: out, AllAttempts: attempts}, cmd.ErrOrStderr())
				if err != nil {
					return fmt.Errorf("assignment %s: %w", id, err)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: %d submitted (%d new files), %d not submitted\n", sum.Dir, sum.Submitted, sum.Files, sum.Unsubmitted)
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "`directory` to download into (required)")
	cmd.Flags().BoolVar(&all, "all", false, "download every assignment in the course")
	cmd.Flags().BoolVar(&attempts, "attempts", false, "keep every attempt, in attempt-N folders")
	return cmd
}

// assignmentID resolves a synced file or a Canvas ID to an assignment ID.
func (a *app) assignmentID(cmd *cobra.Command, c *canvas.Client, course, ref string) (string, error) {
	if _, err := strconv.Atoi(ref); err == nil {
		return ref, nil
	}
	paths, err := a.relPaths([]string{ref})
	if err != nil {
		return "", err
	}
	state, err := syncer.LoadState(filepath.Join(a.dir, syncer.StateFile))
	if err != nil {
		return "", err
	}
	e, ok := state.Entries[paths[0]]
	if !ok {
		return "", fmt.Errorf("%s is not a synced file or an assignment ID", ref)
	}
	courseAPI := "/api/v1/courses/" + url.PathEscape(course)
	switch e.Kind {
	case "assignments", "quizzes":
		return e.ID, nil // a New Quiz's ID is its assignment's
	case "discussions", "classic_quizzes":
		path := courseAPI + "/discussion_topics/" + e.ID
		if e.Kind == "classic_quizzes" {
			path = courseAPI + "/quizzes/" + e.ID
		}
		obj, err := c.Get(cmd.Context(), path)
		if err != nil {
			return "", err
		}
		if obj["assignment_id"] == nil {
			return "", fmt.Errorf("%s is not graded, so it has no submissions", ref)
		}
		return fmt.Sprint(obj["assignment_id"]), nil
	}
	return "", fmt.Errorf("%s is a %s, which has no submissions", ref, e.Kind)
}

// warnIfTracked warns when the output directory is in a git work tree that
// does not ignore it, where students' work could be committed.
func warnIfTracked(cmd *cobra.Command, dir string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	if exec.Command("git", "-C", dir, "rev-parse", "--is-inside-work-tree").Run() != nil {
		return
	}
	if exec.Command("git", "-C", dir, "check-ignore", "-q", ".").Run() == nil {
		return
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is inside a git repository that does not ignore it; students' submissions could be committed\n", dir)
}
