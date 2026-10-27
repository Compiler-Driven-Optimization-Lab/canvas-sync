package syncer

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/files"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/resource"
)

func TestPlainFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "modules/week-1/module.yml", "name: Week 1\nitems:\n  - overview.page.md\n  - syllabus.pdf\n")
	writeFile(t, root, "modules/week-1/overview.page.md", "---\ntitle: Overview\n---\nSee ![the diagram](img/diagram.png) and [the logo](/unfiled/logo.png).\n")
	writeFile(t, root, "modules/week-1/syllabus.pdf", "%PDF-1.4\n")
	writeFile(t, root, "modules/week-1/img/diagram.png", "png")
	writeFile(t, root, "modules/week-1/unused.pdf", "%PDF-1.4\n")
	writeFile(t, root, "modules/week-1/.DS_Store", "junk")
	writeFile(t, root, "modules/week-1/notes.md", "draft")
	writeFile(t, root, "unfiled/logo.png", "png")
	writeFile(t, root, "README.pdf", "not under modules/ or unfiled/")

	targets := []kind.Target{{Kind: files.New()}, {Kind: resource.Page}, {Kind: modules.New()}}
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
	if page, err = s.load("modules/week-1/overview.page.md", resource.Page); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `src="/courses/1/files/77/preview"`) || !strings.Contains(string(page), `href="/courses/1/files/78"`) {
		t.Errorf("page after upload:\n%s", page)
	}
	delete(s.state.Entries, "unfiled/logo.png")
	s.pushing = true
	if _, err := s.load("modules/week-1/overview.page.md", resource.Page); err == nil || !strings.Contains(err.Error(), "unfiled/logo.png, which is not uploaded yet") {
		t.Errorf("push with a file not uploaded: %v", err)
	}
	s.pushing = false

	// A Git LFS pointer is a problem, and a broken link is one too.
	writeFile(t, root, "modules/week-1/syllabus.pdf", "version https://git-lfs.github.com/spec/v1\noid sha256:ab\nsize 9\n")
	writeFile(t, root, "modules/week-1/overview.page.md", "---\ntitle: Overview\n---\n[gone](missing.pdf)\n")
	problems := fmt.Sprint(s.Check())
	if !strings.Contains(problems, "syllabus.pdf: is a Git LFS pointer") || !strings.Contains(problems, "missing.pdf is not a file canvas-sync uploads") {
		t.Errorf("problems: %s", problems)
	}
}
