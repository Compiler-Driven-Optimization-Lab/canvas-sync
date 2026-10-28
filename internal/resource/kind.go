package resource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/outcomes"
)

type FieldType int

const (
	String FieldType = iota
	Bool
	Number
	List     // comma-separated in the header, a JSON array in the API
	Group    // an assignment group's name in the header, its ID in the API
	Outcomes // outcomes' vendor_guids, aligned with a rubric (see outcomes.Index.Align)
)

// groupName is a Group field's value before it is resolved to an ID.
type groupName string

// Field maps one header key to a Canvas API field. A dotted API name
// ("assignment.due_at") addresses a field of a nested object.
type Field struct {
	Key  string
	API  string
	Type FieldType
}

// Kind is a type of Canvas content whose local form is an HTML file with a
// metadata header. These types differ only in field names, so each is
// described as data rather than code. Defaults may be set per course by
// course.yml.
type Kind struct {
	Key        string  // name in course.yml, e.g. "pages"
	Name       string  // singular name used in messages
	Collection string  // API collection under /api/v1/courses/:id
	Suffix     string  // file names end in .<suffix>.html or .<suffix>.md
	ModuleType string  // module item type that links to this kind
	Link       string  // see kind.Spec.Link
	Wrapper    string  // key wrapping request bodies; empty sends fields at the top level
	IDField    string  // API field holding the stable numeric ID
	BodyField  string  // API field holding the HTML body
	SlugField  string  // API field used as the filename; empty derives it from the title
	Fields     []Field // header fields; the first must be the title
	Defaults   []KV    // header values used when a file omits the key

	// EditorField holds the user who last edited (or wrote) an object,
	// for types students can change; see kind.Editor.
	EditorField string

	// VersionField changes on every edit in Canvas. When empty, the synced
	// fields themselves are hashed, for types that report no update time.
	VersionField string

	// Include, when set, limits listings to the objects it accepts.
	Include func(obj map[string]any) bool

	// Expand, when set, adds data held by other endpoints to objects as
	// they are listed, fetched or returned from a push.
	Expand func(ctx context.Context, c *canvas.Client, course string, objs []canvas.Object) error

	// Groups resolves Group fields; course.Config shares one between kinds.
	Groups *grading.Groups
	// Outcomes resolves Outcomes fields; nil when the course has no
	// outcomes file.
	Outcomes *outcomes.Index
}

var Page = Kind{
	Key:          "pages",
	Name:         "page",
	Collection:   "pages",
	Suffix:       "page",
	ModuleType:   "Page",
	Link:         "pages/{slug}",
	Wrapper:      "wiki_page",
	IDField:      "page_id",
	BodyField:    "body",
	SlugField:    "url",
	VersionField: "updated_at",
	EditorField:  "last_edited_by",
	Fields: []Field{
		{"title", "title", String},
		{"published", "published", Bool},
		{"front_page", "front_page", Bool},
		{"editing_roles", "editing_roles", String},
	},
}

// Assignment excludes quizzes and graded discussions, whose assignments
// belong to them; editing their description would edit the wrong object.
// New Quizzes and discussions have their own kinds, and classic quizzes
// are not synced.
var Assignment = Kind{
	Key:          "assignments",
	Name:         "assignment",
	Collection:   "assignments",
	Suffix:       "assignment",
	ModuleType:   "Assignment",
	Link:         "assignments/{id}",
	Wrapper:      "assignment",
	IDField:      "id",
	BodyField:    "description",
	VersionField: "updated_at",
	Fields: []Field{
		{"title", "name", String},
		{"published", "published", Bool},
		{"points_possible", "points_possible", Number},
		{"grading_type", "grading_type", String},
		{"group", "assignment_group_id", Group},
		{"submission_types", "submission_types", List},
		{"due_at", "due_at", String},
		{"unlock_at", "unlock_at", String},
		{"lock_at", "lock_at", String},
		{"outcomes", "", Outcomes},
	},
	Include: func(obj map[string]any) bool {
		if quiz, _ := obj["is_quiz_lti_assignment"].(bool); quiz {
			return false
		}
		types, _ := obj["submission_types"].([]any)
		return !slices.Contains(types, any("online_quiz")) && !slices.Contains(types, any("discussion_topic"))
	},
}

// Discussion covers graded and ungraded discussion topics. Announcements
// are discussion topics too, but Canvas leaves them out of this listing.
// A graded discussion's points and due date belong to its assignment;
// setting either makes the discussion graded.
var Discussion = Kind{
	Key:         "discussions",
	Name:        "discussion",
	Collection:  "discussion_topics",
	Suffix:      "discussion",
	ModuleType:  "Discussion",
	Link:        "discussion_topics/{id}",
	EditorField: "author",
	IDField:     "id",
	BodyField:   "message",
	Fields: []Field{
		{"title", "title", String},
		{"published", "published", Bool},
		{"discussion_type", "discussion_type", String},
		{"pinned", "pinned", Bool},
		{"require_initial_post", "require_initial_post", Bool},
		{"allow_rating", "allow_rating", Bool},
		{"delayed_post_at", "delayed_post_at", String},
		{"lock_at", "lock_at", String},
		{"points_possible", "assignment.points_possible", Number},
		{"group", "assignment.assignment_group_id", Group},
		{"due_at", "assignment.due_at", String},
	},
	Expand: attachAssignments,
}

// attachAssignments sets each graded topic's "assignment" to its assignment
// as the assignments API reports it, which topic responses do not include
// consistently.
func attachAssignments(ctx context.Context, c *canvas.Client, course string, topics []canvas.Object) error {
	graded := false
	for _, t := range topics {
		delete(t, "assignment")
		graded = graded || t["assignment_id"] != nil
	}
	if !graded {
		return nil
	}
	assignments, err := c.List(ctx, "/api/v1/courses/"+url.PathEscape(course)+"/assignments")
	if err != nil {
		return err
	}
	byID := map[string]canvas.Object{}
	for _, a := range assignments {
		byID[fmt.Sprint(a["id"])] = a
	}
	for _, t := range topics {
		if id := t["assignment_id"]; id != nil {
			if a, ok := byID[fmt.Sprint(id)]; ok {
				t["assignment"] = a
			}
		}
	}
	return nil
}

func (k Kind) Spec() kind.Spec {
	return kind.Spec{Key: k.Key, Name: k.Name, Suffix: k.Suffix, Ext: ".html", Markdown: true, ModuleType: k.ModuleType, Link: k.Link}
}

func (k Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	objs, err := c.List(ctx, k.path(course, ""))
	if err != nil {
		return nil, err
	}
	if k.Include != nil {
		objs = slices.DeleteFunc(objs, func(o canvas.Object) bool { return !k.Include(o) })
	}
	if err := k.expand(ctx, c, course, objs...); err != nil {
		return nil, err
	}
	out := make([]kind.Remote, len(objs))
	for i, o := range objs {
		out[i] = k.remote(o)
	}
	return out, nil
}

// expand runs Expand and replaces group IDs with their names.
func (k Kind) expand(ctx context.Context, c *canvas.Client, course string, objs ...canvas.Object) error {
	if k.Expand != nil {
		if err := k.Expand(ctx, c, course, objs); err != nil {
			return err
		}
	}
	for _, f := range k.Fields {
		if f.Type != Group {
			continue
		}
		for _, o := range objs {
			id := getPath(o, f.API)
			if id == nil {
				continue
			}
			name, err := k.groups().Name(ctx, c, course, fmt.Sprint(id))
			if err != nil {
				return err
			}
			setPath(o, f.API, name)
		}
	}
	return nil
}

func (k Kind) groups() *grading.Groups {
	if k.Groups == nil {
		return &grading.Groups{}
	}
	return k.Groups
}

// resolveGroups replaces group names in a request body with their IDs.
func (k Kind) resolveGroups(ctx context.Context, c *canvas.Client, course string, body map[string]any) error {
	obj := body
	if k.Wrapper != "" {
		obj, _ = body[k.Wrapper].(map[string]any)
	}
	groups := k.groups()
	for _, f := range k.Fields {
		name, ok := getPath(obj, f.API).(groupName)
		if f.Type != Group || !ok {
			continue
		}
		id, err := groups.ID(ctx, c, course, string(name))
		if err != nil {
			return err
		}
		setPath(obj, f.API, json.Number(id))
	}
	return nil
}

// EditedBy returns who last edited an object, for kinds with an
// EditorField, and "" for the others, which only staff can change.
func (k Kind) EditedBy(ctx context.Context, c *canvas.Client, course, id string) (string, error) {
	if k.EditorField == "" {
		return "", nil
	}
	obj, err := c.Get(ctx, k.path(course, id))
	if err != nil {
		return "", err
	}
	user, _ := obj[k.EditorField].(map[string]any)
	if user["id"] == nil {
		return "", nil
	}
	return fmt.Sprint(user["id"]), nil
}

func (k Kind) Fetch(ctx context.Context, c *canvas.Client, course, id string) ([]byte, error) {
	obj, err := c.Get(ctx, k.path(course, id))
	if err != nil {
		return nil, err
	}
	if err := k.expand(ctx, c, course, obj); err != nil {
		return nil, err
	}
	if _, ok := k.outcomesField(); ok && k.Outcomes != nil {
		if _, err := k.Outcomes.Rows(ctx, c, course); err != nil {
			return nil, err
		}
	}
	return k.FromRemote(obj).Render(), nil
}

func (k Kind) Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (kind.Pushed, error) {
	doc, err := Parse(data)
	if err != nil {
		return kind.Pushed{}, err
	}
	body, err := k.Payload(doc)
	if err != nil {
		return kind.Pushed{}, err
	}
	if err := k.resolveGroups(ctx, c, course, body); err != nil {
		return kind.Pushed{}, err
	}
	var obj canvas.Object
	if id == "" {
		obj, err = c.Post(ctx, k.path(course, ""), body)
	} else {
		obj, err = c.Put(ctx, k.path(course, id), body)
	}
	if err != nil {
		return kind.Pushed{}, err
	}
	if aligned, err := k.align(ctx, c, course, k.ID(obj), doc); err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: k.ID(obj)}}, err
	} else if aligned {
		// The rubric is part of the object's version.
		if obj, err = c.Get(ctx, k.path(course, k.ID(obj))); err != nil {
			return kind.Pushed{Remote: kind.Remote{ID: k.ID(obj)}}, err
		}
	}
	if err := k.expand(ctx, c, course, obj); err != nil {
		return kind.Pushed{}, err
	}
	return kind.Pushed{Remote: k.remote(obj), Warnings: k.verify(doc, obj)}, nil
}

// align makes the object's outcomes rubric match its outcomes header, for
// kinds with an Outcomes field in a course with an outcomes file, and
// reports whether it did.
func (k Kind) align(ctx context.Context, c *canvas.Client, course, id string, doc Doc) (bool, error) {
	f, ok := k.outcomesField()
	if !ok || k.Outcomes == nil {
		return false, nil
	}
	v, _ := doc.Get(f.Key)
	if err := k.Outcomes.Align(ctx, c, course, id, outcomes.ParseList(v)); err != nil {
		return false, fmt.Errorf("outcomes: %w", err)
	}
	return true, nil
}

func (k Kind) outcomesField() (Field, bool) {
	for _, f := range k.Fields {
		if f.Type == Outcomes {
			return f, true
		}
	}
	return Field{}, false
}

// verify compares the header values sent with what Canvas reports. Canvas
// ignores some invalid values (a malformed date in a nested assignment, for
// one) without an error, which would otherwise go unnoticed.
func (k Kind) verify(sent Doc, obj map[string]any) []string {
	values := map[string]string{}
	for _, kv := range append(slices.Clone(k.Defaults), sent.Meta...) {
		values[kv.Key] = kv.Value
	}
	var warnings []string
	for _, f := range k.Fields {
		want, ok := values[f.Key]
		if !ok || f.Type == Outcomes {
			continue
		}
		got, _ := decode(getPath(obj, f.API))
		if !sameValue(f.Type, want, got) {
			warnings = append(warnings, fmt.Sprintf("Canvas did not keep %s: sent %q, has %q", f.Key, want, got))
		}
	}
	return warnings
}

func sameValue(t FieldType, a, b string) bool {
	if a == b {
		return true
	}
	switch t {
	case Number:
		x, errA := strconv.ParseFloat(a, 64)
		y, errB := strconv.ParseFloat(b, 64)
		return errA == nil && errB == nil && x == y
	case Bool:
		x, errA := strconv.ParseBool(a)
		y, errB := strconv.ParseBool(b)
		return errA == nil && errB == nil && x == y
	case List:
		return strings.ReplaceAll(a, " ", "") == strings.ReplaceAll(b, " ", "")
	}
	// Canvas returns times in UTC.
	x, errA := time.Parse(time.RFC3339, a)
	y, errB := time.Parse(time.RFC3339, b)
	return errA == nil && errB == nil && x.Equal(y)
}

func (k Kind) Delete(ctx context.Context, c *canvas.Client, course, id string) error {
	return c.Delete(ctx, k.path(course, id))
}

func (k Kind) Check(data []byte) (string, error) {
	doc, err := Parse(data)
	if err != nil {
		return "", err
	}
	if _, err := k.Payload(doc); err != nil {
		return "", err
	}
	for _, f := range k.Fields {
		v, ok := doc.Get(f.Key)
		switch {
		case !ok || v == "":
		case f.Type == Group:
			if err := k.Groups.Known(v); err != nil {
				return "", err
			}
		case f.Type == Outcomes:
			if k.Outcomes == nil {
				return "", errors.New("outcomes: course.yml names no outcomes file (outcomes: outcomes.csv)")
			}
			if err := k.Outcomes.Check(outcomes.ParseList(v)); err != nil {
				return "", fmt.Errorf("outcomes: %w", err)
			}
		}
	}
	title, _ := doc.Get(k.Fields[0].Key)
	return title, nil
}

func (k Kind) path(course, id string) string {
	p := "/api/v1/courses/" + url.PathEscape(course) + "/" + k.Collection
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func (k Kind) remote(obj map[string]any) kind.Remote {
	r := kind.Remote{ID: k.ID(obj), Title: k.Title(obj), Slug: k.Slug(obj)}
	if k.VersionField != "" {
		r.Version, _ = obj[k.VersionField].(string)
	} else {
		r.Version = kind.Hash(k.FromRemote(obj).Render())
	}
	return r
}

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
		if f.Type == Outcomes {
			continue // a rubric, not a field of the object
		}
		setPath(obj, f.API, v)
	}
	if t, _ := obj[k.Fields[0].API].(string); t == "" {
		return nil, fmt.Errorf("%s needs a %q", k.Name, k.Fields[0].Key)
	}
	if k.Wrapper == "" {
		return obj, nil
	}
	return map[string]any{k.Wrapper: obj}, nil
}

// FromRemote converts a Canvas object into a local file.
func (k Kind) FromRemote(obj map[string]any) Doc {
	var d Doc
	for _, f := range k.Fields {
		if f.Type == Outcomes {
			if guids := k.Outcomes.Aligned(obj); len(guids) > 0 {
				d.Meta = append(d.Meta, KV{f.Key, strings.Join(guids, ", ")})
			}
			continue
		}
		if v, ok := decode(getPath(obj, f.API)); ok {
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
	return kind.Slugify(k.Title(obj))
}

func setPath(obj map[string]any, path string, v any) {
	parent, name, nested := strings.Cut(path, ".")
	if !nested {
		obj[path] = v
		return
	}
	child, ok := obj[parent].(map[string]any)
	if !ok {
		child = map[string]any{}
		obj[parent] = child
	}
	setPath(child, name, v)
}

func getPath(obj map[string]any, path string) any {
	parent, name, nested := strings.Cut(path, ".")
	if !nested {
		return obj[path]
	}
	child, _ := obj[parent].(map[string]any)
	return getPath(child, name)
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
	case Group:
		return groupName(v), nil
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
	case json.Number:
		// Canvas reports whole numbers as 5.0; write them as 5.
		if f, err := v.Float64(); err == nil && f == math.Trunc(f) && math.Abs(f) < 1e15 {
			return strconv.FormatInt(int64(f), 10), true
		}
		return v.String(), true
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
