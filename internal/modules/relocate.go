package modules

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Relocate implements kind.Relative.
func (k *Kind) Relocate(data []byte, from, to string) ([]byte, error) {
	return Relocate(data, from, to, nil)
}

// Relocate rewrites the references in a module file that moves from
// directory from to directory to, where "" stands for repository paths
// rather than a directory. moved, when not nil, maps the repository path of
// each referenced file to its new path, for files that move too. Comments
// and formatting are kept as far as YAML allows.
func Relocate(data []byte, from, to string, moved func(string) string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return data, nil
	}
	var errs []error
	rewrite := func(n *yaml.Node, module bool) {
		p, err := Resolve(from, n.Value, module)
		if err != nil {
			errs = append(errs, err)
			return
		}
		if moved != nil {
			p = moved(p)
		}
		n.Value = Refer(to, p, module)
	}
	for _, n := range ItemNodes(&doc) {
		rewrite(n, false)
	}
	for _, n := range field(doc.Content[0], "prerequisites") {
		if n.Kind == yaml.ScalarNode && !isID(n.Value) {
			rewrite(n, true)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return encode(&doc)
}

// ItemNodes returns the YAML nodes holding the content paths of a module
// file's items.
func ItemNodes(doc *yaml.Node) []*yaml.Node {
	if len(doc.Content) == 0 {
		return nil
	}
	var out []*yaml.Node
	for _, it := range field(doc.Content[0], "items") {
		switch it.Kind {
		case yaml.ScalarNode:
			out = append(out, it)
		case yaml.MappingNode:
			for i := 0; i+1 < len(it.Content); i += 2 {
				if it.Content[i].Value == "content" {
					out = append(out, it.Content[i+1])
				}
			}
		}
	}
	return out
}

// field returns the elements of a mapping's sequence value.
func field(m *yaml.Node, key string) []*yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key && m.Content[i+1].Kind == yaml.SequenceNode {
			return m.Content[i+1].Content
		}
	}
	return nil
}

// Resolve returns the repository path of a reference in a module file in
// directory dir ("" for a file with repository paths). A reference starting
// with / is from the repository root. A module reference names the
// module's directory, and resolves to its module.yml.
func Resolve(dir, ref string, module bool) (string, error) {
	p := ref
	if after, ok := strings.CutPrefix(ref, "/"); ok {
		p = path.Clean(after)
	} else {
		p = path.Join(dir, ref)
	}
	if p == ".." || strings.HasPrefix(p, "../") || p == "." {
		return "", fmt.Errorf("%s is outside the course repository", ref)
	}
	if module && path.Base(p) != File {
		p += "/" + File
	}
	return p, nil
}

// Refer writes the reference to repository path p from a module file in
// directory dir ("" for repository paths): relative to dir when p is in dir
// or a sibling of it, and from the repository root otherwise. A module is
// referred to by its directory.
func Refer(dir, p string, module bool) string {
	if module && path.Base(p) == File && dir != "" {
		p = path.Dir(p)
	}
	if dir == "" {
		return p
	}
	if rel, ok := strings.CutPrefix(p, dir+"/"); ok {
		return rel
	}
	parent := path.Dir(dir)
	if parent == "." {
		return "../" + p
	}
	if rel, ok := strings.CutPrefix(p, parent+"/"); ok {
		return "../" + rel
	}
	return "/" + p
}

// Append adds a content item to the end of a module file.
func Append(data []byte, ref string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("not a module file")
	}
	m := doc.Content[0]
	item := &yaml.Node{Kind: yaml.ScalarNode, Value: ref}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "items" {
			v := m.Content[i+1]
			if v.Kind == yaml.ScalarNode && v.Tag == "!!null" {
				*v = yaml.Node{Kind: yaml.SequenceNode}
			}
			if v.Kind != yaml.SequenceNode {
				return nil, errors.New("items is not a list")
			}
			v.Content = append(v.Content, item)
			return encode(&doc)
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "items"}, &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{item}})
	return encode(&doc)
}

func encode(doc *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}
