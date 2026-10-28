package quiztext

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/newquiz"
)

// Convert writes a New Quizzes file as a text quiz. Questions the format
// cannot express, stimuli and bank entries become ```item blocks, so nothing
// is lost; the result compiles back to the same quiz content.
func Convert(f newquiz.File) ([]byte, error) {
	var b strings.Builder
	front := map[string]any{"title": f.Title, "published": f.Published, "points_possible": f.PointsPossible}
	for k, v := range map[string]string{"grading_type": f.GradingType, "group": f.Group, "due_at": f.DueAt, "unlock_at": f.UnlockAt, "lock_at": f.LockAt} {
		if v != "" {
			front[k] = v
		}
	}
	if len(f.Outcomes) > 0 {
		front["outcomes"] = f.Outcomes
	}
	fm, err := yaml.Marshal(front)
	if err != nil {
		return nil, err
	}
	b.WriteString("---\n" + string(fm) + "---\n")
	if f.Instructions != "" {
		writeBlock(&b, "Quiz description:", toMarkdown(f.Instructions))
	}
	// Only options that are on are written: an absent option leaves the
	// quiz's setting as it is in Canvas.
	rv, _ := f.Settings["result_view_settings"].(map[string]any)
	for _, o := range []struct {
		line string
		on   bool
	}{
		{"Shuffle answers: true", f.Settings["shuffle_answers"] == true},
		{"Show correct answers: true", rv["display_item_correct_answer"] == true},
		{"One question at a time: true", f.Settings["one_at_a_time_type"] == "question"},
		{"Can't go back: true", f.Settings["allow_backtracking"] == false},
	} {
		if o.on {
			b.WriteString(o.line + "\n")
		}
	}

	items := append([]newquiz.Item(nil), f.Items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].Position < items[j].Position })
	n := 0
	for _, it := range items {
		b.WriteString("\n")
		if it.EntryType == "Item" {
			n++ // number questions only
		}
		if text, ok := convertItem(it, n, f.Settings["shuffle_answers"] == true); ok {
			b.WriteString(text)
			continue
		}
		data, err := yaml.Marshal(it)
		if err != nil {
			return nil, err
		}
		b.WriteString("```item\n" + string(data) + "```\n")
	}
	return []byte(b.String()), nil
}

// writeBlock writes marker then text, indenting continuation lines to the
// text's start as text2qti requires.
func writeBlock(b *strings.Builder, marker, text string) {
	if len(marker) < 3 {
		marker += strings.Repeat(" ", 3-len(marker))
	}
	marker += " "
	pad := strings.Repeat(" ", len(marker))
	lines := strings.Split(text, "\n")
	b.WriteString(marker + lines[0] + "\n")
	for _, l := range lines[1:] {
		if l == "" {
			b.WriteString("\n")
		} else {
			b.WriteString(pad + l + "\n")
		}
	}
}

var (
	blankSpanRe = regexp.MustCompile(`<span id="blank_([0-9a-f-]+)"></span>`)
	// defaultTitleRe matches the titles Canvas gives untitled questions.
	defaultTitleRe = regexp.MustCompile(`^Question \d*$`)
)

// convertItem writes an item as a question, given whether the quiz shuffles
// answers, or reports false when it has no text form.
func convertItem(it newquiz.Item, n int, shuffle bool) (string, bool) {
	e := it.Entry
	if it.EntryType == "Stimulus" && e != nil {
		return stimulusText(it)
	}
	if it.EntryType != "Item" || e == nil {
		return "", false
	}
	slug, _ := e["interaction_type_slug"].(string)
	body, _ := e["item_body"].(string)
	var b strings.Builder
	if title, _ := e["title"].(string); title != "" && !defaultTitleRe.MatchString(title) && title != defaultTitle(toMarkdown(body)) {
		if strings.Contains(title, "\n") {
			return "", false
		}
		b.WriteString("Title: " + title + "\n")
	}
	b.WriteString("Points: " + strconv.FormatFloat(it.PointsPossible, 'f', -1, 64) + "\n")

	feedback, _ := e["feedback"].(map[string]any)
	answerFeedback, _ := e["answer_feedback"].(map[string]any)
	data, _ := e["interaction_data"].(map[string]any)
	scoring, _ := e["scoring_data"].(map[string]any)
	props, _ := e["properties"].(map[string]any)
	var set Settings // written before the question when not empty
	question := func(text string) {
		if !set.empty() {
			writeSettings(&b, set)
		}
		writeBlock(&b, strconv.Itoa(n)+".", text)
	}

	switch slug {
	case "choice", "multi-answer":
		choices, _ := data["choices"].([]any)
		switch e["scoring_algorithm"] {
		case "Equivalence", "PartialScore":
		case "AllOrNothing":
			set.Scoring = "all-or-nothing"
		case "VaryPointsByAnswer":
			points, ok := answerPoints(choices, scoring, it.PointsPossible)
			if !ok {
				return "", false
			}
			set.AnswerPoints = points
		default:
			return "", false
		}
		if !shuffleSetting(&set, props, "choices", shuffle) {
			return "", false
		}
		correct := map[string]bool{}
		switch v := scoring["value"].(type) {
		case string:
			correct[v] = true
		case []any:
			for _, id := range v {
				correct[fmt.Sprint(id)] = true
			}
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		for i, c := range choices {
			cm, _ := c.(map[string]any)
			id, _ := cm["id"].(string)
			text := toMarkdown(fmt.Sprint(cm["item_body"]))
			letter := string(rune('a' + i%26))
			marker := letter + ")"
			if slug == "choice" && correct[id] {
				marker = "*" + marker
			}
			if slug == "multi-answer" {
				marker = "[ ]"
				if correct[id] {
					marker = "[*]"
				}
			}
			writeBlock(&b, marker, text)
			writeFeedback(&b, "...", answerFeedback[id])
		}
	case "true-false":
		answer, ok := scoring["value"].(bool)
		if !ok {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		if answer {
			b.WriteString("*a) True\nb)  False\n")
		} else {
			b.WriteString("a)  True\n*b) False\n")
		}
	case "numeric":
		values, _ := scoring["value"].([]any)
		var lines []string
		for _, value := range values {
			v, _ := value.(map[string]any)
			line, ok := numericLine(v)
			if !ok {
				return "", false
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		for _, line := range lines {
			b.WriteString("=   " + line + "\n")
		}
	case "essay":
		if !essaySettings(&set, data, props) {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		b.WriteString("____\n")
		if s, _ := scoring["value"].(string); s != "" {
			writeBlock(&b, "!", s)
		}
	case "file-upload":
		if data["restrict_count"] == true {
			set.MaxFiles = toInt(data["files_count"])
		}
		if !sameValues(data, uploadData(&set)) {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		types, _ := props["allowed_types"].(string)
		if restricted, _ := props["restrict_types"].(bool); restricted && types != "" {
			b.WriteString("^^^^ " + strings.ReplaceAll(types, ",", ", ") + "\n")
		} else {
			b.WriteString("^^^^\n")
		}
	case "rich-fill-blank":
		if text, answers, ok := shortAnswer(body, scoring); ok {
			question(text)
			writeFeedback(&b, "...", feedback["neutral"])
			for _, a := range answers {
				b.WriteString("*   " + a + "\n")
			}
			break
		}
		text, ok := blanksText(body, data, scoring)
		if !ok || !dropdownShuffle(&set, props, shuffle) {
			return "", false
		}
		question(text)
		writeFeedback(&b, "...", feedback["neutral"])
	case "matching":
		lines, ok := matchingLines(data, scoring)
		ok = ok && shuffleSetting(&set, props, "questions", shuffle)
		switch e["scoring_algorithm"] {
		case "PartialDeep":
		case "DeepEquals":
			set.Scoring = "all-or-nothing"
		default:
			ok = false
		}
		if !ok {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		b.WriteString(lines)
	case "categorization":
		lines, ok := categoryLines(data, scoring)
		if !ok || !shuffleSetting(&set, props, "questions", shuffle) {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		b.WriteString(lines)
	case "ordering":
		lines, ok := orderLines(data, scoring, props)
		if !ok {
			return "", false
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		b.WriteString(lines)
	case "formula":
		v, _ := scoring["value"].(map[string]any)
		lines, ok := formulaLines(v)
		if !ok {
			return "", false
		}
		vars, _ := v["variables"].([]any)
		for _, vv := range vars {
			name := fmt.Sprint(vv.(map[string]any)["name"])
			body = strings.ReplaceAll(body, "`"+name+"`", "<code>"+name+"</code>")
		}
		question(toMarkdown(body))
		writeFeedback(&b, "...", feedback["neutral"])
		b.WriteString(lines)
	default:
		return "", false
	}
	writeFeedback(&b, "+", feedback["correct"])
	writeFeedback(&b, "-", feedback["incorrect"])
	return b.String(), true
}

// stimulusText writes an existing stimulus as a text region with its Id:.
func stimulusText(it newquiz.Item) (string, bool) {
	e := it.Entry
	if it.ID == "" || e["orientation"] != "top" || e["passage"] != true || e["source_url"] != "" || e["instructions"] != "" {
		return "", false
	}
	title, _ := e["title"].(string)
	body, _ := e["body"].(string)
	if strings.Contains(title, "\n") {
		return "", false
	}
	var b strings.Builder
	b.WriteString("Id: " + it.ID + "\n")
	if title != "" {
		b.WriteString("Text title: " + title + "\n")
	}
	writeBlock(&b, "Text:", toMarkdown(body))
	return b.String(), true
}

func writeFeedback(b *strings.Builder, marker string, v any) {
	if s, _ := v.(string); s != "" {
		writeBlock(b, marker, toMarkdown(s))
	}
}

func numericLine(v map[string]any) (string, bool) {
	s := func(k string) string { return fmt.Sprint(v[k]) }
	switch v["type"] {
	case "exactResponse":
		return s("value"), true
	case "marginOfError":
		if v["margin_type"] == "percent" {
			return s("value") + " +- " + s("margin") + "%", true
		}
		return s("value") + " +- " + s("margin"), true
	case "withinARange":
		return "[" + s("start") + ", " + s("end") + "]", true
	case "preciseResponse":
		kind := map[any]string{"significantDigits": "sig", "decimalPlaces": "dp"}[v["precision_type"]]
		if kind == "" {
			return "", false
		}
		return s("value") + " " + kind + " " + s("precision"), true
	}
	return "", false
}

// blanksText writes a fill-in-the-blank body with [[...]] in place of each
// blank, or reports false when a blank has no text form.
func blanksText(body string, data, scoring map[string]any) (string, bool) {
	blanks, _ := data["blanks"].([]any)
	scores, _ := scoring["value"].([]any)
	choicesByBlank := map[string][]any{}
	for _, bl := range blanks {
		bm, _ := bl.(map[string]any)
		cs, _ := bm["choices"].([]any)
		choicesByBlank[fmt.Sprint(bm["id"])] = cs
	}
	specs := map[string]string{}
	for _, sc := range scores {
		sm, _ := sc.(map[string]any)
		id := fmt.Sprint(sm["id"])
		sd, _ := sm["scoring_data"].(map[string]any)
		value := fmt.Sprint(sd["value"])
		if strings.Contains(value, "]]") {
			return "", false
		}
		switch sm["scoring_algorithm"] {
		case "TextEquivalence":
			if strings.Contains(value, ":") {
				return "", false // would read as a prefix
			}
			specs[id] = value
		case "TextCloseEnough":
			if sd["ignore_case"] != true {
				return "", false
			}
			specs[id] = fmt.Sprintf("~%v: %s", sd["edit_distance"], value)
		case "TextContainsAnswer":
			specs[id] = "contains: " + value
		case "TextRegex":
			specs[id] = "regex: " + value
		case "Equivalence":
			var parts []string
			for _, c := range choicesByBlank[id] {
				cm, _ := c.(map[string]any)
				text := fmt.Sprint(cm["item_body"])
				if strings.ContainsAny(text, "|]") {
					return "", false
				}
				if fmt.Sprint(cm["id"]) == value {
					text = "*" + text
				}
				parts = append(parts, text)
			}
			specs[id] = "select: " + strings.Join(parts, " | ")
		default:
			return "", false
		}
	}
	ok := true
	marked := blankSpanRe.ReplaceAllStringFunc(body, func(m string) string {
		id := blankSpanRe.FindStringSubmatch(m)[1]
		if _, found := specs[id]; !found {
			ok = false
		}
		return "QZXBLANK" + id + "X"
	})
	if !ok || len(specs) != len(blankSpanRe.FindAllString(body, -1)) {
		return "", false
	}
	text := toMarkdown(marked)
	for id, spec := range specs {
		text = strings.ReplaceAll(text, "QZXBLANK"+id+"X", "[["+spec+"]]")
	}
	return text, true
}

var (
	trailingBlankRe = regexp.MustCompile(`\n<p><span id="blank_([0-9a-f-]+)"></span></p>$`)
	alternativesRe  = regexp.MustCompile(`^\^\\s\*\(\?:(.*)\)\\s\*\$$`)
)

// shortAnswer recognizes a text2qti short answer as Build compiles it: one
// blank in a final paragraph, matched exactly or by a list of alternatives.
func shortAnswer(body string, scoring map[string]any) (string, []string, bool) {
	m := trailingBlankRe.FindStringSubmatch(body)
	scores, _ := scoring["value"].([]any)
	if m == nil || len(scores) != 1 || strings.Count(body, "blank_") != 1 {
		return "", nil, false
	}
	sm, _ := scores[0].(map[string]any)
	sd, _ := sm["scoring_data"].(map[string]any)
	value := fmt.Sprint(sd["value"])
	var answers []string
	switch sm["scoring_algorithm"] {
	case "TextEquivalence":
		answers = []string{value}
	case "TextRegex":
		alts := alternativesRe.FindStringSubmatch(value)
		if alts == nil {
			return "", nil, false
		}
		for _, a := range splitUnescaped(alts[1], '|') {
			plain := unquoteMeta(a)
			if regexp.QuoteMeta(plain) != a {
				return "", nil, false // a real pattern, not a quoted answer
			}
			answers = append(answers, plain)
		}
	default:
		return "", nil, false
	}
	for _, a := range answers {
		if strings.Contains(a, "\n") {
			return "", nil, false
		}
	}
	return toMarkdown(strings.TrimSuffix(body, m[0])), answers, true
}

func splitUnescaped(s string, sep byte) []string {
	var parts []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case sep:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

func unquoteMeta(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// writeSettings writes a question's --- block.
func writeSettings(b *strings.Builder, set Settings) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	_ = enc.Encode(set)
	b.WriteString("---\n" + buf.String() + "---\n")
}

// shuffleSetting sets a question's shuffle from its shuffle rule for key
// when it differs from the quiz's, and reports false when the rule locks
// choices in place, which the format cannot express.
func shuffleSetting(set *Settings, props map[string]any, key string, quiz bool) bool {
	rules, _ := props["shuffle_rules"].(map[string]any)
	rule, _ := rules[key].(map[string]any)
	if locked, _ := rule["to_lock"].([]any); len(locked) > 0 {
		return false
	}
	if shuffled, ok := rule["shuffled"].(bool); ok && shuffled != quiz {
		set.Shuffle = &shuffled
	}
	return true
}

// dropdownShuffle sets a fill-in-the-blank question's shuffle from its
// dropdowns' rules, and reports false when they disagree.
func dropdownShuffle(set *Settings, props map[string]any, quiz bool) bool {
	rules, _ := props["shuffle_rules"].(map[string]any)
	blanks, _ := rules["blanks"].(map[string]any)
	children, _ := blanks["children"].(map[string]any)
	seen := map[bool]bool{}
	for _, c := range children {
		cm, _ := c.(map[string]any)
		rule, _ := cm["children"].(map[string]any)
		if choices, ok := rule["choices"].(map[string]any); ok {
			shuffled, _ := choices["shuffled"].(bool)
			seen[shuffled] = true
		}
	}
	if len(seen) > 1 {
		return false
	}
	for shuffled := range seen {
		if shuffled != quiz {
			set.Shuffle = &shuffled
		}
	}
	return true
}

// essaySettings sets an essay's options from its interaction data, and
// reports false when the item has options the format cannot express.
func essaySettings(set *Settings, data, props map[string]any) bool {
	if data["word_limit_enabled"] == true {
		set.MinWords, set.MaxWords = toInt(data["word_limit_min"]), toInt(data["word_limit_max"])
	}
	set.WordCount = data["word_count"] == true
	set.SpellCheck = data["spell_check"] == true
	if data["rce"] == false {
		off := false
		set.RichText = &off
	}
	wantData, wantProps := essayData(set)
	// Canvas returns Build's userResponse as user_response.
	wantData["user_response"] = wantData["userResponse"]
	return sameValues(data, wantData) && sameValues(props, wantProps)
}

// sameValues reports whether each of have's values is want's, compared as
// text, since Canvas writes some numbers as strings.
func sameValues(have, want map[string]any) bool {
	for k, v := range have {
		w, ok := want[k]
		if !ok || fmt.Sprint(v) != fmt.Sprint(w) {
			return false
		}
	}
	return true
}

func toInt(v any) int {
	n, _ := strconv.Atoi(fmt.Sprint(v))
	return n
}

// answerPoints gives the points of a multiple choice question's answers
// by letter, leaving out those Build gives by default: the question's
// points for the correct answer and none for the others.
func answerPoints(choices []any, scoring map[string]any, points float64) (map[string]float64, bool) {
	values, _ := scoring["values"].([]any)
	byID := map[string]float64{}
	for _, v := range values {
		vm, _ := v.(map[string]any)
		pts, ok := toFloat(vm["points"])
		if !ok {
			return nil, false
		}
		byID[fmt.Sprint(vm["value"])] = pts
	}
	out := map[string]float64{}
	correct := ""
	for i, c := range choices {
		cm, _ := c.(map[string]any)
		id := fmt.Sprint(cm["id"])
		letter := string(rune('a' + i))
		if id == scoring["value"] {
			correct = letter
			if byID[id] != points {
				out[letter] = byID[id]
			}
		} else if byID[id] != 0 {
			out[letter] = byID[id]
		}
	}
	if correct == "" || len(choices) > 26 {
		return nil, false
	}
	if len(out) == 0 {
		out[correct] = points // so that the block says the points vary
	}
	return out, true
}

// oneLine reports whether s fits on a line of plain text.
func oneLine(s string) bool {
	return strings.TrimSpace(s) == s && s != "" && !strings.Contains(s, "\n")
}

// matchingLines writes a matching question's Match: and Distractor: lines.
func matchingLines(data, scoring map[string]any) (string, bool) {
	value, _ := scoring["value"].(map[string]any)
	prompts, _ := data["questions"].([]any)
	answers, _ := data["answers"].([]any)
	if len(prompts) == 0 {
		return "", false
	}
	var b strings.Builder
	used := map[string]bool{}
	for _, p := range prompts {
		pm, _ := p.(map[string]any)
		prompt, _ := pm["item_body"].(string)
		answer, _ := value[fmt.Sprint(pm["id"])].(string)
		if !oneLine(prompt) || !oneLine(answer) || strings.Contains(prompt, "->") {
			return "", false
		}
		b.WriteString("Match: " + prompt + " -> " + answer + "\n")
		used[answer] = true
	}
	for _, a := range answers {
		answer, _ := a.(string)
		if !used[answer] {
			if !oneLine(answer) {
				return "", false
			}
			b.WriteString("Distractor: " + answer + "\n")
			used[answer] = true
		}
	}
	return b.String(), true
}

// categoryLines writes a categorization question's categories, each with
// its items indented below, and its Distractor: lines.
func categoryLines(data, scoring map[string]any) (string, bool) {
	categories, _ := data["categories"].(map[string]any)
	items, _ := data["distractors"].(map[string]any)
	order, _ := data["category_order"].([]any)
	values, _ := scoring["value"].([]any)
	if scoring["score_method"] != "all_or_nothing" || len(order) == 0 || len(order) != len(values) {
		return "", false
	}
	text := func(parts map[string]any, id any) (string, bool) {
		pm, _ := parts[fmt.Sprint(id)].(map[string]any)
		s, _ := pm["item_body"].(string)
		return s, oneLine(s)
	}
	members := map[string][]any{}
	for _, v := range values {
		vm, _ := v.(map[string]any)
		sd, _ := vm["scoring_data"].(map[string]any)
		list, _ := sd["value"].([]any)
		if vm["scoring_algorithm"] != "AllOrNothing" || len(list) == 0 {
			return "", false
		}
		members[fmt.Sprint(vm["id"])] = list
	}
	var b strings.Builder
	placed := map[string]bool{}
	for _, id := range order {
		name, ok := text(categories, id)
		if !ok || members[fmt.Sprint(id)] == nil {
			return "", false
		}
		b.WriteString("Category: " + name + "\n")
		for _, m := range members[fmt.Sprint(id)] {
			item, ok := text(items, m)
			if !ok {
				return "", false
			}
			b.WriteString("    " + item + "\n")
			placed[fmt.Sprint(m)] = true
		}
	}
	var rest []string
	for id := range items {
		if placed[id] {
			continue
		}
		item, ok := text(items, id)
		if !ok {
			return "", false
		}
		rest = append(rest, item)
	}
	sort.Strings(rest)
	for _, item := range rest {
		b.WriteString("Distractor: " + item + "\n")
	}
	return b.String(), true
}

// orderLines writes an ordering question's choices, 1), 2), ..., and its
// labels.
func orderLines(data, scoring, props map[string]any) (string, bool) {
	choices, _ := data["choices"].(map[string]any)
	order, _ := scoring["value"].([]any)
	top, _ := props["top_label"].(string)
	bottom, _ := props["bottom_label"].(string)
	if len(order) < 2 || len(order) != len(choices) || props["include_labels"] != (top != "" || bottom != "") ||
		strings.Contains(top+bottom, "\n") || props["display_answers_paragraph"] == true {
		return "", false
	}
	var b strings.Builder
	if top != "" {
		b.WriteString("Top label: " + top + "\n")
	}
	if bottom != "" {
		b.WriteString("Bottom label: " + bottom + "\n")
	}
	for i, id := range order {
		cm, _ := choices[fmt.Sprint(id)].(map[string]any)
		body, ok := cm["item_body"].(string)
		if !ok {
			return "", false
		}
		writeBlock(&b, strconv.Itoa(i+1)+")", toMarkdown(body))
	}
	return b.String(), true
}

func formulaLines(v map[string]any) (string, bool) {
	var b bytes.Buffer
	b.WriteString("Formula: " + fmt.Sprint(v["formula"]) + "\n")
	vars, _ := v["variables"].([]any)
	for _, vv := range vars {
		m, _ := vv.(map[string]any)
		fmt.Fprintf(&b, "Var: %v [%v, %v] %v\n", m["name"], m["min"], m["max"], m["precision"])
	}
	answers := "Answers: " + fmt.Sprint(v["answer_count"])
	numeric, _ := v["numeric"].(map[string]any)
	switch numeric["type"] {
	case "exactResponse", nil:
	case "marginOfError":
		answers += " +- " + fmt.Sprint(numeric["margin"])
		if numeric["margin_type"] == "percent" {
			answers += "%"
		}
	default:
		return "", false
	}
	if v["scientific_notation"] == true {
		answers += " sci"
	}
	b.WriteString(answers + "\n")
	return b.String(), true
}

var uuidRe = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
