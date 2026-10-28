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
	"html"
	"maps"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/outcomes"
)

// File is the local form of a quiz.
type File struct {
	Title          string  `yaml:"title"`
	Published      bool    `yaml:"published"`
	PointsPossible float64 `yaml:"points_possible"`
	GradingType    string  `yaml:"grading_type,omitempty"`
	Group          string  `yaml:"group,omitempty"` // assignment group name
	// Outcomes are the outcomes the quiz is aligned with, by vendor_guid,
	// through a rubric (see outcomes.Index.Align).
	Outcomes     []string       `yaml:"outcomes,omitempty"`
	DueAt        string         `yaml:"due_at,omitempty"`
	UnlockAt     string         `yaml:"unlock_at,omitempty"`
	LockAt       string         `yaml:"lock_at,omitempty"`
	Settings     map[string]any `yaml:"quiz_settings,omitempty"`
	Instructions string         `yaml:"instructions"`
	Items        []Item         `yaml:"items"`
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
	// Groups resolves assignment group names; course.Config shares one
	// between kinds.
	Groups *grading.Groups
	// Outcomes resolves outcomes; nil when the course has no outcomes file.
	Outcomes *outcomes.Index

	mu    sync.Mutex
	cache map[string][]byte
}

func New() *Kind {
	return &Kind{cache: map[string][]byte{}}
}

func (k *Kind) Spec() kind.Spec {
	// A New Quiz is an assignment, which is where Canvas links to it.
	return kind.Spec{Key: "quizzes", Name: "quiz", Suffix: "quiz", Ext: ".yml", ModuleType: "Assignment", Link: "assignments/{id}"}
}

func (k *Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	quizzes, err := c.List(ctx, quizPath(course, ""))
	if err != nil {
		return nil, err
	}
	out := make([]kind.Remote, len(quizzes))
	err = canvas.Parallel(ctx, len(quizzes), func(ctx context.Context, i int) error {
		var err error
		out[i], _, err = k.load(ctx, c, course, quizzes[i])
		return err
	})
	if err != nil {
		return nil, err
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
	if k.Outcomes != nil {
		// The quiz's outcomes are its assignment's rubric.
		if _, err := k.Outcomes.Rows(ctx, c, course); err != nil {
			return kind.Remote{}, nil, err
		}
		a, err := c.Get(ctx, "/api/v1/courses/"+url.PathEscape(course)+"/assignments/"+url.PathEscape(id))
		if err != nil {
			return kind.Remote{}, nil, err
		}
		f.Outcomes = k.Outcomes.Aligned(a)
	}
	if f.Group != "" {
		if f.Group, err = k.groups().Name(ctx, c, course, f.Group); err != nil {
			return kind.Remote{}, nil, err
		}
	}
	data, err := Render(f)
	if err != nil {
		return kind.Remote{}, nil, err
	}
	k.mu.Lock()
	k.cache[id] = data
	k.mu.Unlock()
	return kind.Remote{ID: id, Title: f.Title, Slug: kind.Slugify(f.Title), Version: kind.Hash(data)}, data, nil
}

func (k *Kind) Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (kind.Pushed, error) {
	f, err := Parse(data)
	if err != nil {
		return kind.Pushed{}, err
	}
	var group string
	if f.Group != "" {
		if group, err = k.groups().ID(ctx, c, course, f.Group); err != nil {
			return kind.Pushed{}, err
		}
	}
	body := map[string]any{"quiz": f.quizFields(group)}
	if id == "" {
		q, err := c.Post(ctx, quizPath(course, ""), body)
		if err != nil {
			return kind.Pushed{}, err
		}
		id = fmt.Sprint(q["id"])
	} else if _, err := c.Patch(ctx, quizPath(course, id), body); err != nil {
		return kind.Pushed{}, err
	}
	warnings, err := syncItems(ctx, c, course, id, f.Items)
	if err != nil {
		// The quiz exists now, so report its ID for a retry to update it.
		return kind.Pushed{Remote: kind.Remote{ID: id}, Warnings: warnings}, err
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

	if k.Outcomes != nil {
		if err := k.Outcomes.Align(ctx, c, course, id, f.Outcomes); err != nil {
			return kind.Pushed{Remote: kind.Remote{ID: id}, Warnings: warnings}, fmt.Errorf("outcomes: %w", err)
		}
	}

	r, rendered, err := k.load(ctx, c, course, q)
	if err != nil {
		return kind.Pushed{}, err
	}
	return kind.Pushed{Remote: r, Data: rendered, Warnings: warnings}, nil
}

// syncItems makes the quiz's items match local, matching them by ID.
// Stimuli and bank entries cannot be changed through the API; a stimulus
// whose text differs from Canvas's is reported in the warnings.
func syncItems(ctx context.Context, c *canvas.Client, course, quiz string, local []Item) ([]string, error) {
	var warnings []string
	remoteItems, err := c.List(ctx, quizPath(course, quiz)+"/items")
	if err != nil {
		return nil, err
	}
	remote := map[string]Item{}
	var ordered []Item
	for _, r := range remoteItems {
		it := itemFromRemote(r)
		remote[it.ID] = it
		ordered = append(ordered, it)
	}
	local = match(local, ordered)

	itemsPath := quizPath(course, quiz) + "/items"
	keep := map[string]bool{}
	for i, it := range local {
		if it.Position == 0 {
			it.Position = i + 1
		}
		if it.ID == "" {
			if _, err := c.Post(ctx, itemsPath, itemPayload(it)); err != nil {
				return warnings, fmt.Errorf("creating item %d: %w", i+1, err)
			}
			continue
		}
		r, ok := remote[it.ID]
		if !ok {
			return warnings, fmt.Errorf("item %s is not in the quiz in Canvas; remove its id to create it", it.ID)
		}
		keep[it.ID] = true
		switch {
		case it.EntryType == "Stimulus":
			if plainText(text(it)) != plainText(text(r)) {
				warnings = append(warnings, fmt.Sprintf("stimulus %s cannot be changed through the API; edit it in Canvas and pull", it.ID))
			}
			continue
		case it.EntryType == "BankEntry", reflect.DeepEqual(normalize(toAny(it)), normalize(toAny(r))):
			continue
		}
		if _, err := c.Patch(ctx, itemsPath+"/"+url.PathEscape(it.ID), itemPayload(it)); err != nil {
			return warnings, fmt.Errorf("updating item %s: %w", it.ID, err)
		}
	}
	for id := range remote {
		if !keep[id] {
			if err := c.Delete(ctx, itemsPath+"/"+url.PathEscape(id)); err != nil {
				return warnings, fmt.Errorf("deleting item %s: %w", id, err)
			}
		}
	}
	return warnings, nil
}

// text is an item's question or passage text.
func text(it Item) string {
	if s, ok := it.Entry["item_body"].(string); ok {
		return s
	}
	s, _ := it.Entry["body"].(string)
	return s
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// plainText is HTML's text with markup and spacing dropped, to tell an edit
// from a difference in formatting.
func plainText(s string) string {
	s = html.UnescapeString(tagRe.ReplaceAllString(s, " "))
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\u00a0", " ")), " ")
}

// match gives items without an ID, such as those compiled from a text quiz,
// the ID of a remote item that no local item claims: first one with the
// same content (titles aside), then, like a diff, one of the same type
// between the remote items its matched neighbours have, then any of the
// same type. A matched item takes over the remote item's choice and blank
// IDs, so unchanged questions are left alone and edited ones are updated
// in place, keeping students' responses attached.
func match(local, remote []Item) []Item {
	local = slices.Clone(local)
	claimed := map[string]bool{}
	for _, it := range local {
		if it.ID != "" {
			claimed[it.ID] = true
		}
	}
	free := func(r Item) bool { return !claimed[r.ID] }
	take := func(i int, r Item) {
		local[i] = adoptIDs(local[i], r)
		claimed[r.ID] = true
	}

	for i, it := range local {
		if it.ID != "" {
			continue
		}
		fp := fingerprint(it)
		for _, r := range remote {
			if free(r) && fingerprint(r) == fp {
				take(i, r)
				break
			}
		}
	}
	at := map[string]int{} // remote ID -> index
	for j, r := range remote {
		at[r.ID] = j
	}
	// Each run of unmatched local items sits between matched neighbours;
	// pair it with the free remote items between theirs, most alike first.
	for i := 0; i < len(local); {
		if local[i].ID != "" {
			i++
			continue
		}
		start := i
		for i < len(local) && local[i].ID == "" {
			i++
		}
		lo, hi := -1, len(remote)
		for k := start - 1; k >= 0; k-- {
			if j, ok := at[local[k].ID]; ok {
				lo = j
				break
			}
		}
		for k := i; k < len(local); k++ {
			if j, ok := at[local[k].ID]; ok {
				hi = j
				break
			}
		}
		type pair struct {
			l, r  int
			score float64
		}
		var pairs []pair
		for l := start; l < i; l++ {
			for r := lo + 1; r < hi && r < len(remote); r++ {
				if free(remote[r]) && sameType(local[l], remote[r]) {
					pairs = append(pairs, pair{l, r, resemblance(local[l], remote[r])})
				}
			}
		}
		sort.SliceStable(pairs, func(a, b int) bool { return pairs[a].score > pairs[b].score })
		for _, p := range pairs {
			if local[p.l].ID == "" && free(remote[p.r]) {
				take(p.l, remote[p.r])
			}
		}
	}
	for i, it := range local {
		if it.ID != "" {
			continue
		}
		for _, r := range remote {
			if free(r) && sameType(it, r) {
				take(i, r)
				break
			}
		}
	}
	return local
}

// resemblance scores how likely b is a's question before an edit. An edit
// usually changes the text or the answers but not both, so either being
// unchanged counts for most; text similarity breaks ties.
func resemblance(a, b Item) float64 {
	body := text
	answers := func(it Item) string {
		it.Entry = maps.Clone(it.Entry)
		delete(it.Entry, "item_body")
		delete(it.Entry, "body")
		return fingerprint(it)
	}
	score := similarity(body(a), body(b))
	if body(a) == body(b) {
		score += 2
	}
	if answers(a) == answers(b) {
		score += 2
	}
	return score
}

// similarity is the Dice coefficient of two strings' character bigrams.
func similarity(a, b string) float64 {
	grams := func(s string) map[string]int {
		s = " " + s + " " // so that short strings have bigrams too
		m := map[string]int{}
		for i := 0; i+1 < len(s); i++ {
			m[s[i:i+2]]++
		}
		return m
	}
	ga, gb := grams(a), grams(b)
	shared, total := 0, 0
	for g, n := range ga {
		shared += min(n, gb[g])
		total += n
	}
	for _, n := range gb {
		total += n
	}
	if total == 0 {
		return 1
	}
	return 2 * float64(shared) / float64(total)
}

func sameType(a, b Item) bool {
	return a.EntryType == b.EntryType && a.Entry["interaction_type_slug"] == b.Entry["interaction_type_slug"]
}

// fingerprint is an item's content with its IDs, position and title
// masked.
func fingerprint(it Item) string {
	it.ID, it.Position = "", 0
	it.Entry = maps.Clone(it.Entry)
	delete(it.Entry, "title")
	data, _ := json.Marshal(normalize(toAny(it)))
	text := string(data)
	for i, id := range structuralIDs(it.Entry) {
		text = strings.ReplaceAll(text, id, fmt.Sprintf("#%d", i))
	}
	return text
}

// adoptIDs gives local the remote item's ID and replaces the choice, blank
// and answer IDs in local's entry with remote's, pairing them in order.
func adoptIDs(local, remote Item) Item {
	local.ID = remote.ID
	if !sameType(local, remote) {
		return local
	}
	ours, theirs := structuralIDs(local.Entry), structuralIDs(remote.Entry)
	data, err := json.Marshal(local.Entry)
	if err != nil {
		return local
	}
	text := string(data)
	for i, id := range ours {
		if i < len(theirs) {
			text = strings.ReplaceAll(text, id, theirs[i])
		}
	}
	var entry map[string]any
	if json.Unmarshal([]byte(text), &entry) == nil {
		local.Entry = entry
	}
	return local
}

// structuralIDs lists the IDs an item's parts are referred to by: choices,
// blanks, dropdown choices, numeric answers, matching prompts, categories
// and the items sorted into them, in order. Ordering choices and
// categorization items are kept in maps, so they are listed in their
// correct order, and then by text.
func structuralIDs(entry map[string]any) []string {
	var ids []string
	add := func(v any) {
		id, ok := v.(string)
		if m, isMap := v.(map[string]any); isMap {
			id, ok = m["id"].(string)
		}
		if ok && id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	data, _ := entry["interaction_data"].(map[string]any)
	choices, _ := data["choices"].([]any)
	for _, c := range choices {
		add(c)
	}
	blanks, _ := data["blanks"].([]any)
	for _, b := range blanks {
		add(b)
		bm, _ := b.(map[string]any)
		bc, _ := bm["choices"].([]any)
		for _, c := range bc {
			add(c)
		}
	}
	prompts, _ := data["questions"].([]any)
	for _, p := range prompts {
		add(p)
	}
	categories, _ := data["category_order"].([]any)
	for _, c := range categories {
		add(c)
	}
	scoring, _ := entry["scoring_data"].(map[string]any)
	if values, ok := scoring["value"].([]any); ok {
		for _, v := range values {
			add(v)
			sd, _ := field(v, "scoring_data").(map[string]any)
			members, _ := sd["value"].([]any)
			for _, m := range members {
				add(m)
			}
		}
	}
	for _, key := range []string{"choices", "distractors"} {
		parts, _ := data[key].(map[string]any)
		var rest []any
		for _, part := range parts {
			rest = append(rest, part)
		}
		sort.Slice(rest, func(i, j int) bool {
			a, b := field(rest[i], "item_body"), field(rest[j], "item_body")
			if a != b {
				return fmt.Sprint(a) < fmt.Sprint(b)
			}
			return fmt.Sprint(field(rest[i], "id")) < fmt.Sprint(field(rest[j], "id"))
		})
		for _, part := range rest {
			add(part)
		}
	}
	return ids
}

func field(v any, key string) any {
	m, _ := v.(map[string]any)
	return m[key]
}

func (k *Kind) Delete(ctx context.Context, c *canvas.Client, course, id string) error {
	return c.Delete(ctx, quizPath(course, id))
}

func (k *Kind) Check(data []byte) (string, error) {
	f, err := Parse(data)
	if err != nil {
		return "", err
	}
	if f.Group != "" {
		if err := k.Groups.Known(f.Group); err != nil {
			return "", err
		}
	}
	if len(f.Outcomes) > 0 {
		if k.Outcomes == nil {
			return "", errors.New("outcomes: course.yml names no outcomes file (outcomes: outcomes.csv)")
		}
		if err := k.Outcomes.Check(f.Outcomes); err != nil {
			return "", fmt.Errorf("outcomes: %w", err)
		}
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

// Parse reads a quiz file.
func Parse(data []byte) (File, error) {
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

// Render writes a quiz file.
func Render(f File) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}

func (k *Kind) groups() *grading.Groups {
	if k.Groups == nil {
		return &grading.Groups{}
	}
	return k.Groups
}

// quizFields returns the quiz's settings as the API takes them, with its
// assignment group's ID.
func (f File) quizFields(groupID string) map[string]any {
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
	if groupID != "" {
		q["assignment_group_id"] = groupID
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
		Title:          str(q["title"]),
		Published:      q["published"] == true,
		PointsPossible: num(q["points_possible"]),
		GradingType:    str(q["grading_type"]),
		Group:          str(q["assignment_group_id"]),
		DueAt:          str(q["due_at"]),
		UnlockAt:       str(q["unlock_at"]),
		LockAt:         str(q["lock_at"]),
		Instructions:   stripTokens(str(q["instructions"])).(string),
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
