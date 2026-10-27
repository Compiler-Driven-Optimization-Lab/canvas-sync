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
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/resource"
)

// fakeCanvas serves the /api/v1 collections of the HTML kinds for course 1,
// storing objects in memory.
type fakeCanvas struct {
	mu    sync.Mutex
	objs  map[string]map[int]map[string]any // collection -> id -> object
	ids   int
	clock int
}

var fakeKinds = map[string]resource.Kind{"pages": resource.Page, "assignments": resource.Assignment}

func newFakeCanvas() *fakeCanvas {
	return &fakeCanvas{objs: map[string]map[int]map[string]any{"pages": {}, "assignments": {}}, ids: 100}
}

// put stores fields as a new or updated object and bumps its updated_at.
func (f *fakeCanvas) put(collection string, id int, fields map[string]any) map[string]any {
	k := fakeKinds[collection]
	obj := f.objs[collection][id]
	if obj == nil {
		obj = map[string]any{k.IDField: id}
		f.objs[collection][id] = obj
	}
	for key, v := range fields {
		obj[key] = v
	}
	if collection == "pages" {
		obj["url"] = kind.Slugify(obj["title"].(string))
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
	case f.objs[collection][id] == nil && r.Method != http.MethodPost:
		http.NotFound(w, r)
		return
	case r.Method == http.MethodGet:
		out = f.objs[collection][id]
	case r.Method == http.MethodDelete:
		out = f.objs[collection][id]
		delete(f.objs[collection], id)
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
		}
		out = f.put(collection, id, body[fakeKinds[collection].Wrapper])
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

func targets() []kind.Target {
	return []kind.Target{
		{Kind: resource.Page, Dir: "pages"},
		{Kind: resource.Assignment, Dir: "assignments"},
	}
}

func newSyncer(t *testing.T, srv *httptest.Server, root string, out io.Writer) *Syncer {
	t.Helper()
	s, err := New(canvas.New(srv.URL, "token"), "1", root, targets(), out)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func expectStatus(t *testing.T, s *Syncer, want map[string]Change) {
	t.Helper()
	items, err := s.Status(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Change{}
	for _, it := range items {
		got[it.Path] = it.Change
	}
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

	s := newSyncer(t, srv, root, io.Discard)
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
	// Pages are pushed before assignments, in target order.
	if a := fake.objs["assignments"][102]; a["name"] != "Lab 1" || a["description"] != "<p>lab</p>\n" {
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

	// Edits on both sides are a conflict that push refuses without -force.
	fake.put("pages", 101, map[string]any{"body": "<p>edited in canvas</p>"})
	expectStatus(t, s, map[string]Change{"pages/home.html": RemoteModified})
	writeFile(t, root, "pages/home.html", "<!--canvas\ntitle: Home\n-->\n<p>edited locally</p>\n")
	expectStatus(t, s, map[string]Change{"pages/home.html": Conflict})
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if body := fake.objs["pages"][101]["body"]; body != "<p>edited in canvas</p>" {
		t.Errorf("push overwrote a conflicting page: %v", body)
	}
	s.Force = true
	if err := s.Push(ctx, []string{"pages"}); err != nil {
		t.Fatal(err)
	}
	if body := fake.objs["pages"][101]["body"]; body != "<p>edited locally</p>\n" {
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
	s := newSyncer(t, srv, root, &out)

	// Pull must not clobber the untracked local file either.
	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 1 || fake.objs["pages"][1]["body"] != "<p>old</p>" {
		t.Fatalf("pages changed without -force: %v\n%s", fake.objs["pages"], out.String())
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

func TestPrune(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	fake.put("pages", 1, map[string]any{"title": "Copy", "body": "<p>copy</p>"})
	fake.put("pages", 2, map[string]any{"title": "Edited", "body": "<p>x</p>"})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	var out bytes.Buffer
	s := newSyncer(t, srv, root, &out)
	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(root, "pages/copy.html"))
	os.Remove(filepath.Join(root, "pages/edited.html"))
	fake.put("pages", 2, map[string]any{"body": "<p>edited in canvas</p>"})

	// Without -prune a deletion is only reported.
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 2 {
		t.Fatal("push deleted without -prune")
	}

	// -prune deletes, but not a page edited in Canvas since the last sync.
	s.Prune = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if fake.objs["pages"][1] != nil || fake.objs["pages"][2] == nil {
		t.Fatalf("pages = %v\n%s", fake.objs["pages"], out.String())
	}
	expectStatus(t, s, map[string]Change{"pages/edited.html": LocalDeleted})

	s.Force = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 0 {
		t.Fatalf("pages = %v", fake.objs["pages"])
	}
	expectStatus(t, s, map[string]Change{})
}

func TestPullOnlyTargetsAreNeverPushed(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	fake.put("assignments", 1, map[string]any{"name": "Quiz-like", "description": "<p>a</p>"})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	s := newSyncer(t, srv, root, io.Discard)
	s.Targets[1].PullOnly = true
	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "assignments/quiz-like.html", "<!--canvas\ntitle: Quiz-like\n-->\n<p>changed</p>\n")
	writeFile(t, root, "assignments/new.html", "<!--canvas\ntitle: New\n-->\n<p>new</p>\n")
	s.Force = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["assignments"]) != 1 || fake.objs["assignments"][1]["description"] != "<p>a</p>" {
		t.Fatalf("pull-only assignments were pushed: %v", fake.objs["assignments"])
	}
}

type upperRenderer struct{}

func (upperRenderer) Fragment(md string) (string, error)      { return md, nil }
func (upperRenderer) Template(_, text string) (string, error) { return text, nil }

// Render stands in for Markdown: it upper-cases the body of a header file.
func (upperRenderer) Render(src []byte) ([]byte, error) {
	d, err := resource.Parse(src)
	if err != nil {
		return nil, err
	}
	d.Body = strings.ToUpper(d.Body)
	return d.Render(), nil
}

func TestMarkdownIsRenderedAndOneWay(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	writeFile(t, root, "pages/about.md", "<!--canvas\ntitle: About\n-->\nhello\n")
	var out bytes.Buffer
	s := newSyncer(t, srv, root, &out)

	if _, err := s.Status(ctx, nil); err == nil {
		t.Fatal("status accepted Markdown without a renderer")
	}
	s.Render = upperRenderer{}
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if body := fake.objs["pages"][101]["body"]; body != "HELLO\n" {
		t.Fatalf("body = %q", body)
	}

	// A Canvas edit is never pulled over the Markdown source.
	fake.put("pages", 101, map[string]any{"body": "<p>edited</p>"})
	s.Force = true
	if err := s.Pull(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root, "pages/about.md")); string(data) != "<!--canvas\ntitle: About\n-->\nhello\n" {
		t.Fatalf("pull overwrote the Markdown source: %q", data)
	}

	writeFile(t, root, "pages/about.html", "<!--canvas\ntitle: About\n-->\n")
	if _, err := s.Status(ctx, nil); err == nil || !strings.Contains(err.Error(), "keep one") {
		t.Fatalf("err = %v, want a duplicate-source error", err)
	}
}

func TestStateForgetsItemsGoneOnBothSides(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	writeFile(t, root, "pages/tmp.html", "<!--canvas\ntitle: Tmp\n-->\n<p>tmp</p>\n")
	s := newSyncer(t, srv, root, io.Discard)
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

func TestIgnoredFilesAreLeftAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("needs git")
	}
	ctx := context.Background()
	fake := newFakeCanvas()
	fake.put("pages", 1, map[string]any{"title": "Draft notes", "body": "<p>remote</p>"})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	writeFile(t, root, ".gitignore", "pages/scratch-*.html\n")
	writeFile(t, root, ".canvasignore", "pages/draft-*\n")
	writeFile(t, root, "pages/scratch-1.html", "<!--canvas\ntitle: Scratch\n-->\n")
	writeFile(t, root, "pages/kept.html", "<!--canvas\ntitle: Kept\n-->\n<p>kept</p>\n")

	s := newSyncer(t, srv, root, io.Discard)
	// The Canvas page would be pulled to pages/draft-notes.html, which is
	// ignored; the scratch file is ignored by git.
	expectStatus(t, s, map[string]Change{"pages/kept.html": LocalNew})
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// A synced file that becomes ignored is not reported deleted, so prune
	// cannot delete its page.
	writeFile(t, root, ".canvasignore", "pages/draft-*\npages/kept.html\n")
	os.Remove(filepath.Join(root, "pages/kept.html"))
	s.Prune = true
	expectStatus(t, s, map[string]Change{})
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.objs["pages"]) != 2 {
		t.Errorf("pages = %v", fake.objs["pages"])
	}
}

func TestForcedPushRestoresCanvasEdits(t *testing.T) {
	ctx := context.Background()
	fake := newFakeCanvas()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	root := t.TempDir()
	writeFile(t, root, "pages/p.html", "<!--canvas\ntitle: P\n-->\n<p>repo</p>\n")
	s := newSyncer(t, srv, root, io.Discard)
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	fake.put("pages", 101, map[string]any{"body": "<p>edited in canvas</p>"})

	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if fake.objs["pages"][101]["body"] != "<p>edited in canvas</p>" {
		t.Fatal("push without --force overwrote a Canvas edit")
	}
	s.Force = true
	if err := s.Push(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if fake.objs["pages"][101]["body"] != "<p>repo</p>\n" {
		t.Errorf("forced push did not restore the page: %v", fake.objs["pages"][101]["body"])
	}
	expectStatus(t, s, map[string]Change{})
}
