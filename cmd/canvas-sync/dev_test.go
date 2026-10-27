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

func TestQuestionFiles(t *testing.T) {
	t.Setenv("CANVAS_TOKEN", "")
	root := t.TempDir()
	ctx := context.Background()
	var out bytes.Buffer
	cs := func(args ...string) error {
		t.Helper()
		out.Reset()
		return run(ctx, append([]string{"-C", root}, args...), &out, &out)
	}
	must := func(args ...string) {
		t.Helper()
		if err := cs(args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out.String())
		}
	}
	file := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	write := func(p, data string) {
		t.Helper()
		if err := os.WriteFile(file(p), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	must("init", "https://canvas.example.edu/courses/1")
	must("new", "module", "Week 1")
	must("new", "quiz", "Caches", "-m", file("modules/week-1"))
	must("new", "question", "AMAT", "-b", file("bank/caches"))
	must("new", "question", "Order levels")
	if _, err := os.Stat(file("bank/order-levels.question.md")); err != nil {
		t.Fatal(err)
	}
	// A question file in a module's directory is not stray content.
	write("modules/week-1/local.question.md", "1.  Explain.\n____\n")
	write("modules/week-1/caches.quiz.md", "---\ntitle: Caches\n---\nInclude: bank/caches/amat.question.md\nInclude: /modules/week-1/local.question.md\n")
	must("check")
	if strings.Contains(out.String(), "warning") {
		t.Errorf("check warned:\n%s", out.String())
	}
	must("quiz", "build", file("modules/week-1/caches.quiz.md"))
	if got := strings.Count(out.String(), "entry_type: Item"); got != 2 {
		t.Errorf("built %d items:\n%s", got, out.String())
	}

	must("mv", file("bank/caches"), file("bank/memory"))
	data, err := os.ReadFile(file("modules/week-1/caches.quiz.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Include: bank/memory/amat.question.md\nInclude: /modules/week-1/local.question.md\n") {
		t.Errorf("includes not moved:\n%s", data)
	}
	must("check")

	// A broken question file fails check even when no quiz includes it.
	write("bank/order-levels.question.md", "1.  Order.\n1)  a\n")
	if err := cs("check"); err == nil || !strings.Contains(out.String(), "bank/order-levels.question.md: line 1") {
		t.Errorf("check = %v:\n%s", err, out.String())
	}
}

// mv keeps Markdown links working: links to moved files, and a moved
// page's ./ links.
func TestMvRewritesLinks(t *testing.T) {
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
	write := func(p, data string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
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
	write("modules/week-1/syllabus.pdf", "%PDF-1.4\n")
	write("modules/week-1/notes.pdf", "%PDF-1.4\n")
	write("modules/week-1/intro.page.md", "---\ntitle: Intro\n---\n[Syllabus](./syllabus.pdf), [notes](./notes.pdf), [also](modules/week-1/syllabus.pdf)\n")
	write("bank/q.question.md", "1.  Read [the syllabus](modules/week-1/syllabus.pdf).\n____\n")
	write("modules/week-1/module.yml", read("modules/week-1/module.yml")+"  - intro.page.md\n  - syllabus.pdf\n  - notes.pdf\n")
	cs("check")

	cs("mv", filepath.Join(root, "modules", "week-1", "syllabus.pdf"), filepath.Join(root, "modules", "week-1", "docs", "syllabus.pdf"))
	if got, want := read("modules/week-1/intro.page.md"), "[Syllabus](./docs/syllabus.pdf), [notes](./notes.pdf), [also](modules/week-1/docs/syllabus.pdf)"; !strings.Contains(got, want) {
		t.Errorf("intro.page.md =\n%s", got)
	}
	if got := read("bank/q.question.md"); !strings.Contains(got, "(modules/week-1/docs/syllabus.pdf)") {
		t.Errorf("q.question.md =\n%s", got)
	}

	cs("mv", filepath.Join(root, "modules", "week-1", "intro.page.md"), filepath.Join(root, "unfiled", "intro.page.md"))
	if got, want := read("unfiled/intro.page.md"), "[Syllabus](../modules/week-1/docs/syllabus.pdf), [notes](../modules/week-1/notes.pdf)"; !strings.Contains(got, want) {
		t.Errorf("moved intro.page.md =\n%s", got)
	}
	write("modules/week-1/module.yml", strings.Replace(read("modules/week-1/module.yml"), "  - ../../unfiled/intro.page.md\n", "  - /unfiled/intro.page.md\n", 1))
	cs("check")
}
