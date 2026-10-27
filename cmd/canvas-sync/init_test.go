package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeCourse(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/courses/7", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"id": 7, "name": "Sandbox"}`)
	})
	mux.HandleFunc("/api/v1/courses/7/pages", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"page_id": 5, "url": "welcome", "title": "Welcome", "updated_at": "t1"}, {"page_id": 6, "url": "syllabus", "title": "Syllabus", "updated_at": "t1"}]`)
	})
	mux.HandleFunc("/api/v1/courses/7/pages/5", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"page_id": 5, "url": "welcome", "title": "Welcome", "published": true, "body": "<p>hi</p>", "updated_at": "t1"}`)
	})
	mux.HandleFunc("/api/v1/courses/7/pages/6", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"page_id": 6, "url": "syllabus", "title": "Syllabus", "body": "", "updated_at": "t1"}`)
	})
	module := `{"id": 3, "name": "Week 1", "position": 1, "published": true, "prerequisite_module_ids": []}`
	mux.HandleFunc("/api/v1/courses/7/modules", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "["+module+"]")
	})
	mux.HandleFunc("/api/v1/courses/7/modules/3", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, module)
	})
	mux.HandleFunc("/api/v1/courses/7/modules/3/items", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id": 30, "type": "SubHeader", "title": "Start", "indent": 0, "published": true}, {"id": 31, "type": "Page", "page_url": "welcome", "indent": 1}]`)
	})
	mux.HandleFunc("/api/v1/courses/7/folders", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id": 1, "full_name": "course files", "parent_folder_id": null}, {"id": 2, "full_name": "course files/modules/week-1", "parent_folder_id": 1}]`)
	})
	mux.HandleFunc("/api/v1/courses/7/files", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id": 40, "display_name": "notes.pdf", "folder_id": 2, "modified_at": "t1", "size": 9}]`)
	})
	mux.HandleFunc("/api/v1/courses/7/assignment_groups", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"id": 2, "name": "Quizzes", "position": 2, "group_weight": 40, "rules": {"drop_lowest": 1}}, {"id": 1, "name": "Labs", "position": 1, "group_weight": 60, "rules": {}}]`)
	})
	for _, empty := range []string{"/api/v1/courses/7/assignments", "/api/v1/courses/7/discussion_topics", "/api/v1/courses/7/quizzes", "/api/quiz/v1/courses/7/quizzes"} {
		mux.HandleFunc(empty, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestInitImportsCourse(t *testing.T) {
	srv := fakeCourse(t)
	t.Setenv("CANVAS_TOKEN", "token")
	root := filepath.Join(t.TempDir(), "course")

	var out bytes.Buffer
	if err := run(context.Background(), []string{"init", "-C", root, srv.URL + "/courses/7/pages"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	cfg, _ := os.ReadFile(filepath.Join(root, "course.yml"))
	if !strings.HasPrefix(string(cfg), "# Sandbox\n") || !strings.Contains(string(cfg), "course_id: 7\n") {
		t.Errorf("course.yml =\n%s", cfg)
	}
	if !strings.Contains(string(cfg), "grading:\n  weighted: false\n  groups:\n    - name: Labs\n      weight: 60\n    - name: Quizzes\n      weight: 40\n      drop_lowest: 1\n") {
		t.Errorf("course.yml lacks the assignment groups:\n%s", cfg)
	}
	page, _ := os.ReadFile(filepath.Join(root, "modules", "week-1", "welcome.page.html"))
	if want := "<!--canvas\ntitle: Welcome\npublished: true\n-->\n<p>hi</p>\n"; string(page) != want {
		t.Errorf("welcome.page.html = %q", page)
	}
	mod, _ := os.ReadFile(filepath.Join(root, "modules", "week-1", "module.yml"))
	if want := "items:\n  - header: Start\n    published: true\n  - content: welcome.page.html\n    indent: 1\n"; !strings.HasSuffix(string(mod), want) {
		t.Errorf("module.yml =\n%s", mod)
	}
	if _, err := os.Stat(filepath.Join(root, "unfiled", "syllabus.page.html")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".canvas-state.json")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, "modules", "week-1", "notes.pdf")); err == nil {
		t.Error("init downloaded a file without pull --files")
	}
	if attrs, _ := os.ReadFile(filepath.Join(root, ".gitattributes")); !strings.Contains(string(attrs), "*.pdf filter=lfs diff=lfs merge=lfs -text") {
		t.Errorf(".gitattributes =\n%s", attrs)
	}

	// A second init must not clobber the configuration.
	if err := run(context.Background(), []string{"init", "-C", root}, &out, &out); err == nil {
		t.Error("second init succeeded without -force")
	}
}

func TestInitWithoutAccess(t *testing.T) {
	srv := fakeCourse(t)
	t.Setenv("CANVAS_TOKEN", "")
	root := t.TempDir()

	var out bytes.Buffer
	if err := run(context.Background(), []string{"init", "-C", root, srv.URL + "/courses/7"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "unfiled")); err == nil {
		t.Error("imported content without a token")
	}
	if !strings.Contains(out.String(), "CANVAS_TOKEN is not set") {
		t.Errorf("output = %q", out.String())
	}

	// An unreadable course still produces a scaffold.
	t.Setenv("CANVAS_TOKEN", "token")
	root = t.TempDir()
	if err := run(context.Background(), []string{"init", "-C", root, srv.URL + "/courses/8"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "cannot read course 8") {
		t.Errorf("output = %q", out.String())
	}
}

func TestVersionFlag(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"--version"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "canvas-sync ") || !strings.Contains(out.String(), "(go") {
		t.Errorf("--version printed %q", out.String())
	}
}

func TestInitWritesCI(t *testing.T) {
	t.Setenv("CANVAS_TOKEN", "")
	root := t.TempDir()
	var out bytes.Buffer
	if err := run(context.Background(), []string{"init", "-C", root, "--ci", "gitlab"}, &out, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if ci, _ := os.ReadFile(filepath.Join(root, ".gitlab-ci.yml")); !strings.Contains(string(ci), "component: $CI_SERVER_FQDN/") {
		t.Errorf(".gitlab-ci.yml =\n%s", ci)
	}
	root = t.TempDir()
	if err := run(context.Background(), []string{"init", "-C", root, "--ci", "github"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".github", "workflows", "canvas.yml")); err != nil {
		t.Error(err)
	}
	if err := run(context.Background(), []string{"init", "-C", t.TempDir(), "--ci", "jenkins"}, &out, &out); err == nil {
		t.Error("--ci jenkins was accepted")
	}
}
