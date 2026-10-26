// Package course loads a course repository's .course.yml.
package course

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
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
