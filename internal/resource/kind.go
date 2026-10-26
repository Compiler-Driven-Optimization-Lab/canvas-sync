package resource

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type FieldType int

const (
	String FieldType = iota
	Bool
	Number
	List // comma-separated in the header, a JSON array in the API
)

// Field maps one header key to a Canvas API field.
type Field struct {
	Key  string
	API  string
	Type FieldType
}

// Kind describes one type of Canvas content. Pages and assignments differ
// only in field names, so each is described as data rather than code; adding
// another type (announcements, discussions) is a matter of adding a Kind.
// Dir and Defaults may be overridden per course by .course.yml.
type Kind struct {
	Name       string  // singular name used in messages
	Collection string  // API collection segment, e.g. "pages"
	Dir        string  // local directory, relative to the course root
	Wrapper    string  // key that wraps request bodies, e.g. "wiki_page"
	IDField    string  // API field holding the stable numeric ID
	BodyField  string  // API field holding the HTML body
	SlugField  string  // API field used as the filename; empty derives it from the title
	Fields     []Field // header fields; the first must be the title
	Defaults   []KV    // header values used when a file omits the key
}

var Page = Kind{
	Name:       "page",
	Collection: "pages",
	Dir:        "pages",
	Wrapper:    "wiki_page",
	IDField:    "page_id",
	BodyField:  "body",
	SlugField:  "url",
	Fields: []Field{
		{"title", "title", String},
		{"published", "published", Bool},
		{"front_page", "front_page", Bool},
		{"editing_roles", "editing_roles", String},
	},
}

var Assignment = Kind{
	Name:       "assignment",
	Collection: "assignments",
	Dir:        "assignments",
	Wrapper:    "assignment",
	IDField:    "id",
	BodyField:  "description",
	Fields: []Field{
		{"title", "name", String},
		{"published", "published", Bool},
		{"points_possible", "points_possible", Number},
		{"grading_type", "grading_type", String},
		{"submission_types", "submission_types", List},
		{"due_at", "due_at", String},
		{"unlock_at", "unlock_at", String},
		{"lock_at", "lock_at", String},
	},
}

var Kinds = []Kind{Page, Assignment}

// Payload builds a create/update request body from a local file. Only fields
// present in the header or in Defaults are sent, so settings managed in
// Canvas are left alone.
func (k Kind) Payload(d Doc) (map[string]any, error) {
	obj := map[string]any{k.BodyField: d.Body}
	// Header values come after the defaults so that they win.
	for _, kv := range append(slices.Clone(k.Defaults), d.Meta...) {
		f, v, err := k.encode(kv)
		if err != nil {
			return nil, err
		}
		obj[f.API] = v
	}
	if t, _ := obj[k.Fields[0].API].(string); t == "" {
		return nil, fmt.Errorf("%s needs a %q", k.Name, k.Fields[0].Key)
	}
	return map[string]any{k.Wrapper: obj}, nil
}

// FromRemote converts a Canvas object into a local file.
func (k Kind) FromRemote(obj map[string]any) Doc {
	var d Doc
	for _, f := range k.Fields {
		if v, ok := decode(obj[f.API]); ok {
			d.Meta = append(d.Meta, KV{f.Key, v})
		}
	}
	d.Body, _ = obj[k.BodyField].(string)
	return d
}

func (k Kind) ID(obj map[string]any) string {
	v, ok := obj[k.IDField]
	if !ok || v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func (k Kind) Title(obj map[string]any) string {
	s, _ := obj[k.Fields[0].API].(string)
	return s
}

func (k Kind) Slug(obj map[string]any) string {
	if s, _ := obj[k.SlugField].(string); s != "" {
		return s
	}
	return Slugify(k.Title(obj))
}

func UpdatedAt(obj map[string]any) string {
	s, _ := obj["updated_at"].(string)
	return s
}

func Slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimSuffix(b.String(), "-")
	if slug == "" {
		return "untitled"
	}
	return slug
}

// Validate checks that header keys exist and their values parse.
func (k Kind) Validate(meta []KV) error {
	for _, kv := range meta {
		if _, _, err := k.encode(kv); err != nil {
			return err
		}
	}
	return nil
}

func (k Kind) encode(kv KV) (Field, any, error) {
	f, ok := k.field(kv.Key)
	if !ok {
		return f, nil, fmt.Errorf("unknown %s field %q", k.Name, kv.Key)
	}
	v, err := f.encode(kv.Value)
	if err != nil {
		return f, nil, fmt.Errorf("field %q: %w", kv.Key, err)
	}
	return f, v, nil
}

func (k Kind) field(key string) (Field, bool) {
	for _, f := range k.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// encode converts a header value to its API form. An empty value sends null,
// which clears optional fields such as due_at.
func (f Field) encode(v string) (any, error) {
	if v == "" {
		return nil, nil
	}
	switch f.Type {
	case Bool:
		return strconv.ParseBool(v)
	case Number:
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return nil, err
		}
		return json.Number(v), nil
	case List:
		parts := strings.Split(v, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts, nil
	default:
		return v, nil
	}
}

func decode(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "", false
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case []any:
		parts := make([]string, len(v))
		for i, p := range v {
			parts[i] = fmt.Sprint(p)
		}
		return strings.Join(parts, ", "), true
	default:
		return fmt.Sprint(v), true
	}
}
