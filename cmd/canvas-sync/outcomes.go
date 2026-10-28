package main

import (
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"cdol-infra-canvas/internal/outcomes"
)

func (a *app) outcomesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "outcomes",
		Short: "Report what each outcome is aligned with in Canvas",
		Long: `List the outcomes of the course's outcomes file (course.yml's outcomes:)
and what each is aligned with in Canvas: assignments and quizzes through
rubrics (the outcomes: header makes one), quizzes aligned in New Quizzes,
and New Quizzes questions, by their number in the quiz. Synced content is
shown by its file. Question alignments can only be made in New Quizzes;
canvas-sync's pushes keep them.`,
		Args: args(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := a.open(cmd)
			if err != nil {
				return err
			}
			if s.cfg.Outcomes == "" {
				return errors.New("course.yml names no outcomes file (outcomes: outcomes.csv)")
			}
			ctx, course := cmd.Context(), s.cfg.Canvas.CourseID
			index := s.cfg.OutcomesIndex(a.dir)
			local, err := index.Local()
			if err != nil {
				return err
			}
			if _, err := index.Rows(ctx, s.client, course); err != nil {
				return err
			}
			aligned, err := outcomes.Alignments(ctx, s.client, course)
			if err != nil {
				return err
			}
			// Synced assignments and quizzes, by assignment ID.
			files := map[string]string{}
			quizzes := map[string]bool{}
			for _, t := range s.targets {
				key := t.Kind.Spec().Key
				if key != "assignments" && key != "quizzes" {
					continue
				}
				for p, id := range s.syncer.Tracked(t) {
					files[id] = p
					quizzes[id] = key == "quizzes"
				}
			}
			// Question numbers, by quiz and entry ID, fetched as needed.
			numbers := map[string]map[string]int{}
			number := func(quiz, entry string) (int, error) {
				if numbers[quiz] == nil {
					items, err := s.client.List(ctx, "/api/quiz/v1/courses/"+url.PathEscape(course)+"/quizzes/"+url.PathEscape(quiz)+"/items")
					if err != nil {
						return 0, err
					}
					numbers[quiz] = map[string]int{}
					var positions []int
					byPosition := map[int]string{}
					for _, it := range items {
						e, _ := it["entry"].(map[string]any)
						if it["entry_type"] != "Item" {
							continue // stimuli are not numbered
						}
						var pos int
						fmt.Sscan(fmt.Sprint(it["position"]), &pos)
						positions = append(positions, pos)
						byPosition[pos] = fmt.Sprint(e["id"])
					}
					sort.Ints(positions)
					for i, pos := range positions {
						numbers[quiz][byPosition[pos]] = i + 1
					}
				}
				return numbers[quiz][entry], nil
			}
			out := cmd.OutOrStdout()
			for _, row := range local.Rows {
				if row.IsGroup() || row.Deleted() {
					continue
				}
				fmt.Fprintf(out, "%s  %s\n", row.DisplayName(), row.Title())
				id, _ := index.Lookup(row.GUID())
				if id == "" {
					fmt.Fprintln(out, "    not in Canvas yet; push the outcomes file")
					continue
				}
				list := aligned[id]
				if len(list) == 0 {
					fmt.Fprintln(out, "    not aligned")
				}
				for _, al := range list {
					where := al.Title
					if p, ok := files[al.AssignmentID]; ok {
						where = p
					}
					switch {
					case len(al.Questions) > 0:
						for _, q := range al.Questions {
							n, err := number(al.AssignmentID, q.EntryID)
							if err != nil {
								return err
							}
							fmt.Fprintf(out, "    %s, question %d (%s)\n", where, n, q.Title)
						}
					case al.Direct && strings.HasPrefix(al.Title, outcomes.RubricPrefix):
						// The rubric's own title; its assignment is listed too.
					case al.Direct:
						kind := "assignment"
						if quizzes[al.AssignmentID] {
							kind = "quiz"
						}
						fmt.Fprintf(out, "    %s, the whole %s (rubric)\n", where, kind)
					default:
						fmt.Fprintf(out, "    %s, the whole quiz (New Quizzes)\n", where)
					}
				}
			}
			return nil
		},
	}
}
