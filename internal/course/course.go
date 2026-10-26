// Package course loads a course repository's .course.yml.
package course

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/resource"
)

// File is the course configuration, kept at the root of a course repository.
const File = ".course.yml"

type Config struct {
	Canvas struct {
		BaseURL  string `yaml:"base_url"`
		CourseID string `yaml:"course_id"`
	} `yaml:"canvas"`

	// Content selects which kinds to sync, keyed by API collection name
	// ("pages", "assignments"). When empty, every kind is synced from its
	// default directory.
	Content map[string]Content `yaml:"content"`
}

type Content struct {
	Dir      string            `yaml:"dir"`
	Defaults map[string]string `yaml:"defaults"`
}

func Load(file string) (*Config, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if c.Canvas.BaseURL == "" || c.Canvas.CourseID == "" {
		return nil, fmt.Errorf("%s: canvas.base_url and canvas.course_id are required", file)
	}
	if _, err := c.Kinds(); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &c, nil
}

// Kinds returns the kinds this course syncs, with its directory and default
// overrides applied.
func (c *Config) Kinds() ([]resource.Kind, error) {
	if len(c.Content) == 0 {
		return resource.Kinds, nil
	}
	known := map[string]bool{}
	var kinds []resource.Kind
	for _, k := range resource.Kinds {
		known[k.Collection] = true
		content, ok := c.Content[k.Collection]
		if !ok {
			continue
		}
		if content.Dir != "" {
			dir := path.Clean(content.Dir)
			if path.IsAbs(dir) || dir == ".." || strings.HasPrefix(dir, "../") {
				return nil, fmt.Errorf("content.%s.dir must stay inside the course repository", k.Collection)
			}
			k.Dir = dir
		}
		k.Defaults = nil
		keys := make([]string, 0, len(content.Defaults))
		for key := range content.Defaults {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			k.Defaults = append(k.Defaults, resource.KV{Key: key, Value: content.Defaults[key]})
		}
		if err := k.Validate(k.Defaults); err != nil {
			return nil, fmt.Errorf("content.%s.defaults: %w", k.Collection, err)
		}
		kinds = append(kinds, k)
	}
	for name := range c.Content {
		if !known[name] {
			return nil, errors.New("content." + name + ": unknown content type")
		}
	}
	return kinds, nil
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

// Template renders a commented .course.yml. name may be empty.
func Template(baseURL, courseID, name string) []byte {
	var b strings.Builder
	if name != "" {
		fmt.Fprintf(&b, "# %s\n", name)
	}
	fmt.Fprintf(&b, `canvas:
  base_url: %s
  course_id: %s

# Content types to sync, keyed by Canvas collection. Remove an entry to stop
# syncing that type. Each takes a local dir and optional header defaults:
#
#   assignments:
#     dir: assignments
#     defaults:
#       published: false
content:
`, baseURL, courseID)
	for _, k := range resource.Kinds {
		fmt.Fprintf(&b, "  %s:\n    dir: %s\n", k.Collection, k.Dir)
	}
	return []byte(b.String())
}
