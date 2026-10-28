package outcomes

import (
	"context"
	"fmt"
	"strings"

	"cdol-infra-canvas/internal/canvas"
)

// Alignment is something an outcome is aligned with, as Canvas reports it.
type Alignment struct {
	AssignmentID string // the aligned assignment or quiz, "" for other content
	Title        string
	// Direct alignments are Canvas's own, through rubrics; the others are
	// made in New Quizzes, with the quiz or with its Questions.
	Direct    bool
	Questions []Question
}

// Question is a New Quizzes question an outcome is aligned with.
type Question struct {
	EntryID string // the quiz API's entry.id
	Title   string
}

// Alignments returns what each of the course's outcomes is aligned with,
// by the outcome's Canvas ID, through Canvas's GraphQL API, which reports
// New Quizzes' alignments (with questions) as well as rubrics'. A rubric's
// alignment is reported once, as its assignment's.
func Alignments(ctx context.Context, c *canvas.Client, course string) (map[string][]Alignment, error) {
	root, err := c.Get(ctx, "/api/v1/courses/"+course+"/root_outcome_group")
	if err != nil {
		return nil, err
	}
	const query = `query($group: ID!, $course: ID!, $after: String) {
  learningOutcomeGroup(id: $group) {
    outcomes(first: 50, after: $after) {
      pageInfo { hasNextPage endCursor }
      nodes { ... on LearningOutcome { _id
        alignments(contextId: $course, contextType: "Course") { _id title contentType url quizItems { _id title } } } }
    }
  }
}`
	out := map[string][]Alignment{}
	var after any
	for {
		resp, err := c.Post(ctx, "/api/graphql", map[string]any{"query": query, "variables": map[string]any{
			"group": str(root["id"]), "course": course, "after": after,
		}})
		if err != nil {
			return nil, err
		}
		if errs, _ := resp["errors"].([]any); len(errs) > 0 {
			return nil, fmt.Errorf("GraphQL: %v", errs[0])
		}
		data, _ := resp["data"].(map[string]any)
		group, _ := data["learningOutcomeGroup"].(map[string]any)
		page, _ := group["outcomes"].(map[string]any)
		nodes, _ := page["nodes"].([]any)
		for _, n := range nodes {
			node, _ := n.(map[string]any)
			list, _ := node["alignments"].([]any)
			for _, a := range list {
				am, _ := a.(map[string]any)
				if str(am["contentType"]) == "Rubric" {
					continue // its assignment's alignment is reported
				}
				al := Alignment{Title: str(am["title"]), Direct: strings.HasPrefix(str(am["_id"]), "D_")}
				if id, ok := strings.CutPrefix(str(am["url"]), "/courses/"+course+"/assignments/"); ok {
					al.AssignmentID = id
				}
				items, _ := am["quizItems"].([]any)
				for _, it := range items {
					im, _ := it.(map[string]any)
					al.Questions = append(al.Questions, Question{EntryID: str(im["_id"]), Title: str(im["title"])})
				}
				out[str(node["_id"])] = append(out[str(node["_id"])], al)
			}
		}
		info, _ := page["pageInfo"].(map[string]any)
		if info["hasNextPage"] != true {
			return out, nil
		}
		after = str(info["endCursor"])
	}
}
