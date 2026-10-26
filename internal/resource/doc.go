// Package resource defines the on-disk format of synced Canvas content and
// how each kind of content maps to the Canvas API.
package resource

import (
	"errors"
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	headerOpen  = "<!--canvas"
	headerClose = "-->"
	frontMatter = "---"
)

// Doc is a local content file: a metadata header followed by the body. The
// header is either an HTML comment of "key: value" lines, which is what pull
// writes, or YAML front matter, which suits Markdown and may hold vars:
//
//	<!--canvas                ---
//	title: Home               title: Home
//	published: true           published: true
//	-->                       vars:
//	<div>...</div>              heading: Computing Infrastructure
//	                          ---
type Doc struct {
	Meta []KV
	Vars map[string]any // front matter vars, used when rendering Markdown
	Body string
}

type KV struct {
	Key, Value string
}

func (d Doc) Get(key string) (string, bool) {
	for _, kv := range d.Meta {
		if kv.Key == key {
			return kv.Value, true
		}
	}
	return "", false
}

func Parse(data []byte) (Doc, error) {
	s := strings.TrimPrefix(string(data), "\uFEFF")
	s = strings.TrimLeft(s, " \t\r\n")
	if strings.HasPrefix(s, frontMatter+"\n") || strings.HasPrefix(s, frontMatter+"\r\n") {
		return parseFrontMatter(s)
	}
	if !strings.HasPrefix(s, headerOpen) {
		return Doc{}, fmt.Errorf("file must start with a %q header or %q front matter", headerOpen, frontMatter)
	}
	s = s[len(headerOpen):]
	end := strings.Index(s, headerClose)
	if end < 0 {
		return Doc{}, errors.New("unterminated header")
	}

	var d Doc
	for _, line := range strings.Split(s[:end], "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return Doc{}, fmt.Errorf("header line %q: expected \"key: value\"", line)
		}
		d.Meta = append(d.Meta, KV{strings.TrimSpace(key), strings.TrimSpace(value)})
	}
	body := s[end+len(headerClose):]
	body = strings.TrimPrefix(body, "\r")
	d.Body = strings.TrimPrefix(body, "\n")
	return d, nil
}

func parseFrontMatter(s string) (Doc, error) {
	s = strings.ReplaceAll(s, "\r\n", "\n")[len(frontMatter)+1:]
	var header, body string
	if rest, ok := strings.CutPrefix(s, frontMatter+"\n"); ok {
		body = rest // empty front matter
	} else {
		var found bool
		header, body, found = strings.Cut(s, "\n"+frontMatter+"\n")
		if !found {
			if header, found = strings.CutSuffix(s, "\n"+frontMatter); !found {
				return Doc{}, errors.New("unterminated front matter")
			}
		}
	}

	var root yaml.Node
	if err := yaml.Unmarshal([]byte(header), &root); err != nil {
		return Doc{}, fmt.Errorf("front matter: %w", err)
	}
	d := Doc{Body: body}
	if len(root.Content) == 0 {
		return d, nil
	}
	m := root.Content[0]
	if m.Kind != yaml.MappingNode {
		return Doc{}, errors.New("front matter must be a mapping")
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, v := m.Content[i].Value, m.Content[i+1]
		switch {
		case key == "vars":
			vars, err := Plain(v)
			if err != nil {
				return Doc{}, fmt.Errorf("front matter vars: %w", err)
			}
			if d.Vars, _ = vars.(map[string]any); d.Vars == nil && vars != nil {
				return Doc{}, errors.New("front matter vars must be a mapping")
			}
		case v.Kind == yaml.ScalarNode:
			value := v.Value
			if v.Tag == "!!null" {
				value = ""
			}
			d.Meta = append(d.Meta, KV{key, value})
		case v.Kind == yaml.SequenceNode:
			var parts []string
			for _, e := range v.Content {
				if e.Kind != yaml.ScalarNode {
					return Doc{}, fmt.Errorf("front matter %s: expected a list of values", key)
				}
				parts = append(parts, e.Value)
			}
			d.Meta = append(d.Meta, KV{key, strings.Join(parts, ", ")})
		default:
			return Doc{}, fmt.Errorf("front matter %s: expected a value or a list", key)
		}
	}
	return d, nil
}

func (d Doc) Render() []byte {
	var b strings.Builder
	b.WriteString(headerOpen + "\n")
	for _, kv := range d.Meta {
		fmt.Fprintf(&b, "%s: %s\n", kv.Key, kv.Value)
	}
	b.WriteString(headerClose + "\n")
	b.WriteString(d.Body)
	if !strings.HasSuffix(d.Body, "\n") {
		b.WriteString("\n")
	}
	return []byte(b.String())
}

// Plain converts a YAML node to plain Go values, keeping timestamps as the
// text they were written as: decoded, a date would print in Go's format,
// which Canvas does not accept.
func Plain(n *yaml.Node) (any, error) {
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return Plain(n.Content[0])
	case yaml.MappingNode:
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			v, err := Plain(n.Content[i+1])
			if err != nil {
				return nil, err
			}
			m[n.Content[i].Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		s := make([]any, len(n.Content))
		for i, e := range n.Content {
			v, err := Plain(e)
			if err != nil {
				return nil, err
			}
			s[i] = v
		}
		return s, nil
	case yaml.AliasNode:
		return Plain(n.Alias)
	}
	if n.Tag == "!!timestamp" {
		return n.Value, nil
	}
	var v any
	err := n.Decode(&v)
	return v, err
}
