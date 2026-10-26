package resource

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseRenderRoundTrip(t *testing.T) {
	src := "<!--canvas\ntitle: Lab 1: Slurm\npublished: true\n-->\n<p>Hello</p>\n"
	d, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if title, _ := d.Get("title"); title != "Lab 1: Slurm" {
		t.Errorf("title = %q", title)
	}
	if d.Body != "<p>Hello</p>\n" {
		t.Errorf("body = %q", d.Body)
	}
	if got := string(d.Render()); got != src {
		t.Errorf("render = %q, want %q", got, src)
	}
}

func TestParseRequiresHeader(t *testing.T) {
	if _, err := Parse([]byte("<p>no header</p>")); err == nil {
		t.Error("expected an error for a file without a header")
	}
}

func TestAssignmentPayload(t *testing.T) {
	d := Doc{
		Meta: []KV{
			{"title", "Lab 1"},
			{"points_possible", "10"},
			{"submission_types", "online_upload, online_text_entry"},
			{"due_at", ""},
		},
		Body: "<p>Do the lab.</p>",
	}
	got, err := Assignment.Payload(d)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"assignment": map[string]any{
		"name":             "Lab 1",
		"description":      "<p>Do the lab.</p>",
		"points_possible":  json.Number("10"),
		"submission_types": []string{"online_upload", "online_text_entry"},
		"due_at":           nil,
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %#v\nwant %#v", got, want)
	}
}

func TestPayloadDefaults(t *testing.T) {
	k := Page
	k.Defaults = []KV{{"published", "false"}, {"editing_roles", "teachers"}}
	got, err := k.Payload(Doc{Meta: []KV{{"title", "Home"}, {"published", "true"}}})
	if err != nil {
		t.Fatal(err)
	}
	page := got["wiki_page"].(map[string]any)
	if page["published"] != true || page["editing_roles"] != "teachers" {
		t.Errorf("payload = %v", page)
	}
}

func TestPayloadRejectsUnknownField(t *testing.T) {
	d := Doc{Meta: []KV{{"title", "Home"}, {"publshed", "true"}}}
	if _, err := Page.Payload(d); err == nil {
		t.Error("expected an error for a misspelled field")
	}
}

func TestFromRemote(t *testing.T) {
	obj := map[string]any{
		"name":             "Lab 1",
		"published":        false,
		"points_possible":  json.Number("10"),
		"submission_types": []any{"online_upload"},
		"due_at":           nil,
		"description":      "<p>x</p>",
	}
	d := Assignment.FromRemote(obj)
	want := []KV{{"title", "Lab 1"}, {"published", "false"}, {"points_possible", "10"}, {"submission_types", "online_upload"}}
	if !reflect.DeepEqual(d.Meta, want) || d.Body != "<p>x</p>" {
		t.Errorf("doc = %#v", d)
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Lab 1: Slurm Basics": "lab-1-slurm-basics",
		"  --Hello--  ":       "hello",
		"???":                 "untitled",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
