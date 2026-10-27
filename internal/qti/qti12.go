package qti

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/newquiz"
)

// QTI 1.2 as Canvas writes it: New Quizzes' own export, whose question
// types and extensions (blanks, categorization, ordering, formulas, essay
// options) Canvas reads back into New Quizzes.
const (
	ns12        = "http://www.imsglobal.org/xsd/ims_qtiasiv1p2"
	schema12    = "http://www.imsglobal.org/xsd/ims_qtiasiv1p2 http://www.imsglobal.org/xsd/ims_qtiasiv1p2p1.xsd"
	ccNS        = "http://www.imsglobal.org/xsd/imsccv1p1/imscp_v1p1"
	canvasNS    = "http://canvas.instructure.com/xsd/cccv1p0"
	canvasXSD   = "http://canvas.instructure.com/xsd/cccv1p0 https://canvas.instructure.com/xsd/cccv1p0.xsd"
	qtiType12   = "imsqti_xmlv1p2"
	metaType12  = "associatedcontent/imscc_xmlv1p1/learning-application-resource"
	fullScore12 = "100"
)

// Export12 converts a quiz to a QTI 1.2 package in Canvas's form: a
// manifest, the assessment, and Canvas's quiz settings beside it. Canvas
// matches the three by one identifier, derived from the quiz's title.
func Export12(f newquiz.File, opts Options) (*Package, error) {
	p := &Package{Files: map[string][]byte{}}
	var base *url.URL
	if opts.BaseURL != "" {
		var err error
		if base, err = url.Parse(strings.TrimSuffix(opts.BaseURL, "/") + "/"); err != nil {
			return nil, err
		}
	}
	ident := hashID(f.Title)
	section := el("section", "ident", "root_section")
	n := 0
	for i, it := range f.Items {
		c := &converter{base: base, warnings: &p.Warnings, where: fmt.Sprintf("item %d", i+1)}
		id := hashID(fmt.Sprintf("%s\x00%d", ident, i))
		var item *node
		var err error
		switch it.EntryType {
		case "BankEntry":
			c.warn("left out an item bank entry, whose questions are in a bank the export cannot read")
			continue
		case "Stimulus":
			// Canvas imports a text-only question as a stimulus.
			item = item12(id, str(it.Entry["title"]), meta12("text_only_question", 0)).add(
				el("presentation").add(el("material").add(mattext(str(it.Entry["body"]), c))))
		default:
			if item, err = question12(id, it, c); err != nil {
				return nil, fmt.Errorf("item %d: %w", i+1, err)
			}
		}
		if item == nil {
			continue
		}
		n++
		section.add(item)
	}
	if n == 0 {
		return nil, fmt.Errorf("the quiz has no questions to export")
	}
	assessment := el("questestinterop", "xmlns", ns12, "xmlns:xsi", xsi, "xsi:schemaLocation", schema12).add(
		el("assessment", "ident", ident, "title", f.Title).add(section))
	file := ident + "/" + ident + ".xml"
	metaFile := ident + "/assessment_meta.xml"
	p.Files[file] = document(assessment)
	p.Files[metaFile] = document(quizMeta(ident, f, base, &p.Warnings))
	manifest := el("manifest", "identifier", "manifest-"+ident, "xmlns", ccNS).add(
		el("metadata").add(el("schema").add(text("IMS Content")), el("schemaversion").add(text("1.1.3"))),
		el("organizations"),
		el("resources").add(
			el("resource", "identifier", ident, "type", qtiType12).add(
				el("file", "href", file), el("dependency", "identifierref", ident+"_meta")),
			el("resource", "identifier", ident+"_meta", "type", metaType12, "href", metaFile).add(
				el("file", "href", metaFile)),
		),
	)
	p.Files["imsmanifest.xml"] = document(manifest)
	return p, nil
}

// quizMeta is Canvas's description of the quiz: its settings, imported
// with it.
func quizMeta(ident string, f newquiz.File, base *url.URL, warnings *[]string) *node {
	c := &converter{base: base, warnings: warnings, where: "instructions"}
	rv, _ := f.Settings["result_view_settings"].(map[string]any)
	flag := func(b bool) text { return text(strconv.FormatBool(b)) }
	q := el("quiz", "identifier", ident, "xmlns", canvasNS, "xmlns:xsi", xsi, "xsi:schemaLocation", canvasXSD).add(
		el("title").add(text(f.Title)),
		el("description").add(text(absoluteLinks(f.Instructions, c))),
		el("shuffle_answers").add(flag(f.Settings["shuffle_answers"] == true)),
		el("quiz_type").add(text("assignment")),
		el("points_possible").add(text(num(f.PointsPossible))),
		el("show_correct_answers").add(flag(rv["display_item_correct_answer"] == true)),
		el("one_question_at_a_time").add(flag(f.Settings["one_at_a_time_type"] == "question")),
		el("cant_go_back").add(flag(f.Settings["allow_backtracking"] == false)),
	)
	for _, d := range []struct{ name, value string }{{"due_at", f.DueAt}, {"lock_at", f.LockAt}, {"unlock_at", f.UnlockAt}} {
		if d.value != "" {
			q.add(el(d.name).add(text(d.value)))
		}
	}
	grading := f.GradingType
	if grading == "" {
		grading = "points"
	}
	q.add(el("assignment", "identifier", ident+"_assignment").add(
		el("title").add(text(f.Title)),
		el("workflow_state").add(text("unpublished")),
		el("quiz_identifierref").add(text(ident)),
		el("points_possible").add(text(num(f.PointsPossible))),
		el("grading_type").add(text(grading)),
		el("submission_types").add(text("online_quiz")),
	))
	return q
}

func item12(id, title string, meta *node) *node {
	return el("item", "ident", id, "title", title).add(el("itemmetadata").add(meta))
}

// meta12 is an item's metadata: its Canvas question type and points, and
// any further fields, in name, value pairs.
func meta12(questionType string, points float64, fields ...string) *node {
	md := el("qtimetadata")
	add := func(name, value string) {
		md.add(el("qtimetadatafield").add(el("fieldlabel").add(text(name)), el("fieldentry").add(text(value))))
	}
	add("question_type", questionType)
	add("points_possible", num(points))
	for i := 0; i+1 < len(fields); i += 2 {
		add(fields[i], fields[i+1])
	}
	return md
}

func question12(id string, it newquiz.Item, c *converter) (*node, error) {
	e := it.Entry
	slug := str(e["interaction_type_slug"])
	title := str(e["title"])
	points := it.PointsPossible
	data, _ := e["interaction_data"].(map[string]any)
	scoring, _ := e["scoring_data"].(map[string]any)
	value := scoring["value"]
	// Choices keep their shuffle rule as choices, matching and
	// categorization as questions.
	rules, _ := field(e["properties"], "shuffle_rules").(map[string]any)
	shuffle := yesNo(field(rules["choices"], "shuffled") == true || field(rules["questions"], "shuffled") == true)
	algorithm := str(e["scoring_algorithm"])

	body := e["item_body"]
	var meta *node
	var responses []any // presentation's responses, after the question text
	var conds []any     // resprocessing's conditions, after the outcomes
	var feedback []any  // itemfeedback
	var extension *node // itemproc_extension
	outcome := el("decvar", "maxvalue", "100", "minvalue", "0", "varname", "SCORE", "vartype", "Decimal")

	switch slug {
	case "choice", "multi-answer":
		choices := list(data["choices"])
		sort.SliceStable(choices, func(i, j int) bool {
			return num64(field(choices[i], "position")) < num64(field(choices[j], "position"))
		})
		var ids []string
		render := el("render_choice", "shuffle", shuffle)
		for _, ch := range choices {
			cid := str(field(ch, "id"))
			ids = append(ids, cid)
			render.add(el("response_label", "ident", cid).add(el("material").add(mattext(str(field(ch, "item_body")), c))))
		}
		cardinality := "Single"
		if slug == "multi-answer" {
			cardinality = "Multiple"
		}
		responses = append(responses, el("response_lid", "ident", "response1", "rcardinality", cardinality).add(render))
		conds, feedback = answerFeedback12(e, c)
		switch {
		case slug == "multi-answer":
			meta = meta12("multiple_answers_question", points, "original_answer_ids", strings.Join(ids, ","), "scoring_algorithm", algorithm)
			correct := map[string]bool{}
			for _, v := range list(value) {
				correct[str(v)] = true
			}
			and := el("and")
			var wrong []any
			for _, cid := range ids {
				if correct[cid] {
					and.add(varequal("response1", cid))
				} else {
					wrong = append(wrong, el("not").add(varequal("response1", cid)))
				}
			}
			and.add(wrong...)
			conds = append(conds, respcondition("No", el("conditionvar").add(and), setvar("Set", fullScore12)))
		case algorithm == "VaryPointsByAnswer":
			meta = meta12("multiple_choice_question", points, "original_answer_ids", strings.Join(ids, ","))
			// Each answer's points, as points rather than a percentage.
			for _, v := range list(scoring["values"]) {
				cid := str(field(v, "value"))
				cond := respcondition("No", el("conditionvar").add(varequal("response1", cid)), setvar("Set", num(num64(field(v, "points")))))
				if cid == str(value) {
					cond.attrs = append(cond.attrs, "correctanswer", "Yes")
				}
				conds = append(conds, cond)
			}
		default:
			meta = meta12("multiple_choice_question", points, "original_answer_ids", strings.Join(ids, ","))
			conds = append(conds, respcondition("No", el("conditionvar").add(varequal("response1", str(value))), setvar("Set", fullScore12)))
		}

	case "true-false":
		trueLabel, falseLabel := str(data["true_choice"]), str(data["false_choice"])
		if trueLabel == "" {
			trueLabel = "True"
		}
		if falseLabel == "" {
			falseLabel = "False"
		}
		meta = meta12("true_false_question", points, "original_answer_ids", "true_choice,false_choice")
		responses = append(responses, el("response_lid", "ident", "response1", "rcardinality", "Single").add(el("render_choice").add(
			el("response_label", "ident", "true_choice").add(el("material").add(el("mattext", "texttype", "text/plain").add(text(trueLabel)))),
			el("response_label", "ident", "false_choice").add(el("material").add(el("mattext", "texttype", "text/plain").add(text(falseLabel)))),
		)))
		correct := "false_choice"
		if value == true {
			correct = "true_choice"
		}
		conds = append(conds, respcondition("No", el("conditionvar").add(varequal("response1", correct)), setvar("Set", fullScore12)))

	case "numeric":
		meta = meta12("numerical_question", points)
		responses = append(responses, numberResponse())
		for _, v := range list(value) {
			cond, err := numericCondition12(v)
			if err != nil {
				return nil, err
			}
			conds = append(conds, respcondition("No", el("conditionvar").add(cond), setvar("Set", fullScore12)))
		}

	case "formula":
		meta = meta12("calculated_question", points)
		responses = append(responses, numberResponse())
		conds = append(conds,
			el("respcondition", "title", "correct").add(el("conditionvar").add(el("other")), setvar("Set", fullScore12)),
			el("respcondition", "title", "incorrect").add(el("conditionvar").add(el("not").add(el("other"))), setvar("Set", "0")),
		)
		var err error
		if extension, err = calculated(value); err != nil {
			return nil, err
		}

	case "rich-fill-blank":
		var err error
		var ids []string
		props, _ := e["properties"].(map[string]any)
		body, responses, conds, ids, err = blanks12(str(body), data, props, list(value))
		if err != nil {
			return nil, err
		}
		answerIDs, _ := json.Marshal(ids)
		meta = meta12("fill_in_multiple_blanks_question", points, "original_answer_ids", string(answerIDs))

	case "essay":
		meta = meta12("essay_question", points, "grading_notes", plain(str(value)))
		resp := el("response_str", "ident", "response1", "rcardinality", "Single",
			"rce", yesNo(data["rce"] != false), "word_count", yesNo(data["word_count"] == true),
			"spell_check", yesNo(data["spell_check"] == true), "word_limit_enabled", yesNo(data["word_limit_enabled"] == true))
		if data["word_limit_enabled"] == true {
			for _, k := range []string{"word_limit_min", "word_limit_max"} {
				if v := str(data[k]); v != "" {
					resp.attrs = append(resp.attrs, k, v)
				}
			}
		}
		responses = append(responses, resp.add(el("render_fib").add(el("response_label", "ident", "answer1", "rshuffle", "No"))))
		conds = append(conds, respcondition("No", el("conditionvar").add(el("other"))))

	case "file-upload":
		meta = meta12("file_upload_question", points)
		props, _ := e["properties"].(map[string]any)
		if props["restrict_types"] == true {
			c.warn("upload file types are not restricted after import (Canvas allows %s)", str(props["allowed_types"]))
		}
		if data["restrict_count"] == true {
			c.warn("the number of uploads is not limited after import (Canvas allows %s)", str(data["files_count"]))
		}

	case "matching":
		meta = meta12("matching_question", points, "scoring_algorithm", algorithm)
		responses, conds = matching12(data, scoring, shuffle)

	case "categorization":
		meta = meta12("categorization_question", points, "score_method", str(scoring["score_method"]))
		responses, conds = categorization12(data, list(value), shuffle)

	case "ordering":
		meta = meta12("ordering_question", points)
		responses, conds = ordering12(data, list(value), e, c)
		outcome = el("decvar", "defaultval", "1", "varname", "ORDERSCORE", "vartype", "Integer")

	default:
		c.warn("left out a %s question, which QTI 1.2 cannot hold", slug)
		return nil, nil
	}

	fb, _ := e["feedback"].(map[string]any)
	for _, k := range []struct{ key, ident string }{{"correct", "correct_fb"}, {"neutral", "general_fb"}, {"incorrect", "general_incorrect_fb"}} {
		if s := str(fb[k.key]); strings.TrimSpace(plain(s)) != "" {
			feedback = append(feedback, itemfeedback(k.ident, s, c))
		}
	}

	item := item12(id, title, meta)
	item.add(el("presentation").add(append([]any{el("material").add(mattext(str(body), c))}, responses...)...))
	item.add(el("resprocessing").add(append([]any{el("outcomes").add(outcome)}, conds...)...))
	item.add(extension)
	item.add(feedback...)
	return item, nil
}

// answerFeedback12 shows the feedback on the choice a student picked.
func answerFeedback12(e map[string]any, c *converter) (conds, feedback []any) {
	fb, _ := e["answer_feedback"].(map[string]any)
	keys := make([]string, 0, len(fb))
	for k := range fb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.TrimSpace(plain(str(fb[k]))) == "" {
			continue
		}
		conds = append(conds, respcondition("Yes", el("conditionvar").add(varequal("response1", k)),
			el("displayfeedback", "feedbacktype", "Response", "linkrefid", k+"_fb")))
		feedback = append(feedback, itemfeedback(k+"_fb", str(fb[k]), c))
	}
	return conds, feedback
}

func numberResponse() *node {
	return el("response_str", "ident", "response1", "rcardinality", "Single").add(
		el("render_fib", "fibtype", "Decimal").add(el("response_label", "ident", "answer1")))
}

// numericCondition12 matches one numeric answer, as Canvas writes it: the
// answer, with its margin or precision as attributes, or the range of
// numbers it stands for. Canvas drops a question whose exact answer has no
// range, so an exact answer has an empty one.
func numericCondition12(v any) (*node, error) {
	value := str(field(v, "value"))
	x, _ := strconv.ParseFloat(value, 64)
	between := func(lo *node, hi *node) *node { return el("and").add(lo, hi) }
	switch t := str(field(v, "type")); t {
	case "exactResponse":
		return el("or").add(varequal("response1", value), between(vcompare("vargte", value), vcompare("varlte", value))), nil
	case "marginOfError":
		margin := str(field(v, "margin"))
		m, _ := strconv.ParseFloat(margin, 64)
		mode := "absolute"
		if str(field(v, "margin_type")) == "percent" {
			mode = "percent"
			m = x * m / 100
			if m < 0 {
				m = -m
			}
		}
		return el("or").add(
			varequal("response1", value, "margintype", mode, "margin", margin),
			between(vcompare("vargte", round12(x-m)), vcompare("varlte", round12(x+m))),
		), nil
	case "withinARange":
		return between(vcompare("vargte", str(field(v, "start"))), vcompare("varlte", str(field(v, "end")))), nil
	case "preciseResponse":
		kind, precision := str(field(v, "precision_type")), str(field(v, "precision"))
		p, _ := strconv.Atoi(precision)
		var half float64 // half a unit in the last place kept
		if kind == "significantDigits" {
			exp, _ := strconv.Atoi(strings.Split(strconv.FormatFloat(x, 'e', -1, 64), "e")[1])
			half = 5 * pow10(exp-p)
		} else {
			half = 5 * pow10(-p-1)
		}
		return el("or").add(
			varequal("response1", value, "precisiontype", kind, "precision", precision),
			between(vcompare("vargt", round12(x-half)), vcompare("varlte", round12(x+half))),
		), nil
	default:
		return nil, fmt.Errorf("unknown numeric answer type %q", t)
	}
}

// plainNumber writes a solution in scientific notation, a*10^b, as a
// number.
func plainNumber(s string) string {
	mantissa, exp, ok := strings.Cut(s, "*10^")
	if !ok {
		return s
	}
	m, err1 := strconv.ParseFloat(mantissa, 64)
	e, err2 := strconv.Atoi(exp)
	if err1 != nil || err2 != nil {
		return s
	}
	return num(m * pow10(e))
}

// round12 writes a computed bound without the noise of binary floating
// point (0.028690000000000004).
func round12(f float64) string {
	g, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'g', 12, 64), 64)
	return num(g)
}

func pow10(n int) float64 {
	f, _ := strconv.ParseFloat("1e"+strconv.Itoa(n), 64)
	return f
}

// calculated is a formula question's extension: its formula, variables
// and the solutions generated for them.
func calculated(value any) (*node, error) {
	numeric, _ := field(value, "numeric").(map[string]any)
	tolerance := el("answer_tolerance")
	switch str(numeric["type"]) {
	case "marginOfError":
		margin := str(numeric["margin"])
		if str(numeric["margin_type"]) == "percent" {
			tolerance.attrs = []string{"margin_type", "percent"}
			margin += "%"
		} else {
			tolerance.attrs = []string{"margin_type", "absolute"}
		}
		tolerance.add(text(margin))
	case "exactResponse", "":
		tolerance.add(text("0"))
	default:
		return nil, fmt.Errorf("formula answers of type %q have no QTI 1.2 form", str(numeric["type"]))
	}
	vars := el("vars")
	for _, v := range list(field(value, "variables")) {
		vars.add(el("var", "name", str(field(v, "name")), "scale", str(field(v, "precision"))).add(
			el("min").add(text(str(field(v, "min")))), el("max").add(text(str(field(v, "max"))))))
	}
	sets := el("var_sets")
	places := 0 // the most decimal places of any answer, which Canvas rounds to
	for i, s := range list(field(value, "generated_solutions")) {
		answer := plainNumber(str(field(s, "output")))
		if _, frac, ok := strings.Cut(answer, "."); ok && len(frac) > places {
			places = len(frac)
		}
		set := el("var_set", "ident", hashID(fmt.Sprintf("%v\x00%d", field(value, "formula"), i)))
		for _, in := range list(field(s, "inputs")) {
			set.add(el("var", "name", str(field(in, "name"))).add(text(str(field(in, "value")))))
		}
		sets.add(set.add(el("answer").add(text(answer))))
	}
	if len(sets.kids) == 0 {
		return nil, fmt.Errorf("formula question has no generated solutions")
	}
	return el("itemproc_extension").add(el("calculated").add(
		tolerance,
		el("formulas", "decimal_places", strconv.Itoa(places), "scientific_notation", strconv.FormatBool(field(value, "scientific_notation") == true)).add(
			el("formula").add(text(str(field(value, "formula"))))),
		vars,
		sets,
	)), nil
}

var blankSpan = regexp.MustCompile(`<span id="blank_([^"]+)"></span>`)

// blanks12 writes each blank as [id] in the question text and as a
// response listing its answers, each blank worth an equal share.
func blanks12(body string, data, props map[string]any, scores []any) (string, []any, []any, []string, error) {
	choices := map[string][]any{}
	shuffles := map[string]bool{}
	// Canvas keeps dropdowns' shuffle rules by the blanks' positions.
	children, _ := field(field(props["shuffle_rules"], "blanks"), "children").(map[string]any)
	for i, b := range list(data["blanks"]) {
		bid := str(field(b, "id"))
		choices[bid] = list(field(b, "choices"))
		shuffles[bid] = field(field(field(children[strconv.Itoa(i)], "children"), "choices"), "shuffled") == true
	}
	var responses, conds []any
	var ids []string
	share := fmt.Sprintf("%.2f", 100/float64(max(len(scores), 1)))
	for _, s := range scores {
		bid := str(field(s, "id"))
		sd, _ := field(s, "scoring_data").(map[string]any)
		alg := str(field(s, "scoring_algorithm"))
		render := el("render_choice")
		correct := bid + "-0"
		switch alg {
		case "Equivalence":
			if shuffles[bid] {
				render.attrs = []string{"shuffle", "Yes"}
			}
			for i, ch := range choices[bid] {
				cid := str(field(ch, "id"))
				ids = append(ids, cid)
				render.add(el("response_label", "scoring_algorithm", alg, "answer_type", "dropdown", "ident", cid, "position", strconv.Itoa(i+1)).add(
					el("material").add(el("mattext", "texttype", "text/plain").add(text(plain(str(field(ch, "item_body"))))))))
			}
			correct = str(sd["value"])
		case "TextEquivalence", "TextContainsAnswer", "TextRegex", "TextCloseEnough":
			label := el("response_label", "scoring_algorithm", alg, "answer_type", "openEntry", "ident", correct)
			if alg == "TextCloseEnough" {
				label.attrs = append(label.attrs, "levenshtein_distance", str(sd["edit_distance"]), "ignore_case", strconv.FormatBool(sd["ignore_case"] == true))
			}
			ids = append(ids, correct)
			render.add(label.add(el("material").add(el("mattext", "texttype", "text/plain").add(text(str(sd["value"]))))))
		default:
			return "", nil, nil, nil, fmt.Errorf("blanks scored by %s have no QTI 1.2 form", alg)
		}
		respident := "response_" + bid
		responses = append(responses, el("response_lid", "ident", respident).add(
			el("material").add(el("mattext").add(text(str(sd["blank_text"])))), render))
		conds = append(conds, respcondition("", el("conditionvar").add(varequal(respident, correct)), setvar("Add", share)))
	}
	body = blankSpan.ReplaceAllString(body, "[$1]")
	return body, responses, conds, ids, nil
}

// matching12 writes a response per prompt, offering every answer; an
// answer's identifier is the first prompt it answers, or distractor_n.
func matching12(data, scoring map[string]any, shuffle string) (responses, conds []any) {
	value, _ := scoring["value"].(map[string]any)
	prompts := list(data["questions"])
	answerID := map[string]string{}
	for _, p := range prompts {
		a := str(value[str(field(p, "id"))])
		if _, ok := answerID[a]; !ok {
			answerID[a] = str(field(p, "id"))
		}
	}
	labels := func() *node {
		render := el("render_choice", "shuffle", shuffle)
		d := 0
		for _, a := range list(data["answers"]) {
			id, ok := answerID[str(a)]
			if !ok {
				id = fmt.Sprintf("distractor_%d", d)
				d++
			}
			render.add(el("response_label", "ident", id).add(el("material").add(el("mattext").add(text(str(a))))))
		}
		return render
	}
	share := fmt.Sprintf("%.2f", 100/float64(max(len(prompts), 1)))
	for _, p := range prompts {
		pid := str(field(p, "id"))
		respident := "response_" + pid
		responses = append(responses, el("response_lid", "ident", respident).add(
			el("material").add(el("mattext", "texttype", "text/plain").add(text(str(field(p, "item_body"))))), labels()))
		conds = append(conds, respcondition("", el("conditionvar").add(varequal(respident, answerID[str(value[pid])])), setvar("Add", share)))
	}
	return responses, conds
}

// categorization12 writes a response per category, offering every item,
// and a condition per category listing its members.
func categorization12(data map[string]any, scoring []any, shuffle string) (responses, conds []any) {
	categories, _ := data["categories"].(map[string]any)
	items, _ := data["distractors"].(map[string]any)
	keys := make([]string, 0, len(items))
	for k := range items {
		keys = append(keys, k)
	}
	// Sorted by ID, which says nothing of an item's category.
	sort.Strings(keys)
	for _, cat := range list(data["category_order"]) {
		render := el("render_choice", "shuffle", shuffle)
		for _, k := range keys {
			render.add(el("response_label", "ident", k).add(el("material").add(el("mattext", "texttype", "text/plain").add(text(str(field(items[k], "item_body")))))))
		}
		responses = append(responses, el("response_lid", "ident", str(cat), "rcardinality", "Multiple").add(
			el("material").add(el("mattext", "texttype", "text/plain").add(text(str(field(categories[str(cat)], "item_body"))))), render))
	}
	share := fmt.Sprintf("%.2f", 100/float64(max(len(scoring), 1)))
	for _, v := range scoring {
		cv := el("conditionvar")
		sd, _ := field(v, "scoring_data").(map[string]any)
		for _, m := range list(sd["value"]) {
			cv.add(varequal(str(field(v, "id")), str(m)))
		}
		conds = append(conds, respcondition("", cv, setvar("Add", share)))
	}
	return responses, conds
}

// ordering12 lists the choices by ID, which says nothing of their order,
// between the labels for the list's ends, and requires the right order.
func ordering12(data map[string]any, order []any, e map[string]any, c *converter) (responses, conds []any) {
	choices, _ := data["choices"].(map[string]any)
	keys := make([]string, 0, len(choices))
	for k := range choices {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	flow := el("flow_label")
	for _, k := range keys {
		flow.add(el("response_label", "ident", k).add(el("material").add(mattext(str(field(choices[k], "item_body")), c))))
	}
	ext := el("render_extension")
	props, _ := e["properties"].(map[string]any)
	labels := props["include_labels"] == true
	if top := str(props["top_label"]); labels && top != "" {
		ext.add(el("material", "position", "top").add(el("mattext").add(text(top))))
	}
	ext.add(el("ims_render_object", "shuffle", "No").add(flow))
	if bottom := str(props["bottom_label"]); labels && bottom != "" {
		ext.add(el("material", "position", "bottom").add(el("mattext").add(text(bottom))))
	}
	responses = append(responses, el("response_lid", "ident", "response1", "rcardinality", "Ordered").add(ext))
	cv := el("conditionvar")
	for _, id := range order {
		cv.add(varequal("response1", str(id)))
	}
	conds = append(conds, respcondition("No", cv, setvar("Set", fullScore12)))
	return responses, conds
}

func respcondition(cont string, kids ...any) *node {
	n := el("respcondition")
	if cont != "" {
		n.attrs = []string{"continue", cont}
	}
	return n.add(kids...)
}

func varequal(respident, value string, attrs ...string) *node {
	return el("varequal", append([]string{"respident", respident}, attrs...)...).add(text(value))
}

func vcompare(name, value string) *node {
	return el(name, "respident", "response1").add(text(value))
}

func setvar(action, value string) *node {
	return el("setvar", "action", action, "varname", "SCORE").add(text(value))
}

func itemfeedback(ident, htmlText string, c *converter) *node {
	return el("itemfeedback", "ident", ident).add(el("flow_mat").add(el("material").add(mattext(htmlText, c))))
}

// mattext holds HTML as text, with its links made absolute.
func mattext(htmlText string, c *converter) *node {
	return el("mattext", "texttype", "text/html").add(text(absoluteLinks(htmlText, c)))
}

var linkAttr = regexp.MustCompile(`(\s(?:href|src)=")([^"]*)"`)

func absoluteLinks(htmlText string, c *converter) string {
	return linkAttr.ReplaceAllStringFunc(htmlText, func(m string) string {
		parts := linkAttr.FindStringSubmatch(m)
		return parts[1] + c.absolute(parts[2]) + `"`
	})
}

func yesNo(b bool) string {
	if b {
		return "Yes"
	}
	return "No"
}

// hashID is a stable identifier for s, of the form Canvas uses.
func hashID(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "g" + hex.EncodeToString(sum[:16])
}
