package submissions

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"cdol-infra-canvas/internal/canvas"
)

func TestDownload(t *testing.T) {
	var downloads atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/courses/1/assignments/5":
			fmt.Fprint(w, `{"id": 5, "name": "Lab 1: Caches"}`)
		case "/api/v1/courses/1/assignments/5/submissions":
			fmt.Fprintf(w, `[
			  {"id": 1, "user_id": 10, "attempt": 2, "submitted_at": "2026-10-02T00:00:00Z", "late": true, "score": 8, "grade": "8",
			   "workflow_state": "graded", "submission_type": "online_upload",
			   "user": {"id": 10, "name": "Ada Lovelace", "sortable_name": "Lovelace, Ada"},
			   "attachments": [{"id": 100, "display_name": "../report.pdf", "size": 5, "url": "%[1]s/files/100/download"},
			                   {"id": 101, "display_name": "report.pdf", "size": 5, "url": "%[1]s/files/101/download"}],
			   "submission_comments": [{"author_name": "TA", "created_at": "2026-10-03", "comment": "Good"}],
			   "submission_history": [
			     {"attempt": 1, "submitted_at": "2026-10-01T00:00:00Z", "submission_type": "online_text_entry", "body": "<p>first</p>"},
			     {"attempt": 2, "submitted_at": "2026-10-02T00:00:00Z", "submission_type": "online_upload",
			      "attachments": [{"id": 100, "display_name": "../report.pdf", "size": 5, "url": "%[1]s/files/100/download"}]}]},
			  {"id": 2, "user_id": 11, "submitted_at": null, "workflow_state": "unsubmitted",
			   "user": {"id": 11, "name": "Alan Turing", "sortable_name": "Turing, Alan"}},
			  {"id": 3, "anonymous_id": "xQz", "submitted_at": "2026-10-02T00:00:00Z", "submission_type": "online_url", "url": "https://example.com/work"}
			]`, srv.URL)
		case "/files/100/download", "/files/101/download":
			downloads.Add(1)
			fmt.Fprint(w, "%PDF!")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := canvas.New(srv.URL, "token")
	dir := t.TempDir()

	sum, err := Download(context.Background(), c, "1", "5", Options{Dir: dir}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Submitted != 2 || sum.Unsubmitted != 1 || sum.Files != 2 || filepath.Base(sum.Dir) != "lab-1-caches-5" {
		t.Errorf("summary = %+v", sum)
	}
	ada := filepath.Join(sum.Dir, "lovelace-ada-10")
	for _, f := range []string{"report.pdf", "101-report.pdf", "comments.txt"} {
		if _, err := os.Stat(filepath.Join(ada, f)); err != nil {
			t.Error(err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(sum.Dir, "anonymous-xQz", "link.url")); !strings.Contains(string(data), "URL=https://example.com/work") {
		t.Errorf("link.url = %q", data)
	}
	rows, _ := csv.NewReader(mustOpen(t, filepath.Join(sum.Dir, "submissions.csv"))).ReadAll()
	if len(rows) != 4 || rows[1][9] != "8" || rows[1][10] != "2" || rows[2][7] != "unsubmitted" {
		t.Errorf("csv = %v", rows)
	}

	// The marks file lists the students who can be named, and keeps what
	// the grader writes in it when submissions are downloaded again.
	marks := filepath.Join(sum.Dir, MarksFile)
	if data, _ := os.ReadFile(marks); string(data) != "user_id,name,score,comment\n10,\"Lovelace, Ada\",,\n11,\"Turing, Alan\",,\n" {
		t.Errorf("marks.csv = %q", data)
	}
	const filled = "user_id,name,score,comment\n10,\"Lovelace, Ada\",9,Good" // Turing's row deleted, no final newline
	if err := os.WriteFile(marks, []byte(filled), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if data, _ := os.ReadFile(marks); string(data) != filled+"\n11,\"Turing, Alan\",,\n" {
			t.Errorf("marks.csv after downloading again = %q", data)
		}
	}()

	// Running again downloads nothing new.
	sum, err = Download(context.Background(), c, "1", "5", Options{Dir: dir}, io.Discard)
	if err != nil || sum.Files != 0 || downloads.Load() != 2 {
		t.Errorf("second run: %+v, %v, %d downloads", sum, err, downloads.Load())
	}

	// Every attempt in its own folder.
	if _, err := Download(context.Background(), c, "1", "5", Options{Dir: dir, AllAttempts: true}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(ada, "attempt-1", "submission.html")); string(data) != "<p>first</p>" {
		t.Errorf("attempt 1 = %q", data)
	}
	if _, err := os.Stat(filepath.Join(ada, "attempt-2", "report.pdf")); err != nil {
		t.Error(err)
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd": "passwd",
		`a\b:c?.txt`:       "b_c_.txt",
		"..":               "fallback",
		"":                 "fallback",
		".download-123":    "fallback",
	} {
		if got := safeName(in, "fallback"); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func mustOpen(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}
