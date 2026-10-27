package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewAndMvKeepModulesConsistent(t *testing.T) {
	t.Setenv("CANVAS_TOKEN", "")
	root := t.TempDir()
	ctx := context.Background()
	var out bytes.Buffer
	cs := func(args ...string) {
		t.Helper()
		out.Reset()
		if err := run(ctx, append([]string{"-C", root}, args...), &out, &out); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out.String())
		}
	}
	read := func(p string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	cs("init", "https://canvas.example.edu/courses/1")
	cs("new", "module", "Week 1")
	cs("new", "module", "Week 2")
	cs("new", "page", "Intro", "-m", filepath.Join(root, "modules", "week-1"))
	cs("new", "quiz", "Caches", "-m", filepath.Join(root, "modules", "week-1"))
	cs("new", "page", "Syllabus")
	if got := read("modules/week-1/module.yml"); !strings.HasSuffix(got, "  - header: Overview\n  - intro.page.md\n  - caches.quiz.md\n") {
		t.Errorf("week-1/module.yml =\n%s", got)
	}
	week2 := read("modules/week-2/module.yml") + "prerequisites: [../week-1]\n"
	week2 = strings.Replace(week2, "  - header: Overview\n", "  - header: Overview\n  - ../week-1/intro.page.md\n  - /unfiled/syllabus.page.md\n", 1)
	if err := os.WriteFile(filepath.Join(root, "modules", "week-2", "module.yml"), []byte(week2), 0o644); err != nil {
		t.Fatal(err)
	}
	cs("check")

	cs("mv", filepath.Join(root, "modules", "week-1"), filepath.Join(root, "modules", "caches"))
	cs("mv", filepath.Join(root, "unfiled", "syllabus.page.md"), filepath.Join(root, "modules", "week-2", "syllabus.page.md"))
	got := read("modules/week-2/module.yml")
	for _, want := range []string{"  - ../caches/intro.page.md\n", "  - syllabus.page.md\n", "prerequisites: [../caches]"} {
		if !strings.Contains(got, want) {
			t.Errorf("week-2/module.yml lacks %q:\n%s", want, got)
		}
	}
	cs("check")

	// Content a module's directory holds but does not list is reported.
	if err := os.WriteFile(filepath.Join(root, "modules", "caches", "stray.page.md"), []byte("---\ntitle: Stray\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "modules", "caches", "notes.md"), []byte("notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	cs("check")
	for _, want := range []string{"stray.page.md is in modules/caches/ but its module.yml does not list it", "notes.md is not synced"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("check output lacks %q:\n%s", want, out.String())
		}
	}
}
