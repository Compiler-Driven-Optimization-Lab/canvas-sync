package course

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/resource"
)

func load(t *testing.T, yml string) (*Config, error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), File)
	if err := os.WriteFile(file, []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(file)
}

func TestLoad(t *testing.T) {
	c, err := load(t, `
canvas:
  base_url: https://canvas.ualberta.ca
  course_id: 37629
content:
  assignments:
    defaults:
      published: false
      points_possible: 10
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.Canvas.CourseID != "37629" {
		t.Errorf("course_id = %q", c.Canvas.CourseID)
	}
	targets, err := c.Targets()
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].Kind.Spec().Key != "assignments" {
		t.Fatalf("targets = %+v", targets)
	}
	want := []resource.KV{{Key: "points_possible", Value: "10"}, {Key: "published", Value: "false"}}
	if got := targets[0].Kind.(resource.Kind).Defaults; !reflect.DeepEqual(got, want) {
		t.Errorf("defaults = %v", got)
	}
	// The package-level kinds must not be modified.
	if resource.Assignment.Groups != nil || resource.Assignment.Defaults != nil {
		t.Error("Kinds modified resource.Assignment")
	}
}

func TestLoadDefaultsToAllKinds(t *testing.T) {
	c, err := load(t, "canvas:\n  base_url: https://x.example\n  course_id: 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if targets, _ := c.Targets(); len(targets) != len(Kinds()) {
		t.Errorf("got %d targets", len(targets))
	}
}

func TestLoadErrors(t *testing.T) {
	base := "canvas:\n  base_url: https://x.example\n  course_id: 1\n"
	for name, tc := range map[string]struct{ yml, want string }{
		"missing course":  {"canvas:\n  base_url: https://x.example\n", "course_id are required"},
		"unknown key":     {base + "cours_id: 2\n", "cours_id"},
		"unknown kind":    {base + "content:\n  quizes: {}\n", "unknown content type"},
		"bad default key": {base + "content:\n  pages:\n    defaults:\n      publshed: true\n", "publshed"},
		"bad default val": {base + "content:\n  pages:\n    defaults:\n      published: maybe\n", "published"},
		"old dir":         {base + "content:\n  pages:\n    dir: pages\n", "canvas-sync reorganize"},
		"unnamed group":   {base + "grading:\n  groups:\n    - weight: 10\n", "needs a name"},
		"repeated group":  {base + "grading:\n  groups:\n    - name: A\n    - name: A\n", "listed twice"},
		"bad mode":        {base + "content:\n  pages:\n    mode: push\n", "sync or pull"},
		"quiz defaults":   {base + "content:\n  quizzes:\n    defaults:\n      published: true\n", "take no defaults"},
		"bad style":       {base + "render:\n  styles:\n    paragraph: x\n", "unknown element"},
	} {
		_, err := load(t, tc.yml)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", name, err, tc.want)
		}
	}
}

func TestParseURL(t *testing.T) {
	for raw, want := range map[string][2]string{
		"https://canvas.ualberta.ca/courses/37629":                {"https://canvas.ualberta.ca", "37629"},
		"https://canvas.ualberta.ca/courses/37629/pages/home?x=1": {"https://canvas.ualberta.ca", "37629"},
		"https://canvas.ualberta.ca/api/v1/courses/37629/pages":   {"https://canvas.ualberta.ca", "37629"},
	} {
		base, id, err := ParseURL(raw)
		if err != nil || base != want[0] || id != want[1] {
			t.Errorf("ParseURL(%q) = %q, %q, %v", raw, base, id, err)
		}
	}
	for _, raw := range []string{"canvas.ualberta.ca/courses/1", "https://canvas.ualberta.ca/courses/abc", "https://canvas.ualberta.ca/"} {
		if _, _, err := ParseURL(raw); err == nil {
			t.Errorf("ParseURL(%q) succeeded", raw)
		}
	}
}

func TestTemplateLoads(t *testing.T) {
	c, err := load(t, string(Template("https://canvas.ualberta.ca", "37629", "CDOL Infrastructure", grading.Config{})))
	if err != nil {
		t.Fatal(err)
	}
	if targets, _ := c.Targets(); c.Canvas.CourseID != "37629" || len(targets) != len(Kinds()) {
		t.Errorf("config = %+v", c)
	}
}

// The example course must load and render, since it doubles as documentation.
func TestExampleCourseRenders(t *testing.T) {
	root := filepath.Join("..", "..", "examples", "cdol-infra")
	c, err := Load(filepath.Join(root, File))
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Renderer(root)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "unfiled", "home-page.page.md"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Render(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"front_page: true\n-->\n",
		`url('/courses/37629/files/9579876/preview')`,
		`<li style="max-width: 680px;`,
		`href="/courses/37629/pages/syllabus"`,
		"Computing Infrastructure</h2>",
		"Ayrton Chilibeck</p>", // from course.yml vars
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("rendered home page lacks %q", want)
		}
	}
}

func TestCourseVarsKeepTimestamps(t *testing.T) {
	c, err := load(t, "canvas:\n  base_url: https://x.example\n  course_id: 1\nvars:\n  term_end: 2026-12-10T23:59:00-07:00\n  instructor: A\n")
	if err != nil {
		t.Fatal(err)
	}
	if c.Vars["term_end"] != "2026-12-10T23:59:00-07:00" || c.Vars["instructor"] != "A" {
		t.Errorf("vars = %#v", c.Vars)
	}
}

func TestTemplateWithGroupsLoads(t *testing.T) {
	on := true
	g := grading.Config{Weighted: &on, Groups: []grading.Group{{Name: "Labs", Weight: 60}, {Name: "Quizzes: weekly", Weight: 40, DropLowest: 1}}}
	c, err := load(t, string(Template("https://canvas.ualberta.ca", "1", "", g)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Grading, g) {
		t.Errorf("grading = %+v", c.Grading)
	}
	if names := c.Groups().Names; !reflect.DeepEqual(names, []string{"Labs", "Quizzes: weekly"}) {
		t.Errorf("group names = %v", names)
	}
}
