// Package resource defines the on-disk format of synced Canvas content and
// how each kind of content maps to the Canvas API.
package resource

import (
	"errors"
	"fmt"
	"strings"
)

const (
	headerOpen  = "<!--canvas"
	headerClose = "-->"
)

// Doc is a local content file: a metadata header in an HTML comment followed
// by the raw HTML body that is sent to Canvas verbatim.
//
//	<!--canvas
//	title: Home
//	published: true
//	-->
//	<div>...</div>
type Doc struct {
	Meta []KV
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
	if !strings.HasPrefix(s, headerOpen) {
		return Doc{}, fmt.Errorf("file must start with a %q header", headerOpen)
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
