package render

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/outcomes"
)

const outcomesFile = `vendor_guid,object_type,title,description,display_name,parent_guids,workflow_state
caches,group,Caches,,,,
co1,outcome,Explain cache behaviour,<p>Explain it.</p>,CO1,caches,
co2,outcome,Design a hierarchy,,,,
old,outcome,Retired,,,,deleted
`

func TestOutcomeReferences(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "outcomes.csv"), []byte(outcomesFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "layouts"), 0o755); err != nil {
		t.Fatal(err)
	}
	layout := `{{ range outcomes }}<li>{{ .DisplayName }} ({{ .Group }}): {{ .Title }} {{ .URL }}</li>{{ end }}|{{ (outcome "co1").Description }}`
	if err := os.WriteFile(filepath.Join(root, "layouts", "syllabus.html"), []byte(layout), 0o644); err != nil {
		t.Fatal(err)
	}
	index := &outcomes.Index{Root: root, Path: "outcomes.csv"}
	r, err := New(root, Config{Layouts: "layouts"}, Course{ID: "1", Outcomes: index})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Fragment("Aim for [](outcome:co1), [the second](outcome:co2#x).")
	if err != nil {
		t.Fatal(err)
	}
	// Before Canvas has the outcomes, links go to the outcomes page.
	if want := `Aim for <a href="/courses/1/outcomes">CO1: Explain cache behaviour</a>, <a href="/courses/1/outcomes#x">the second</a>.`; !strings.Contains(got, want) {
		t.Errorf("rendered %q, want %q", got, want)
	}
	page, err := r.Render([]byte("---\ntitle: Syllabus\nlayout: syllabus\n---\nBody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "<li>CO1 (Caches): Explain cache behaviour /courses/1/outcomes</li><li>Design a hierarchy (): Design a hierarchy /courses/1/outcomes</li>|<p>Explain it.</p>"; !strings.Contains(string(page), want) {
		t.Errorf("layout gave:\n%s", page)
	}
	for _, md := range []string{"[x](outcome:nope)", "[x](outcome:caches)"} {
		if _, err := r.Fragment(md); err == nil || !strings.Contains(err.Error(), "is not in outcomes.csv") {
			t.Errorf("%s: %v", md, err)
		}
	}
	if _, err := newRenderer(t, nil).Fragment("[x](outcome:co1)"); err == nil || !strings.Contains(err.Error(), "names no outcomes file") {
		t.Errorf("without an outcomes file: %v", err)
	}
}
