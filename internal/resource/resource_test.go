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

func TestParseFrontMatter(t *testing.T) {
	src := "---\ntitle: \"Lab 1: Slurm\"\npublished: true\ndue_at:\nsubmission_types: [online_upload, online_text_entry]\nvars:\n  heading: Labs\n  weeks: [1, 2]\n---\nBody\n"
	d, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := []KV{{"title", "Lab 1: Slurm"}, {"published", "true"}, {"due_at", ""}, {"submission_types", "online_upload, online_text_entry"}}
	if !reflect.DeepEqual(d.Meta, want) {
		t.Errorf("meta = %v", d.Meta)
	}
	if d.Vars["heading"] != "Labs" || len(d.Vars["weeks"].([]any)) != 2 {
		t.Errorf("vars = %v", d.Vars)
	}
	if d.Body != "Body\n" {
		t.Errorf("body = %q", d.Body)
	}
	for _, bad := range []string{"---\ntitle: x\n", "---\n- a\n---\n", "---\nnested: {a: 1}\n---\n"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded", bad)
		}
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

func TestGradedDiscussionFields(t *testing.T) {
	got, err := Discussion.Payload(Doc{Meta: []KV{{"title", "Week 1"}, {"points_possible", "5"}, {"due_at", "2026-11-20T23:59:00Z"}}, Body: "<p>Discuss.</p>"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"title":      "Week 1",
		"message":    "<p>Discuss.</p>",
		"assignment": map[string]any{"points_possible": json.Number("5"), "due_at": "2026-11-20T23:59:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("payload = %#v", got)
	}
	d := Discussion.FromRemote(map[string]any{"title": "Week 1", "message": "m", "assignment": map[string]any{"points_possible": json.Number("5.0")}})
	if v, _ := d.Get("points_possible"); v != "5" {
		t.Errorf("meta = %v", d.Meta)
	}
}

func TestFrontMatterKeepsTimestampsAsWritten(t *testing.T) {
	d, err := Parse([]byte("---\ntitle: x\nvars:\n  due: 2026-12-10T23:59:00-07:00\n  day: 2026-12-10\n  n: 3\n---\n"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Vars["due"] != "2026-12-10T23:59:00-07:00" || d.Vars["day"] != "2026-12-10" || d.Vars["n"] != 3 {
		t.Errorf("vars = %#v", d.Vars)
	}
}

func TestVerifyReportsDroppedValues(t *testing.T) {
	sent := Doc{Meta: []KV{{"title", "W"}, {"points_possible", "5"}, {"due_at", "2026-12-10T23:59:00-07:00"}, {"published", "false"}}}
	kept := map[string]any{"title": "W", "published": false, "assignment": map[string]any{"points_possible": json.Number("5.0"), "due_at": "2026-12-11T06:59:00Z"}}
	if w := Discussion.verify(sent, kept); len(w) != 0 {
		t.Errorf("warnings for kept values: %v", w)
	}
	dropped := map[string]any{"title": "W", "published": false, "assignment": map[string]any{"points_possible": nil, "due_at": nil}}
	if w := Discussion.verify(sent, dropped); len(w) != 2 {
		t.Errorf("warnings = %v, want two", w)
	}
}
