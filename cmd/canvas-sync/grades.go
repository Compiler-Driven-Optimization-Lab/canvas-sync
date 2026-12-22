package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/grades"
	"cdol-infra-canvas/internal/submissions"
)

// folderID finds the assignment ID in a folder the submissions command made.
var folderID = regexp.MustCompile(`-(\d+)$`)

func (a *app) gradesCmd() *cobra.Command {
	var courseURL, assignment string
	var columns []string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "grades <file.csv>",
		Short: "Upload grades and comments from a CSV file",
		Long: `Upload the grades in a CSV file to the Canvas gradebook. The file is
compared with Canvas first, and only the cells that differ are uploaded, so
running it again changes nothing and a file can be uploaded as it fills in.
Blank cells are skipped: a blank never clears a grade.

The file is one of:

  A marks file    Columns user_id and score, and optionally name and
                  comment, for one assignment. The submissions command
                  writes one, marks.csv, in each assignment's folder; from
                  there the assignment is known, and elsewhere --assignment
                  names it. A comment is added to the student's submission
                  unless it is already there.

  A gradebook     Canvas's own export (Grades > Export): the ID column is
                  the student and each "Name (ID)" column an assignment.
                  Every assignment column is compared unless --column
                  chooses some. Read-only columns are ignored.

A score is a number, a grade in the assignment's own scheme ("B+",
"complete"), or EX to excuse the student. Canvas applies an assignment's
late policy to the score entered. Grades for an assignment set to post
manually stay hidden from students until they are posted in Canvas.`,
		Example: `  canvas-sync grades ~/grading/lab-1-814923/marks.csv --dry-run
  canvas-sync grades marks.csv --assignment modules/week-1/lab-1.assignment.md
  canvas-sync grades gradebook.csv --column "Lab 1" --column 814924
  canvas-sync grades gradebook.csv --course https://canvas.example.edu/courses/123`,
		Args: args(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, argv []string) error {
			c, courseID, err := a.remote(courseURL)
			if err != nil {
				return err
			}
			f, err := os.Open(argv[0])
			if err != nil {
				return err
			}
			defer f.Close()
			opts := grades.Options{Columns: columns}
			if assignment != "" {
				if opts.AssignmentID, err = a.assignmentID(cmd, c, courseID, assignment); err != nil {
					return err
				}
			} else if abs, err := filepath.Abs(argv[0]); err == nil && filepath.Base(abs) == submissions.MarksFile {
				// In a folder the submissions command made, named for its assignment.
				if m := folderID.FindStringSubmatch(filepath.Base(filepath.Dir(abs))); m != nil {
					opts.AssignmentID = m[1]
				}
			}
			cells, err := grades.Parse(f, opts)
			if err != nil {
				return fmt.Errorf("%s: %w", argv[0], err)
			}
			plan, err := grades.Compare(cmd.Context(), c, courseID, cells)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			last := ""
			for _, ch := range plan.Changes {
				if heading := fmt.Sprintf("%s (%s)", ch.Assignment, ch.AssignmentID); heading != last {
					fmt.Fprintln(out, heading)
					last = heading
				}
				fmt.Fprintln(out, "  "+ch.Describe())
			}
			for _, cell := range plan.Missing {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is not a student assigned assignment %s; skipped\n", cell.Who(), cell.AssignmentID)
			}
			if dryRun {
				fmt.Fprintf(out, "%d to upload, %d already in Canvas, %d skipped (dry run)\n", len(plan.Changes), plan.Unchanged, len(plan.Missing))
				return nil
			}
			done, err := grades.Apply(cmd.Context(), c, courseID, plan.Changes)
			fmt.Fprintf(out, "%d uploaded, %d already in Canvas, %d skipped\n", done, plan.Unchanged, len(plan.Missing))
			return err
		},
	}
	cmd.Flags().StringVarP(&assignment, "assignment", "a", "", "the marks file's assignment: a synced `file` or a Canvas assignment ID")
	cmd.Flags().StringArrayVar(&columns, "column", nil, "upload only this gradebook `column`, by header, name or assignment ID (repeatable)")
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "show what would be uploaded without changing Canvas")
	courseFlag(cmd, &courseURL)
	return cmd
}

// courseFlag adds --course to a command that needs only the course, not
// its repository, so that grading can happen in a folder of its own.
func courseFlag(cmd *cobra.Command, courseURL *string) {
	cmd.Flags().StringVar(courseURL, "course", "", "the course's `URL`, instead of the one in course.yml")
}

// remote connects to the course at courseURL, or to course.yml's when
// that is empty.
func (a *app) remote(courseURL string) (*canvas.Client, string, error) {
	cfg := &course.Config{}
	if courseURL != "" {
		base, id, err := course.ParseURL(courseURL)
		if err != nil {
			return nil, "", usageError{err}
		}
		cfg.Canvas.BaseURL, cfg.Canvas.CourseID = base, id
	} else {
		var err error
		if cfg, err = a.config(); err != nil {
			return nil, "", fmt.Errorf("%w, or give --course", err)
		}
	}
	c, err := a.client(cfg)
	return c, cfg.Canvas.CourseID, err
}
