package main

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"testing"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/resource"
	"cdol-infra-canvas/internal/syncer"
)

// The JSON status matches its schema: the same fields, change names and
// content types.
func TestStatusJSONFollowsSchema(t *testing.T) {
	data, err := os.ReadFile("../../docs/schema/status.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Required   []string `json:"required"`
		Properties struct {
			Counts struct {
				Required []string `json:"required"`
			} `json:"counts"`
		} `json:"properties"`
		Defs struct {
			Change struct {
				Enum []string `json:"enum"`
			} `json:"change"`
			Item struct {
				Properties struct {
					Kind struct {
						Enum []string `json:"enum"`
					} `json:"kind"`
				} `json:"properties"`
			} `json:"item"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	var slugs []string
	for _, c := range syncer.Changes {
		slugs = append(slugs, c.Slug())
	}
	if !slices.Equal(schema.Defs.Change.Enum, slugs) || !slices.Equal(schema.Properties.Counts.Required, slugs) {
		t.Errorf("schema changes %v and counts %v, want %v", schema.Defs.Change.Enum, schema.Properties.Counts.Required, slugs)
	}
	// Every kind, with the outcomes file, which a course's outcomes: adds.
	cfgWithOutcomes, err := course.Parse([]byte("canvas:\n  base_url: https://canvas.example.edu\n  course_id: \"7\"\noutcomes: outcomes.csv\n"))
	if err != nil {
		t.Fatal(err)
	}
	targets, err := cfgWithOutcomes.Targets()
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, tg := range targets {
		kinds = append(kinds, tg.Kind.Spec().Key)
	}
	if !slices.Equal(schema.Defs.Item.Properties.Kind.Enum, kinds) {
		t.Errorf("schema kinds %v, want %v", schema.Defs.Item.Properties.Kind.Enum, kinds)
	}

	cfg, err := course.Parse([]byte("canvas:\n  base_url: https://canvas.example.edu\n  course_id: \"7\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	items := []syncer.Item{
		{Path: "unfiled/a.page.md", Target: kind.Target{Kind: resource.Page}, ID: "5", Change: syncer.LocalModified},
		{Path: "unfiled/b.page.md", Target: kind.Target{Kind: resource.Page}, Change: syncer.LocalNew},
	}
	if err := writeStatusJSON(&out, cfg, items, []grading.Change{{What: `create group "Labs"`, Local: true}}); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := append([]string(nil), schema.Required...)
	sort.Strings(want)
	if !slices.Equal(keys, want) {
		t.Errorf("keys %v, want %v", keys, want)
	}
	counts := got["counts"].(map[string]any)
	if counts["local-modified"] != 1.0 || counts["local-new"] != 1.0 || counts["conflict"] != 0.0 {
		t.Errorf("counts %v", counts)
	}
	if first := got["items"].([]any)[0].(map[string]any); first["canvas_id"] != "5" || first["kind"] != "pages" || first["change"] != "local-modified" {
		t.Errorf("item %v", first)
	}
	if second := got["items"].([]any)[1].(map[string]any); second["canvas_id"] != nil {
		t.Errorf("a file never pushed has a canvas_id: %v", second)
	}
}
