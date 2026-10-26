// Package newquiz syncs New Quizzes through the New Quizzes API under
// /api/quiz/v1. Each quiz is one YAML file holding its settings,
// instructions and items (questions and stimuli).
//
// Unlike HTML content, a quiz file is a complete mirror of the quiz: push
// sends every field and makes Canvas's items match the file's, creating,
// updating and deleting items by ID. Push then rewrites the file from
// Canvas so that new items record the IDs Canvas gave them.
package newquiz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"sync"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

// File is the local form of a quiz.
type File struct {
	Title             string         `yaml:"title"`
	Published         bool           `yaml:"published"`
	PointsPossible    float64        `yaml:"points_possible"`
	GradingType       string         `yaml:"grading_type,omitempty"`
	AssignmentGroupID string         `yaml:"assignment_group_id,omitempty"`
	DueAt             string         `yaml:"due_at,omitempty"`
	UnlockAt          string         `yaml:"unlock_at,omitempty"`
	LockAt            string         `yaml:"lock_at,omitempty"`
	Settings          map[string]any `yaml:"quiz_settings,omitempty"`
	Instructions      string         `yaml:"instructions"`
	Items             []Item         `yaml:"items"`
}

// Item is one quiz entry. EntryType is "Item" (a question), "Stimulus" (a
// passage that questions refer to) or "BankEntry" (a link to an item bank,
// which is left untouched apart from being removed when deleted locally).
// The API creates only questions; stimuli and bank entries are added in
// Canvas and then pulled.
type Item struct {
	ID             string         `yaml:"id,omitempty"`
	Position       int            `yaml:"position"`
	PointsPossible float64        `yaml:"points_possible"`
	EntryType      string         `yaml:"entry_type"`
	Properties     map[string]any `yaml:"properties,omitempty"`
	Entry          map[string]any `yaml:"entry"`
}

// Kind caches files rendered while listing, so that a pull right after a
// status does not fetch every quiz's items twice.
type Kind struct {
	mu    sync.Mutex
	cache map[string][]byte
}

func New() *Kind {
	return &Kind{cache: map[string][]byte{}}
}

func (k *Kind) Spec() kind.Spec {
	return kind.Spec{Key: "quizzes", Name: "quiz", Dir: "quizzes", Ext: ".yml", ModuleType: "Assignment"}
}

func (k *Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	quizzes, err := c.List(ctx, quizPath(course, ""))
	if err != nil {
		return nil, err
	}
	var out []kind.Remote
	for _, q := range quizzes {
		r, _, err := k.load(ctx, c, course, q)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (k *Kind) Fetch(ctx context.Context, c *canvas.Client, course, id string) ([]byte, error) {
	k.mu.Lock()
	data, ok := k.cache[id]
	k.mu.Unlock()
	if ok {
		return data, nil
	}
	q, err := c.Get(ctx, quizPath(course, id))
	if err != nil {
		return nil, err
	}
	_, data, err = k.load(ctx, c, course, q)
	return data, err
}

// load fetches a quiz's items and renders its file.
func (k *Kind) load(ctx context.Context, c *canvas.Client, course string, q canvas.Object) (kind.Remote, []byte, error) {
	id := fmt.Sprint(q["id"])
	items, err := c.List(ctx, quizPath(course, id)+"/items")
	if err != nil {
		return kind.Remote{}, nil, err
	}
	f := fromRemote(q, items)
	data, err := render(f)
	if err != nil {
		return kind.Remote{}, nil, err
	}
	k.mu.Lock()
	k.cache[id] = data
	k.mu.Unlock()
	return kind.Remote{ID: id, Title: f.Title, Slug: kind.Slugify(f.Title), Version: kind.Hash(data)}, data, nil
}

func (k *Kind) Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (kind.Pushed, error) {
	f, err := parse(data)
	if err != nil {
		return kind.Pushed{}, err
	}
	body := map[string]any{"quiz": f.quizFields()}
	if id == "" {
		q, err := c.Post(ctx, quizPath(course, ""), body)
		if err != nil {
			return kind.Pushed{}, err
		}
		id = fmt.Sprint(q["id"])
	} else if _, err := c.Patch(ctx, quizPath(course, id), body); err != nil {
		return kind.Pushed{}, err
	}
	if err := syncItems(ctx, c, course, id, f.Items); err != nil {
		// The quiz exists now, so report its ID for a retry to update it.
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}

	// The quiz API does not change publication, so do it through the quiz's
	// assignment, which shares its ID.
	q, err := c.Get(ctx, quizPath(course, id))
	if err != nil {
		return kind.Pushed{}, err
	}
	if published, _ := q["published"].(bool); published != f.Published {
		assignment := map[string]any{"assignment": map[string]any{"published": f.Published}}
		if _, err := c.Put(ctx, "/api/v1/courses/"+url.PathEscape(course)+"/assignments/"+url.PathEscape(id), assignment); err != nil {
			return kind.Pushed{}, fmt.Errorf("setting published: %w", err)
		}
		if q, err = c.Get(ctx, quizPath(course, id)); err != nil {
			return kind.Pushed{}, err
		}
	}

	r, rendered, err := k.load(ctx, c, course, q)
	if err != nil {
		return kind.Pushed{}, err
	}
	return kind.Pushed{Remote: r, Data: rendered}, nil
}

// syncItems makes the quiz's items match local, matching them by ID.
func syncItems(ctx context.Context, c *canvas.Client, course, quiz string, local []Item) error {
	remoteItems, err := c.List(ctx, quizPath(course, quiz)+"/items")
	if err != nil {
		return err
	}
	remote := map[string]Item{}
	for _, r := range remoteItems {
		it := itemFromRemote(r)
		remote[it.ID] = it
	}

	itemsPath := quizPath(course, quiz) + "/items"
	keep := map[string]bool{}
	for i, it := range local {
		if it.Position == 0 {
			it.Position = i + 1
		}
		if it.ID == "" {
			if _, err := c.Post(ctx, itemsPath, itemPayload(it)); err != nil {
				return fmt.Errorf("creating item %d: %w", i+1, err)
			}
			continue
		}
		r, ok := remote[it.ID]
		if !ok {
			return fmt.Errorf("item %s is not in the quiz in Canvas; remove its id to create it", it.ID)
		}
		keep[it.ID] = true
		if it.EntryType == "BankEntry" || reflect.DeepEqual(normalize(toAny(it)), normalize(toAny(r))) {
			continue
		}
		if _, err := c.Patch(ctx, itemsPath+"/"+url.PathEscape(it.ID), itemPayload(it)); err != nil {
			return fmt.Errorf("updating item %s: %w", it.ID, err)
		}
	}
	for id := range remote {
		if !keep[id] {
			if err := c.Delete(ctx, itemsPath+"/"+url.PathEscape(id)); err != nil {
				return fmt.Errorf("deleting item %s: %w", id, err)
			}
		}
	}
	return nil
}

func (k *Kind) Delete(ctx context.Context, c *canvas.Client, course, id string) error {
	return c.Delete(ctx, quizPath(course, id))
}

func (k *Kind) Check(data []byte) (string, error) {
	f, err := parse(data)
	if err != nil {
		return "", err
	}
	return f.Title, nil
}

func quizPath(course, id string) string {
	p := "/api/quiz/v1/courses/" + url.PathEscape(course) + "/quizzes"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
}

func parse(data []byte) (File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return f, err
	}
	if f.Title == "" {
		return f, errors.New("quiz needs a title")
	}
	for i, it := range f.Items {
		switch it.EntryType {
		case "Item":
		case "Stimulus", "BankEntry":
			// The API creates only questions.
			if it.ID == "" {
				return f, fmt.Errorf("item %d: a %s can only be added in Canvas", i+1, it.EntryType)
			}
		default:
			return f, fmt.Errorf("item %d: entry_type must be Item, Stimulus or BankEntry", i+1)
		}
		if it.Entry == nil {
			return f, fmt.Errorf("item %d: missing entry", i+1)
		}
	}
	return f, nil
}

func render(f File) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}

func (f File) quizFields() map[string]any {
	q := map[string]any{
		"title":           f.Title,
		"instructions":    f.Instructions,
		"points_possible": f.PointsPossible,
		"due_at":          nullable(f.DueAt),
		"unlock_at":       nullable(f.UnlockAt),
		"lock_at":         nullable(f.LockAt),
	}
	if f.GradingType != "" {
		q["grading_type"] = f.GradingType
	}
	if f.AssignmentGroupID != "" {
		q["assignment_group_id"] = f.AssignmentGroupID
	}
	if f.Settings != nil {
		q["quiz_settings"] = f.Settings
	}
	return q
}

func itemPayload(it Item) map[string]any {
	item := map[string]any{
		"position":        it.Position,
		"points_possible": it.PointsPossible,
		"entry_type":      it.EntryType,
		"entry":           it.Entry,
	}
	if len(it.Properties) > 0 {
		item["properties"] = it.Properties
	}
	return map[string]any{"item": item}
}

func fromRemote(q canvas.Object, items []canvas.Object) File {
	f := File{
		Title:             str(q["title"]),
		Published:         q["published"] == true,
		PointsPossible:    num(q["points_possible"]),
		GradingType:       str(q["grading_type"]),
		AssignmentGroupID: str(q["assignment_group_id"]),
		DueAt:             str(q["due_at"]),
		UnlockAt:          str(q["unlock_at"]),
		LockAt:            str(q["lock_at"]),
		Instructions:      stripTokens(str(q["instructions"])).(string),
	}
	if s, ok := normalize(q["quiz_settings"]).(map[string]any); ok {
		f.Settings = s
	}
	for _, it := range items {
		f.Items = append(f.Items, itemFromRemote(it))
	}
	return f
}

func itemFromRemote(it canvas.Object) Item {
	out := Item{
		ID:             str(it["id"]),
		Position:       int(num(it["position"])),
		PointsPossible: num(it["points_possible"]),
		EntryType:      str(it["entry_type"]),
	}
	if p, ok := normalize(it["properties"]).(map[string]any); ok && len(p) > 0 {
		out.Properties = p
	}
	if e, ok := stripTokens(normalize(it["entry"])).(map[string]any); ok {
		out.Entry = clean(e)
	}
	return out
}

// volatile entry fields are assigned by Canvas and cannot be set.
var volatile = []string{"id", "created_at", "updated_at", "tag_associations"}

func clean(entry map[string]any) map[string]any {
	for _, k := range volatile {
		delete(entry, k)
	}
	// A bank entry wraps the banked item, which carries the same fields.
	if inner, ok := entry["entry"].(map[string]any); ok {
		clean(inner)
	}
	return entry
}

// normalize converts decoded JSON into plain Go values (json.Number to int64
// or float64), so that it renders cleanly as YAML and compares reliably.
func normalize(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			v[k] = normalize(e)
		}
		return v
	case []any:
		for i, e := range v {
			v[i] = normalize(e)
		}
		return v
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		f, _ := v.Float64()
		return f
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e15 {
			return int64(v)
		}
		return v
	case int:
		return int64(v)
	default:
		return v
	}
}

// toAny converts an item to generic values the way a YAML round trip would,
// so local and remote items compare equal when their files would.
func toAny(it Item) any {
	data, _ := yaml.Marshal(it)
	var out any
	yaml.Unmarshal(data, &out)
	return out
}

// fileToken matches the short-lived token New Quizzes appends to every file
// URL it returns. The token changes on each request, so it is dropped: files
// then stay stable across pulls and keep no expiring credentials in git.
var fileToken = regexp.MustCompile(`(https://[\w.-]*inscloudgate\.net/files/[^"'\s?]*)\?token=[\w.-]+`)

func stripTokens(v any) any {
	switch v := v.(type) {
	case string:
		return fileToken.ReplaceAllString(v, "$1")
	case map[string]any:
		for k, e := range v {
			v[k] = stripTokens(e)
		}
	case []any:
		for i, e := range v {
			v[i] = stripTokens(e)
		}
	}
	return v
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func num(v any) float64 {
	switch v := v.(type) {
	case json.Number:
		f, _ := v.Float64()
		return f
	case float64:
		return v
	}
	return 0
}
