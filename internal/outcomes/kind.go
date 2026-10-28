package outcomes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

// Kind syncs the course's outcomes file, the one file at Path. Push
// imports it with Canvas's outcomes CSV import, which creates and updates
// outcomes and groups by vendor_guid and never deletes them: a row with
// workflow_state deleted deletes its outcome.
type Kind struct {
	Path  string // the file's repository path, from course.yml
	Index *Index
}

// pollInterval is how often Push asks whether Canvas finished an import.
var pollInterval = time.Second

// remoteID names the one Canvas object the file stands for: the course's
// outcomes.
const remoteID = "outcomes"

func New(p string, index *Index) Kind {
	return Kind{Path: p, Index: index}
}

func (k Kind) Spec() kind.Spec {
	return kind.Spec{Key: "outcomes", Name: "outcomes file", FileName: path.Base(k.Path), Ext: path.Ext(k.Path), Authored: true}
}

func (k Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	k.Index.Reset()
	rows, err := k.Index.Rows(ctx, c, course)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return []kind.Remote{k.remote(rows)}, nil
}

func (k Kind) remote(rows []Row) kind.Remote {
	return kind.Remote{ID: remoteID, Title: "outcomes", Slug: "outcomes", Path: k.Path, Version: kind.Hash(Write(rows))}
}

// Fetch writes the course's outcomes as an outcomes file. Outcomes and
// groups made without a vendor_guid get Canvas's own, canvas_outcome:ID
// and canvas_outcome_group:ID, which Canvas's import recognizes.
func (k Kind) Fetch(ctx context.Context, c *canvas.Client, course, _ string) ([]byte, error) {
	rows, err := k.Index.Rows(ctx, c, course)
	if err != nil {
		return nil, err
	}
	return Write(rows), nil
}

// Push imports the file and waits for Canvas to finish.
func (k Kind) Push(ctx context.Context, c *canvas.Client, course, _ string, data []byte) (kind.Pushed, error) {
	if _, err := Parse(data); err != nil {
		return kind.Pushed{}, err
	}
	imp, err := c.PostFile(ctx, "/api/v1/courses/"+url.PathEscape(course)+"/outcome_imports?import_type=instructure_csv",
		"attachment", path.Base(k.Path), "text/csv", data)
	if err != nil {
		return kind.Pushed{}, err
	}
	id := fmt.Sprint(imp["id"])
	for {
		state := fmt.Sprint(imp["workflow_state"])
		if state == "succeeded" || state == "failed" {
			if problems := importErrors(imp); len(problems) > 0 {
				return kind.Pushed{}, fmt.Errorf("Canvas's import: %s", strings.Join(problems, "; "))
			}
			if state == "failed" {
				return kind.Pushed{}, errors.New("Canvas's import failed")
			}
			break
		}
		select {
		case <-ctx.Done():
			return kind.Pushed{}, ctx.Err()
		case <-time.After(pollInterval):
		}
		if imp, err = c.Get(ctx, "/api/v1/courses/"+url.PathEscape(course)+"/outcome_imports/"+url.PathEscape(id)); err != nil {
			return kind.Pushed{}, err
		}
	}
	k.Index.Reset()
	rows, err := k.Index.Rows(ctx, c, course)
	if err != nil {
		return kind.Pushed{}, err
	}
	return kind.Pushed{Remote: k.remote(rows)}, nil
}

// importErrors reads an import's processing_errors, [line, message] pairs.
func importErrors(imp canvas.Object) []string {
	list, _ := imp["processing_errors"].([]any)
	var out []string
	for _, e := range list {
		pair, _ := e.([]any)
		if len(pair) == 2 {
			out = append(out, fmt.Sprintf("line %v: %v", pair[0], pair[1]))
		}
	}
	return out
}

func (k Kind) Delete(context.Context, *canvas.Client, string, string) error {
	return errors.New("outcomes are not deleted with their file; mark them workflow_state deleted in it and push")
}

func (k Kind) Check(data []byte) (string, error) {
	_, err := Parse(data)
	return "outcomes", err
}

// Index knows the course's outcomes in Canvas, by vendor_guid, and the
// local outcomes file, for the content that refers to outcomes. Its
// methods may be called concurrently.
type Index struct {
	Root string // the course repository, where Path is read from
	Path string // the outcomes file's repository path; empty without one

	mu     sync.Mutex
	loaded bool
	rows   []Row             // Canvas's outcomes and groups, as file rows
	ids    map[string]string // outcome vendor_guid -> Canvas ID
	guids  map[string]string // Canvas outcome ID -> vendor_guid
	local  *Set
}

// Reset forgets what was loaded from Canvas and the file.
func (x *Index) Reset() {
	if x == nil {
		return
	}
	x.mu.Lock()
	x.loaded, x.local = false, nil
	x.mu.Unlock()
}

// Local returns the outcomes file, parsed; nil when the course has none.
func (x *Index) Local() (*Set, error) {
	if x == nil || x.Path == "" {
		return nil, nil
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.local != nil {
		return x.local, nil
	}
	data, err := os.ReadFile(filepath.Join(x.Root, filepath.FromSlash(x.Path)))
	if err != nil {
		return nil, err
	}
	s, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", x.Path, err)
	}
	x.local = s
	return s, nil
}

// Outcome returns an outcome of the outcomes file.
func (x *Index) Outcome(guid string) (Row, error) {
	s, err := x.Local()
	if err != nil {
		return Row{}, err
	}
	if s == nil {
		return Row{}, errors.New("course.yml names no outcomes file")
	}
	r, ok := s.Find(guid)
	if !ok || r.IsGroup() {
		return Row{}, fmt.Errorf("outcome %q is not in %s", guid, x.Path)
	}
	return r, nil
}

// ID returns an outcome's Canvas ID, loading the course's outcomes once.
func (x *Index) ID(ctx context.Context, c *canvas.Client, course, guid string) (string, bool, error) {
	if _, err := x.Rows(ctx, c, course); err != nil {
		return "", false, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	id, ok := x.ids[guid]
	return id, ok, nil
}

// Lookup returns an outcome's Canvas ID from what Rows already loaded,
// without asking Canvas; loaded is false when nothing was loaded.
func (x *Index) Lookup(guid string) (id string, loaded bool) {
	if x == nil {
		return "", false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.loaded {
		return "", false
	}
	return x.ids[guid], true
}

// GUID returns the vendor_guid of the outcome with a Canvas ID, after
// Rows has loaded them.
func (x *Index) GUID(id string) string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.guids[id]
}

// Rows returns the course's outcomes and groups in Canvas as rows of an
// outcomes file, groups before what they hold.
func (x *Index) Rows(ctx context.Context, c *canvas.Client, course string) ([]Row, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.loaded {
		return x.rows, nil
	}
	base := "/api/v1/courses/" + url.PathEscape(course)
	groups, err := c.List(ctx, base+"/outcome_groups")
	if err != nil {
		return nil, err
	}
	links, err := c.List(ctx, base+"/outcome_group_links?outcome_style=full")
	if err != nil {
		return nil, err
	}
	groupGUID := map[string]string{} // Canvas ID -> vendor_guid; "" for the root
	parentOf := map[string]string{}
	for _, g := range groups {
		id := str(g["id"])
		parent, _ := g["parent_outcome_group"].(map[string]any)
		if parent == nil {
			groupGUID[id] = "" // the root group holds outcomes with no parent
			continue
		}
		groupGUID[id] = orCanvas(str(g["vendor_guid"]), "canvas_outcome_group:"+id)
		parentOf[id] = str(parent["id"])
	}
	var rows []Row
	// Groups in order of depth, so that parents come first.
	depth := func(id string) int {
		d := 0
		for p := parentOf[id]; p != "" && groupGUID[p] != ""; p = parentOf[p] {
			d++
		}
		return d
	}
	var groupIDs []string
	for id, guid := range groupGUID {
		if guid != "" {
			groupIDs = append(groupIDs, id)
		}
	}
	sort.Slice(groupIDs, func(i, j int) bool {
		if depth(groupIDs[i]) != depth(groupIDs[j]) {
			return depth(groupIDs[i]) < depth(groupIDs[j])
		}
		return groupGUID[groupIDs[i]] < groupGUID[groupIDs[j]]
	})
	byID := map[string]canvas.Object{}
	for _, g := range groups {
		byID[str(g["id"])] = g
	}
	for _, id := range groupIDs {
		g := byID[id]
		rows = append(rows, Row{Fields: map[string]string{
			"vendor_guid": groupGUID[id], "object_type": "group", "title": str(g["title"]),
			"description": str(g["description"]), "parent_guids": groupGUID[parentOf[id]],
		}})
	}
	// An outcome linked into several groups has them all as parents.
	outcomes := map[string]canvas.Object{}
	parents := map[string][]string{}
	for _, l := range links {
		o, _ := l["outcome"].(map[string]any)
		g, _ := l["outcome_group"].(map[string]any)
		id := str(o["id"])
		outcomes[id] = o
		if guid := groupGUID[str(g["id"])]; guid != "" {
			parents[id] = append(parents[id], guid)
		}
	}
	x.ids, x.guids = map[string]string{}, map[string]string{}
	var outcomeIDs []string
	for id, o := range outcomes {
		guid := orCanvas(str(o["vendor_guid"]), "canvas_outcome:"+id)
		x.ids[guid], x.guids[id] = id, guid
		outcomeIDs = append(outcomeIDs, id)
	}
	sort.Slice(outcomeIDs, func(i, j int) bool { return x.guids[outcomeIDs[i]] < x.guids[outcomeIDs[j]] })
	for _, id := range outcomeIDs {
		o := outcomes[id]
		sort.Strings(parents[id])
		row := Row{Fields: map[string]string{
			"vendor_guid": x.guids[id], "object_type": "outcome", "title": str(o["title"]),
			"description": str(o["description"]), "display_name": str(o["display_name"]),
			"calculation_method": str(o["calculation_method"]), "calculation_int": str(o["calculation_int"]),
			"mastery_points": number(o["mastery_points"]), "parent_guids": strings.Join(parents[id], " "),
		}}
		ratings, _ := o["ratings"].([]any)
		for _, r := range ratings {
			rm, _ := r.(map[string]any)
			row.Ratings = append(row.Ratings, Rating{Points: number(rm["points"]), Description: str(rm["description"])})
		}
		rows = append(rows, row)
	}
	x.rows, x.loaded = rows, true
	return rows, nil
}

func orCanvas(guid, fallback string) string {
	if guid == "" {
		return fallback
	}
	return guid
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// number writes a JSON number as the file would: 4, not 4.0.
func number(v any) string {
	switch n := v.(type) {
	case nil:
		return ""
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
		return n.String()
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
