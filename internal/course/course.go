// Package course loads a course repository's course.yml.
package course

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/files"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/outcomes"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
	"cdol-infra-canvas/internal/resource"
)

// File is the course configuration, kept at the root of a course repository.
const File = "course.yml"

type Config struct {
	Canvas struct {
		BaseURL  string `yaml:"base_url"`
		CourseID string `yaml:"course_id"`
	} `yaml:"canvas"`

	// Content selects which kinds to sync, keyed by kind (see Kinds). When
	// empty, every kind is synced.
	Content map[string]Content `yaml:"content"`

	// Grading lists the assignment groups that content refers to by name.
	Grading grading.Config `yaml:"grading"`

	// Outcomes is the path of the course's outcomes file, a CSV in
	// Canvas's outcomes format (see package outcomes); empty when the
	// course does not sync its outcomes.
	Outcomes string `yaml:"outcomes"`

	Render render.Config `yaml:"render"`

	// Vars are course-wide values for layouts and Markdown front matter,
	// such as the instructor's name or term dates.
	Vars map[string]any `yaml:"-"`
	// RawVars keeps vars as written, see resource.Plain.
	RawVars yaml.Node `yaml:"vars"`

	groups   *grading.Groups
	outcomes *outcomes.Index
}

type Content struct {
	// Mode is "sync" (the default) or "pull", which keeps the files up to
	// date with Canvas but never pushes them.
	Mode     string            `yaml:"mode"`
	Defaults map[string]string `yaml:"defaults"`
}

// Kinds returns every kind canvas-sync knows, in sync order.
func Kinds() []kind.Kind {
	// Files come first, since content links to them, and modules last:
	// they refer to the other kinds' content.
	return []kind.Kind{files.New(), resource.Page, resource.Assignment, resource.Discussion, quiztext.New(), modules.New()}
}

func Load(file string) (*Config, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	c, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return c, nil
}

// Parse reads and validates a course.yml.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if c.Canvas.BaseURL == "" || c.Canvas.CourseID == "" {
		return nil, errors.New("canvas.base_url and canvas.course_id are required")
	}
	if c.Outcomes != "" && (!filepath.IsLocal(filepath.FromSlash(c.Outcomes)) || path.Ext(c.Outcomes) != ".csv") {
		return nil, fmt.Errorf("outcomes: %q is not a .csv file inside the repository", c.Outcomes)
	}
	if !c.RawVars.IsZero() {
		vars, err := resource.Plain(&c.RawVars)
		if err != nil {
			return nil, fmt.Errorf("vars: %w", err)
		}
		if c.Vars, _ = vars.(map[string]any); c.Vars == nil && vars != nil {
			return nil, errors.New("vars must be a mapping")
		}
	}
	if err := c.Grading.Validate(); err != nil {
		return nil, err
	}
	if _, err := c.Targets(); err != nil {
		return nil, err
	}
	if err := c.Render.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Groups returns the course's assignment group resolver, shared by every
// kind with a group field.
func (c *Config) Groups() *grading.Groups {
	if c.groups == nil {
		c.groups = &grading.Groups{}
		for _, g := range c.Grading.Groups {
			c.groups.Names = append(c.groups.Names, g.Name)
		}
	}
	return c.groups
}

// OutcomesIndex returns the course's outcomes resolver, shared by the
// kinds and renderer that refer to outcomes. root is the repository's.
func (c *Config) OutcomesIndex(root string) *outcomes.Index {
	if c.outcomes == nil {
		c.outcomes = &outcomes.Index{Path: c.Outcomes}
	}
	c.outcomes.Root = root
	return c.outcomes
}

// Targets returns the kinds this course syncs, with its overrides applied.
func (c *Config) Targets() ([]kind.Target, error) {
	known := map[string]bool{"outcomes": true}
	var targets []kind.Target
	all := Kinds()
	if c.Outcomes != "" {
		// After files, before the content that refers to outcomes.
		all = append(all[:1], append([]kind.Kind{outcomes.New(c.Outcomes, c.OutcomesIndex(""))}, all[1:]...)...)
	} else if _, ok := c.Content["outcomes"]; ok {
		return nil, errors.New("content.outcomes: course.yml names no outcomes file (outcomes: outcomes.csv)")
	}
	for _, k := range all {
		spec := k.Spec()
		known[spec.Key] = true
		content, ok := c.Content[spec.Key]
		if len(c.Content) > 0 && !ok {
			continue
		}
		var index *outcomes.Index
		if c.Outcomes != "" {
			index = c.OutcomesIndex("")
		}
		switch gk := k.(type) {
		case resource.Kind:
			gk.Groups, gk.Outcomes = c.Groups(), index
			k = gk
		case quiztext.Kind:
			gk.Kind.Groups, gk.Kind.Outcomes = c.Groups(), index
		}
		t := kind.Target{Kind: k}
		switch content.Mode {
		case "", "sync":
		case "pull":
			t.PullOnly = true
		default:
			return nil, fmt.Errorf("content.%s.mode must be sync or pull", spec.Key)
		}
		if len(content.Defaults) > 0 {
			rk, ok := k.(resource.Kind)
			if !ok {
				return nil, fmt.Errorf("content.%s.defaults: %s files take no defaults", spec.Key, spec.Name)
			}
			keys := make([]string, 0, len(content.Defaults))
			for key := range content.Defaults {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			rk.Defaults = nil
			for _, key := range keys {
				rk.Defaults = append(rk.Defaults, resource.KV{Key: key, Value: content.Defaults[key]})
			}
			if err := rk.Validate(rk.Defaults); err != nil {
				return nil, fmt.Errorf("content.%s.defaults: %w", spec.Key, err)
			}
			t.Kind = rk
		}
		targets = append(targets, t)
	}
	for name := range c.Content {
		if !known[name] {
			return nil, errors.New("content." + name + ": unknown content type")
		}
	}
	return targets, nil
}

// Renderer builds the Markdown renderer for the course rooted at root.
func (c *Config) Renderer(root string) (*render.Renderer, error) {
	course := render.Course{BaseURL: c.Canvas.BaseURL, ID: c.Canvas.CourseID, Vars: c.Vars}
	if c.Outcomes != "" {
		course.Outcomes = c.OutcomesIndex(root)
	}
	return render.New(root, c.Render, course)
}

// ParseURL extracts the Canvas base URL and course ID from any URL inside a
// course, such as https://canvas.example.edu/courses/123/pages/home.
func ParseURL(raw string) (baseURL, courseID string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", err
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "", fmt.Errorf("%q is not a Canvas course URL", raw)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if _, err := strconv.ParseUint(parts[i+1], 10, 64); parts[i] == "courses" && err == nil {
			return u.Scheme + "://" + u.Host, parts[i+1], nil
		}
	}
	return "", "", fmt.Errorf("%q does not contain /courses/<id>", raw)
}

// Template renders a commented course.yml. name may be empty, and so may
// groups, the course's assignment groups.
func Template(baseURL, courseID, name string, g grading.Config) []byte {
	var b strings.Builder
	if name != "" {
		fmt.Fprintf(&b, "# %s\n", name)
	}
	fmt.Fprintf(&b, `canvas:
  base_url: %s
  course_id: %s

# Content lives in module directories, each holding a module.yml that lists
# its items in order, and files named by kind:
#
#   modules/week-1/module.yml
#   modules/week-1/overview.page.md       (or .page.html)
#   modules/week-1/lab-1.assignment.md
#   modules/week-1/check-in.discussion.md
#   modules/week-1/caches.quiz.md         (or .quiz.yml)
#   unfiled/syllabus.page.md              content in no module
#
# Every kind is synced. To sync only some, or to set a mode (sync, or pull
# to never push) or header defaults, list them:
#
# content:
#   pages: {}
#   assignments:
#     defaults:
#       published: false
#   modules:
#     mode: pull
`, baseURL, courseID)
	b.WriteString(`
# The gradebook's assignment groups, in order, which assignments, graded
# discussions and quizzes join with "group: <name>". push creates and
# updates them, and with --prune deletes empty groups not listed here.
`)
	if len(g.Groups) == 0 {
		b.WriteString(`#
# grading:
#   weighted: true          # weight the final grade by group
#   groups:
#     - name: Labs
#       weight: 60
#     - name: Quizzes
#       weight: 40
#       drop_lowest: 1
`)
	} else {
		enc := yaml.NewEncoder(&b)
		enc.SetIndent(2)
		enc.Encode(map[string]grading.Config{"grading": g})
		enc.Close()
	}
	b.WriteString(`
# Course-wide values for layouts and Markdown front matter:
#
# vars:
#   instructor: Jane Doe
#   term_end: 2026-12-10T23:59:00-07:00   # due_at: "{{ .Vars.term_end }}"

# Markdown files are rendered to HTML before pushing:
#
# render:
#   layouts: layouts        # layouts/home.html, used with "layout: home"
#   styles:                 # inline styles for elements from Markdown
#     p: "margin: 0 0 12px; line-height: 1.6;"
#   files:                  # ![alt](file:banner) and {{ file "banner" }}
#     banner: /courses/1/files/2/preview
`)
	return []byte(b.String())
}
