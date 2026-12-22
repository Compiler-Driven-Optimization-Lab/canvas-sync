// Package submissions downloads students' submissions to an assignment.
package submissions

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

type Options struct {
	Dir         string // where each assignment's folder is made
	AllAttempts bool   // every attempt in attempt-N folders, not just the latest
}

type Summary struct {
	Dir         string // the assignment's folder
	Submitted   int
	Unsubmitted int
	Files       int // files downloaded; ones already present are not counted
}

// Download writes an assignment's submissions under opts.Dir:
//
//	<assignment>-<id>/
//	  submissions.csv              one row per student
//	  marks.csv                    scores and comments to fill in (see MarksFile)
//	  <student>-<user id>/         or anonymous-<id> when grading is anonymous
//	    <uploaded files>
//	    submission.html            a text entry
//	    link.url                   a website URL
//	    comments.txt               submission comments
//
// With AllAttempts each attempt gets its own attempt-N folder. Files already
// present with the right size are not downloaded again. Quiz responses are
// not files; their scores are in submissions.csv.
func Download(ctx context.Context, c *canvas.Client, course, assignmentID string, opts Options, log io.Writer) (Summary, error) {
	base := "/api/v1/courses/" + url.PathEscape(course) + "/assignments/" + url.PathEscape(assignmentID)
	a, err := c.Get(ctx, base)
	if err != nil {
		return Summary{}, err
	}
	name, _ := a["name"].(string)
	sum := Summary{Dir: filepath.Join(opts.Dir, kind.Slugify(name)+"-"+assignmentID)}
	subs, err := c.List(ctx, base+"/submissions?include[]=user&include[]=submission_history&include[]=submission_comments")
	if err != nil {
		return sum, err
	}
	if err := os.MkdirAll(sum.Dir, 0o755); err != nil {
		return sum, err
	}

	index, err := os.Create(filepath.Join(sum.Dir, "submissions.csv"))
	if err != nil {
		return sum, err
	}
	defer index.Close()
	w := csv.NewWriter(index)
	w.Write([]string{"user_id", "name", "sortable_name", "attempt", "submitted_at", "late", "missing", "workflow_state", "score", "grade", "files", "folder"})

	var students [][2]string // user ID and name, for the marks file
	for _, s := range subs {
		user, _ := s["user"].(map[string]any)
		folder := studentFolder(s, user)
		if user != nil && user["id"] != nil {
			students = append(students, [2]string{str(user["id"]), str(user["sortable_name"])})
		}
		submitted := s["submitted_at"] != nil
		row := []string{
			str(s["user_id"]), str(user["name"]), str(user["sortable_name"]), str(s["attempt"]),
			str(s["submitted_at"]), str(s["late"]), str(s["missing"]), str(s["workflow_state"]),
			str(s["score"]), str(s["grade"]), "", "",
		}
		if !submitted {
			sum.Unsubmitted++
			w.Write(row)
			continue
		}
		sum.Submitted++
		attempts := []map[string]any{s}
		if history, _ := s["submission_history"].([]any); opts.AllAttempts && len(history) > 0 {
			attempts = attempts[:0]
			for _, h := range history {
				if hm, ok := h.(map[string]any); ok && hm["submitted_at"] != nil {
					attempts = append(attempts, hm)
				}
			}
		}
		files := 0
		for _, at := range attempts {
			dir := filepath.Join(sum.Dir, folder)
			if opts.AllAttempts {
				dir = filepath.Join(dir, "attempt-"+str(at["attempt"]))
			}
			n, downloaded, err := writeAttempt(ctx, c, at, dir)
			if err != nil {
				return sum, fmt.Errorf("%s: %w", folder, err)
			}
			files += n
			sum.Files += downloaded
		}
		if err := writeComments(s, filepath.Join(sum.Dir, folder)); err != nil {
			return sum, err
		}
		row[10], row[11] = strconv.Itoa(files), folder
		w.Write(row)
		fmt.Fprintf(log, "%s/%s\n", filepath.Base(sum.Dir), folder)
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return sum, err
	}
	return sum, writeMarks(filepath.Join(sum.Dir, MarksFile), students)
}

// MarksFile is the file in an assignment's folder that the grader fills
// in: user_id, name, score, comment. Unlike submissions.csv it is never
// rewritten; downloading again only adds rows for students it lacks.
const MarksFile = "marks.csv"

func writeMarks(path string, students [][2]string) error {
	have := map[string]bool{}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	w := csv.NewWriter(f) // f is at its end
	width := 4
	if len(rows) == 0 {
		w.Write([]string{"user_id", "name", "score", "comment"})
	} else {
		// Keep whatever columns the grader has added after the first two.
		width = len(rows[0])
		if width < 2 || strings.TrimSpace(strings.TrimPrefix(rows[0][0], "\ufeff")) != "user_id" {
			return nil // no longer the file written here; leave it alone
		}
		for _, row := range rows[1:] {
			if len(row) > 0 {
				have[strings.TrimSpace(row[0])] = true
			}
		}
		if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
			last := make([]byte, 1)
			if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
				if _, err := f.WriteString("\n"); err != nil {
					return err
				}
			}
		}
	}
	for _, s := range students {
		if !have[s[0]] {
			row := make([]string, width)
			row[0], row[1] = s[0], s[1]
			w.Write(row)
		}
	}
	w.Flush()
	return w.Error()
}

// writeAttempt writes one attempt's files, returning how many it has and
// how many were downloaded.
func writeAttempt(ctx context.Context, c *canvas.Client, at map[string]any, dir string) (files, downloaded int, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, 0, err
	}
	used := map[string]bool{}
	attachments, _ := at["attachments"].([]any)
	for _, att := range attachments {
		am, _ := att.(map[string]any)
		name := safeName(str(am["display_name"]), "file-"+str(am["id"]))
		if used[name] {
			name = str(am["id"]) + "-" + name
		}
		used[name] = true
		files++
		path := filepath.Join(dir, name)
		if fi, err := os.Stat(path); err == nil && fmt.Sprint(fi.Size()) == str(am["size"]) {
			continue
		}
		if err := download(ctx, c, str(am["url"]), path); err != nil {
			return files, downloaded, fmt.Errorf("%s: %w", name, err)
		}
		downloaded++
	}
	if body, _ := at["body"].(string); body != "" {
		files++
		if err := os.WriteFile(filepath.Join(dir, "submission.html"), []byte(body), 0o644); err != nil {
			return files, downloaded, err
		}
	}
	if link, _ := at["url"].(string); link != "" && at["submission_type"] == "online_url" {
		files++
		if err := os.WriteFile(filepath.Join(dir, "link.url"), []byte("[InternetShortcut]\nURL="+link+"\n"), 0o644); err != nil {
			return files, downloaded, err
		}
	}
	return files, downloaded, nil
}

func writeComments(s map[string]any, dir string) error {
	comments, _ := s["submission_comments"].([]any)
	if len(comments) == 0 {
		return nil
	}
	var b strings.Builder
	for _, c := range comments {
		cm, _ := c.(map[string]any)
		fmt.Fprintf(&b, "%s, %s:\n%s\n\n", str(cm["author_name"]), str(cm["created_at"]), str(cm["comment"]))
	}
	return os.WriteFile(filepath.Join(dir, "comments.txt"), []byte(b.String()), 0o644)
}

// download writes to a temporary file first, so that an interrupted
// download is not mistaken for a complete one.
func download(ctx context.Context, c *canvas.Client, rawURL, path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := c.Download(ctx, rawURL, tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func studentFolder(s, user map[string]any) string {
	if user == nil || user["id"] == nil {
		// Anonymous grading hides who submitted.
		return "anonymous-" + safeName(str(s["anonymous_id"]), str(s["id"]))
	}
	name := str(user["sortable_name"])
	if name == "" {
		name = str(user["name"])
	}
	return kind.Slugify(name) + "-" + str(user["id"])
}

// safeName makes an uploaded file's name safe to write: no directories,
// separators or characters Windows rejects.
func safeName(name, fallback string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".download-") {
		return fallback
	}
	return name
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
