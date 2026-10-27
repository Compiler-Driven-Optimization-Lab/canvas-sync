package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newRenderer(t *testing.T, layouts map[string]string) *Renderer {
	t.Helper()
	root := t.TempDir()
	cfg := Config{
		Styles: map[string]string{"p": "margin: 0", "li": "color: red;"},
		Files:  map[string]string{"banner": "/courses/1/files/9/preview"},
	}
	if layouts != nil {
		cfg.Layouts = "layouts"
		os.MkdirAll(filepath.Join(root, "layouts"), 0o755)
		for name, src := range layouts {
			os.WriteFile(filepath.Join(root, "layouts", name), []byte(src), 0o644)
		}
	}
	r, err := New(root, cfg, Course{BaseURL: "https://canvas.example.edu", ID: "1", Vars: map[string]any{"instructor": "Course default", "term_end": "2026-12-10T23:59:00-07:00"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRenderStylesAndLinks(t *testing.T) {
	r := newRenderer(t, nil)
	src := "<!--canvas\ntitle: About\npublished: true\n-->\n" +
		"Hello **world**.\n\n- one\n- [syllabus](page:syllabus)\n\n![logo](file:banner)\n\n" +
		"<p style=\"color: blue\">raw</p>\n"
	got, err := r.Render([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := "<!--canvas\ntitle: About\npublished: true\n-->\n" +
		`<p style="margin: 0">Hello <strong>world</strong>.</p>` + "\n" +
		"<ul>\n" + `<li style="color: red;">one</li>` + "\n" +
		`<li style="color: red;"><a href="/courses/1/pages/syllabus">syllabus</a></li>` + "\n</ul>\n" +
		`<p style="margin: 0"><img src="/courses/1/files/9/preview" alt="logo"/></p>` + "\n" +
		`<p style="margin: 0; color: blue">raw</p>` + "\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderLayout(t *testing.T) {
	r := newRenderer(t, map[string]string{
		"home.html":   `<div style="background: url('{{ file "banner" }}')"><h2>{{ .Title }}</h2><p>{{ .Vars.instructor }}</p>{{ .Content }}{{ template "footer.html" . }}</div>`,
		"footer.html": `<footer>{{ .Course.URL }}</footer>`,
	})
	src := "<!--canvas\ntitle: Infra\nlayout: home\nvar.instructor: Ayrton\nfront_page: true\n-->\nWelcome\n"
	got, err := r.Render([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := "<!--canvas\ntitle: Infra\nfront_page: true\n-->\n" +
		`<div style="background: url('/courses/1/files/9/preview')"><h2>Infra</h2><p>Ayrton</p>` +
		`<p style="margin: 0">Welcome</p>` + "\n" +
		`<footer>https://canvas.example.edu/courses/1</footer></div>` + "\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRenderFrontMatterAndCourseVars(t *testing.T) {
	r := newRenderer(t, map[string]string{
		"card.html": `<h2>{{ .Vars.heading }}</h2><p>{{ .Vars.instructor }}</p>{{ .Content }}`,
	})
	src := "---\ntitle: Lab\nlayout: card\ndue_at: \"{{ .Vars.term_end }}\"\nvars:\n  heading: Labs\n---\nText\n"
	got, err := r.Render([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := "<!--canvas\ntitle: Lab\ndue_at: 2026-12-10T23:59:00-07:00\n-->\n" +
		`<h2>Labs</h2><p>Course default</p><p style="margin: 0">Text</p>` + "\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// Page vars override course vars.
	src = "---\ntitle: Lab\nlayout: card\nvars:\n  heading: Labs\n  instructor: Someone else\n---\nText\n"
	if got, _ := r.Render([]byte(src)); !strings.Contains(string(got), "<p>Someone else</p>") {
		t.Errorf("page var did not override the course var:\n%s", got)
	}
}

func TestRenderErrors(t *testing.T) {
	r := newRenderer(t, map[string]string{"home.html": `{{ .Vars.missing }}`})
	for name, src := range map[string]string{
		"unknown alias":  "<!--canvas\ntitle: x\n-->\n![a](file:nope)\n",
		"unknown layout": "<!--canvas\ntitle: x\nlayout: other\n-->\nx\n",
		"missing var":    "<!--canvas\ntitle: x\nlayout: home\n-->\nx\n",
		"bad header var": "---\ntitle: x\ndue_at: \"{{ .Vars.nope }}\"\n---\nx\n",
		"no header":      "just text\n",
	} {
		if _, err := r.Render([]byte(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := (Config{Styles: map[string]string{"paragraph": "x"}}).Validate(); err == nil || !strings.Contains(err.Error(), "paragraph") {
		t.Errorf("Validate err = %v", err)
	}
}

func TestFragmentResolvesLinksWithoutStyles(t *testing.T) {
	r := newRenderer(t, nil)
	got, err := r.Fragment("See [the syllabus](page:syllabus) and `code`.")
	if err != nil {
		t.Fatal(err)
	}
	if want := `<p>See <a href="/courses/1/pages/syllabus">the syllabus</a> and <code>code</code>.</p>`; got != want {
		t.Errorf("got %s", got)
	}
	if v, err := r.Template("due_at", "{{ .Vars.term_end }}"); err != nil || v != "2026-12-10T23:59:00-07:00" {
		t.Errorf("Template = %q, %v", v, err)
	}
}

func TestLinksToRepositoryFiles(t *testing.T) {
	var asked []string
	files := func(p string, image bool) (string, bool, error) {
		asked = append(asked, p)
		switch p {
		case "modules/week-1/syllabus.pdf", "unfiled/logo.png":
			u := "/courses/1/files/9"
			if image {
				u += "/preview"
			}
			return u, true, nil
		case "modules/week-1/lab.assignment.md":
			return "/courses/1/assignments/4", true, nil
		}
		return "", false, nil
	}
	r := newRenderer(t, nil).In("modules/week-1", files)
	got, err := r.Fragment("[the syllabus](./syllabus.pdf) ![logo](unfiled/logo.png) [rooted](/unfiled/logo.png) " +
		"[lab](modules/week-1/lab.assignment.md#part-2) [page](/courses/1/pages/x) [web](https://example.com/a.pdf) [anchor](#top)")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<a href="/courses/1/files/9">the syllabus</a>`, `<img src="/courses/1/files/9/preview" alt="logo"/>`,
		`<a href="/courses/1/files/9">rooted</a>`, `<a href="/courses/1/assignments/4#part-2">lab</a>`,
		`<a href="/courses/1/pages/x">page</a>`, `href="https://example.com/a.pdf"`, `href="#top"`} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered lacks %s:\n%s", want, got)
		}
	}
	if strings.Join(asked, " ") != "modules/week-1/syllabus.pdf unfiled/logo.png unfiled/logo.png modules/week-1/lab.assignment.md courses/1/pages/x" {
		t.Errorf("asked about %q", asked)
	}
	// Without ./, a path is from the root.
	for _, md := range []string{"[x](syllabus.pdf)", "[x](missing.pdf)", "[x](../../../outside.pdf)"} {
		if _, err := r.Fragment(md); err == nil {
			t.Errorf("%s rendered without an error", md)
		}
	}
	// Without a linker, as for quizzes compiled on their own, links stay.
	if got, err := newRenderer(t, nil).Fragment("[x](missing.pdf)"); err != nil || !strings.Contains(got, `href="missing.pdf"`) {
		t.Errorf("Fragment = %q, %v", got, err)
	}
	// A nil linker keeps the one the renderer has.
	if got, err := r.In("modules/week-1/img", nil).Fragment("![x](../syllabus.pdf)"); err != nil || !strings.Contains(got, `/files/9/preview`) {
		t.Errorf("In(dir, nil): %q, %v", got, err)
	}
}
