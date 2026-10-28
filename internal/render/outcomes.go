package render

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/net/html"

	"cdol-infra-canvas/internal/outcomes"
)

// Outcome is an outcome as layouts and header templates see it:
// {{ (outcome "co1").Title }}, or {{ range outcomes }}...{{ end }}.
type Outcome struct {
	GUID        string // its vendor_guid
	Title       string
	DisplayName string // its short name, or its title
	Description string // HTML
	Group       string // the title of its first group, "" at the top
	URL         string // its page in Canvas
}

// outcome returns an outcome of the course's outcomes file.
func (r *Renderer) outcome(guid string) (Outcome, error) {
	if r.course.Outcomes == nil {
		return Outcome{}, errors.New("course.yml names no outcomes file (outcomes: outcomes.csv)")
	}
	row, err := r.course.Outcomes.Outcome(guid)
	if err != nil {
		return Outcome{}, err
	}
	return r.outcomeOf(row), nil
}

func (r *Renderer) outcomeOf(row outcomes.Row) Outcome {
	o := Outcome{GUID: row.GUID(), Title: row.Title(), DisplayName: row.DisplayName(), Description: row.Description(), URL: r.outcomeURL(row.GUID())}
	if parents := row.Parents(); len(parents) > 0 {
		if s, _ := r.course.Outcomes.Local(); s != nil {
			if g, ok := s.Find(parents[0]); ok {
				o.Group = g.Title()
			}
		}
	}
	return o
}

// outcomesList returns the outcomes of the outcomes file, in its order,
// leaving out groups and deleted outcomes.
func (r *Renderer) outcomesList() ([]Outcome, error) {
	if r.course.Outcomes == nil {
		return nil, errors.New("course.yml names no outcomes file (outcomes: outcomes.csv)")
	}
	s, err := r.course.Outcomes.Local()
	if err != nil {
		return nil, err
	}
	var out []Outcome
	for _, row := range s.Rows {
		if !row.IsGroup() && !row.Deleted() {
			out = append(out, r.outcomeOf(row))
		}
	}
	return out, nil
}

// outcomeURL is an outcome's page in Canvas, from the Canvas IDs the
// outcomes index loaded when listing the course; before an outcome is in
// Canvas, or offline, it is the course's outcomes page.
func (r *Renderer) outcomeURL(guid string) string {
	base := "/courses/" + r.course.ID + "/outcomes"
	if id, _ := r.course.Outcomes.Lookup(guid); id != "" {
		return base + "/" + id
	}
	return base
}

// outcomeLink resolves an outcome:guid link, filling in the text of a link
// that has none with the outcome's name.
func (r *Renderer) outcomeLink(n *html.Node, ref string) (string, error) {
	guid, fragment, _ := strings.Cut(ref, "#")
	o, err := r.outcome(guid)
	if err != nil {
		return "", fmt.Errorf("link outcome:%s: %w", guid, err)
	}
	if n.Data == "a" && n.FirstChild == nil {
		name := o.Title
		if o.DisplayName != o.Title {
			name = o.DisplayName + ": " + o.Title
		}
		n.AppendChild(&html.Node{Type: html.TextNode, Data: name})
	}
	if fragment != "" {
		return o.URL + "#" + fragment, nil
	}
	return o.URL, nil
}
