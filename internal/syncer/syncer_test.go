package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/resource"
)

// fakeCanvas serves the subset of the Canvas API used by the syncer for
// course 1, storing objects in memory.
type fakeCanvas struct {
	mu    sync.Mutex
	objs  map[string]map[int]map[string]any // collection -> id -> object
	ids   int
	clock int
}

func newFakeCanvas() *fakeCanvas {
	return &fakeCanvas{objs: map[string]map[int]map[string]any{"pages": {}, "assignments": {}}, ids: 100}
}

func kindFor(collection string) resource.Kind {
	if collection == "pages" {
		return resource.Page
	}
	return resource.Assignment
}

// put stores obj as a new or updated object and bumps its updated_at.
func (f *fakeCanvas) put(collection string, id int, fields map[string]any) map[string]any {
	k := kindFor(collection)
	obj := f.objs[collection][id]
	if obj == nil {
		obj = map[string]any{k.IDField: id}
		f.objs[collection][id] = obj
	}
	for key, v := range fields {
		obj[key] = v
	}
	if collection == "pages" {
		obj["url"] = resource.Slugify(obj["title"].(string))
	}
	f.clock++
	obj["updated_at"] = fmt.Sprintf("2026-01-01T00:00:%02dZ", f.clock)
	return obj
}

func (f *fakeCanvas) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/courses/1/"), "/")
	collection := parts[0]
	if f.objs[collection] == nil {
		http.NotFound(w, r)
		return
	}
	var id int
	if len(parts) > 1 {
		id, _ = strconv.Atoi(parts[1])
	}

	var out any
	switch {
	case r.Method == http.MethodGet && len(parts) == 1:
		ids := make([]int, 0)
		for id := range f.objs[collection] {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		list := []map[string]any{}
		for _, id := range ids {
			list = append(list, f.objs[collection][id])
		}
		out = list
	case r.Method == http.MethodGet:
		if f.objs[collection][id] == nil {
			http.NotFound(w, r)
			return
		}
		out = f.objs[collection][id]
	case r.Method == http.MethodPost || r.Method == http.MethodPut:
		var body map[string]map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if err := dec.Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodPost {
			f.ids++
			id = f.ids
		} else if f.objs[collection][id] == nil {
			http.NotFound(w, r)
			return
		}
		out = f.put(collection, id, body[kindFor(collection).Wrapper])
	default:
		http.Error(w, "unsupported", http.StatusMethodNotAllowed)
		return
	}
	json.NewEncoder(w).Encode(out)
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func statusMap(t *testing.T, s *Syncer) map[string]Change {
	t.Helper()
	items, err := s.Status(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Change{}
	for _, it := range items {
		got[it.Path] = it.Change
	}
	return got
}

func expectStatus(t *testing.T, s *Syncer, want map[string]Change) {
	t.Helper()
	got := statusMap(t, s)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("status = %v, want %v", got, want)
	}
}

func TestSyncCycle(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	fake.put("pages", 1, map[string]any{"title": "Syllabus", "body": "<p>syllabus</p>", "published": true})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	writeFile(t, root, "pages/home.html", "<!--canvas\ntitle: Home\nfront_page: true\n-->\n<p>home</p>\n")
	writeFile(t, root, "assignments/lab-1.html", "<!--canvas\ntitle: Lab 1\npoints_possible: 10\n-->\n<p>lab</p>\n")

	s, err := New(canvas.New(srv.URL, "token"), "1", root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	expectStatus(t, s, map[string]Change{
		"assignments/lab-1.html": LocalNew,
		"pages/home.html":        LocalNew,
		"pages/syllabus.html":    RemoteNew,
	})

	// A dry run changes nothing.
	s.DryRun = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	s.DryRun = false
	if len(fake.objs["pages"]) != 1 {
		t.Fatal("dry run created a page")
	}

	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if a := fake.objs["assignments"][101]; a["name"] != "Lab 1" || a["description"] != "<p>lab</p>\n" {
		t.Errorf("assignment = %v", a)
	}
	expectStatus(t, s, map[string]Change{"pages/syllabus.html": RemoteNew})

	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	expectStatus(t, s, map[string]Change{})
	data, _ := os.ReadFile(filepath.Join(root, "pages/syllabus.html"))
	if want := "<!--canvas\ntitle: Syllabus\npublished: true\n-->\n<p>syllabus</p>\n"; string(data) != want {
		t.Errorf("pulled file = %q, want %q", data, want)
	}

	// Edits on both sides are a conflict that push refuses without --force.
	fake.put("pages", 102, map[string]any{"body": "<p>edited in canvas</p>"})
	expectStatus(t, s, map[string]Change{"pages/home.html": RemoteModified})
	writeFile(t, root, "pages/home.html", "<!--canvas\ntitle: Home\n-->\n<p>edited locally</p>\n")
	expectStatus(t, s, map[string]Change{"pages/home.html": Conflict})
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if body := fake.objs["pages"][102]["body"]; body != "<p>edited in canvas</p>" {
		t.Errorf("push overwrote a conflicting page: %v", body)
	}
	s.Force = true
	if err := s.Push(ctx, []string{"pages"}); err != nil {
		t.Fatal(err)
	}
	if body := fake.objs["pages"][102]["body"]; body != "<p>edited locally</p>\n" {
		t.Errorf("forced push did not overwrite: %v", body)
	}
	expectStatus(t, s, map[string]Change{})
}

func TestPushAdoptsSameTitleOnlyWithForce(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	fake.put("pages", 1, map[string]any{"title": "Home", "body": "<p>old</p>"})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	writeFile(t, root, "pages/home.html", "<!--canvas\ntitle: Home\n-->\n<p>new</p>\n")
	var out bytes.Buffer
	s, err := New(canvas.New(srv.URL, "token"), "1", root, &out)
	if err != nil {
		t.Fatal(err)
	}

	// Pull must not clobber the untracked local file either.
	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 1 || fake.objs["pages"][1]["body"] != "<p>old</p>" {
		t.Fatalf("pages changed without --force: %v\n%s", fake.objs["pages"], out.String())
	}

	s.Force = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 1 || fake.objs["pages"][1]["body"] != "<p>new</p>\n" {
		t.Fatalf("forced push did not adopt the page: %v", fake.objs["pages"])
	}
	expectStatus(t, s, map[string]Change{})
}

func TestStateForgetsItemsGoneOnBothSides(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	writeFile(t, root, "pages/tmp.html", "<!--canvas\ntitle: Tmp\n-->\n<p>tmp</p>\n")
	s, err := New(canvas.New(srv.URL, "token"), "1", root, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}

	os.Remove(filepath.Join(root, "pages/tmp.html"))
	expectStatus(t, s, map[string]Change{"pages/tmp.html": LocalDeleted})
	delete(fake.objs["pages"], 101)
	expectStatus(t, s, map[string]Change{})

	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadState(filepath.Join(root, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Entries) != 0 {
		t.Errorf("state still has %v", reloaded.Entries)
	}
}
