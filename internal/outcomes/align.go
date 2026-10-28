package outcomes

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/canvas"
)

// RubricPrefix starts the title of the rubric canvas-sync gives an
// assignment or quiz to align it with outcomes. An assignment's outcomes:
// header is that rubric: push makes it match, and pull reads the header
// from it. A rubric with another title is someone else's, and left alone.
const RubricPrefix = "Outcomes: "

// Aligned returns the vendor_guids of the outcomes an assignment's
// canvas-sync rubric aligns it with, in order, from the assignment as the
// API returns it; Rows must have loaded the course's outcomes.
func (x *Index) Aligned(assignment canvas.Object) []string {
	settings, _ := assignment["rubric_settings"].(map[string]any)
	if x == nil || !strings.HasPrefix(str(settings["title"]), RubricPrefix) {
		return nil
	}
	criteria, _ := assignment["rubric"].([]any)
	var guids []string
	for _, c := range criteria {
		cm, _ := c.(map[string]any)
		if id := str(cm["outcome_id"]); id != "" {
			if guid := x.GUID(id); guid != "" {
				guids = append(guids, guid)
			}
		}
	}
	return guids
}

// ParseList reads an outcomes: header, vendor_guids separated by commas or
// spaces, in brackets or not: co1, co2 or [co1, co2].
func ParseList(v string) []string {
	v = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(v), "["), "]")
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
}

// Check reports an outcomes: header naming something that is not an
// outcome of the outcomes file.
func (x *Index) Check(guids []string) error {
	for _, g := range guids {
		if _, err := x.Outcome(g); err != nil {
			return err
		}
	}
	return nil
}

// Align makes the canvas-sync rubric of an assignment (by its assignment
// ID; a New Quiz's is the quiz's) align it with the outcomes guids, in
// order: it creates, updates or deletes the rubric. The rubric is not used
// for grading, so the assignment's points stay as they are. An assignment
// with a rubric of someone else's is an error, unless guids is empty.
func (x *Index) Align(ctx context.Context, c *canvas.Client, course, assignmentID string, guids []string) error {
	base := "/api/v1/courses/" + url.PathEscape(course)
	a, err := c.Get(ctx, base+"/assignments/"+url.PathEscape(assignmentID))
	if err != nil {
		return err
	}
	settings, _ := a["rubric_settings"].(map[string]any)
	rubricID, title := str(settings["id"]), str(settings["title"])
	ours := strings.HasPrefix(title, RubricPrefix)
	if len(guids) == 0 {
		if rubricID != "" && ours {
			return c.Delete(ctx, base+"/rubrics/"+url.PathEscape(rubricID))
		}
		return nil
	}
	if rubricID != "" && !ours {
		return fmt.Errorf("it has the rubric %q already; outcomes: aligns it with a rubric of canvas-sync's own, so remove that rubric or the header", title)
	}
	if _, err := x.Rows(ctx, c, course); err != nil {
		return err
	}
	if slices.Equal(x.Aligned(a), guids) && title == RubricPrefix+str(a["name"]) {
		return nil
	}
	criteria := map[string]any{}
	for i, guid := range guids {
		row, err := x.Outcome(guid)
		if err != nil {
			return err
		}
		id, ok, err := x.ID(ctx, c, course, guid)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("outcome %q is not in Canvas yet; push the outcomes file first", guid)
		}
		criteria[strconv.Itoa(i)] = criterion(id, row)
	}
	body := map[string]any{
		"rubric": map[string]any{"title": RubricPrefix + str(a["name"]), "criteria": criteria, "free_form_criterion_comments": false},
		"rubric_association": map[string]any{
			"association_type": "Assignment", "association_id": assignmentID,
			"purpose": "grading", "use_for_grading": false,
		},
		// A string: Canvas matches it against a pattern, failing on a boolean.
		"skip_updating_points_possible": "true",
	}
	if rubricID == "" {
		_, err = c.Post(ctx, base+"/rubrics", body)
		return err
	}
	// Updating in place keeps the rubric's assessments.
	r, err := c.Get(ctx, base+"/rubrics/"+url.PathEscape(rubricID)+"?include[]=associations")
	if err != nil {
		return err
	}
	assocs, _ := r["associations"].([]any)
	for _, as := range assocs {
		am, _ := as.(map[string]any)
		if str(am["association_type"]) == "Assignment" && str(am["association_id"]) == assignmentID {
			body["rubric_association_id"] = str(am["id"])
		}
	}
	_, err = c.Put(ctx, base+"/rubrics/"+url.PathEscape(rubricID), body)
	return err
}

// criterion is a rubric criterion for an outcome, with its ratings.
func criterion(id string, row Row) map[string]any {
	points := 0.0
	ratings := map[string]any{}
	for i, r := range row.Ratings {
		p, _ := strconv.ParseFloat(r.Points, 64)
		points = max(points, p)
		ratings[strconv.Itoa(i)] = map[string]any{"description": r.Description, "points": p}
	}
	c := map[string]any{"learning_outcome_id": id, "description": row.DisplayName(), "long_description": row.Description(), "points": points}
	if len(ratings) > 0 {
		c["ratings"] = ratings
	}
	return c
}
