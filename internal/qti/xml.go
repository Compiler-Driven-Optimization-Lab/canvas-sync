package qti

import (
	"html"
	"strings"
)

// node is an XML element under construction. Children are *node, text
// (escaped when written) or raw (written as is: already valid XML).
type node struct {
	name  string
	attrs []string // name, value pairs
	kids  []any
}

type text string
type raw string

func el(name string, attrs ...string) *node {
	return &node{name: name, attrs: attrs}
}

func (n *node) add(kids ...any) *node {
	for _, k := range kids {
		if k != nil && k != (*node)(nil) {
			n.kids = append(n.kids, k)
		}
	}
	return n
}

// write serializes n, indenting elements whose children are all elements,
// and leaving mixed content (such as HTML) as it is.
func (n *node) write(b *strings.Builder, indent string) {
	b.WriteString("<" + n.name)
	for i := 0; i+1 < len(n.attrs); i += 2 {
		b.WriteString(" " + n.attrs[i] + `="` + escapeAttr(n.attrs[i+1]) + `"`)
	}
	if len(n.kids) == 0 {
		b.WriteString("/>")
		return
	}
	b.WriteString(">")
	elementsOnly := true
	for _, k := range n.kids {
		if _, ok := k.(*node); !ok {
			elementsOnly = false
		}
	}
	for _, k := range n.kids {
		switch k := k.(type) {
		case *node:
			if elementsOnly {
				b.WriteString("\n" + indent + "  ")
				k.write(b, indent+"  ")
			} else {
				k.write(b, indent)
			}
		case text:
			b.WriteString(escapeText(string(k)))
		case raw:
			b.WriteString(string(k))
		}
	}
	if elementsOnly {
		b.WriteString("\n" + indent)
	}
	b.WriteString("</" + n.name + ">")
}

func document(root *node) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	root.write(&b, "")
	b.WriteString("\n")
	return []byte(b.String())
}

func escapeText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func escapeAttr(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", `"`, "&quot;", "\n", "&#10;").Replace(s)
}

// plain returns the text of an HTML fragment.
func plain(htmlText string) string {
	var b strings.Builder
	inTag := false
	for _, r := range htmlText {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(html.UnescapeString(b.String()))
}
