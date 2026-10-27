// Package outcomes syncs a course's learning outcomes, kept in the
// repository as a CSV file in Canvas's own outcomes format, and aligns
// assignments and quizzes with them.
//
// The file is the one Canvas imports and exports
// (https://community.canvaslms.com/t5/Admin-Guide/How-do-I-format-a-CSV-file-to-import-outcomes-to-a-course/ta-p/1062):
// a row per outcome or group, each named by a vendor_guid that stays the
// same, so importing the file again updates outcomes in place.
//
//	vendor_guid,object_type,title,description,display_name,calculation_method,calculation_int,mastery_points,parent_guids,workflow_state,ratings,,,
//	caches,group,Caches,,,,,,,,,,,
//	co1,outcome,Explain cache behaviour,<p>...</p>,CO1,highest,,3,caches,,4,Exceeds,3,Meets,0,Does not meet
package outcomes

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// Columns are the CSV's columns before the ratings, in the order Write
// uses. Canvas also accepts canvas_id, course_id and friendly_description.
var Columns = []string{"vendor_guid", "object_type", "title", "description", "display_name",
	"calculation_method", "calculation_int", "mastery_points", "parent_guids", "workflow_state"}

var optional = []string{"canvas_id", "course_id", "friendly_description"}

// CalculationMethods maps each calculation method to the range its
// calculation_int must be in, or nil when it takes none.
var CalculationMethods = map[string][2]int{
	"decaying_average":          {1, 99},
	"weighted_average":          {1, 99},
	"standard_decaying_average": {50, 99},
	"n_mastery":                 {1, 10},
	"highest":                   {},
	"latest":                    {},
	"average":                   {},
}

// Row is an outcome or a group.
type Row struct {
	Line   int               // in the file, from 1; 0 for rows from Canvas
	Fields map[string]string // by column
	// Ratings are an outcome's rating tiers, highest points first.
	Ratings []Rating
}

type Rating struct {
	Points      string
	Description string
}

func (r Row) GUID() string        { return r.Fields["vendor_guid"] }
func (r Row) IsGroup() bool       { return r.Fields["object_type"] == "group" }
func (r Row) Title() string       { return r.Fields["title"] }
func (r Row) Description() string { return r.Fields["description"] }
func (r Row) Deleted() bool       { return r.Fields["workflow_state"] == "deleted" }

// DisplayName is the outcome's short name, or its title when it has none.
func (r Row) DisplayName() string {
	if n := r.Fields["display_name"]; n != "" {
		return n
	}
	return r.Title()
}

// Parents are the vendor_guids of the groups the row is in.
func (r Row) Parents() []string {
	return strings.Fields(r.Fields["parent_guids"])
}

// Set is a parsed outcomes file.
type Set struct {
	Rows   []Row
	byGUID map[string]int
}

// Find returns the row with a vendor_guid.
func (s *Set) Find(guid string) (Row, bool) {
	if s == nil {
		return Row{}, false
	}
	i, ok := s.byGUID[guid]
	if !ok {
		return Row{}, false
	}
	return s.Rows[i], true
}

// Parse reads an outcomes file and checks it as Canvas's importer would,
// reporting every problem with its line.
func Parse(data []byte) (*Set, error) {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("the outcomes file is empty")
	}
	if err != nil {
		return nil, err
	}
	end := slices.Index(header, "ratings")
	if end < 0 {
		end = len(header)
	}
	columns := header[:end]
	for _, extra := range header[min(end+1, len(header)):] {
		if extra != "" {
			return nil, fmt.Errorf("line 1: column %q comes after ratings, which must be last", extra)
		}
	}
	for _, c := range columns {
		if !slices.Contains(Columns, c) && !slices.Contains(optional, c) {
			return nil, fmt.Errorf("line 1: unknown column %q", c)
		}
	}
	for _, c := range []string{"vendor_guid", "object_type", "title"} {
		if !slices.Contains(columns, c) {
			return nil, fmt.Errorf("line 1: the %s column is required", c)
		}
	}

	s := &Set{byGUID: map[string]int{}}
	var problems []error
	for line := 2; ; line++ {
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if strings.Join(record, "") == "" {
			continue
		}
		row := Row{Line: line, Fields: map[string]string{}}
		for i, c := range columns {
			if i < len(record) {
				row.Fields[c] = strings.TrimSpace(record[i])
			}
		}
		if len(record) > len(columns) {
			row.Ratings, err = ratings(record[len(columns):])
		}
		if err == nil {
			err = s.check(row)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("line %d: %w", line, err))
			continue
		}
		s.byGUID[row.GUID()] = len(s.Rows)
		s.Rows = append(s.Rows, row)
	}
	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	if len(s.Rows) == 0 {
		return nil, errors.New("the outcomes file has no outcomes")
	}
	return s, nil
}

// ratings reads the points, description pairs after the columns.
func ratings(cells []string) ([]Rating, error) {
	for len(cells) > 0 && strings.TrimSpace(cells[len(cells)-1]) == "" {
		cells = cells[:len(cells)-1]
	}
	var out []Rating
	prior := 0.0
	for i := 0; i < len(cells); i += 2 {
		tier := i/2 + 1
		points := strings.TrimSpace(cells[i])
		p, err := strconv.ParseFloat(points, 64)
		if err != nil {
			return nil, fmt.Errorf("rating %d: points %q are not a number", tier, points)
		}
		if tier > 1 && p > prior {
			return nil, fmt.Errorf("rating %d: points must decrease from tier to tier (%s after %v)", tier, points, prior)
		}
		prior = p
		desc := ""
		if i+1 < len(cells) {
			desc = strings.TrimSpace(cells[i+1])
		}
		out = append(out, Rating{Points: points, Description: desc})
	}
	return out, nil
}

// check validates a row against the rows before it.
func (s *Set) check(r Row) error {
	guid := r.GUID()
	switch {
	case guid == "":
		return errors.New("vendor_guid is required")
	case strings.ContainsAny(guid, " \t"):
		return fmt.Errorf("vendor_guid %q has spaces", guid)
	case r.Title() == "":
		return errors.New("title is required")
	}
	if _, dup := s.byGUID[guid]; dup {
		return fmt.Errorf("vendor_guid %q is used twice", guid)
	}
	switch r.Fields["workflow_state"] {
	case "", "active", "deleted":
	default:
		return fmt.Errorf("workflow_state is active or deleted, not %q", r.Fields["workflow_state"])
	}
	for _, p := range r.Parents() {
		parent, ok := s.Find(p)
		if !ok || !parent.IsGroup() {
			return fmt.Errorf("parent %q is not a group on an earlier line", p)
		}
	}
	switch r.Fields["object_type"] {
	case "group":
		if len(r.Parents()) > 1 {
			return errors.New("a group has one parent")
		}
		for _, c := range []string{"calculation_method", "calculation_int", "mastery_points"} {
			if r.Fields[c] != "" {
				return fmt.Errorf("a group has no %s", c)
			}
		}
		if len(r.Ratings) > 0 {
			return errors.New("a group has no ratings")
		}
	case "outcome":
		method, n := r.Fields["calculation_method"], r.Fields["calculation_int"]
		if method != "" {
			bounds, ok := CalculationMethods[method]
			if !ok {
				return fmt.Errorf("unknown calculation_method %q", method)
			}
			switch {
			case bounds == [2]int{} && n != "":
				return fmt.Errorf("calculation_method %s takes no calculation_int", method)
			case bounds != [2]int{} && n != "":
				v, err := strconv.Atoi(n)
				if err != nil || v < bounds[0] || v > bounds[1] {
					return fmt.Errorf("calculation_int for %s is a whole number from %d to %d, not %q", method, bounds[0], bounds[1], n)
				}
			}
		} else if n != "" {
			return errors.New("calculation_int needs a calculation_method")
		}
		if m := r.Fields["mastery_points"]; m != "" {
			if _, err := strconv.ParseFloat(m, 64); err != nil {
				return fmt.Errorf("mastery_points %q is not a number", m)
			}
		}
	default:
		return fmt.Errorf("object_type is outcome or group, not %q", r.Fields["object_type"])
	}
	return nil
}

// Write writes rows as an outcomes file, with the columns in Columns'
// order and every row's ratings padded to the longest.
func Write(rows []Row) []byte {
	most := 0
	for _, r := range rows {
		most = max(most, len(r.Ratings))
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	header := append(append([]string{}, Columns...), "ratings")
	for i := 1; i < most*2; i++ {
		header = append(header, "")
	}
	w.Write(header)
	for _, r := range rows {
		record := make([]string, 0, len(header))
		for _, c := range Columns {
			record = append(record, r.Fields[c])
		}
		for _, rt := range r.Ratings {
			record = append(record, rt.Points, rt.Description)
		}
		for len(record) < len(header) {
			record = append(record, "")
		}
		w.Write(record)
	}
	w.Flush()
	return b.Bytes()
}
