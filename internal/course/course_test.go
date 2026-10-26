package course

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
    dir: content/assignments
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
	kinds, err := c.Kinds()
	if err != nil {
		t.Fatal(err)
	}
	if len(kinds) != 1 || kinds[0].Name != "assignment" || kinds[0].Dir != "content/assignments" {
		t.Fatalf("kinds = %+v", kinds)
	}
	want := []resource.KV{{Key: "points_possible", Value: "10"}, {Key: "published", Value: "false"}}
	if !reflect.DeepEqual(kinds[0].Defaults, want) {
		t.Errorf("defaults = %v", kinds[0].Defaults)
	}
	// The package-level kinds must not be modified.
	if resource.Assignment.Dir != "assignments" || resource.Assignment.Defaults != nil {
		t.Error("Kinds modified resource.Assignment")
	}
}

func TestLoadDefaultsToAllKinds(t *testing.T) {
	c, err := load(t, "canvas:\n  base_url: https://x.example\n  course_id: 1\n")
	if err != nil {
		t.Fatal(err)
	}
	if kinds, _ := c.Kinds(); len(kinds) != len(resource.Kinds) {
		t.Errorf("got %d kinds", len(kinds))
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
		"escaping dir":    {base + "content:\n  pages:\n    dir: ../elsewhere\n", "inside the course"},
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
	c, err := load(t, string(Template("https://canvas.ualberta.ca", "37629", "CDOL Infrastructure")))
	if err != nil {
		t.Fatal(err)
	}
	if kinds, _ := c.Kinds(); c.Canvas.CourseID != "37629" || len(kinds) != len(resource.Kinds) {
		t.Errorf("config = %+v", c)
	}
}
