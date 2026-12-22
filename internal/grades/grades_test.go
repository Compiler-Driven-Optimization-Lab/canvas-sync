package grades

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
)

const gradebook = "\ufeffStudent,ID,SIS User ID,SIS Login ID,Section,Lab 1 (5),\"Essay, part 2 (6)\",Assignments Current Score\n" +
	",,,,,Manual Posting,,\n" +
	"    Points Possible,,,,,10.00,20.00,(read only)\n" +
	"\"Lovelace, Ada\",10,1,ada,A1,8.00,B+,80\n" +
	"\"Turing, Alan\",11,2,alan,A1,9.50,,95\n" +
	"\"Hopper, Grace\",12,3,grace,A1,,EX,\n"

func TestParseGradebook(t *testing.T) {
	cells, err := Parse(strings.NewReader(gradebook), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cells {
		got = append(got, c.UserID+"/"+c.AssignmentID+"="+c.Value)
	}
	if want := "10/5=8.00 10/6=B+ 11/5=9.50 12/6=EX"; strings.Join(got, " ") != want {
		t.Errorf("cells = %v, want %s", got, want)
	}
	if cells[0].Student != "Lovelace, Ada" {
		t.Errorf("student = %q", cells[0].Student)
	}

	for _, column := range []string{"Lab 1 (5)", "Lab 1", "5"} {
		cells, err := Parse(strings.NewReader(gradebook), Options{Columns: []string{column}})
		if err != nil || len(cells) != 2 || cells[1].AssignmentID != "5" {
			t.Errorf("--column %q: %v, %v", column, cells, err)
		}
	}
	if _, err := Parse(strings.NewReader(gradebook), Options{Columns: []string{"Lab 2"}}); err == nil {
		t.Error("an unknown column was accepted")
	}
	if _, err := Parse(strings.NewReader(gradebook), Options{AssignmentID: "5"}); err == nil {
		t.Error("an assignment was accepted for a gradebook")
	}
}

func TestParseMarks(t *testing.T) {
	const marks = "user_id,name,score,comment\n10,\"Lovelace, Ada\",8,Good\n11,\"Turing, Alan\",,\n12,\"Hopper, Grace\",,See me\n"
	cells, err := Parse(strings.NewReader(marks), Options{AssignmentID: "5"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cells) != 2 || cells[0].Value != "8" || cells[0].Comment != "Good" || cells[1].UserID != "12" || cells[1].Value != "" {
		t.Errorf("cells = %+v", cells)
	}
	if _, err := Parse(strings.NewReader(marks), Options{}); err == nil {
		t.Error("a marks file was accepted without an assignment")
	}
	if _, err := Parse(strings.NewReader("user_id,score\n,7\n"), Options{AssignmentID: "5"}); err == nil {
		t.Error("a score without a user was accepted")
	}
	if _, err := Parse(strings.NewReader("who,what\na,b\n"), Options{}); err == nil {
		t.Error("an unrecognized file was accepted")
	}
}

// fakeCanvas holds submissions keyed "assignment/user" and records PUTs.
type fakeCanvas struct {
	mu   sync.Mutex
	subs map[string]map[string]any
	puts []string
}

func (f *fakeCanvas) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	const course = "/api/v1/courses/1"
	switch {
	case r.URL.Path == course+"/assignments":
		fmt.Fprint(w, `[{"id": 5, "name": "Lab 1", "points_possible": 10, "grading_type": "points"},
		                {"id": 6, "name": "Essay", "points_possible": 20, "grading_type": "letter_grade"}]`)
	case r.URL.Path == course+"/students/submissions":
		if got := r.URL.Query()["assignment_ids[]"]; len(got) == 0 || r.URL.Query().Get("student_ids[]") != "all" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		var list []map[string]any
		for _, s := range f.subs {
			list = append(list, s)
		}
		json.NewEncoder(w).Encode(list)
	case r.Method == http.MethodPut:
		var a, u string
		fmt.Sscanf(strings.TrimPrefix(r.URL.Path, course), "/assignments/%s", &a)
		a, u, _ = strings.Cut(a, "/submissions/")
		s := f.subs[a+"/"+u]
		if s == nil {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Submission struct {
				PostedGrade string `json:"posted_grade"`
				Excuse      bool   `json:"excuse"`
			} `json:"submission"`
			Comment struct {
				Text string `json:"text_comment"`
			} `json:"comment"`
		}
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		f.puts = append(f.puts, a+"/"+u+" "+string(raw))
		if g := body.Submission.PostedGrade; g != "" && g != "999" {
			s["grade"], s["excused"] = g, false
			var n json.Number
			if json.Unmarshal([]byte(g), &n) == nil {
				s["score"], s["entered_score"] = n, n
			}
		}
		if body.Submission.Excuse {
			s["excused"], s["grade"], s["score"] = true, nil, nil
		}
		if body.Comment.Text != "" {
			list, _ := s["submission_comments"].([]any)
			s["submission_comments"] = append(list, map[string]any{"comment": body.Comment.Text})
		}
		json.NewEncoder(w).Encode(s)
	default:
		http.NotFound(w, r)
	}
}

func sub(assignment, user int, score any, grade any) map[string]any {
	return map[string]any{"assignment_id": assignment, "user_id": user, "score": score, "grade": grade, "excused": false}
}

func TestCompareAndApply(t *testing.T) {
	fake := &fakeCanvas{subs: map[string]map[string]any{
		"5/10": sub(5, 10, 8, "8"),     // unchanged
		"5/11": sub(5, 11, 7, "7"),     // regraded
		"5/12": sub(5, 12, nil, nil),   // ungraded, gets a comment only
		"6/10": sub(6, 10, 17.4, "B+"), // unchanged letter grade
		"6/12": sub(6, 12, nil, nil),   // to excuse
		"5/13": sub(5, 13, 6, "6"),     // late: Canvas deducted a point
		"6/13": sub(6, 13, 19, "A"),    // letter grade changes
		"5/14": sub(5, 14, 9, "9"),     // comment already there
		"6/14": sub(6, 14, nil, nil),   // already excused
		"5/15": sub(5, 15, nil, nil),   // first grade, over the points possible
		"6/11": sub(6, 11, 12.5, "C"),  // blank in the file
		"5/16": sub(5, 16, 5, "5"),     // excused in Canvas, graded in the file
		"6/16": sub(6, 16, 0, "F"),     // unchanged zero
		"5/17": sub(5, 17, 2.5, "2.5"), // unchanged, written "2.50"
		"5/18": sub(5, 18, 0, "0"),     // zero differs from the file
	}}
	fake.subs["5/13"]["points_deducted"] = 1
	fake.subs["5/14"]["submission_comments"] = []any{map[string]any{"comment": "Nice work\n"}}
	fake.subs["6/14"]["excused"] = true
	fake.subs["5/16"]["excused"] = true
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := canvas.New(srv.URL, "token")
	ctx := context.Background()

	cells := []Cell{
		{UserID: "10", AssignmentID: "5", Value: "8.00"},
		{UserID: "11", AssignmentID: "5", Value: "7.5", Student: "Turing, Alan"},
		{UserID: "12", AssignmentID: "5", Comment: "See me"},
		{UserID: "10", AssignmentID: "6", Value: "B+"},
		{UserID: "12", AssignmentID: "6", Value: "ex"},
		{UserID: "13", AssignmentID: "5", Value: "8"},
		{UserID: "13", AssignmentID: "6", Value: "A-"},
		{UserID: "14", AssignmentID: "5", Value: "9", Comment: "Nice work"},
		{UserID: "14", AssignmentID: "6", Value: "EX"},
		{UserID: "15", AssignmentID: "5", Value: "11"},
		{UserID: "16", AssignmentID: "5", Value: "5"},
		{UserID: "16", AssignmentID: "6", Value: "F"},
		{UserID: "17", AssignmentID: "5", Value: "2.50"},
		{UserID: "18", AssignmentID: "5", Value: "1"},
		{UserID: "77", AssignmentID: "5", Value: "3"}, // not in the course
	}
	plan, err := Compare(ctx, c, "1", cells)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ch := range plan.Changes {
		got = append(got, ch.AssignmentID+"/"+ch.Describe())
	}
	want := []string{
		"5/Turing, Alan (11): 7 -> 7.5",
		"5/user 12: add comment",
		"6/user 12: ungraded -> ex",
		"5/user 13: 6 -> 8  (Canvas deducts 1 for lateness from the grade entered)",
		"6/user 13: A -> A-",
		"5/user 15: ungraded -> 11  (above the 10 points possible)",
		"5/user 16: EX -> 5",
		"5/user 18: 0 -> 1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if plan.Unchanged != 6 || len(plan.Missing) != 1 || plan.Missing[0].UserID != "77" {
		t.Errorf("unchanged = %d, missing = %v", plan.Unchanged, plan.Missing)
	}
	if len(fake.puts) != 0 {
		t.Fatalf("comparing wrote to Canvas: %v", fake.puts)
	}

	done, err := Apply(ctx, c, "1", plan.Changes)
	if err != nil || done != len(want) {
		t.Fatalf("applied %d, %v", done, err)
	}
	sort.Strings(fake.puts)
	puts := strings.Join(fake.puts, "\n")
	for _, p := range []string{
		`5/11 {"submission":{"posted_grade":"7.5"}}`,
		`5/12 {"comment":{"text_comment":"See me"}}`,
		`6/12 {"submission":{"excuse":true}}`,
		`6/13 {"submission":{"posted_grade":"A-"}}`,
	} {
		if !strings.Contains(puts, p) {
			t.Errorf("no PUT %s in:\n%s", p, puts)
		}
	}

	// Canvas now agrees with the file.
	plan, err = Compare(ctx, c, "1", cells)
	if err != nil || len(plan.Changes) != 0 {
		t.Errorf("second comparison: %+v, %v", plan.Changes, err)
	}

	// A grade Canvas did not store is an error, not a silent success.
	if _, err := Apply(ctx, c, "1", []Change{{Cell: Cell{UserID: "10", AssignmentID: "5", Value: "999"}, SetGrade: true}}); err == nil {
		t.Error("a grade Canvas ignored was reported as uploaded")
	}

	if _, err := Compare(ctx, c, "1", []Cell{{UserID: "10", AssignmentID: "404", Value: "1"}}); err == nil {
		t.Error("an unknown assignment was accepted")
	}
}
