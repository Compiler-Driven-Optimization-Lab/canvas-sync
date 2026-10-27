package syncer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/files"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/resource"
)

func TestPlainFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "modules/week-1/module.yml", "name: Week 1\nitems:\n  - overview.page.md\n  - lab.assignment.md\n  - syllabus.pdf\n")
	writeFile(t, root, "modules/week-1/overview.page.md", "---\ntitle: Overview\n---\nSee ![the diagram](./img/diagram.png), [the logo](/unfiled/logo.png) and [the lab](modules/week-1/lab.assignment.md).\n")
	writeFile(t, root, "modules/week-1/lab.assignment.md", "---\ntitle: Lab\n---\nDo it.\n")
	writeFile(t, root, "modules/week-1/syllabus.pdf", "%PDF-1.4\n")
	writeFile(t, root, "modules/week-1/img/diagram.png", "png")
	writeFile(t, root, "modules/week-1/unused.pdf", "%PDF-1.4\n")
	writeFile(t, root, "modules/week-1/.DS_Store", "junk")
	writeFile(t, root, "modules/week-1/notes.md", "draft")
	writeFile(t, root, "unfiled/logo.png", "png")
	writeFile(t, root, "README.pdf", "not under modules/ or unfiled/")

	targets := []kind.Target{{Kind: files.New()}, {Kind: resource.Page}, {Kind: resource.Assignment}, {Kind: modules.New()}}
	r, err := render.New(root, render.Config{}, render.Course{BaseURL: "https://canvas.example.edu", ID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	var warnings bytes.Buffer
	s, err := New(nil, "1", root, targets, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s.Render, s.Warn = r, &warnings

	found, err := s.Files()
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(found["files"]); got != "[modules/week-1/img/diagram.png modules/week-1/syllabus.pdf modules/week-1/unused.pdf unfiled/logo.png]" {
		t.Errorf("files = %s", got)
	}

	if problems := s.Check(); len(problems) != 0 {
		t.Fatalf("problems: %v", problems)
	}
	w := warnings.String()
	if !strings.Contains(w, "modules/week-1/unused.pdf is in modules/week-1/ but neither its module.yml nor any page links to it") ||
		strings.Contains(w, "syllabus.pdf") || strings.Contains(w, "diagram.png") || !strings.Contains(w, "notes.md is not synced") {
		t.Errorf("warnings:\n%s", w)
	}

	// Links name the file's Canvas ID once it is uploaded, and a
	// placeholder before; push refuses the placeholder.
	page, err := s.load("modules/week-1/overview.page.md", resource.Page)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `src="/courses/1/files/new/preview"`) {
		t.Errorf("page before upload:\n%s", page)
	}
	s.state.Entries["modules/week-1/img/diagram.png"] = &Entry{Kind: "files", ID: "77"}
	s.state.Entries["unfiled/logo.png"] = &Entry{Kind: "files", ID: "78"}
	s.state.Entries["modules/week-1/lab.assignment.md"] = &Entry{Kind: "assignments", ID: "5"}
	if page, err = s.load("modules/week-1/overview.page.md", resource.Page); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`src="/courses/1/files/77/preview"`, `href="/courses/1/files/78"`, `href="/courses/1/assignments/5"`} {
		if !strings.Contains(string(page), want) {
			t.Errorf("page after upload lacks %s:\n%s", want, page)
		}
	}
	// Pushed with a link to an object not yet in Canvas, a file is noted
	// to be pushed again.
	delete(s.state.Entries, "unfiled/logo.png")
	s.pushing = true
	if _, err := s.load("modules/week-1/overview.page.md", resource.Page); err != nil {
		t.Fatal(err)
	}
	s.pushing = false
	if got := fmt.Sprint(s.unresolved); got != "map[modules/week-1/overview.page.md:[unfiled/logo.png]]" {
		t.Errorf("unresolved = %s", got)
	}

	// A Git LFS pointer is a problem, and a broken link is one too.
	writeFile(t, root, "modules/week-1/syllabus.pdf", "version https://git-lfs.github.com/spec/v1\noid sha256:ab\nsize 9\n")
	writeFile(t, root, "modules/week-1/overview.page.md", "---\ntitle: Overview\n---\n[gone](./missing.pdf)\n")
	problems := fmt.Sprint(s.Check())
	if !strings.Contains(problems, "syllabus.pdf: is a Git LFS pointer") || !strings.Contains(problems, "missing.pdf is not a file or content that canvas-sync syncs") {
		t.Errorf("problems: %s", problems)
	}
}

// recorder is a kind whose objects all exist in Canvas, unchanged since
// the last sync, and which records deletions.
type recorder struct {
	key, suffix string
	log         *[]string
}

func (r recorder) Spec() kind.Spec {
	return kind.Spec{Key: r.key, Name: r.key, Suffix: r.suffix, Ext: ".txt"}
}
func (r recorder) List(context.Context, *canvas.Client, string) ([]kind.Remote, error) {
	return []kind.Remote{{ID: "1", Version: "v"}}, nil
}
func (recorder) Fetch(context.Context, *canvas.Client, string, string) ([]byte, error) {
	return nil, nil
}
func (recorder) Push(context.Context, *canvas.Client, string, string, []byte) (kind.Pushed, error) {
	return kind.Pushed{}, nil
}
func (r recorder) Delete(_ context.Context, _ *canvas.Client, _, id string) error {
	*r.log = append(*r.log, r.key)
	return nil
}
func (recorder) Check([]byte) (string, error) { return "", nil }

// Deletions run in reverse order, so that a module goes before the
// content it lists, which Canvas would otherwise edit it to drop.
func TestPruneDeletesModulesFirst(t *testing.T) {
	var log []string
	content, mods := recorder{"content", "content", &log}, recorder{"mods", "mod", &log}
	root := t.TempDir()
	s, err := New(nil, "1", root, []kind.Target{{Kind: content}, {Kind: mods}}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s.state.Entries["a.content.txt"] = &Entry{Kind: "content", ID: "1", Version: "v"}
	s.state.Entries["a.mod.txt"] = &Entry{Kind: "mods", ID: "1", Version: "v"}
	s.Prune = true
	if err := s.Push(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(log) != "[mods content]" {
		t.Errorf("deleted in order %v", log)
	}
}

func TestPointerOID(t *testing.T) {
	oid := strings.Repeat("ab", 32)
	if got := pointerOID([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:" + oid + "\nsize 12\n")); got != oid {
		t.Errorf("pointerOID = %q", got)
	}
	for _, not := range []string{"%PDF-1.4", "version https://git-lfs.github.com/spec/v1\noid sha256:short\n"} {
		if got := pointerOID([]byte(not)); got != "" {
			t.Errorf("pointerOID(%q) = %q", not, got)
		}
	}
}

// File settings come from git attributes, and a bad one is a problem.
func TestFileAttributes(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}
	writeFile(t, root, ".gitattributes", "modules/**/solutions/* canvas-access=hidden\nmodules/w/bad.pdf canvas-access=secret\n")
	writeFile(t, root, "modules/w/solutions/a.pdf", "%PDF-1.4\n")
	writeFile(t, root, "modules/w/notes.pdf", "%PDF-1.4\n")
	s, err := New(nil, "1", root, []kind.Target{{Kind: files.New()}}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := s.attributes([]string{"modules/w/solutions/a.pdf", "modules/w/notes.pdf"}, files.New().Attributes())
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(attrs) != "map[modules/w/solutions/a.pdf:map[canvas-access:hidden]]" {
		t.Errorf("attributes = %v", attrs)
	}
	if problems := s.Check(); len(problems) != 0 {
		t.Errorf("problems: %v", problems)
	}
	writeFile(t, root, "modules/w/bad.pdf", "%PDF-1.4\n")
	if problems := fmt.Sprint(s.Check()); !strings.Contains(problems, "bad.pdf: canvas-access is published, hidden or unpublished") {
		t.Errorf("problems: %s", problems)
	}
}

// edited is a kind whose two objects changed in Canvas, by the users in
// by, keyed by object ID.
type edited struct {
	by map[string]string
}

func (edited) Spec() kind.Spec {
	return kind.Spec{Key: "notes", Name: "note", Suffix: "note", Ext: ".txt"}
}
func (edited) List(context.Context, *canvas.Client, string) ([]kind.Remote, error) {
	return []kind.Remote{{ID: "1", Version: "v2"}, {ID: "2", Version: "v2"}}, nil
}
func (edited) Fetch(_ context.Context, _ *canvas.Client, _, id string) ([]byte, error) {
	return []byte("from Canvas " + id), nil
}
func (edited) Push(context.Context, *canvas.Client, string, string, []byte) (kind.Pushed, error) {
	return kind.Pushed{}, nil
}
func (edited) Delete(context.Context, *canvas.Client, string, string) error { return nil }
func (edited) Check([]byte) (string, error)                                 { return "", nil }
func (e edited) EditedBy(_ context.Context, _ *canvas.Client, _, id string) (string, error) {
	return e.by[id], nil
}

// pull --staff-only leaves alone what someone other than staff changed.
func TestPullStaffOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/courses/1/users" || len(r.URL.Query()["enrollment_type[]"]) != 3 {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`[{"id": 10}]`))
	}))
	defer srv.Close()
	root := t.TempDir()
	writeFile(t, root, "a.note.txt", "local a")
	writeFile(t, root, "b.note.txt", "local b")
	var out bytes.Buffer
	s, err := New(canvas.New(srv.URL, "token"), "1", root, []kind.Target{{Kind: edited{by: map[string]string{"1": "10", "2": "99"}}}}, &out)
	if err != nil {
		t.Fatal(err)
	}
	s.state.Entries["a.note.txt"] = &Entry{Kind: "notes", ID: "1", Hash: kind.Hash([]byte("local a")), Version: "v1"}
	s.state.Entries["b.note.txt"] = &Entry{Kind: "notes", ID: "2", Hash: kind.Hash([]byte("local b")), Version: "v1"}
	s.StaffOnly = true
	if err := s.Pull(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(root, "a.note.txt"))
	b, _ := os.ReadFile(filepath.Join(root, "b.note.txt"))
	if string(a) != "from Canvas 1" || string(b) != "local b" || !strings.Contains(out.String(), "b.note.txt: last changed in Canvas by user 99, who is not course staff") {
		t.Errorf("a = %q, b = %q, output:\n%s", a, b, out.String())
	}
}
