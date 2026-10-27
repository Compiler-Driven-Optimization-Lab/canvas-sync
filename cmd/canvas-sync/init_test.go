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
		fmt.Fprint(w, `[{"page_id": 5, "url": "welcome", "title": "Welcome", "updated_at": "t1"}]`)
	})
	mux.HandleFunc("/api/v1/courses/7/pages/5", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"page_id": 5, "url": "welcome", "title": "Welcome", "published": true, "body": "<p>hi</p>", "updated_at": "t1"}`)
	})
	for _, empty := range []string{"/api/v1/courses/7/assignments", "/api/v1/courses/7/discussion_topics", "/api/v1/courses/7/quizzes", "/api/quiz/v1/courses/7/quizzes", "/api/v1/courses/7/modules"} {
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
	page, _ := os.ReadFile(filepath.Join(root, "pages", "welcome.html"))
	if want := "<!--canvas\ntitle: Welcome\npublished: true\n-->\n<p>hi</p>\n"; string(page) != want {
		t.Errorf("welcome.html = %q", page)
	}
	if _, err := os.Stat(filepath.Join(root, "assignments")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".canvas-state.json")); err != nil {
		t.Error(err)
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
	if _, err := os.Stat(filepath.Join(root, "pages", "welcome.html")); err == nil {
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
