package newquiz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
)

// fakeQuizzes serves the New Quizzes API for course 1 and records writes.
type fakeQuizzes struct {
	mu      sync.Mutex
	quizzes map[string]map[string]any
	items   map[string][]map[string]any
	nextID  int
	writes  []string
}

func newFake() *fakeQuizzes {
	return &fakeQuizzes{
		quizzes: map[string]map[string]any{"10": {
			"id": "10", "title": "Quiz 1", "published": false, "points_possible": 2.0,
			"grading_type": "points", "due_at": nil, "instructions": "<p>Go.</p>",
			"quiz_settings": map[string]any{"shuffle_answers": false},
		}},
		items: map[string][]map[string]any{"10": {
			{"id": "1", "position": 1, "points_possible": 0.0, "entry_type": "Stimulus", "properties": map[string]any{},
				"entry": map[string]any{"id": "e1", "title": "Preamble", "body": "<p>Read this.</p>", "created_at": "t"}},
			{"id": "2", "position": 2, "points_possible": 1.0, "entry_type": "Item", "properties": map[string]any{},
				"entry": map[string]any{"id": "e2", "title": "Q", "item_body": "<p>2+2?</p>", "interaction_type_slug": "numeric",
					"scoring_data": map[string]any{"value": []any{map[string]any{"type": "exactResponse", "value": "4"}}}}},
			{"id": "3", "position": 3, "points_possible": 1.0, "entry_type": "BankEntry", "properties": map[string]any{},
				"entry": map[string]any{"id": "b1", "bank_id": "7", "entry": map[string]any{"id": "e3", "title": "Banked"}}},
		}},
		nextID: 100,
	}
}

func (f *fakeQuizzes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]map[string]any
	if r.Body != nil && (r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut) {
		json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	} else if r.Method == http.MethodDelete {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
	}

	if id, ok := strings.CutPrefix(r.URL.Path, "/api/v1/courses/1/assignments/"); ok && r.Method == http.MethodPut {
		f.quizzes[id]["published"] = body["assignment"]["published"]
		json.NewEncoder(w).Encode(map[string]any{"id": id})
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/quiz/v1/courses/1/quizzes"), "/"), "/")
	var out any
	switch {
	case parts[0] == "" && r.Method == http.MethodGet:
		ids := []string{}
		for id := range f.quizzes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := []any{}
		for _, id := range ids {
			list = append(list, f.quizzes[id])
		}
		out = list
	case parts[0] == "" && r.Method == http.MethodPost:
		f.nextID++
		q := body["quiz"]
		q["id"] = strconv.Itoa(f.nextID)
		q["published"] = false
		f.quizzes[q["id"].(string)] = q
		out = q
	case len(parts) == 1:
		q := f.quizzes[parts[0]]
		if q == nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPatch:
			for k, v := range body["quiz"] {
				q[k] = v
			}
		case http.MethodDelete:
			delete(f.quizzes, parts[0])
		}
		out = q
	case len(parts) == 2 && r.Method == http.MethodGet:
		out = f.items[parts[0]]
	case len(parts) == 2 && r.Method == http.MethodPost:
		f.nextID++
		it := body["item"]
		it["id"] = strconv.Itoa(f.nextID)
		f.items[parts[0]] = append(f.items[parts[0]], it)
		out = it
	case len(parts) == 3:
		list := f.items[parts[0]]
		for i, it := range list {
			if it["id"] != parts[2] {
				continue
			}
			if r.Method == http.MethodDelete {
				f.items[parts[0]] = append(list[:i], list[i+1:]...)
			} else {
				for k, v := range body["item"] {
					it[k] = v
				}
			}
			out = it
		}
	default:
		http.Error(w, "unsupported "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		return
	}
	json.NewEncoder(w).Encode(out)
}

func TestQuizRoundTrip(t *testing.T) {
	ctx := context.Background()
	fake := newFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	c := canvas.New(srv.URL, "token")
	k := New()

	remotes, err := k.List(ctx, c, "1")
	if err != nil {
		t.Fatal(err)
	}
	if len(remotes) != 1 || remotes[0].Title != "Quiz 1" || remotes[0].Slug != "quiz-1" {
		t.Fatalf("remotes = %+v", remotes)
	}
	data, err := k.Fetch(ctx, c, "1", "10")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"title: Quiz 1\n", "points_possible: 2\n", "entry_type: BankEntry", "body: <p>Read this.</p>"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("file lacks %q:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "created_at") || strings.Contains(string(data), "e2") {
		t.Errorf("file keeps volatile fields:\n%s", data)
	}

	// Pushing the file unchanged writes only the quiz settings.
	if _, err := k.Push(ctx, c, "1", "10", data); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fake.writes) != "[PATCH /api/quiz/v1/courses/1/quizzes/10]" {
		t.Errorf("unchanged push wrote %v", fake.writes)
	}
	fake.writes = nil

	// Edit question 2, drop the stimulus, add a question, publish.
	f, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	f.Published = true
	f.Items[1].Entry["item_body"] = "<p>3+3?</p>"
	f.Items = append(f.Items[1:], Item{EntryType: "Item", PointsPossible: 1, Entry: map[string]any{"title": "New", "item_body": "<p>New?</p>", "interaction_type_slug": "essay"}})
	edited, _ := Render(f)

	res, err := k.Push(ctx, c, "1", "10", edited)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PATCH /api/quiz/v1/courses/1/quizzes/10",
		"PATCH /api/quiz/v1/courses/1/quizzes/10/items/2",
		"POST /api/quiz/v1/courses/1/quizzes/10/items",
		"DELETE /api/quiz/v1/courses/1/quizzes/10/items/1",
		"PUT /api/v1/courses/1/assignments/10",
	}
	if fmt.Sprint(fake.writes) != fmt.Sprint(want) {
		t.Errorf("writes = %v\nwant     %v", fake.writes, want)
	}
	if !strings.Contains(string(res.Data), "id: \"101\"") || !strings.Contains(string(res.Data), "published: true") {
		t.Errorf("pushed file lacks the new item's ID or publication:\n%s", res.Data)
	}
	remotes, _ = k.List(ctx, c, "1")
	if remotes[0].Version != res.Version {
		t.Error("version after push differs from the listed version")
	}
}

func TestParseRejects(t *testing.T) {
	for name, src := range map[string]string{
		"no title":       "items: []\n",
		"unknown field":  "title: x\nshuffle: true\n",
		"new bank entry": "title: x\nitems:\n  - entry_type: BankEntry\n    entry: {}\n",
		"new stimulus":   "title: x\nitems:\n  - entry_type: Stimulus\n    entry: {}\n",
		"bad entry type": "title: x\nitems:\n  - entry_type: Question\n    entry: {}\n",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestStripTokens(t *testing.T) {
	in := map[string]any{"item_body": `<img src="https://inst-fs-yul-prod.inscloudgate.net/files/e2/a.png?token=eyJ0.eyJ1.sig-_x" alt="a">`}
	want := `<img src="https://inst-fs-yul-prod.inscloudgate.net/files/e2/a.png" alt="a">`
	if got := stripTokens(in).(map[string]any)["item_body"]; got != want {
		t.Errorf("got %s", got)
	}
}

func TestMatchAlignsLikeADiff(t *testing.T) {
	q := func(id, title, body string) Item {
		return Item{ID: id, EntryType: "Item", Entry: map[string]any{
			"title": title, "interaction_type_slug": "numeric", "item_body": body,
		}}
	}
	remote := []Item{q("1", "Question 1", "a"), q("2", "Question 2", "b"), q("3", "Question 3", "c"), q("4", "Question 4", "d")}
	// Insert x before b, edit b to b2; titles renumber.
	local := []Item{q("", "Question 1", "a"), q("", "Question 2", "x"), q("", "Question 3", "b2"), q("", "Question 4", "c"), q("", "Question 5", "d")}
	got := match(local, remote)
	want := []string{"1", "", "2", "3", "4"}
	for i, it := range got {
		if it.ID != want[i] {
			t.Fatalf("matched IDs = %v, want %v", ids(got), want)
		}
	}
}

func ids(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

// An edited question pairs with its old item even when a new question with
// similar text is inserted before it.
func TestMatchPrefersSameAnswers(t *testing.T) {
	q := func(id, body, answer string) Item {
		return Item{ID: id, EntryType: "Item", Entry: map[string]any{
			"interaction_type_slug": "numeric", "item_body": body,
			"scoring_data": map[string]any{"value": []any{map[string]any{"type": "withinARange", "start": answer, "end": "8"}}},
		}}
	}
	remote := []Item{q("1", "<p>How many cores?</p>", "2")}
	local := []Item{q("", "<p>How many sockets?</p>", "1"), q("", "<p>How many cores does a node have?</p>", "2")}
	if got := ids(match(local, remote)); got[1] != "1" {
		t.Errorf("matched IDs = %v, want the edited question to keep 1", got)
	}
}

// A categorization question keeps its categories and items in maps; their
// IDs pair by category and then by text, so an unchanged question
// fingerprints the same as its item in Canvas and adopts its IDs.
func TestStructuralIDsOfMaps(t *testing.T) {
	q := func(hw, sw, coffee, cat1, cat2 string) Item {
		part := func(id, body string) map[string]any { return map[string]any{"id": id, "item_body": body} }
		member := func(cat, item string) map[string]any {
			return map[string]any{"id": cat, "scoring_algorithm": "AllOrNothing", "scoring_data": map[string]any{"value": []any{item}}}
		}
		return Item{EntryType: "Item", Entry: map[string]any{
			"interaction_type_slug": "categorization",
			"interaction_data": map[string]any{
				"categories":     map[string]any{cat1: part(cat1, "Hardware"), cat2: part(cat2, "Software")},
				"distractors":    map[string]any{hw: part(hw, "TLB"), sw: part(sw, "Scheduler"), coffee: part(coffee, "Coffee")},
				"category_order": []any{cat1, cat2},
			},
			"scoring_data": map[string]any{"value": []any{member(cat1, hw), member(cat2, sw)}, "score_method": "all_or_nothing"},
		}}
	}
	local, remote := q("l1", "l2", "l3", "l4", "l5"), q("r1", "r2", "r3", "r4", "r5")
	remote.ID = "9"
	if got := structuralIDs(local.Entry); !reflect.DeepEqual(got, []string{"l4", "l5", "l1", "l2", "l3"}) {
		t.Errorf("structuralIDs = %v", got)
	}
	if fingerprint(local) != fingerprint(remote) {
		t.Errorf("fingerprints differ:\n%s\n%s", fingerprint(local), fingerprint(remote))
	}
	if got := match([]Item{local}, []Item{remote})[0]; fingerprint(got) != fingerprint(remote) || !reflect.DeepEqual(structuralIDs(got.Entry), structuralIDs(remote.Entry)) {
		t.Errorf("adopted IDs = %v", structuralIDs(got.Entry))
	}
}
