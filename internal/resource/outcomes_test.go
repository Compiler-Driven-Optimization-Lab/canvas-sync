package resource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/outcomes"
)

func TestOutcomesHeader(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "outcomes.csv"), []byte("vendor_guid,object_type,title\nco1,outcome,Explain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	k := Assignment
	k.Outcomes = &outcomes.Index{Root: root, Path: "outcomes.csv"}
	doc := "<!--canvas\ntitle: Lab\noutcomes: co1\n-->\n<p>x</p>\n"
	if _, err := k.Check([]byte(doc)); err != nil {
		t.Fatal(err)
	}
	d, _ := Parse([]byte(doc))
	if body, err := k.Payload(d); err != nil || body["assignment"].(map[string]any)[""] != nil {
		t.Errorf("payload %v, %v", body, err)
	}
	if _, err := k.Check([]byte(strings.Replace(doc, "co1", "co9", 1))); err == nil || !strings.Contains(err.Error(), `outcome "co9" is not in outcomes.csv`) {
		t.Errorf("unknown outcome: %v", err)
	}
	if _, err := Assignment.Check([]byte(doc)); err == nil || !strings.Contains(err.Error(), "names no outcomes file") {
		t.Errorf("without an outcomes file: %v", err)
	}
}
