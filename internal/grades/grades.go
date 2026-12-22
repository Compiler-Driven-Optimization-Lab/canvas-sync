// Package grades uploads grades and comments from a CSV file to Canvas.
package grades

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"cdol-infra-canvas/internal/canvas"
)

// Cell is one grade in a file: a student's mark for an assignment.
type Cell struct {
	UserID       string
	AssignmentID string
	Student      string // as the file names them; may be empty
	Value        string // a score, a grade such as "B+", or "EX" to excuse
	Comment      string
}

// Options says how to read a file.
type Options struct {
	// AssignmentID is the assignment a marks file is for. A gradebook
	// export names its assignments itself and must not be given one.
	AssignmentID string
	// Columns limits a gradebook export to these columns, each given as
	// its header ("Lab 1 (123)"), its name or its assignment ID.
	Columns []string
}

var columnHeader = regexp.MustCompile(`^(.*) \((\d+)\)$`)

// Parse reads grades from either kind of file:
//
//   - a marks file, with user_id and score columns and optionally name and
//     comment, for the one assignment opts names;
//   - a Canvas gradebook export, where the ID column is the student and
//     each "Name (assignment ID)" column an assignment. Its other rows
//     (posting policy, points possible) and read-only columns are ignored.
//
// Cells with neither a value nor a comment are left out: a blank never
// clears a grade.
func Parse(r io.Reader, opts Options) ([]Cell, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("the file is empty")
	}
	header := rows[0]
	col := map[string]int{}
	for i, h := range header {
		h = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
		header[i] = h
		if _, dup := col[h]; !dup {
			col[h] = i
		}
	}
	get := func(row []string, name string) string {
		if i, ok := col[name]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}

	if _, ok := col["user_id"]; ok {
		if _, ok := col["score"]; !ok {
			return nil, errors.New("a marks file needs a score column beside user_id")
		}
		if opts.AssignmentID == "" {
			return nil, errors.New("a marks file is for one assignment; name it with --assignment")
		}
		if len(opts.Columns) > 0 {
			return nil, errors.New("--column applies to a gradebook export, not a marks file")
		}
		var cells []Cell
		for n, row := range rows[1:] {
			c := Cell{
				UserID: get(row, "user_id"), AssignmentID: opts.AssignmentID,
				Student: get(row, "name"), Value: get(row, "score"), Comment: get(row, "comment"),
			}
			if c.Value == "" && c.Comment == "" {
				continue
			}
			if !isID(c.UserID) {
				return nil, fmt.Errorf("line %d has a score but no user_id", n+2)
			}
			cells = append(cells, c)
		}
		return cells, nil
	}

	if _, ok := col["ID"]; !ok {
		return nil, errors.New("not a marks file (user_id and score columns) or a Canvas gradebook export (an ID column)")
	}
	if opts.AssignmentID != "" {
		return nil, errors.New("a gradebook export names its assignments; choose among them with --column, not --assignment")
	}
	type column struct {
		index int
		id    string
	}
	var columns []column
	wanted := map[string]bool{}
	for _, w := range opts.Columns {
		wanted[w] = false
	}
	for i, h := range header {
		m := columnHeader.FindStringSubmatch(h)
		if m == nil {
			continue
		}
		if len(wanted) > 0 {
			hit := false
			for _, key := range []string{h, m[1], m[2]} {
				if _, ok := wanted[key]; ok {
					wanted[key], hit = true, true
				}
			}
			if !hit {
				continue
			}
		}
		columns = append(columns, column{i, m[2]})
	}
	for w, found := range wanted {
		if !found {
			return nil, fmt.Errorf("the gradebook has no column %q", w)
		}
	}
	if len(columns) == 0 {
		return nil, errors.New("the gradebook has no assignment columns")
	}
	var cells []Cell
	for _, row := range rows[1:] {
		id := get(row, "ID")
		if !isID(id) {
			continue // the posting policy and points possible rows
		}
		for _, c := range columns {
			if c.index >= len(row) {
				continue
			}
			if v := strings.TrimSpace(row[c.index]); v != "" {
				cells = append(cells, Cell{UserID: id, AssignmentID: c.id, Student: get(row, "Student"), Value: v})
			}
		}
	}
	return cells, nil
}

func isID(s string) bool {
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}

// Change is a difference between a file and Canvas, which Apply uploads.
type Change struct {
	Cell
	Assignment string // the assignment's name
	Old        string // Canvas's grade, "" when ungraded
	SetGrade   bool   // Value differs from Canvas's grade
	Excuse     bool   // Value is EX: excuse rather than grade
	AddComment bool   // Comment is not yet on the submission
	Note       string // something the grader should know
}

// Plan is what uploading a file would do.
type Plan struct {
	Changes   []Change
	Unchanged int    // cells Canvas already agrees with
	Missing   []Cell // students Canvas has no submission record for
}

// Compare fetches the grades Canvas holds for the cells' assignments and
// works out which cells differ from them.
func Compare(ctx context.Context, c *canvas.Client, course string, cells []Cell) (Plan, error) {
	var plan Plan
	if len(cells) == 0 {
		return plan, nil
	}
	courseAPI := "/api/v1/courses/" + url.PathEscape(course)
	assignments, err := c.List(ctx, courseAPI+"/assignments")
	if err != nil {
		return plan, err
	}
	type assignment struct {
		name   string
		points float64
		scored bool // graded in points, so that points possible is a limit worth noting
	}
	known := map[string]assignment{}
	for _, a := range assignments {
		pts, err := strconv.ParseFloat(str(a["points_possible"]), 64)
		known[str(a["id"])] = assignment{str(a["name"]), pts, err == nil && str(a["grading_type"]) == "points"}
	}
	ids := map[string]bool{}
	for _, cell := range cells {
		ids[cell.AssignmentID] = true
	}
	q := url.Values{"student_ids[]": {"all"}, "include[]": {"submission_comments"}}
	for _, id := range sortedKeys(ids) {
		if _, ok := known[id]; !ok {
			return plan, fmt.Errorf("the course has no assignment %s", id)
		}
		q.Add("assignment_ids[]", id)
	}
	subs, err := c.List(ctx, courseAPI+"/students/submissions?"+q.Encode())
	if err != nil {
		return plan, err
	}
	current := map[[2]string]canvas.Object{}
	for _, s := range subs {
		current[[2]string{str(s["assignment_id"]), str(s["user_id"])}] = s
	}

	for _, cell := range cells {
		s, ok := current[[2]string{cell.AssignmentID, cell.UserID}]
		if !ok {
			plan.Missing = append(plan.Missing, cell)
			continue
		}
		a := known[cell.AssignmentID]
		ch := Change{Cell: cell, Assignment: a.name, Old: str(s["grade"])}
		excused, _ := s["excused"].(bool)
		if excused {
			ch.Old = "EX"
		}
		want, numeric := number(cell.Value)
		switch {
		case cell.Value == "":
		case strings.EqualFold(cell.Value, "EX"):
			ch.Excuse, ch.SetGrade = true, !excused
		case numeric:
			have, graded := number(str(s["score"]))
			ch.SetGrade = excused || !graded || math.Abs(have-want) >= 0.005
			if graded && !excused {
				ch.Old = str(s["score"])
			}
			if deducted, _ := number(str(s["points_deducted"])); ch.SetGrade && deducted > 0 {
				ch.Note = fmt.Sprintf("Canvas deducts %g for lateness from the grade entered", deducted)
			} else if ch.SetGrade && a.scored && want > a.points {
				ch.Note = fmt.Sprintf("above the %g points possible", a.points)
			}
		default:
			ch.SetGrade = excused || cell.Value != str(s["grade"])
		}
		if cell.Comment != "" {
			ch.AddComment = true
			comments, _ := s["submission_comments"].([]any)
			for _, sc := range comments {
				if m, _ := sc.(map[string]any); m != nil && strings.TrimSpace(str(m["comment"])) == cell.Comment {
					ch.AddComment = false
				}
			}
		}
		if ch.SetGrade || ch.AddComment {
			plan.Changes = append(plan.Changes, ch)
		} else {
			plan.Unchanged++
		}
	}
	return plan, nil
}

// Apply uploads changes, several at a time, and returns how many Canvas
// accepted. It stops at the first failure; comparing again afterwards
// shows what is left.
func Apply(ctx context.Context, c *canvas.Client, course string, changes []Change) (int, error) {
	var done atomic.Int32
	err := canvas.Parallel(ctx, len(changes), func(ctx context.Context, i int) error {
		ch := changes[i]
		body := map[string]any{}
		if ch.SetGrade && ch.Excuse {
			body["submission"] = map[string]any{"excuse": true}
		} else if ch.SetGrade {
			body["submission"] = map[string]any{"posted_grade": ch.Value}
		}
		if ch.AddComment {
			body["comment"] = map[string]any{"text_comment": ch.Comment}
		}
		path := "/api/v1/courses/" + url.PathEscape(course) + "/assignments/" + url.PathEscape(ch.AssignmentID) + "/submissions/" + url.PathEscape(ch.UserID)
		got, err := c.Put(ctx, path, body)
		if err != nil {
			return fmt.Errorf("%s, %s: %w", ch.Assignment, ch.Who(), err)
		}
		// Canvas answers 200 to a grade it could not parse and leaves the
		// old one, so check what it stored. A lateness deduction is the
		// one reason a stored score differs from the one entered.
		if want, numeric := number(ch.Value); ch.SetGrade && !ch.Excuse && numeric {
			have, ok := number(str(got["entered_score"]))
			if !ok {
				have, ok = number(str(got["score"]))
			}
			if !ok || math.Abs(have-want) >= 0.005 {
				return fmt.Errorf("%s, %s: Canvas stored %q, not %s", ch.Assignment, ch.Who(), str(got["score"]), ch.Value)
			}
		}
		done.Add(1)
		return nil
	})
	return int(done.Load()), err
}

// Who names the student for messages.
func (c Cell) Who() string {
	if c.Student == "" {
		return "user " + c.UserID
	}
	return c.Student + " (" + c.UserID + ")"
}

// Describe is one line saying what a change does.
func (ch Change) Describe() string {
	var parts []string
	if ch.SetGrade {
		old := ch.Old
		if old == "" {
			old = "ungraded"
		}
		parts = append(parts, old+" -> "+ch.Value)
	}
	if ch.AddComment {
		parts = append(parts, "add comment")
	}
	line := ch.Who() + ": " + strings.Join(parts, ", ")
	if ch.Note != "" {
		line += "  (" + ch.Note + ")"
	}
	return line
}

func number(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
