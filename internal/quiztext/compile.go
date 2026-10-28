package quiztext

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/outcomes"
)

// Compile reads a text quiz and writes the New Quizzes file it stands for.
func Compile(src []byte, r kind.Renderer) ([]byte, error) {
	q, err := Parse(src)
	if err != nil {
		return nil, err
	}
	f, err := Build(q, r)
	if err != nil {
		return nil, err
	}
	return newquiz.Render(f)
}

var frontKeys = []string{"title", "published", "points_possible", "grading_type", "group", "outcomes", "due_at", "unlock_at", "lock_at", "instructions", "quiz_settings"}

// Build compiles a parsed quiz. Its items have no IDs; when pushing, newquiz
// matches them to the quiz's items in Canvas.
func Build(q *Quiz, r kind.Renderer) (newquiz.File, error) {
	var f newquiz.File
	if err := Expand(q, r.ReadFile); err != nil {
		return f, err
	}
	for key := range q.Front {
		if !contains(frontKeys, key) {
			return f, fmt.Errorf("front matter: unknown key %q (expected one of %s)", key, strings.Join(frontKeys, ", "))
		}
	}
	str := func(key string) (string, error) {
		v, ok := q.Front[key]
		if !ok || v == nil {
			return "", nil
		}
		s := fmt.Sprint(v)
		if strings.Contains(s, "{{") {
			return r.Template(key, s)
		}
		return s, nil
	}
	var err error
	get := func(key string, dst *string) {
		if err == nil {
			*dst, err = str(key)
		}
	}
	get("title", &f.Title)
	get("grading_type", &f.GradingType)
	get("group", &f.Group)
	get("due_at", &f.DueAt)
	get("unlock_at", &f.UnlockAt)
	get("lock_at", &f.LockAt)
	var instructions string
	get("instructions", &instructions)
	if err != nil {
		return f, err
	}
	if f.Title == "" {
		f.Title = q.Title
	}
	if f.Title == "" {
		return f, errors.New("quiz needs a title (front matter title or a Quiz title: line)")
	}
	if v, ok := q.Front["published"]; ok {
		if f.Published, ok = v.(bool); !ok {
			return f, errors.New("front matter: published must be true or false")
		}
	}
	if instructions == "" {
		instructions = q.Description
	}
	if instructions != "" {
		if f.Instructions, err = renderText(instructions, r, nil); err != nil {
			return f, fmt.Errorf("instructions: %w", err)
		}
	}
	if s, ok := q.Front["quiz_settings"].(map[string]any); ok {
		f.Settings = s
	}
	switch v := q.Front["outcomes"].(type) {
	case nil:
	case string:
		f.Outcomes = outcomes.ParseList(v)
	case []any:
		for _, g := range v {
			f.Outcomes = append(f.Outcomes, fmt.Sprint(g))
		}
	default:
		return f, errors.New("front matter: outcomes is a list of outcomes' vendor_guids")
	}
	applyOptions(&f, q.Options)

	total := 0.0
	for i, question := range q.Questions {
		qr := r
		if question.File != "" {
			// ./ links in a question file are relative to that file.
			qr = r.In(path.Dir(question.File), nil)
		}
		it, err := buildItem(i, question, q.Options, qr)
		if err != nil {
			if question.File != "" {
				return f, fmt.Errorf("%s: line %d: %w", question.File, question.Line, err)
			}
			return f, fmt.Errorf("line %d: %w", question.Line, err)
		}
		it.Position = i + 1
		total += it.PointsPossible
		f.Items = append(f.Items, it)
	}
	f.PointsPossible = total
	if v, ok := q.Front["points_possible"]; ok {
		p, ok := toFloat(v)
		if !ok {
			return f, errors.New("front matter: points_possible must be a number")
		}
		f.PointsPossible = p
	}
	return f, nil
}

func applyOptions(f *newquiz.File, opts map[string]bool) {
	if len(opts) == 0 {
		return
	}
	if f.Settings == nil {
		f.Settings = map[string]any{}
	}
	for name, v := range opts {
		switch name {
		case "shuffle answers":
			f.Settings["shuffle_answers"] = v
		case "one question at a time":
			f.Settings["one_at_a_time_type"] = map[bool]string{true: "question", false: "none"}[v]
		case "can't go back":
			f.Settings["allow_backtracking"] = !v
		case "show correct answers":
			rv, _ := f.Settings["result_view_settings"].(map[string]any)
			if rv == nil {
				rv = map[string]any{}
				f.Settings["result_view_settings"] = rv
			}
			rv["display_item_correct_answer"] = v
		}
	}
}

func buildItem(index int, q *Question, opts map[string]bool, r kind.Renderer) (newquiz.Item, error) {
	if q.Type == Verbatim {
		return *q.Item, nil
	}
	if q.Type == Stimulus {
		body, err := renderText(q.Text, r, nil)
		if err != nil {
			return newquiz.Item{}, err
		}
		return newquiz.Item{ID: q.ID, EntryType: "Stimulus", Entry: map[string]any{
			"title": q.Title, "body": body, "instructions": "", "source_url": "", "orientation": "top", "passage": true,
		}}, nil
	}
	ids := idSource{seed: fmt.Sprintf("%d\x00%s", index, q.Text)}
	title := q.Title
	if title == "" {
		title = defaultTitle(q.Text)
	}
	entry := map[string]any{
		"title":           title,
		"calculator_type": "none",
		"properties":      map[string]any{},
		"answer_feedback": map[string]any{},
		"feedback":        map[string]any{},
	}
	var blanks []blank
	body, err := renderText(q.Text, r, func(text string) (string, error) {
		b, err := parseBlank(text)
		if err != nil {
			return "", err
		}
		blanks = append(blanks, b)
		return `<span id="blank_` + ids.next("blank") + `"></span>`, nil
	})
	if err != nil {
		return newquiz.Item{}, err
	}
	feedback := map[string]any{}
	for key, text := range map[string]string{"neutral": q.Feedback, "correct": q.Correct, "incorrect": q.Incorrect} {
		if text != "" {
			if feedback[key], err = renderText(text, r, nil); err != nil {
				return newquiz.Item{}, err
			}
		}
	}
	entry["feedback"] = feedback

	shuffled := q.Settings.shuffle(opts["shuffle answers"])
	switch q.Type {
	case Choice, Multi:
		if q.Type == Choice && isTrueFalse(q.Choices) {
			entry["interaction_type_slug"] = "true-false"
			entry["interaction_data"] = map[string]any{"true_choice": "True", "false_choice": "False"}
			entry["scoring_algorithm"] = "Equivalence"
			entry["scoring_data"] = map[string]any{"value": strings.EqualFold(correctText(q.Choices), "true")}
			break
		}
		choices, correct, feedback, err := buildChoices(q.Choices, &ids, r)
		if err != nil {
			return newquiz.Item{}, err
		}
		entry["interaction_data"] = map[string]any{"choices": choices}
		entry["answer_feedback"] = feedback
		entry["properties"] = map[string]any{"shuffle_rules": map[string]any{"choices": map[string]any{"shuffled": shuffled, "to_lock": []any{}}}}
		set := q.Settings
		if set == nil {
			set = &Settings{}
		}
		if q.Type == Choice {
			entry["properties"].(map[string]any)["vary_points_by_answer"] = len(set.AnswerPoints) > 0
			entry["interaction_type_slug"] = "choice"
			entry["scoring_algorithm"] = "Equivalence"
			entry["scoring_data"] = map[string]any{"value": correct[0]}
			if len(set.AnswerPoints) > 0 {
				var values []any
				for i, c := range choices {
					id := c.(map[string]any)["id"].(string)
					pts, ok := set.AnswerPoints[string(rune('a'+i))]
					if !ok && id == correct[0] {
						pts = q.Points
					}
					values = append(values, map[string]any{"value": id, "points": pts})
				}
				entry["scoring_algorithm"] = "VaryPointsByAnswer"
				entry["scoring_data"].(map[string]any)["values"] = values
			}
		} else {
			entry["interaction_type_slug"] = "multi-answer"
			entry["scoring_algorithm"] = map[bool]string{false: "PartialScore", true: "AllOrNothing"}[set.Scoring == "all-or-nothing"]
			entry["scoring_data"] = map[string]any{"value": toAnySlice(correct)}
		}
	case Short:
		// New Quizzes has no short answer type; it is one blank.
		b := blank{kind: "exact", answer: q.Answers[0]}
		if len(q.Answers) > 1 {
			alts := make([]string, len(q.Answers))
			for i, a := range q.Answers {
				alts[i] = regexp.QuoteMeta(a)
			}
			b = blank{kind: "regex", answer: `^\s*(?:` + strings.Join(alts, "|") + `)\s*$`}
		}
		blanks = append(blanks, b)
		body += "\n" + `<p><span id="blank_` + ids.next("blank") + `"></span></p>`
		fallthrough
	case Fill:
		fillBlanks(entry, body, blanks, &ids, shuffled)
	case Numeric:
		var values []any
		for _, n := range q.Numeric {
			v := map[string]any{"id": ids.next("answer"), "type": n.Type}
			set := func(k, s string) {
				if s != "" {
					v[k] = s
				}
			}
			set("value", n.Value)
			set("margin", n.Margin)
			set("margin_type", n.MarginType)
			set("start", n.Start)
			set("end", n.End)
			set("precision", n.Precision)
			set("precision_type", n.PrecisionType)
			values = append(values, v)
		}
		entry["interaction_type_slug"] = "numeric"
		entry["interaction_data"] = map[string]any{}
		entry["scoring_algorithm"] = "Numeric"
		entry["scoring_data"] = map[string]any{"value": values}
	case Essay:
		entry["interaction_type_slug"] = "essay"
		entry["interaction_data"], entry["properties"] = essayData(q.Settings)
		entry["scoring_algorithm"] = "None"
		entry["scoring_data"] = map[string]any{"value": q.Solution}
	case Upload:
		entry["interaction_type_slug"] = "file-upload"
		entry["interaction_data"] = uploadData(q.Settings)
		entry["properties"] = map[string]any{"allowed_types": q.Types, "restrict_types": q.Types != ""}
		entry["scoring_algorithm"] = "None"
		entry["scoring_data"] = map[string]any{"value": ""}
	case Matching:
		var questions, matches []any
		var answers []string
		value := map[string]any{}
		for _, m := range q.Matches {
			id := ids.next("match")
			questions = append(questions, map[string]any{"id": id, "item_body": m.Prompt})
			matches = append(matches, map[string]any{"answer_body": m.Answer, "question_id": id, "question_body": m.Prompt})
			value[id] = m.Answer
			if !contains(answers, m.Answer) {
				answers = append(answers, m.Answer)
			}
		}
		for _, d := range q.Distractors {
			if contains(answers, d) {
				return newquiz.Item{}, fmt.Errorf("distractor %q is also an answer", d)
			}
			answers = append(answers, d)
		}
		// Sorted, so that the answers' order does not give away the matches.
		sort.Strings(answers)
		entry["interaction_type_slug"] = "matching"
		entry["interaction_data"] = map[string]any{"answers": toAnySlice(answers), "questions": questions}
		entry["properties"] = map[string]any{"shuffle_rules": map[string]any{"questions": map[string]any{"shuffled": shuffled}}}
		entry["scoring_algorithm"] = "PartialDeep"
		if q.Settings != nil && q.Settings.Scoring == "all-or-nothing" {
			entry["scoring_algorithm"] = "DeepEquals"
		}
		entry["scoring_data"] = map[string]any{"value": value, "edit_data": map[string]any{"matches": matches, "distractors": toAnySlice(q.Distractors)}}
	case Category:
		categories, items := map[string]any{}, map[string]any{}
		var order, value []any
		add := func(text string) string {
			id := ids.next("item")
			items[id] = map[string]any{"id": id, "item_body": text}
			return id
		}
		for _, g := range q.Categories {
			id := ids.next("category")
			categories[id] = map[string]any{"id": id, "item_body": g.Name}
			order = append(order, id)
			var members []any
			for _, text := range g.Items {
				members = append(members, add(text))
			}
			value = append(value, map[string]any{"id": id, "scoring_algorithm": "AllOrNothing", "scoring_data": map[string]any{"value": members}})
		}
		for _, d := range q.Distractors {
			add(d)
		}
		entry["interaction_type_slug"] = "categorization"
		// Canvas calls every item to sort a distractor, right or wrong.
		entry["interaction_data"] = map[string]any{"categories": categories, "distractors": items, "category_order": order}
		entry["properties"] = map[string]any{"shuffle_rules": map[string]any{"questions": map[string]any{"shuffled": shuffled}}}
		entry["scoring_algorithm"] = "Categorization"
		entry["scoring_data"] = map[string]any{"value": value, "score_method": "all_or_nothing"}
	case Ordering:
		choices := map[string]any{}
		var value []any
		for _, text := range q.Order {
			id := ids.next("choice")
			body, err := renderText(text, r, nil)
			if err != nil {
				return newquiz.Item{}, err
			}
			choices[id] = map[string]any{"id": id, "item_body": body}
			value = append(value, id)
		}
		entry["interaction_type_slug"] = "ordering"
		entry["interaction_data"] = map[string]any{"choices": choices}
		entry["properties"] = map[string]any{
			"top_label": q.Labels[0], "bottom_label": q.Labels[1], "include_labels": q.Labels != [2]string{},
			"shuffle_rules": nil, "display_answers_paragraph": false,
		}
		entry["scoring_algorithm"] = "DeepEquals"
		entry["scoring_data"] = map[string]any{"value": value}
	case Formula:
		value, err := buildFormula(q.Formula, ids.seed)
		if err != nil {
			return newquiz.Item{}, err
		}
		body = formulaVars(body, q.Formula.Vars)
		entry["interaction_type_slug"] = "formula"
		entry["interaction_data"] = map[string]any{}
		entry["scoring_algorithm"] = "Numeric"
		entry["scoring_data"] = map[string]any{"value": value}
	}
	entry["item_body"] = body
	if q.Type != Fill && q.Type != Short && len(blanks) > 0 {
		return newquiz.Item{}, errors.New("[[blanks]] belong in fill-in-the-blank questions")
	}
	return newquiz.Item{ID: q.ID, EntryType: "Item", PointsPossible: q.Points, Entry: entry}, nil
}

func buildChoices(answers []*Answer, ids *idSource, r kind.Renderer) (choices []any, correct []string, feedback map[string]any, err error) {
	feedback = map[string]any{}
	for i, a := range answers {
		id := ids.next("choice")
		body, err := renderText(a.Text, r, nil)
		if err != nil {
			return nil, nil, nil, err
		}
		choices = append(choices, map[string]any{"id": id, "position": i + 1, "item_body": body})
		if a.Correct {
			correct = append(correct, id)
		}
		if a.Feedback != "" {
			if feedback[id], err = renderText(a.Feedback, r, nil); err != nil {
				return nil, nil, nil, err
			}
		}
	}
	return choices, correct, feedback, nil
}

func fillBlanks(entry map[string]any, body string, blanks []blank, ids *idSource, shuffled bool) {
	ids.reset("blank")
	var data, scoring []any
	children := map[string]any{}
	// working_item_body is the editor's form of the body, with each blank
	// written as its answer in backticks. Canvas fails (HTTP 502) when the
	// two disagree.
	working := body
	for i, b := range blanks {
		id := ids.next("blank")
		children[strconv.Itoa(i)] = map[string]any{"children": nil}
		bd := map[string]any{"id": id, "answer_type": "openEntry", "choices": nil}
		sd := map[string]any{"blank_text": b.answer, "value": b.answer}
		algorithm := map[string]string{"exact": "TextEquivalence", "close": "TextCloseEnough", "contains": "TextContainsAnswer", "regex": "TextRegex"}[b.kind]
		switch b.kind {
		case "close":
			sd["edit_distance"] = b.distance
			sd["ignore_case"] = true
		case "select":
			algorithm = "Equivalence"
			var choices []any
			for j, c := range b.choices {
				cid := ids.next("blank-choice")
				choices = append(choices, map[string]any{"id": cid, "item_body": c.Text, "position": strconv.Itoa(j + 1)})
				if c.Correct {
					sd = map[string]any{"blank_text": c.Text, "value": cid}
				}
			}
			bd["answer_type"], bd["choices"] = "dropdown", choices
			children[strconv.Itoa(i)] = map[string]any{"children": map[string]any{"choices": map[string]any{"shuffled": shuffled}}}
		}
		data = append(data, bd)
		scoring = append(scoring, map[string]any{"id": id, "scoring_algorithm": algorithm, "scoring_data": sd})
		working = strings.Replace(working, `<span id="blank_`+id+`"></span>`, "`"+fmt.Sprint(sd["blank_text"])+"`", 1)
	}
	entry["interaction_type_slug"] = "rich-fill-blank"
	entry["interaction_data"] = map[string]any{"blanks": data}
	entry["properties"] = map[string]any{"shuffle_rules": map[string]any{"blanks": map[string]any{"children": children}}}
	entry["scoring_algorithm"] = "MultipleMethods"
	entry["scoring_data"] = map[string]any{"value": scoring, "working_item_body": working}
}

// essayData gives an essay's interaction data and properties. Canvas keeps
// most options in both.
func essayData(set *Settings) (data, props map[string]any) {
	if set == nil {
		set = &Settings{}
	}
	limited := set.MinWords != 0 || set.MaxWords != 0
	least, most := any(nil), any(nil)
	if set.MinWords != 0 {
		least = set.MinWords
	}
	if set.MaxWords != 0 {
		most = set.MaxWords
	}
	data = map[string]any{
		"essay": nil, "file_upload": false, "rce": set.RichText == nil || *set.RichText, "spell_check": set.SpellCheck,
		"userResponse": map[string]any{"value": map[string]any{}}, "word_count": set.WordCount,
		"word_limit_enabled": limited, "word_limit_max": most, "word_limit_min": least,
	}
	props = map[string]any{
		"rich_content_editor": false, "show_word_count": set.WordCount, "spell_check": set.SpellCheck,
		"word_limit": limited, "word_limit_max": set.MaxWords, "word_limit_min": set.MinWords,
	}
	return data, props
}

// uploadData gives a file upload question's interaction data.
func uploadData(set *Settings) map[string]any {
	if set == nil || set.MaxFiles == 0 {
		return map[string]any{"files_count": 1, "restrict_count": false}
	}
	return map[string]any{"files_count": set.MaxFiles, "restrict_count": true}
}

// buildFormula evaluates the formula at random values of its variables to
// produce the solutions New Quizzes grades against. The values derive from
// the question, so compiling again gives the same solutions.
func buildFormula(f *FormulaAnswer, seed string) (map[string]any, error) {
	e, err := parseExpr(f.Expr)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(seed + f.Expr))
	rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(sum[:8]), binary.LittleEndian.Uint64(sum[8:16])))

	var variables []any
	for _, v := range f.Vars {
		variables = append(variables, map[string]any{
			"name": v.Name, "min": fixed(v.Min, v.Precision), "max": fixed(v.Max, v.Precision), "precision": v.Precision,
		})
	}
	var solutions []any
	for len(solutions) < f.Count {
		var inputs []any
		env := map[string]float64{}
		var out float64
		ok := false
		for try := 0; try < 100 && !ok; try++ {
			inputs = inputs[:0]
			for _, v := range f.Vars {
				x := v.Min + rng.Float64()*(v.Max-v.Min)
				x, _ = strconv.ParseFloat(fixed(x, v.Precision), 64)
				env[v.Name] = x
				inputs = append(inputs, map[string]any{"name": v.Name, "value": x})
			}
			out, err = e.eval(env)
			ok = err == nil && !math.IsNaN(out) && !math.IsInf(out, 0)
		}
		if !ok {
			return nil, fmt.Errorf("formula has no finite value over its variables' ranges")
		}
		solutions = append(solutions, map[string]any{"inputs": inputs, "output": formatSolution(out, f.Scientific)})
	}
	numeric := map[string]any{"type": "exactResponse"}
	if f.Margin != "" {
		numeric = map[string]any{"type": "marginOfError", "margin": f.Margin, "margin_type": f.MarginType}
	}
	return map[string]any{
		"formula":             f.Expr,
		"variables":           variables,
		"answer_count":        strconv.Itoa(f.Count),
		"numeric":             numeric,
		"scientific_notation": f.Scientific,
		"generated_solutions": solutions,
	}, nil
}

// formulaVars writes a formula's variables as New Quizzes expects them in
// the question, `name`, whether the source quoted them as code or not.
func formulaVars(body string, vars []Var) string {
	for _, v := range vars {
		body = strings.ReplaceAll(body, "<code>"+v.Name+"</code>", "`"+v.Name+"`")
	}
	return body
}

// renderText renders Markdown with math as Canvas equations and, when
// blankFn is set, [[blanks]] as the HTML it returns.
func renderText(md string, r kind.Renderer, blankFn func(string) (string, error)) (string, error) {
	protected, spans := protect(md)
	out, err := r.Fragment(protected)
	if err != nil {
		return "", err
	}
	var blankErr error
	out = restore(out, spans, func(_ int, s span) string {
		if s.math {
			return equation(s.text)
		}
		if blankFn == nil {
			if blankErr == nil {
				blankErr = errors.New("[[blanks]] belong in question text")
			}
			return ""
		}
		h, err := blankFn(s.text)
		if err != nil && blankErr == nil {
			blankErr = err
		}
		return h
	})
	return out, blankErr
}

// idSource derives UUID-shaped IDs for a question's parts from the question,
// so that compiling twice gives the same IDs.
type idSource struct {
	seed   string
	counts map[string]int
}

func (s *idSource) next(kind string) string {
	if s.counts == nil {
		s.counts = map[string]int{}
	}
	n := s.counts[kind]
	s.counts[kind]++
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", s.seed, kind, n)))
	h := hex.EncodeToString(sum[:16])
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-a" + h[17:20] + "-" + h[20:32]
}

// reset restarts a kind's sequence, so blanks rendered in the body and
// listed in the item data get the same IDs.
func (s *idSource) reset(kind string) {
	if s.counts != nil {
		s.counts[kind] = 0
	}
}

var (
	// linkRe matches a Markdown link or image, whose text stays in a title.
	linkRe   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	markupRe = regexp.MustCompile("[*_`#>\\[\\]$]|<[^>]*>")
)

// defaultTitle names an untitled question after its text, which unlike its
// number does not change when questions are inserted before it.
func defaultTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = linkRe.ReplaceAllString(line, "$1")
	line = strings.Join(strings.Fields(markupRe.ReplaceAllString(line, "")), " ")
	if r := []rune(line); len(r) > 50 {
		line = strings.TrimSpace(string(r[:50])) + "…"
	}
	if line == "" {
		return "Question"
	}
	return line
}

func isTrueFalse(choices []*Answer) bool {
	if len(choices) != 2 {
		return false
	}
	texts := []string{strings.ToLower(choices[0].Text), strings.ToLower(choices[1].Text)}
	sort.Strings(texts)
	return texts[0] == "false" && texts[1] == "true"
}

func correctText(choices []*Answer) string {
	for _, c := range choices {
		if c.Correct {
			return c.Text
		}
	}
	return ""
}

func fixed(v float64, precision int) string {
	return strconv.FormatFloat(v, 'f', precision, 64)
}

func toFloat(v any) (float64, bool) {
	switch v := v.(type) {
	case int:
		return float64(v), true
	case float64:
		return v, true
	}
	return 0, false
}

func toAnySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
