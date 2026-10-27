// Package modules syncs course modules, each as a module.yml file in a
// directory that also holds the module's content.
//
// Module items refer to synced content by the path of its file, relative to
// the module's directory ("intro.page.md", "../week-1/lab.assignment.md",
// or "/unfiled/glossary.page.html" from the repository root), which the
// syncer's index resolves to the Canvas object, so a module can list a page
// that is created in the same push. Plain files (PDFs, slides) that are
// synced are listed by path the same way. Content that is not synced and
// external tools are written with their Canvas type and ID instead.
//
// The items' order in the file is their order in Canvas. Push makes
// Canvas's items match the file, matching each item to an existing one by
// what it links to, so module.yml holds no Canvas IDs and is never
// rewritten by push.
package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

// File is the name of a module's file in its directory.
const File = "module.yml"

type Module struct {
	Name                      string `yaml:"name"`
	Position                  int    `yaml:"position,omitempty"`
	Published                 bool   `yaml:"published"`
	UnlockAt                  string `yaml:"unlock_at,omitempty"`
	RequireSequentialProgress bool   `yaml:"require_sequential_progress,omitempty"`
	// Prerequisites are module directories, or Canvas module IDs for
	// modules that are not synced. Canvas requires them to come earlier in
	// the course.
	Prerequisites []string `yaml:"prerequisites,omitempty"`
	Items         []Item   `yaml:"items"`
}

// Item is one module item. Exactly one of Content, Header, URL or Type
// says what it is. An item that is only content may be written as its path.
type Item struct {
	Content    string      `yaml:"content,omitempty"` // path of a synced file
	Header     string      `yaml:"header,omitempty"`  // a text header
	URL        string      `yaml:"url,omitempty"`     // an external link, or an ExternalTool's launch URL
	Type       string      `yaml:"type,omitempty"`    // File, ExternalTool, or content that is not synced
	ContentID  string      `yaml:"content_id,omitempty"`
	PageURL    string      `yaml:"page_url,omitempty"`
	Title      string      `yaml:"title,omitempty"` // for links, files and tools; a file's defaults to its name
	Indent     int         `yaml:"indent,omitempty"`
	NewTab     bool        `yaml:"new_tab,omitempty"`
	Published  *bool       `yaml:"published,omitempty"` // for headers and links; content has its own
	Completion *Completion `yaml:"completion,omitempty"`
}

func (it *Item) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		it.Content = n.Value
		return nil
	}
	type plain Item
	return n.Decode((*plain)(it))
}

func (it Item) MarshalYAML() (any, error) {
	if (it == Item{Content: it.Content}) {
		return it.Content, nil
	}
	type plain Item
	return plain(it), nil
}

type Completion struct {
	Type     string  `yaml:"type"` // must_view, must_submit, must_contribute, min_score, must_mark_done
	MinScore float64 `yaml:"min_score,omitempty"`
}

// apiItem is an item as the API describes it, the form items are compared,
// created and versioned in.
type apiItem struct {
	ID          string      `json:"id,omitempty"`
	Type        string      `json:"type"`
	ContentID   string      `json:"content_id,omitempty"`
	PageURL     string      `json:"page_url,omitempty"`
	ExternalURL string      `json:"external_url,omitempty"`
	Title       string      `json:"title,omitempty"`
	Indent      int         `json:"indent"`
	NewTab      bool        `json:"new_tab,omitempty"`
	Published   *bool       `json:"published,omitempty"`
	Completion  *Completion `json:"completion_requirement,omitempty"`
}

// The title of a content item is its content's title; setting it from a
// module would rename the content, so only these types carry their own.
var titled = []string{"SubHeader", "ExternalUrl", "File", "ExternalTool"}

// Only these types have a publication state of their own.
var ownPublished = []string{"SubHeader", "ExternalUrl"}

type Kind struct {
	index kind.Index
}

func New() *Kind {
	return &Kind{}
}

func (k *Kind) Link(idx kind.Index) {
	k.index = idx
}

func (k *Kind) Spec() kind.Spec {
	return kind.Spec{Key: "modules", Name: "module", Suffix: "module", FileName: File, Ext: ".yml", Authored: true, Link: "modules#module_{id}"}
}

func (k *Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	mods, err := c.List(ctx, modulesPath(course, ""))
	if err != nil {
		return nil, err
	}
	out := make([]kind.Remote, len(mods))
	err = canvas.Parallel(ctx, len(mods), func(ctx context.Context, i int) error {
		items, err := c.List(ctx, modulesPath(course, fmt.Sprint(mods[i]["id"]))+"/items")
		if err != nil {
			return err
		}
		out[i] = remote(mods[i], items)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// remote versions a module by its API form, so that the version does not
// change when a file it refers to is renamed. A file item's file is left
// out: replacing a file gives it a new ID, which Canvas moves the item to.
func remote(m canvas.Object, items []canvas.Object) kind.Remote {
	name := str(m["name"])
	versioned := apiItems(items)
	for i := range versioned {
		if versioned[i].Type == "File" {
			versioned[i].ContentID = ""
		}
	}
	v := map[string]any{
		"name": name, "position": m["position"], "published": m["published"],
		"unlock_at": m["unlock_at"], "require_sequential_progress": m["require_sequential_progress"],
		"prerequisite_module_ids": m["prerequisite_module_ids"], "items": versioned,
	}
	data, _ := json.Marshal(v)
	r := kind.Remote{ID: str(m["id"]), Title: name, Slug: kind.Slugify(name), Version: kind.Hash(data)}
	for _, a := range apiItems(items) {
		if a.Type != "SubHeader" && a.Type != "ExternalUrl" {
			r.Contains = append(r.Contains, kind.Ref{ModuleType: a.Type, ID: a.ContentID, Slug: a.PageURL})
		}
	}
	return r
}

func (k *Kind) Fetch(ctx context.Context, c *canvas.Client, course, id string) ([]byte, error) {
	_, data, err := k.fetch(ctx, c, course, id)
	return data, err
}

func (k *Kind) fetch(ctx context.Context, c *canvas.Client, course, id string) (kind.Remote, []byte, error) {
	m, err := c.Get(ctx, modulesPath(course, id))
	if err != nil {
		return kind.Remote{}, nil, err
	}
	items, err := c.List(ctx, modulesPath(course, id)+"/items")
	if err != nil {
		return kind.Remote{}, nil, err
	}
	f := Module{
		Name:                      str(m["name"]),
		Position:                  int(num(m["position"])),
		Published:                 m["published"] == true,
		UnlockAt:                  str(m["unlock_at"]),
		RequireSequentialProgress: m["require_sequential_progress"] == true,
	}
	prereqs, _ := m["prerequisite_module_ids"].([]any)
	for _, p := range prereqs {
		f.Prerequisites = append(f.Prerequisites, k.pathOr(str(p), func(r kind.Ref) bool { return r.Kind == "modules" && r.ID == str(p) }))
	}
	for _, it := range apiItems(items) {
		f.Items = append(f.Items, k.local(it))
	}
	data, err := render(f)
	return remote(m, items), data, err
}

// local converts an API item to its file form, referring to synced content
// by path where the index knows it.
func (k *Kind) local(a apiItem) Item {
	it := Item{Indent: a.Indent, Completion: a.Completion}
	switch a.Type {
	case "SubHeader":
		it.Header, it.Published = a.Title, a.Published
		return it
	case "ExternalUrl":
		it.URL, it.Title, it.NewTab, it.Published = a.ExternalURL, a.Title, a.NewTab, a.Published
		return it
	}
	if p, ok := k.find(a); ok {
		it.Content = p
		if a.Type == "File" && a.Title != path.Base(p) {
			it.Title = a.Title
		}
		return it
	}
	it.Type, it.ContentID, it.PageURL, it.URL, it.NewTab = a.Type, a.ContentID, a.PageURL, a.ExternalURL, a.NewTab
	if slices.Contains(titled, a.Type) {
		it.Title = a.Title
	}
	return it
}

func (k *Kind) find(a apiItem) (string, bool) {
	if k.index == nil || a.Type == "ExternalTool" {
		return "", false
	}
	return k.index.Find(func(r kind.Ref) bool {
		if r.ModuleType != a.Type {
			return false
		}
		if a.Type == "Page" {
			return r.Slug == a.PageURL
		}
		return r.ID == a.ContentID
	})
}

func (k *Kind) pathOr(fallback string, match func(kind.Ref) bool) string {
	if k.index != nil {
		if p, ok := k.index.Find(match); ok {
			return p
		}
	}
	return fallback
}

// resolve converts a file item to its API form.
func (k *Kind) resolve(it Item) (apiItem, error) {
	a := apiItem{Indent: it.Indent, Completion: it.Completion}
	switch {
	case it.Content != "":
		r, ok := k.ref(it.Content)
		if !ok {
			return a, fmt.Errorf("%s is not synced; push it first", it.Content)
		}
		if r.ModuleType == "" {
			return a, fmt.Errorf("%s cannot be a module item", it.Content)
		}
		a.Type = r.ModuleType
		if r.ModuleType == "File" {
			a.Title = it.Title // empty keeps Canvas's, the file's name
		}
		if r.ModuleType == "Page" {
			a.PageURL = r.Slug
		} else {
			a.ContentID = r.ID
		}
	case it.Header != "":
		a.Type, a.Title, a.Published = "SubHeader", it.Header, it.Published
	case it.Type == "":
		a.Type, a.ExternalURL, a.Title, a.NewTab, a.Published = "ExternalUrl", it.URL, it.Title, it.NewTab, it.Published
	default:
		a.Type, a.ContentID, a.PageURL, a.ExternalURL, a.NewTab = it.Type, it.ContentID, it.PageURL, it.URL, it.NewTab
		if slices.Contains(titled, it.Type) {
			a.Title = it.Title
		}
	}
	return a, nil
}

func (k *Kind) ref(path string) (kind.Ref, bool) {
	if k.index == nil {
		return kind.Ref{}, false
	}
	return k.index.Ref(path)
}

func (k *Kind) Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (kind.Pushed, error) {
	f, err := parse(data)
	if err != nil {
		return kind.Pushed{}, err
	}
	// Resolve everything before writing anything.
	items := make([]apiItem, len(f.Items))
	for i, it := range f.Items {
		if items[i], err = k.resolve(it); err != nil {
			return kind.Pushed{}, fmt.Errorf("item %d: %w", i+1, err)
		}
	}
	prereqs := []string{}
	for _, p := range f.Prerequisites {
		if isID(p) {
			prereqs = append(prereqs, p)
			continue
		}
		r, ok := k.ref(p)
		if !ok || r.Kind != "modules" {
			return kind.Pushed{}, fmt.Errorf("prerequisite %s is not a synced module; push it first", p)
		}
		prereqs = append(prereqs, r.ID)
	}

	mod := map[string]any{
		"name":                        f.Name,
		"unlock_at":                   nullable(f.UnlockAt),
		"require_sequential_progress": f.RequireSequentialProgress,
		"prerequisite_module_ids":     prereqs,
	}
	if f.Position > 0 {
		mod["position"] = f.Position
	}
	if id == "" {
		m, err := c.Post(ctx, modulesPath(course, ""), map[string]any{"module": mod})
		if err != nil {
			return kind.Pushed{}, err
		}
		id = str(m["id"])
	}
	// Setting published, even to its current value, publishes or
	// unpublishes every item in the module, so it is sent only to change it.
	var warnings []string
	current, err := c.Get(ctx, modulesPath(course, id))
	if err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}
	if published, _ := current["published"].(bool); published != f.Published {
		mod["published"] = f.Published
		state := "published"
		if !f.Published {
			state = "unpublished"
		}
		warnings = append(warnings, "Canvas "+state+" every item in the module along with it; pull to update their files")
	}
	if _, err := c.Put(ctx, modulesPath(course, id), map[string]any{"module": mod}); err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}
	if err := syncItems(ctx, c, modulesPath(course, id)+"/items", items); err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}
	r, _, err := k.fetch(ctx, c, course, id)
	if err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}
	return kind.Pushed{Remote: r, Warnings: warnings}, nil
}

// syncItems makes a module's items match local. Each local item reuses an
// unused Canvas item with the same target, preferring one that also has the
// same title and URL, so that editing a header or a link updates its item.
// Other items are created, and Canvas items left over are deleted.
func syncItems(ctx context.Context, c *canvas.Client, itemsPath string, local []apiItem) error {
	objs, err := c.List(ctx, itemsPath)
	if err != nil {
		return err
	}
	remote := apiItems(objs)
	match := make([]int, len(local))
	used := make([]bool, len(remote))
	for i := range match {
		match[i] = -1
	}
	for _, exact := range []bool{true, false} {
		for i, a := range local {
			if match[i] >= 0 {
				continue
			}
			for j, r := range remote {
				if !used[j] && sameTarget(a, r) && (!exact || a.Title == r.Title && a.ExternalURL == r.ExternalURL) {
					match[i], used[j] = j, true
					break
				}
			}
		}
	}

	var order []string
	for i, a := range local {
		if match[i] >= 0 {
			r := remote[match[i]]
			a.ID = r.ID
			if a.Title == "" && slices.Contains(titled, a.Type) {
				a.Title = r.Title
			}
			order = append(order, a.ID)
			if !reflect.DeepEqual(a, r) {
				if _, err := c.Put(ctx, itemsPath+"/"+url.PathEscape(a.ID), map[string]any{"module_item": update(a)}); err != nil {
					return fmt.Errorf("updating item %d: %w", i+1, err)
				}
			}
			continue
		}
		body := create(a)
		body["position"] = i + 1
		created, err := c.Post(ctx, itemsPath, map[string]any{"module_item": body})
		if err != nil {
			return fmt.Errorf("creating item %d: %w", i+1, err)
		}
		newID := str(created["id"])
		order = append(order, newID)
		if a.Published != nil && created["published"] != *a.Published {
			if _, err := c.Put(ctx, itemsPath+"/"+url.PathEscape(newID), map[string]any{"module_item": map[string]any{"published": *a.Published}}); err != nil {
				return fmt.Errorf("publishing item %d: %w", i+1, err)
			}
		}
	}
	for j, r := range remote {
		if !used[j] {
			if err := c.Delete(ctx, itemsPath+"/"+url.PathEscape(r.ID)); err != nil {
				return fmt.Errorf("deleting item %s: %w", r.ID, err)
			}
		}
	}
	return reorder(ctx, c, itemsPath, order)
}

// reorder moves items into the order of ids, one position at a time.
func reorder(ctx context.Context, c *canvas.Client, itemsPath string, ids []string) error {
	objs, err := c.List(ctx, itemsPath)
	if err != nil {
		return err
	}
	current := make([]string, len(objs))
	for i, o := range apiItems(objs) {
		current[i] = o.ID
	}
	if slices.Equal(current, ids) {
		return nil
	}
	for i, id := range ids {
		if _, err := c.Put(ctx, itemsPath+"/"+url.PathEscape(id), map[string]any{"module_item": map[string]any{"position": i + 1}}); err != nil {
			return fmt.Errorf("moving item %s: %w", id, err)
		}
	}
	return nil
}

func sameTarget(a, b apiItem) bool {
	return a.Type == b.Type && a.ContentID == b.ContentID && a.PageURL == b.PageURL &&
		(a.Type != "ExternalTool" || a.ExternalURL == b.ExternalURL)
}

func create(a apiItem) map[string]any {
	m := map[string]any{"type": a.Type, "indent": a.Indent}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set("content_id", a.ContentID)
	set("page_url", a.PageURL)
	set("external_url", a.ExternalURL)
	set("title", a.Title)
	if a.NewTab {
		m["new_tab"] = true
	}
	if a.Completion != nil {
		m["completion_requirement"] = completion(a.Completion)
	}
	return m
}

func update(a apiItem) map[string]any {
	m := map[string]any{"indent": a.Indent}
	if a.Title != "" {
		m["title"] = a.Title
	}
	if a.Type == "ExternalUrl" {
		m["external_url"] = a.ExternalURL
	}
	if a.Type == "ExternalUrl" || a.Type == "ExternalTool" {
		m["new_tab"] = a.NewTab
	}
	if a.Published != nil {
		m["published"] = *a.Published
	}
	if a.Completion != nil {
		m["completion_requirement"] = completion(a.Completion)
	}
	return m
}

func completion(c *Completion) map[string]any {
	m := map[string]any{"type": c.Type}
	if c.Type == "min_score" {
		m["min_score"] = c.MinScore
	}
	return m
}

func apiItems(objs []canvas.Object) []apiItem {
	items := make([]apiItem, len(objs))
	for i, o := range objs {
		a := apiItem{
			ID:          str(o["id"]),
			Type:        str(o["type"]),
			ContentID:   str(o["content_id"]),
			PageURL:     str(o["page_url"]),
			ExternalURL: str(o["external_url"]),
			Indent:      int(num(o["indent"])),
			NewTab:      o["new_tab"] == true,
		}
		if slices.Contains(titled, a.Type) {
			a.Title = str(o["title"])
		}
		if slices.Contains(ownPublished, a.Type) {
			if p, ok := o["published"].(bool); ok {
				a.Published = &p
			}
		}
		if cr, ok := o["completion_requirement"].(map[string]any); ok {
			a.Completion = &Completion{Type: str(cr["type"]), MinScore: num(cr["min_score"])}
		}
		items[i] = a
	}
	return items
}

func (k *Kind) Delete(ctx context.Context, c *canvas.Client, course, id string) error {
	return c.Delete(ctx, modulesPath(course, id))
}

func (k *Kind) Check(data []byte) (string, error) {
	f, err := parse(data)
	if err != nil {
		return "", err
	}
	return f.Name, nil
}

func parse(data []byte) (Module, error) {
	var f Module
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return f, err
	}
	if f.Name == "" {
		return f, errors.New("module needs a name")
	}
	for i, it := range f.Items {
		kinds := 0
		for _, set := range []bool{it.Content != "", it.Header != "", it.Type != "", it.URL != "" && it.Type == ""} {
			if set {
				kinds++
			}
		}
		if kinds != 1 {
			return f, fmt.Errorf("item %d: give exactly one of content, header, url or type", i+1)
		}
		if it.Type != "" && it.ContentID == "" && it.PageURL == "" && it.URL == "" {
			return f, fmt.Errorf("item %d: a %s item needs content_id, page_url or url", i+1, it.Type)
		}
	}
	return f, nil
}

func render(f Module) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}

func modulesPath(course, id string) string {
	p := "/api/v1/courses/" + url.PathEscape(course) + "/modules"
	if id != "" {
		p += "/" + url.PathEscape(id)
	}
	return p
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
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	}
	return 0
}

// isID reports whether a prerequisite is a Canvas module ID rather than a
// module directory.
func isID(p string) bool {
	_, err := strconv.ParseUint(p, 10, 64)
	return err == nil
}

// References returns the synced files a module file with repository paths
// refers to: its items' content and its prerequisites' module files.
func References(data []byte) (content, prerequisites []string, err error) {
	f, err := parse(data)
	if err != nil {
		return nil, nil, err
	}
	for _, it := range f.Items {
		if it.Content != "" {
			content = append(content, it.Content)
		}
	}
	for _, p := range f.Prerequisites {
		if !isID(p) {
			prerequisites = append(prerequisites, p)
		}
	}
	return content, prerequisites, nil
}
