// Package grading manages a course's assignment groups: the gradebook's
// categories and their weights, configured in course.yml and referred to by
// name from assignments, graded discussions and quizzes ("group: Labs").
package grading

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"cdol-infra-canvas/internal/canvas"
)

// Config is course.yml's grading section.
type Config struct {
	// Weighted sets whether the course's final grade weights groups by
	// Weight. When nil, Canvas's setting is left alone.
	Weighted *bool   `yaml:"weighted,omitempty"`
	Groups   []Group `yaml:"groups"`
}

// Group is an assignment group, in the gradebook's order.
type Group struct {
	Name        string  `yaml:"name"`
	Weight      float64 `yaml:"weight,omitempty"` // percent of the final grade
	DropLowest  int     `yaml:"drop_lowest,omitempty"`
	DropHighest int     `yaml:"drop_highest,omitempty"`
}

func (c Config) Validate() error {
	seen := map[string]bool{}
	for i, g := range c.Groups {
		switch {
		case g.Name == "":
			return fmt.Errorf("grading.groups[%d] needs a name", i)
		case seen[g.Name]:
			return fmt.Errorf("grading.groups: %q is listed twice", g.Name)
		case g.Weight < 0 || g.DropLowest < 0 || g.DropHighest < 0:
			return fmt.Errorf("grading.groups: %q has a negative value", g.Name)
		}
		seen[g.Name] = true
	}
	return nil
}

// Groups resolves assignment group names to IDs and back, loading the
// course's groups from Canvas once. It is shared by every kind that has a
// group field.
type Groups struct {
	// Names are the groups course.yml lists, which a file's group must be
	// one of; when empty, any group in Canvas is accepted.
	Names []string

	mu     sync.Mutex
	loaded bool
	byID   map[string]string
	byName map[string][]string
}

// Known reports an error, without contacting Canvas, when name is not a
// group listed in course.yml.
func (g *Groups) Known(name string) error {
	if g == nil || len(g.Names) == 0 || slices.Contains(g.Names, name) {
		return nil
	}
	return fmt.Errorf("group %q is not in course.yml's grading.groups", name)
}

// ID returns the ID of the group named name.
func (g *Groups) ID(ctx context.Context, c *canvas.Client, course, name string) (string, error) {
	if err := g.Known(name); err != nil {
		return "", err
	}
	if err := g.load(ctx, c, course); err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch ids := g.byName[name]; len(ids) {
	case 0:
		return "", fmt.Errorf("Canvas has no assignment group %q; add it to course.yml's grading.groups", name)
	case 1:
		return ids[0], nil
	default:
		return "", fmt.Errorf("Canvas has %d assignment groups named %q; rename or delete the extras", len(ids), name)
	}
}

// Name returns the name of the group with the given ID, or the ID itself
// when there is no such group.
func (g *Groups) Name(ctx context.Context, c *canvas.Client, course, id string) (string, error) {
	if err := g.load(ctx, c, course); err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if name, ok := g.byID[id]; ok {
		return name, nil
	}
	return id, nil
}

// Reset forgets the loaded groups, after they change in Canvas.
func (g *Groups) Reset() {
	g.mu.Lock()
	g.loaded = false
	g.mu.Unlock()
}

func (g *Groups) load(ctx context.Context, c *canvas.Client, course string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.loaded {
		return nil
	}
	list, err := c.List(ctx, groupsPath(course, ""))
	if err != nil {
		return fmt.Errorf("listing assignment groups: %w", err)
	}
	g.byID, g.byName = map[string]string{}, map[string][]string{}
	for _, o := range list {
		id, name := fmt.Sprint(o["id"]), fmt.Sprint(o["name"])
		g.byID[id] = name
		g.byName[name] = append(g.byName[name], id)
	}
	g.loaded = true
	return nil
}

// Change is one difference between course.yml and Canvas's groups.
type Change struct {
	What  string // e.g. `create group "Labs"`
	Local bool   // false for a group only in Canvas, which push deletes only with prune
	// Blocked, when set, says why the change cannot be made.
	Blocked string
	apply   func(context.Context) error
}

// Plan compares course.yml's grading with Canvas and returns the changes a
// push would make.
func Plan(ctx context.Context, c *canvas.Client, course string, cfg Config) ([]Change, error) {
	var changes []Change
	if cfg.Weighted != nil {
		obj, err := c.Get(ctx, "/api/v1/courses/"+url.PathEscape(course))
		if err != nil {
			return nil, err
		}
		if obj["apply_assignment_group_weights"] != *cfg.Weighted {
			w := *cfg.Weighted
			changes = append(changes, Change{What: fmt.Sprintf("set weighted grading to %t", w), Local: true, apply: func(ctx context.Context) error {
				_, err := c.Put(ctx, "/api/v1/courses/"+url.PathEscape(course), map[string]any{"course": map[string]any{"apply_assignment_group_weights": w}})
				return err
			}})
		}
	}
	if len(cfg.Groups) == 0 {
		return changes, nil
	}
	list, err := c.List(ctx, groupsPath(course, "")+"?include[]=assignments")
	if err != nil {
		return nil, fmt.Errorf("listing assignment groups: %w", err)
	}
	byName := map[string]canvas.Object{}
	for _, o := range list {
		name := fmt.Sprint(o["name"])
		if _, dup := byName[name]; dup {
			return nil, fmt.Errorf("Canvas has more than one assignment group named %q; rename or delete the extras", name)
		}
		byName[name] = o
	}
	for i, g := range cfg.Groups {
		body := map[string]any{
			"name":         g.Name,
			"position":     i + 1,
			"group_weight": g.Weight,
			"rules":        map[string]any{"drop_lowest": g.DropLowest, "drop_highest": g.DropHighest},
		}
		o, ok := byName[g.Name]
		if !ok {
			changes = append(changes, Change{What: fmt.Sprintf("create group %q", g.Name), Local: true, apply: func(ctx context.Context) error {
				_, err := c.Post(ctx, groupsPath(course, ""), body)
				return err
			}})
			continue
		}
		var diffs []string
		if p := int(num(o["position"])); p != i+1 {
			diffs = append(diffs, fmt.Sprintf("position %d → %d", p, i+1))
		}
		if w := num(o["group_weight"]); w != g.Weight {
			diffs = append(diffs, fmt.Sprintf("weight %g → %g", w, g.Weight))
		}
		rules, _ := o["rules"].(map[string]any)
		if d := int(num(rules["drop_lowest"])); d != g.DropLowest {
			diffs = append(diffs, fmt.Sprintf("drop_lowest %d → %d", d, g.DropLowest))
		}
		if d := int(num(rules["drop_highest"])); d != g.DropHighest {
			diffs = append(diffs, fmt.Sprintf("drop_highest %d → %d", d, g.DropHighest))
		}
		if len(diffs) == 0 {
			continue
		}
		// Rules not managed here, such as never_drop, are kept.
		for k, v := range rules {
			if k != "drop_lowest" && k != "drop_highest" {
				body["rules"].(map[string]any)[k] = v
			}
		}
		id := fmt.Sprint(o["id"])
		changes = append(changes, Change{What: fmt.Sprintf("update group %q: %s", g.Name, strings.Join(diffs, ", ")), Local: true, apply: func(ctx context.Context) error {
			_, err := c.Put(ctx, groupsPath(course, id), body)
			return err
		}})
	}
	for _, o := range list {
		name := fmt.Sprint(o["name"])
		if slices.ContainsFunc(cfg.Groups, func(g Group) bool { return g.Name == name }) {
			continue
		}
		id := fmt.Sprint(o["id"])
		assignments, _ := o["assignments"].([]any)
		n := len(assignments)
		ch := Change{What: fmt.Sprintf("delete group %q", name), apply: func(ctx context.Context) error {
			return c.Delete(ctx, groupsPath(course, id))
		}}
		if n > 0 {
			// Deleting a group deletes its assignments too.
			ch.Blocked = fmt.Sprintf("it holds %d assignments; move them to a listed group first", n)
		}
		changes = append(changes, ch)
	}
	return changes, nil
}

// Apply makes one change in Canvas.
func (ch Change) Apply(ctx context.Context) error {
	return ch.apply(ctx)
}

func groupsPath(course, id string) string {
	p := "/api/v1/courses/" + url.PathEscape(course) + "/assignment_groups"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func num(v any) float64 {
	switch v := v.(type) {
	case json.Number:
		f, _ := v.Float64()
		return f
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

// Current returns the course's assignment groups and weighting in Canvas,
// for writing course.yml.
func Current(ctx context.Context, c *canvas.Client, course string) (Config, error) {
	var cfg Config
	obj, err := c.Get(ctx, "/api/v1/courses/"+url.PathEscape(course))
	if err != nil {
		return cfg, err
	}
	weighted := obj["apply_assignment_group_weights"] == true
	cfg.Weighted = &weighted
	list, err := c.List(ctx, groupsPath(course, ""))
	if err != nil {
		return cfg, err
	}
	slices.SortStableFunc(list, func(a, b canvas.Object) int { return int(num(a["position"]) - num(b["position"])) })
	for _, o := range list {
		rules, _ := o["rules"].(map[string]any)
		cfg.Groups = append(cfg.Groups, Group{
			Name:        fmt.Sprint(o["name"]),
			Weight:      num(o["group_weight"]),
			DropLowest:  int(num(rules["drop_lowest"])),
			DropHighest: int(num(rules["drop_highest"])),
		})
	}
	return cfg, nil
}
