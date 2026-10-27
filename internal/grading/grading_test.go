package grading

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/canvas"
)

func TestPlanAndGroups(t *testing.T) {
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/courses/1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes = append(writes, r.Method+" course")
		}
		fmt.Fprint(w, `{"id": 1, "apply_assignment_group_weights": false}`)
	})
	mux.HandleFunc("/api/v1/courses/1/assignment_groups", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes = append(writes, r.Method+" groups")
			fmt.Fprint(w, `{}`)
			return
		}
		fmt.Fprint(w, `[{"id": 10, "name": "Labs", "position": 1, "group_weight": 50, "rules": {"never_drop": [3]}},
			{"id": 11, "name": "Old", "position": 2, "group_weight": 0, "rules": {}, "assignments": [{"id": 1}]},
			{"id": 12, "name": "Empty", "position": 3, "group_weight": 0, "rules": {}, "assignments": []}]`)
	})
	mux.HandleFunc("/api/v1/courses/1/assignment_groups/", func(w http.ResponseWriter, r *http.Request) {
		writes = append(writes, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/courses/1/assignment_groups/"))
		fmt.Fprint(w, `{}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := canvas.New(srv.URL, "token")
	ctx := context.Background()

	on := true
	changes, err := Plan(ctx, c, "1", Config{Weighted: &on, Groups: []Group{{Name: "Labs", Weight: 60}, {Name: "Quizzes", Weight: 40, DropLowest: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	var whats []string
	for _, ch := range changes {
		whats = append(whats, fmt.Sprintf("%s local=%t blocked=%t", ch.What, ch.Local, ch.Blocked != ""))
	}
	want := []string{
		"set weighted grading to true local=true blocked=false",
		"update group \"Labs\": weight 50 → 60 local=true blocked=false",
		"create group \"Quizzes\" local=true blocked=false",
		"delete group \"Old\" local=false blocked=true",
		"delete group \"Empty\" local=false blocked=false",
	}
	if strings.Join(whats, "\n") != strings.Join(want, "\n") {
		t.Fatalf("plan:\n%s\nwant:\n%s", strings.Join(whats, "\n"), strings.Join(want, "\n"))
	}
	for _, ch := range changes {
		if ch.Blocked == "" {
			if err := ch.Apply(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if fmt.Sprint(writes) != "[PUT course PUT 10 POST groups DELETE 12]" {
		t.Errorf("writes = %v", writes)
	}

	g := &Groups{Names: []string{"Labs"}}
	if id, err := g.ID(ctx, c, "1", "Labs"); err != nil || id != "10" {
		t.Errorf("ID(Labs) = %q, %v", id, err)
	}
	if _, err := g.ID(ctx, c, "1", "Old"); err == nil {
		t.Error("a group missing from course.yml resolved")
	}
	if name, _ := g.Name(ctx, c, "1", "11"); name != "Old" {
		t.Errorf("Name(11) = %q", name)
	}
}
