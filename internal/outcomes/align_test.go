package outcomes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
)

// fakeRubrics serves one assignment's rubric settings and the rubrics
// API, recording writes, over fakeOutcomes' course outcomes.
type fakeRubrics struct {
	mu       sync.Mutex
	settings map[string]any // the assignment's rubric_settings, nil for none
	criteria []any
	writes   []string
}

func (f *fakeRubrics) handler(t *testing.T, outcomesSrv *httptest.Server) http.Handler {
	mux := http.NewServeMux()
	proxy := func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(outcomesSrv.URL + r.URL.RequestURI())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v any
		json.NewDecoder(resp.Body).Decode(&v)
		json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/v1/courses/1/outcome_groups", proxy)
	mux.HandleFunc("/api/v1/courses/1/outcome_group_links", proxy)
	mux.HandleFunc("/api/v1/courses/1/assignments/7", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		a := map[string]any{"id": 7, "name": "Lab 1"}
		if f.settings != nil {
			a["rubric_settings"], a["rubric"] = f.settings, f.criteria
		}
		json.NewEncoder(w).Encode(a)
	})
	rubric := func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `{"id": 30, "associations": [{"id": 40, "association_type": "Assignment", "association_id": 7}]}`)
			return
		}
		if r.Method == http.MethodDelete {
			f.settings = nil
			fmt.Fprint(w, `{}`)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if body["skip_updating_points_possible"] != "true" {
			t.Errorf("skip_updating_points_possible = %v", body["skip_updating_points_possible"])
		}
		if r.Method == http.MethodPut && body["rubric_association_id"] != "40" {
			t.Errorf("update without the association: %v", body)
		}
		rb := body["rubric"].(map[string]any)
		f.settings = map[string]any{"id": 30, "title": rb["title"]}
		f.criteria = nil
		crit := rb["criteria"].(map[string]any)
		for i := 0; i < len(crit); i++ {
			c := crit[fmt.Sprint(i)].(map[string]any)
			f.criteria = append(f.criteria, map[string]any{"outcome_id": c["learning_outcome_id"], "description": c["description"]})
		}
		fmt.Fprint(w, `{}`)
	}
	mux.HandleFunc("/api/v1/courses/1/rubrics", rubric)
	mux.HandleFunc("/api/v1/courses/1/rubrics/30", rubric)
	return mux
}

func TestAlign(t *testing.T) {
	outcomesSrv, _ := fakeOutcomes(t, false)
	fake := &fakeRubrics{}
	srv := httptest.NewServer(fake.handler(t, outcomesSrv))
	defer srv.Close()
	root := t.TempDir()
	file := "vendor_guid,object_type,title,display_name,ratings,,,\nco1,outcome,Explain,CO1,4,Exceeds,0,No\nnew,outcome,Not in Canvas,,,,,\n"
	if err := os.WriteFile(filepath.Join(root, "outcomes.csv"), []byte(file), 0o644); err != nil {
		t.Fatal(err)
	}
	x := &Index{Root: root, Path: "outcomes.csv"}
	c := canvas.New(srv.URL, "token")
	ctx := context.Background()

	if err := x.Align(ctx, c, "1", "7", []string{"co1"}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fake.writes) != "[POST /api/v1/courses/1/rubrics]" || fake.settings["title"] != RubricPrefix+"Lab 1" {
		t.Errorf("create: writes %v, settings %v", fake.writes, fake.settings)
	}
	a := map[string]any{"rubric_settings": fake.settings, "rubric": fake.criteria}
	if got := x.Aligned(a); fmt.Sprint(got) != "[co1]" {
		t.Errorf("Aligned = %v", got)
	}

	// Unchanged, nothing is written.
	fake.writes = nil
	if err := x.Align(ctx, c, "1", "7", []string{"co1"}); err != nil || len(fake.writes) != 0 {
		t.Errorf("unchanged: %v, writes %v", err, fake.writes)
	}

	// An outcome not yet in Canvas, or not in the file, is an error.
	for _, guids := range [][]string{{"new"}, {"nope"}} {
		if err := x.Align(ctx, c, "1", "7", guids); err == nil {
			t.Errorf("%v: no error", guids)
		}
	}

	// A changed list updates the rubric in place; none deletes it.
	fake.criteria = nil
	if err := x.Align(ctx, c, "1", "7", []string{"co1"}); err != nil || !strings.Contains(fmt.Sprint(fake.writes), "PUT /api/v1/courses/1/rubrics/30") {
		t.Errorf("update: %v, writes %v", err, fake.writes)
	}
	if err := x.Align(ctx, c, "1", "7", nil); err != nil || fake.settings != nil {
		t.Errorf("delete: %v, settings %v", err, fake.settings)
	}

	// Someone else's rubric is left alone, and an error to replace.
	fake.settings = map[string]any{"id": 30, "title": "Lab rubric"}
	fake.writes = nil
	if err := x.Align(ctx, c, "1", "7", []string{"co1"}); err == nil || !strings.Contains(err.Error(), `"Lab rubric"`) {
		t.Errorf("foreign rubric: %v", err)
	}
	if err := x.Align(ctx, c, "1", "7", nil); err != nil || len(fake.writes) != 0 {
		t.Errorf("foreign rubric without outcomes: %v, writes %v", err, fake.writes)
	}
	if got := x.Aligned(map[string]any{"rubric_settings": fake.settings, "rubric": []any{map[string]any{"outcome_id": 10}}}); got != nil {
		t.Errorf("Aligned read someone else's rubric: %v", got)
	}

	if got := ParseList(" [co1, co2 co3] "); fmt.Sprint(got) != "[co1 co2 co3]" {
		t.Errorf("ParseList = %v", got)
	}
}
