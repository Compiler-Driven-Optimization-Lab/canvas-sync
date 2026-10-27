package outcomes

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cdol-infra-canvas/internal/canvas"
)

// fakeOutcomes serves a course's outcome groups and links, and an import
// that succeeds on the second poll, or fails with errors.
func fakeOutcomes(t *testing.T, failing bool) (*httptest.Server, *atomic.Int32) {
	var polls, imports atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/courses/1/outcome_groups", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id": 1, "title": "Course", "parent_outcome_group": null},
			{"id": 2, "title": "Caches", "vendor_guid": "caches", "parent_outcome_group": {"id": 1}},
			{"id": 3, "title": "Made in Canvas", "parent_outcome_group": {"id": 2}}]`)
	})
	mux.HandleFunc("/api/v1/courses/1/outcome_group_links", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("outcome_style") != "full" {
			t.Errorf("links without outcome_style=full")
		}
		fmt.Fprint(w, `[{"outcome_group": {"id": 2}, "outcome": {"id": 10, "vendor_guid": "co1", "title": "Explain", "display_name": "CO1",
				"description": "<p>x</p>", "calculation_method": "highest", "mastery_points": 3.0, "ratings": [{"points": 4.0, "description": "Exceeds"}, {"points": 0.0, "description": "No"}]}},
			{"outcome_group": {"id": 1}, "outcome": {"id": 11, "title": "No guid", "calculation_method": "n_mastery", "calculation_int": 2}}]`)
	})
	mux.HandleFunc("/api/v1/courses/1/outcome_imports", func(w http.ResponseWriter, r *http.Request) {
		file, _, err := r.FormFile("attachment")
		if err != nil || r.URL.Query().Get("import_type") != "instructure_csv" {
			t.Errorf("import request: %v %s", err, r.URL)
			return
		}
		data, _ := io.ReadAll(file)
		if !strings.HasPrefix(string(data), "vendor_guid,") {
			t.Errorf("imported %q", data)
		}
		imports.Add(1)
		fmt.Fprint(w, `{"id": 5, "workflow_state": "created", "processing_errors": []}`)
	})
	mux.HandleFunc("/api/v1/courses/1/outcome_imports/5", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case polls.Add(1) < 2:
			fmt.Fprint(w, `{"id": 5, "workflow_state": "importing"}`)
		case failing:
			fmt.Fprint(w, `{"id": 5, "workflow_state": "failed", "processing_errors": [[3, "Points for rating tier 2 not present"]]}`)
		default:
			fmt.Fprint(w, `{"id": 5, "workflow_state": "succeeded", "processing_errors": []}`)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &imports
}

func TestKind(t *testing.T) {
	pollInterval = time.Millisecond
	srv, imports := fakeOutcomes(t, false)
	c := canvas.New(srv.URL, "token")
	k := New("outcomes.csv", &Index{Path: "outcomes.csv"})
	ctx := context.Background()

	remotes, err := k.List(ctx, c, "1")
	if err != nil || len(remotes) != 1 || remotes[0].Path != "outcomes.csv" {
		t.Fatalf("List = %v, %v", remotes, err)
	}
	data, err := k.Fetch(ctx, c, "1", remotes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	want := "caches,group,Caches,,,,,,,,,,,\n" +
		"canvas_outcome_group:3,group,Made in Canvas,,,,,,caches,,,,,\n" +
		"canvas_outcome:11,outcome,No guid,,,n_mastery,2,,,,,,,\n" +
		"co1,outcome,Explain,<p>x</p>,CO1,highest,,3,caches,,4,Exceeds,0,No\n"
	if !strings.HasSuffix(string(data), want) {
		t.Errorf("fetched:\n%s\nwant to end with:\n%s", data, want)
	}
	if _, err := Parse(data); err != nil {
		t.Errorf("the fetched file does not parse: %v", err)
	}
	if id, ok, _ := k.Index.ID(ctx, c, "1", "co1"); !ok || id != "10" || k.Index.GUID("11") != "canvas_outcome:11" {
		t.Errorf("index: co1 is %q, 11 is %q", id, k.Index.GUID("11"))
	}

	pushed, err := k.Push(ctx, c, "1", "outcomes", data)
	if err != nil || imports.Load() != 1 || pushed.Version != remotes[0].Version {
		t.Errorf("Push = %+v, %v after %d imports", pushed, err, imports.Load())
	}
	if _, err := k.Push(ctx, c, "1", "outcomes", []byte("vendor_guid,object_type,title\nbad guid,outcome,T\n")); err == nil {
		t.Error("pushed a file that does not parse")
	}

	srv, _ = fakeOutcomes(t, true)
	k = New("outcomes.csv", &Index{})
	if _, err := k.Push(ctx, canvas.New(srv.URL, "token"), "1", "outcomes", data); err == nil || !strings.Contains(err.Error(), "line 3: Points for rating tier 2") {
		t.Errorf("failed import: %v", err)
	}
}
