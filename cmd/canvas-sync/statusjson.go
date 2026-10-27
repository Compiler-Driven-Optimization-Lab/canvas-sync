package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/syncer"
)

// statusJSON is status --json's output; docs/schema/status.schema.json
// describes it, and a test keeps the two in step.
type statusJSON struct {
	FormatVersion int            `json:"format_version"`
	Course        statusCourse   `json:"course"`
	Items         []statusItem   `json:"items"`
	Groups        []statusGroup  `json:"groups"`
	Counts        map[string]int `json:"counts"`
}

type statusCourse struct {
	BaseURL string `json:"base_url"`
	ID      string `json:"id"`
}

type statusItem struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Change   string `json:"change"`
	CanvasID string `json:"canvas_id,omitempty"`
}

type statusGroup struct {
	Change      string `json:"change"`
	Description string `json:"description"`
}

func writeStatusJSON(w io.Writer, cfg *course.Config, items []syncer.Item, changes []grading.Change) error {
	out := statusJSON{
		FormatVersion: 1,
		Course:        statusCourse{BaseURL: cfg.Canvas.BaseURL, ID: cfg.Canvas.CourseID},
		Items:         []statusItem{},
		Groups:        []statusGroup{},
		Counts:        map[string]int{},
	}
	for _, c := range syncer.Changes {
		out.Counts[c.Slug()] = 0
	}
	for _, it := range items {
		out.Items = append(out.Items, statusItem{Path: it.Path, Kind: it.Target.Kind.Spec().Key, Change: it.Change.Slug(), CanvasID: it.ID})
		out.Counts[it.Change.Slug()]++
	}
	for _, ch := range changes {
		g := statusGroup{Change: "differs", Description: ch.What}
		if !ch.Local {
			g.Change = "remote-only"
		}
		out.Groups = append(out.Groups, g)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// statusSummary sums up status in a line: what push and pull would do.
func statusSummary(items []syncer.Item, changes []grading.Change) string {
	n := map[syncer.Change]int{}
	for _, it := range items {
		n[it.Change]++
	}
	var parts []string
	add := func(count int, what string) {
		if count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, what))
		}
	}
	add(n[syncer.LocalNew]+n[syncer.LocalModified]+len(changes), "to push")
	add(n[syncer.LocalDeleted], "deleted locally (push --prune)")
	add(n[syncer.RemoteModified]+n[syncer.RemoteNew], "changed in Canvas (pull)")
	add(n[syncer.Conflict], "changed on both sides")
	add(n[syncer.RemoteDeleted], "deleted in Canvas")
	return strings.Join(parts, ", ")
}
