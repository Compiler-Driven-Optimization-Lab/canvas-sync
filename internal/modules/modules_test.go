package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

type mapIndex map[string]kind.Ref

func (m mapIndex) Ref(p string) (kind.Ref, bool) { r, ok := m[p]; return r, ok }

func (m mapIndex) Find(match func(kind.Ref) bool) (string, bool) {
	for p, r := range m {
		if match(r) {
			return p, true
		}
	}
	return "", false
}

// fakeModules serves the modules API for course 1 and records writes.
type fakeModules struct {
	mu      sync.Mutex
	modules map[string]map[string]any
	items   map[string][]map[string]any
	nextID  int
	writes  []string
}

func newFake() *fakeModules {
	pub := true
	return &fakeModules{
		modules: map[string]map[string]any{"5": {"id": 5, "name": "Week 1", "position": 1, "published": true, "prerequisite_module_ids": []any{}}},
		items: map[string][]map[string]any{"5": {
			{"id": 11, "type": "Page", "title": "Syllabus", "page_url": "syllabus", "indent": 0, "published": true},
			{"id": 12, "type": "Assignment", "title": "Lab", "content_id": 42, "indent": 0, "published": false},
			{"id": 13, "type": "SubHeader", "title": "Readings", "indent": 0, "published": pub},
			{"id": 14, "type": "ExternalUrl", "title": "Slides", "external_url": "https://example.com", "indent": 1, "published": pub},
		}},
		nextID: 100,
	}
}

func (f *fakeModules) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]map[string]any
	if r.Method != http.MethodGet {
		json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1/courses/1"))
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/courses/1/modules"), "/"), "/")
	var out any
	switch {
	case parts[0] == "":
		ids := []string{}
		for id := range f.modules {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		list := []any{}
		for _, id := range ids {
			list = append(list, f.modules[id])
		}
		out = list
	case len(parts) == 1:
		m := f.modules[parts[0]]
		for k, v := range body["module"] {
			m[k] = v
		}
		out = m
	case len(parts) == 2 && r.Method == http.MethodGet:
		out = f.items[parts[0]]
	case len(parts) == 2:
		f.nextID++
		it := body["module_item"]
		it["id"] = f.nextID
		it["published"] = false
		pos := int(it["position"].(float64))
		list := f.items[parts[0]]
		f.items[parts[0]] = append(list[:pos-1], append([]map[string]any{it}, list[pos-1:]...)...)
		out = it
	case len(parts) == 3:
		list := f.items[parts[0]]
		for i, it := range list {
			if fmt.Sprint(it["id"]) != parts[2] {
				continue
			}
			out = it
			list = append(list[:i], list[i+1:]...)
			if r.Method == http.MethodDelete {
				break
			}
			for k, v := range body["module_item"] {
				if k != "position" {
					it[k] = v
				}
			}
			pos := i + 1
			if p, ok := body["module_item"]["position"].(float64); ok {
				pos = int(p)
			}
			list = append(list[:pos-1], append([]map[string]any{it}, list[pos-1:]...)...)
			break
		}
		f.items[parts[0]] = list
	}
	json.NewEncoder(w).Encode(out)
}

func setup(t *testing.T) (*fakeModules, *canvas.Client, *Kind) {
	t.Helper()
	fake := newFake()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	k := New()
	k.Link(mapIndex{
		"pages/syllabus.html":    {Kind: "pages", ModuleType: "Page", ID: "1", Slug: "syllabus"},
		"pages/new.html":         {Kind: "pages", ModuleType: "Page", ID: "2", Slug: "new-page"},
		"assignments/lab.html":   {Kind: "assignments", ModuleType: "Assignment", ID: "42"},
		"modules/week-1.yml":     {Kind: "modules", ID: "5"},
		"quizzes/not-module.yml": {Kind: "quizzes"},
	})
	return fake, canvas.New(srv.URL, "token"), k
}

func TestModuleRoundTrip(t *testing.T) {
	ctx := context.Background()
	fake, c, k := setup(t)

	data, err := k.Fetch(ctx, c, "1", "5")
	if err != nil {
		t.Fatal(err)
	}
	want := `name: Week 1
position: 1
published: true
items:
  - id: "11"
    content: pages/syllabus.html
  - id: "12"
    content: assignments/lab.html
  - id: "13"
    header: Readings
    published: true
  - id: "14"
    url: https://example.com
    title: Slides
    indent: 1
    published: true
`
	if string(data) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", data, want)
	}

	// Pushing it unchanged writes only the module's own settings.
	if _, err := k.Push(ctx, c, "1", "5", data); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fake.writes) != "[PUT /modules/5]" {
		t.Errorf("unchanged push wrote %v", fake.writes)
	}
	fake.writes = nil

	// Move the header first, indent the lab, drop the link, add a page.
	edited := `name: Week 1
published: true
items:
  - id: "13"
    header: Readings
    published: true
  - id: "11"
    content: pages/syllabus.html
  - id: "12"
    content: assignments/lab.html
    indent: 1
  - content: pages/new.html
`
	res, err := k.Push(ctx, c, "1", "5", []byte(edited))
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprint(fake.writes)
	for _, w := range []string{"PUT /modules/5/items/12", "POST /modules/5/items", "DELETE /modules/5/items/14"} {
		if !strings.Contains(got, w) {
			t.Errorf("writes %s lack %s", got, w)
		}
	}
	order := []string{}
	for _, it := range fake.items["5"] {
		order = append(order, fmt.Sprint(it["id"]))
	}
	if strings.Join(order, ",") != "13,11,12,101" {
		t.Errorf("order = %v", order)
	}
	if !strings.Contains(string(res.Data), "  - id: \"101\"\n    content: pages/new.html\n") {
		t.Errorf("pushed file lacks the new item's ID:\n%s", res.Data)
	}
	remotes, _ := k.List(ctx, c, "1")
	if remotes[0].Version != res.Version {
		t.Error("version after push differs from the listed version")
	}
}

func TestPushRejectsUnsyncedContentBeforeWriting(t *testing.T) {
	ctx := context.Background()
	fake, c, k := setup(t)
	for _, src := range []string{
		"name: W\nitems:\n  - content: pages/missing.html\n",
		"name: W\nitems:\n  - content: quizzes/not-module.yml\n",
		"name: W\nprerequisites: [modules/missing.yml]\nitems: []\n",
	} {
		if _, err := k.Push(ctx, c, "1", "5", []byte(src)); err == nil {
			t.Errorf("push of %q succeeded", src)
		}
	}
	if len(fake.writes) != 0 {
		t.Errorf("rejected pushes wrote %v", fake.writes)
	}
}

func TestParseRejects(t *testing.T) {
	for _, src := range []string{
		"items: []\n",
		"name: W\nitems:\n  - header: H\n    content: pages/x.html\n",
		"name: W\nitems:\n  - indent: 1\n",
		"name: W\nitems:\n  - type: File\n",
	} {
		if _, err := parse([]byte(src)); err == nil {
			t.Errorf("parse(%q) succeeded", src)
		}
	}
	if _, err := parse([]byte("name: W\nitems:\n  - type: File\n    content_id: \"9\"\n    title: notes.pdf\n")); err != nil {
		t.Error(err)
	}
}
