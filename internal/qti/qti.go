// Package qti writes New Quizzes as QTI packages. Export12 writes QTI 1.2
// as Canvas exports New Quizzes, which Canvas imports back as New Quizzes
// with every question type intact. Export writes IMS QTI 2.1 content
// packages: a zip holding imsmanifest.xml, an assessmentTest and an
// assessmentItem per question, which other assessment systems can import.
//
// In QTI 2.1, scoring is carried over as response processing, with each item's SCORE
// worth its points: choices and true/false match the correct response (or
// give each answer its points, when they vary), multiple answers score
// partially (each correct choice adds, each wrong one takes away, never
// below zero) unless all or nothing, numeric answers compare exactly,
// within a margin, within a range or after rounding, fill-in blanks share
// the points between blanks, matching questions score each pair while
// categorization and ordering score only a complete answer, and formula
// questions become template variables drawn at random from their ranges,
// with the answer computed from them. Essays and file uploads are left for
// a grader. Feedback becomes modal feedback, and an essay's grader notes a
// scorer-only rubric.
//
// Some Canvas features have no QTI form and are approximated, with a
// warning: answers within an edit distance match exactly (ignoring case),
// regular expressions are translated to XML Schema patterns where they can
// be, and item-bank entries are left out. Images and links keep pointing at
// Canvas.
package qti

import (
	"archive/zip"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/quiztext"
)

const (
	ns          = "http://www.imsglobal.org/xsd/imsqti_v2p1"
	xsi         = "http://www.w3.org/2001/XMLSchema-instance"
	schema      = "http://www.imsglobal.org/xsd/imsqti_v2p1 http://www.imsglobal.org/xsd/qti/qtiv2p1/imsqti_v2p1.xsd"
	metadataNS  = "http://www.imsglobal.org/xsd/imsqti_metadata_v2p1"
	cpNS        = "http://www.imsglobal.org/xsd/imscp_v1p1"
	cpSchema    = "http://www.imsglobal.org/xsd/imscp_v1p1 http://www.imsglobal.org/xsd/imscp_v1p1.xsd"
	itemType    = "imsqti_item_xmlv2p1"
	testType    = "imsqti_test_xmlv2p1"
	itemsFolder = "items"
)

// Options configure an export.
type Options struct {
	// BaseURL, such as https://canvas.example.edu, makes Canvas's relative
	// links and images absolute.
	BaseURL string
}

// Package is an exported quiz: its files by path, in the zip.
type Package struct {
	Files    map[string][]byte
	Warnings []string // what could not be carried over exactly
}

// Export converts a quiz.
func Export(f newquiz.File, opts Options) (*Package, error) {
	p := &Package{Files: map[string][]byte{}}
	var base *url.URL
	if opts.BaseURL != "" {
		var err error
		if base, err = url.Parse(strings.TrimSuffix(opts.BaseURL, "/") + "/"); err != nil {
			return nil, err
		}
	}
	testID := "test-" + kind.Slugify(f.Title)
	var refs []*node
	var resources []*node
	var itemFiles []string
	n := 0
	for i, it := range f.Items {
		where := fmt.Sprintf("item %d", i+1)
		if it.EntryType == "BankEntry" {
			p.Warnings = append(p.Warnings, where+": left out an item bank entry, whose questions are in a bank the export cannot read")
			continue
		}
		n++
		id := fmt.Sprintf("item-%d", n)
		c := &converter{base: base, warnings: &p.Warnings, where: where}
		var item *node
		var err error
		if it.EntryType == "Stimulus" {
			item = stimulus(id, it, c)
		} else {
			item, err = question(id, it, c)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		file := itemsFolder + "/" + id + ".xml"
		p.Files[file] = document(item)
		itemFiles = append(itemFiles, file)
		// Canvas's importer takes a question's points from its weight.
		refs = append(refs, el("assessmentItemRef", "identifier", id, "href", file).add(
			el("weight", "identifier", "WEIGHT", "value", num(it.PointsPossible))))
		resources = append(resources, el("resource", "identifier", id, "type", itemType, "href", file).add(
			metadata(item), el("file", "href", file)))
	}
	if n == 0 {
		return nil, fmt.Errorf("the quiz has no questions to export")
	}

	// Invisible: the section only groups the items, and Canvas's importer
	// would make a visible section's title a question of its own.
	section := el("assessmentSection", "identifier", "section-1", "title", f.Title, "visible", "false")
	if strings.TrimSpace(plain(f.Instructions)) != "" {
		c := &converter{base: base, warnings: &p.Warnings, where: "instructions"}
		section.add(el("rubricBlock", "view", "candidate").add(raw(div(c.convert(f.Instructions)))))
	}
	section.add(anys(refs)...)
	test := el("assessmentTest", "xmlns", ns, "xmlns:xsi", xsi, "xsi:schemaLocation", schema,
		"identifier", testID, "title", f.Title).add(
		el("outcomeDeclaration", "identifier", "SCORE", "cardinality", "single", "baseType", "float").add(defaultValue("0")),
		el("outcomeDeclaration", "identifier", "MAXSCORE", "cardinality", "single", "baseType", "float").add(defaultValue(num(f.PointsPossible))),
		el("testPart", "identifier", "part-1", "navigationMode", "nonlinear", "submissionMode", "simultaneous").add(section),
		el("outcomeProcessing").add(
			el("setOutcomeValue", "identifier", "SCORE").add(el("sum").add(el("testVariables", "variableIdentifier", "SCORE"))),
			el("setOutcomeValue", "identifier", "MAXSCORE").add(el("sum").add(el("testVariables", "variableIdentifier", "MAXSCORE"))),
		),
	)
	p.Files["assessment.xml"] = document(test)

	testRes := el("resource", "identifier", testID, "type", testType, "href", "assessment.xml").add(el("file", "href", "assessment.xml"))
	for i := range itemFiles {
		testRes.add(el("dependency", "identifierref", fmt.Sprintf("item-%d", i+1)))
	}
	manifest := el("manifest", "xmlns", cpNS, "xmlns:xsi", xsi, "xsi:schemaLocation", cpSchema, "identifier", "manifest-"+testID).add(
		el("metadata").add(el("schema").add(text("QTIv2.1 Package")), el("schemaversion").add(text("1.0.0"))),
		el("organizations"),
		el("resources").add(append([]any{testRes}, anys(resources)...)...),
	)
	p.Files["imsmanifest.xml"] = document(manifest)
	return p, nil
}

// metadata describes an item for the manifest: its interactions, in QTI's
// metadata (qtiMetadata). Canvas's importer reads the interaction type
// only from the QTI namespace itself and recognizes ordering questions
// only from it, so an ordering item's is written there too.
func metadata(item *node) *node {
	var types []string
	var walk func(n *node)
	walk = func(n *node) {
		if strings.HasSuffix(n.name, "Interaction") && !slices.Contains(types, n.name) {
			types = append(types, n.name)
		}
		for _, k := range n.kids {
			if k, ok := k.(*node); ok {
				walk(k)
			}
		}
	}
	walk(item)
	md := el("metadata")
	if len(types) == 0 {
		return md
	}
	qm := el("qtiMetadata", "xmlns", metadataNS)
	for _, t := range types {
		qm.add(el("interactionType").add(text(t)))
	}
	md.add(qm)
	if slices.Equal(types, []string{"orderInteraction"}) {
		md.add(el("qtiMetadata", "xmlns", ns).add(el("interactionType").add(text("orderInteraction"))))
	}
	return md
}

// Zip writes the package as a zip archive, manifest first.
func (p *Package) Zip(w io.Writer) error {
	z := zip.NewWriter(w)
	names := make([]string, 0, len(p.Files))
	for name := range p.Files {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == "imsmanifest.xml") != (names[j] == "imsmanifest.xml") {
			return names[i] == "imsmanifest.xml"
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		fw, err := z.Create(name)
		if err != nil {
			return err
		}
		if _, err := fw.Write(p.Files[name]); err != nil {
			return err
		}
	}
	return z.Close()
}

// stimulus writes a passage as an item with nothing to answer, since QTI
// 2.1 has no shared stimuli.
func stimulus(id string, it newquiz.Item, c *converter) *node {
	title := str(it.Entry["title"])
	if title == "" {
		title = "Passage"
	}
	body := el("itemBody").add(raw(div(c.convert(str(it.Entry["body"])))))
	return itemRoot(id, title, false).add(body)
}

func itemRoot(id, title string, timeDependent bool) *node {
	return el("assessmentItem", "xmlns", ns, "xmlns:xsi", xsi, "xsi:schemaLocation", schema,
		"identifier", id, "title", title, "adaptive", "false", "timeDependent", strconv.FormatBool(timeDependent))
}

// item collects the parts of an assessmentItem, which the schema orders.
type item struct {
	responses  []any
	outcomes   []any
	templates  []any
	templating []any // templateProcessing rules
	body       []any
	processing []any // responseProcessing rules
	feedback   []any // modalFeedback
}

func question(id string, it newquiz.Item, c *converter) (*node, error) {
	e := it.Entry
	slug := str(e["interaction_type_slug"])
	title := str(e["title"])
	if title == "" {
		title = id
	}
	points := it.PointsPossible
	data, _ := e["interaction_data"].(map[string]any)
	scoring, _ := e["scoring_data"].(map[string]any)
	value := scoring["value"]
	shuffle := shuffled(e)

	q := &item{}
	var check func() error // run after the question text is converted
	var notes *node        // a grader's rubric, first in the body
	q.outcomes = append(q.outcomes,
		el("outcomeDeclaration", "identifier", "SCORE", "cardinality", "single", "baseType", "float").add(defaultValue("0")),
		el("outcomeDeclaration", "identifier", "MAXSCORE", "cardinality", "single", "baseType", "float").add(defaultValue(num(points))),
	)
	graded := true

	switch slug {
	case "choice", "multi-answer":
		ids := identifiers{}
		choices, _ := data["choices"].([]any)
		sort.SliceStable(choices, func(i, j int) bool {
			return num64(field(choices[i], "position")) < num64(field(choices[j], "position"))
		})
		interaction := el("choiceInteraction", "responseIdentifier", "RESPONSE", "shuffle", strconv.FormatBool(shuffle), "maxChoices", "1")
		for _, ch := range choices {
			cid := ids.get("choice", str(field(ch, "id")))
			interaction.add(el("simpleChoice", "identifier", cid).add(raw(c.convert(str(field(ch, "item_body"))))))
		}
		if slug == "choice" {
			correct := ids.get("choice", str(value))
			resp := el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "identifier").add(
				el("correctResponse").add(el("value").add(text(correct))))
			if values := list(scoring["values"]); str(e["scoring_algorithm"]) == "VaryPointsByAnswer" && len(values) > 0 {
				// Each answer is worth its own points.
				mapping := el("mapping", "defaultValue", "0")
				for _, v := range values {
					mapping.add(el("mapEntry", "mapKey", ids.get("choice", str(field(v, "value"))), "mappedValue", num(num64(field(v, "points")))))
				}
				resp.add(mapping)
				q.processing = append(q.processing, el("setOutcomeValue", "identifier", "SCORE").add(el("mapResponse", "identifier", "RESPONSE")))
			} else {
				q.processing = append(q.processing, ifThen(el("match").add(variable("RESPONSE"), correctOf("RESPONSE")), setScore(points)))
			}
			q.responses = append(q.responses, resp)
		} else {
			interaction.attrs[len(interaction.attrs)-1] = "0"
			var correct []string
			for _, v := range list(value) {
				correct = append(correct, ids.get("choice", str(v)))
			}
			resp := el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "multiple", "baseType", "identifier")
			cr := el("correctResponse")
			for _, cid := range correct {
				cr.add(el("value").add(text(cid)))
			}
			resp.add(cr)
			if str(e["scoring_algorithm"]) == "AllOrNothing" || len(correct) == 0 {
				q.processing = append(q.processing, ifThen(el("match").add(variable("RESPONSE"), correctOf("RESPONSE")), setScore(points)))
			} else {
				share := points / float64(len(correct))
				mapping := el("mapping", "lowerBound", "0", "upperBound", num(points), "defaultValue", "0")
				for _, ch := range choices {
					cid := ids.get("choice", str(field(ch, "id")))
					v := -share
					if slices.Contains(correct, cid) {
						v = share
					}
					mapping.add(el("mapEntry", "mapKey", cid, "mappedValue", num(v)))
				}
				resp.add(mapping)
				q.processing = append(q.processing, el("setOutcomeValue", "identifier", "SCORE").add(el("mapResponse", "identifier", "RESPONSE")))
			}
			q.responses = append(q.responses, resp)
		}
		q.body = append(q.body, interaction)
		answerFeedback(q, e, ids, slug == "multi-answer", c)

	case "true-false":
		trueLabel, falseLabel := str(data["true_choice"]), str(data["false_choice"])
		if trueLabel == "" {
			trueLabel = "True"
		}
		if falseLabel == "" {
			falseLabel = "False"
		}
		correct := "false"
		if value == true {
			correct = "true"
		}
		q.responses = append(q.responses, el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "identifier").add(
			el("correctResponse").add(el("value").add(text(correct)))))
		q.body = append(q.body, el("choiceInteraction", "responseIdentifier", "RESPONSE", "shuffle", "false", "maxChoices", "1").add(
			el("simpleChoice", "identifier", "true").add(text(trueLabel)),
			el("simpleChoice", "identifier", "false").add(text(falseLabel)),
		))
		q.processing = append(q.processing, ifThen(el("match").add(variable("RESPONSE"), correctOf("RESPONSE")), setScore(points)))

	case "numeric":
		decl := el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "float")
		if answers := list(value); len(answers) > 0 {
			if v := correctNumber(answers[0]); v != "" {
				decl.add(el("correctResponse").add(el("value").add(text(v))))
			}
		}
		q.responses = append(q.responses, decl)
		var conds []any
		for _, v := range list(value) {
			cond, err := numericCondition(v, variable("RESPONSE"))
			if err != nil {
				return nil, err
			}
			conds = append(conds, cond)
		}
		q.body = append(q.body, el("p").add(el("textEntryInteraction", "responseIdentifier", "RESPONSE", "expectedLength", "15")))
		if len(conds) > 0 {
			q.processing = append(q.processing, ifThen(anyOf(conds), setScore(points)))
		}

	case "formula":
		if err := formula(q, value, points, c); err != nil {
			return nil, err
		}
		q.body = append(q.body, el("p").add(el("textEntryInteraction", "responseIdentifier", "RESPONSE", "expectedLength", "15")))

	case "rich-fill-blank":
		if err := blanks(q, data, list(value), points, c); err != nil {
			return nil, err
		}
		check = c.unused

	case "essay":
		graded = false
		q.responses = append(q.responses, el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "string"))
		q.body = append(q.body, el("extendedTextInteraction", "responseIdentifier", "RESPONSE", "expectedLines", "10"))
		if text := str(value); strings.TrimSpace(plain(text)) != "" {
			notes = el("rubricBlock", "view", "scorer").add(raw(div(c.convert(text))))
		}

	case "file-upload":
		graded = false
		q.responses = append(q.responses, el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "file"))
		q.body = append(q.body, el("uploadInteraction", "responseIdentifier", "RESPONSE"))
		if props, _ := e["properties"].(map[string]any); props["restrict_types"] == true {
			c.warn("file types are not restricted in QTI (Canvas allows %s)", str(props["allowed_types"]))
		}

	case "matching":
		matching(q, data, scoring, str(e["scoring_algorithm"]) == "PartialDeep", points)

	case "categorization":
		categorization(q, data, list(value), points)

	case "ordering":
		ordering(q, data, list(value), e, points, c)

	default:
		return nil, fmt.Errorf("%s questions have no QTI 2.1 form in canvas-sync yet", slug)
	}

	generalFeedback(q, e, graded, c)
	root := itemRoot(id, title, false)
	root.add(q.responses...)
	root.add(q.outcomes...)
	root.add(q.templates...)
	if len(q.templating) > 0 {
		root.add(el("templateProcessing").add(q.templating...))
	}
	bodyNode := el("itemBody")
	if notes != nil {
		bodyNode.add(notes)
	}
	bodyNode.add(raw(div(c.convert(str(e["item_body"])))))
	bodyNode.add(q.body...)
	root.add(bodyNode)
	if check != nil {
		if err := check(); err != nil {
			return nil, err
		}
	}
	if len(q.processing) > 0 {
		root.add(el("responseProcessing").add(q.processing...))
	}
	root.add(q.feedback...)
	return root, nil
}

// matching pairs prompts with answers in a matchInteraction, each correct
// pair worth an equal share of the points when partial is set.
func matching(q *item, data, scoring map[string]any, partial bool, points float64) {
	prompts := list(data["questions"])
	answers := map[string]string{} // answer text -> identifier
	answerSet := el("simpleMatchSet")
	for i, a := range list(data["answers"]) {
		id := fmt.Sprintf("answer_%d", i+1)
		answers[str(a)] = id
		answerSet.add(el("simpleAssociableChoice", "identifier", id, "matchMax", strconv.Itoa(len(prompts))).add(text(str(a))))
	}
	value, _ := scoring["value"].(map[string]any)
	promptSet := el("simpleMatchSet")
	var pairs []string
	for i, p := range prompts {
		id := fmt.Sprintf("prompt_%d", i+1)
		promptSet.add(el("simpleAssociableChoice", "identifier", id, "matchMax", "1").add(text(str(field(p, "item_body")))))
		if a, ok := answers[str(value[str(field(p, "id"))])]; ok {
			pairs = append(pairs, id+" "+a)
		}
	}
	q.body = append(q.body, el("matchInteraction", "responseIdentifier", "RESPONSE", "shuffle", "false", "maxAssociations", strconv.Itoa(len(prompts))).add(promptSet, answerSet))
	pairResponse(q, pairs, partial, points)
}

// categorization is a matchInteraction pairing each item with its
// category, worth the points only when every item is in place.
func categorization(q *item, data map[string]any, scoring []any, points float64) {
	categories, _ := data["categories"].(map[string]any)
	items, _ := data["distractors"].(map[string]any)
	ids := identifiers{}
	categorySet := el("simpleMatchSet")
	for _, c := range list(data["category_order"]) {
		categorySet.add(el("simpleAssociableChoice", "identifier", ids.get("category", str(c)), "matchMax", "0").
			add(text(str(field(categories[str(c)], "item_body")))))
	}
	// Sorted by text, so that the items' order does not give their
	// categories away.
	var keys []string
	for k := range items {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return str(field(items[keys[i]], "item_body")) < str(field(items[keys[j]], "item_body"))
	})
	itemSet := el("simpleMatchSet")
	for _, k := range keys {
		itemSet.add(el("simpleAssociableChoice", "identifier", ids.get("item", k), "matchMax", "1").add(text(str(field(items[k], "item_body")))))
	}
	var pairs []string
	for _, v := range scoring {
		category := ids.get("category", str(field(v, "id")))
		sd, _ := field(v, "scoring_data").(map[string]any)
		for _, m := range list(sd["value"]) {
			pairs = append(pairs, ids.get("item", str(m))+" "+category)
		}
	}
	q.body = append(q.body, el("matchInteraction", "responseIdentifier", "RESPONSE", "shuffle", "true", "maxAssociations", strconv.Itoa(len(keys))).add(itemSet, categorySet))
	pairResponse(q, pairs, false, points)
}

// pairResponse declares a matchInteraction's response and scores it: all
// pairs right, or each right pair worth its share when partial is set.
func pairResponse(q *item, pairs []string, partial bool, points float64) {
	resp := el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "multiple", "baseType", "directedPair")
	cr := el("correctResponse")
	for _, p := range pairs {
		cr.add(el("value").add(text(p)))
	}
	resp.add(cr)
	if partial && len(pairs) > 0 {
		mapping := el("mapping", "lowerBound", "0", "upperBound", num(points), "defaultValue", "0")
		for _, p := range pairs {
			mapping.add(el("mapEntry", "mapKey", p, "mappedValue", num(points/float64(len(pairs)))))
		}
		resp.add(mapping)
		q.processing = append(q.processing, el("setOutcomeValue", "identifier", "SCORE").add(el("mapResponse", "identifier", "RESPONSE")))
	} else {
		q.processing = append(q.processing, ifThen(el("match").add(variable("RESPONSE"), correctOf("RESPONSE")), setScore(points)))
	}
	q.responses = append(q.responses, resp)
}

// ordering is an orderInteraction, shuffled since its choices are listed
// in their correct order, worth the points when the order is right. The
// labels for the list's ends become its prompt.
func ordering(q *item, data map[string]any, order []any, e map[string]any, points float64, c *converter) {
	choices, _ := data["choices"].(map[string]any)
	ids := identifiers{}
	interaction := el("orderInteraction", "responseIdentifier", "RESPONSE", "shuffle", "true")
	props, _ := e["properties"].(map[string]any)
	if top, bottom := str(props["top_label"]), str(props["bottom_label"]); props["include_labels"] == true && top+bottom != "" {
		var ends []string
		if top != "" {
			ends = append(ends, "Top: "+top+".")
		}
		if bottom != "" {
			ends = append(ends, "Bottom: "+bottom+".")
		}
		interaction.add(el("prompt").add(text(strings.Join(ends, " "))))
	}
	cr := el("correctResponse")
	for _, id := range order {
		cid := ids.get("choice", str(id))
		cr.add(el("value").add(text(cid)))
		interaction.add(el("simpleChoice", "identifier", cid).add(raw(c.convert(str(field(choices[str(id)], "item_body"))))))
	}
	q.responses = append(q.responses, el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "ordered", "baseType", "identifier").add(cr))
	q.body = append(q.body, interaction)
	q.processing = append(q.processing, ifThen(el("match").add(variable("RESPONSE"), correctOf("RESPONSE")), setScore(points)))
}

// numericCondition is the condition under which response matches one of a
// numeric question's answers.
func numericCondition(v any, response *node) (*node, error) {
	value := str(field(v, "value"))
	switch t := str(field(v, "type")); t {
	case "exactResponse":
		return el("equal", "toleranceMode", "exact").add(response, floatValue(value)), nil
	case "marginOfError":
		mode := "absolute"
		if str(field(v, "margin_type")) == "percent" {
			mode = "relative"
		}
		m := str(field(v, "margin"))
		return el("equal", "toleranceMode", mode, "tolerance", m+" "+m).add(response, floatValue(value)), nil
	case "withinARange":
		return el("and").add(
			el("gte").add(response, floatValue(str(field(v, "start")))),
			el("lte").add(response, floatValue(str(field(v, "end")))),
		), nil
	case "preciseResponse":
		mode := "decimalPlaces"
		if str(field(v, "precision_type")) == "significantDigits" {
			mode = "significantFigures"
		}
		return el("equalRounded", "roundingMode", mode, "figures", str(field(v, "precision"))).add(response, floatValue(value)), nil
	default:
		return nil, fmt.Errorf("unknown numeric answer type %q", t)
	}
}

// correctNumber is a correct response to a numeric answer: its value, or
// the middle of its range.
func correctNumber(v any) string {
	if str(field(v, "type")) == "withinARange" {
		start, err1 := strconv.ParseFloat(str(field(v, "start")), 64)
		end, err2 := strconv.ParseFloat(str(field(v, "end")), 64)
		if err1 != nil || err2 != nil {
			return ""
		}
		return num((start + end) / 2)
	}
	return str(field(v, "value"))
}

// formula makes a formula question's variables template variables drawn
// from their ranges, and its answer the formula's value at them.
func formula(q *item, value any, points float64, c *converter) error {
	vars, _ := field(value, "variables").([]any)
	var names []string
	for _, v := range vars {
		names = append(names, str(field(v, "name")))
	}
	expr := str(field(value, "formula"))
	tree, err := quiztext.ParseFormula(expr, names)
	if err != nil {
		return fmt.Errorf("formula %q: %w", expr, err)
	}
	answer, err := formulaExpr(tree)
	if err != nil {
		return fmt.Errorf("formula %q: %w", expr, err)
	}
	for _, v := range vars {
		name := str(field(v, "name"))
		if !ncName.MatchString(name) {
			return fmt.Errorf("formula variable %q is not a valid QTI identifier", name)
		}
		precision := int(num64(field(v, "precision")))
		min, max := str(field(v, "min")), str(field(v, "max"))
		q.templates = append(q.templates, el("templateDeclaration", "identifier", name, "cardinality", "single", "baseType", "float", "mathVariable", "true", "paramVariable", "true"))
		var draw *node
		if precision <= 0 && isInteger(min) && isInteger(max) {
			draw = el("integerToFloat").add(el("randomInteger", "min", trimInt(min), "max", trimInt(max)))
		} else {
			draw = el("roundTo", "roundingMode", "decimalPlaces", "figures", strconv.Itoa(max0(precision))).add(el("randomFloat", "min", min, "max", max))
		}
		q.templating = append(q.templating, el("setTemplateValue", "identifier", name).add(draw))
	}
	q.templates = append(q.templates, el("templateDeclaration", "identifier", "ANSWER", "cardinality", "single", "baseType", "float", "mathVariable", "true"))
	q.templating = append(q.templating,
		el("setTemplateValue", "identifier", "ANSWER").add(answer),
		el("setCorrectResponse", "identifier", "RESPONSE").add(variable("ANSWER")),
	)
	q.responses = append(q.responses, el("responseDeclaration", "identifier", "RESPONSE", "cardinality", "single", "baseType", "float"))
	numeric, _ := field(value, "numeric").(map[string]any)
	// Canvas grades against its solutions, rounded as they are written, so
	// an exact answer is one that rounds the same way.
	cond := el("equal", "toleranceMode", "exact").add(variable("RESPONSE"), variable("ANSWER"))
	if mode, figures, ok := solutionRounding(list(field(value, "generated_solutions"))); ok {
		cond = el("equalRounded", "roundingMode", mode, "figures", strconv.Itoa(figures)).add(variable("RESPONSE"), variable("ANSWER"))
	}
	if str(numeric["type"]) == "marginOfError" {
		cond, _ = numericCondition(map[string]any{"type": "marginOfError", "value": "0", "margin": numeric["margin"], "margin_type": numeric["margin_type"]}, variable("RESPONSE"))
		cond.kids[1] = variable("ANSWER")
	}
	q.processing = append(q.processing, ifThen(cond, setScore(points)))
	c.vars = names
	return nil
}

// solutionRounding infers how a formula question's solutions are rounded:
// to significant figures in scientific notation (9.41*10^0), and to decimal
// places otherwise, as many as the most precise solution has.
func solutionRounding(solutions []any) (mode string, figures int, ok bool) {
	for _, sol := range solutions {
		out := str(field(sol, "output"))
		if mant, _, sci := strings.Cut(out, "*10^"); sci {
			// The mantissa is normalized, so all of its digits count.
			digits := strings.NewReplacer("-", "", ".", "").Replace(mant)
			return "significantFigures", max(1, len(digits)), true
		}
		if _, frac, found := strings.Cut(out, "."); found && len(frac) > figures {
			figures = len(frac)
		}
		mode, ok = "decimalPlaces", true
	}
	return mode, figures, ok
}

var mathOperators = []string{"sin", "cos", "tan", "asin", "acos", "atan", "ln", "log", "exp", "abs", "floor", "ceil"}

func formulaExpr(n quiztext.Node) (*node, error) {
	args := make([]any, len(n.Args))
	for i, a := range n.Args {
		x, err := formulaExpr(a)
		if err != nil {
			return nil, err
		}
		args[i] = x
	}
	switch op := n.Op; {
	case op == "num":
		return floatValue(num(n.Num)), nil
	case op == "var":
		return variable(n.Name), nil
	case op == "const":
		return el("mathConstant", "name", n.Name), nil
	case op == "neg":
		return el("product").add(floatValue("-1"), args[0]), nil
	case op == "+":
		return el("sum").add(args...), nil
	case op == "-":
		return el("subtract").add(args...), nil
	case op == "*":
		return el("product").add(args...), nil
	case op == "/":
		return el("divide").add(args...), nil
	case op == "^" || op == "pow":
		if len(args) != 2 {
			return nil, fmt.Errorf("pow takes two arguments")
		}
		return el("power").add(args...), nil
	case op == "sqrt":
		return el("power").add(args[0], floatValue("0.5")), nil
	case op == "round":
		return el("integerToFloat").add(el("round").add(args...)), nil
	case op == "min" || op == "max":
		return el(op).add(args...), nil
	case slices.Contains(mathOperators, op):
		return el("mathOperator", "name", op).add(args...), nil
	}
	return nil, fmt.Errorf("function %s has no QTI form", n.Op)
}

// blanks writes a fill-in-the-blank question: each blank becomes a text
// entry or, for a dropdown, an inline choice, and earns an equal share of
// the points.
func blanks(q *item, data map[string]any, scoring []any, points float64, c *converter) error {
	defs, _ := data["blanks"].([]any)
	rules := map[string]map[string]any{}
	for _, s := range scoring {
		if m, ok := s.(map[string]any); ok {
			rules[str(m["id"])] = m
		}
	}
	interactions := map[string]*node{}
	share := 0.0
	if len(defs) > 0 {
		share = points / float64(len(defs))
	}
	q.processing = append(q.processing, el("setOutcomeValue", "identifier", "SCORE").add(floatValue("0")))
	for i, d := range defs {
		bid := str(field(d, "id"))
		resp := fmt.Sprintf("RESPONSE_%d", i+1)
		rule := rules[bid]
		sd, _ := rule["scoring_data"].(map[string]any)
		var cond *node
		if str(field(d, "answer_type")) == "dropdown" {
			ids := identifiers{}
			in := el("inlineChoiceInteraction", "responseIdentifier", resp, "shuffle", "false")
			choices, _ := field(d, "choices").([]any)
			for _, ch := range choices {
				label := plain(str(field(ch, "item_body")))
				in.add(el("inlineChoice", "identifier", ids.named("choice", str(field(ch, "id")), label)).add(text(label)))
			}
			correct := ids.get("choice", str(sd["value"]))
			q.responses = append(q.responses, el("responseDeclaration", "identifier", resp, "cardinality", "single", "baseType", "identifier").add(
				el("correctResponse").add(el("value").add(text(correct)))))
			interactions[bid] = in
			cond = el("match").add(variable(resp), correctOf(resp))
		} else {
			answer := str(sd["value"])
			decl := el("responseDeclaration", "identifier", resp, "cardinality", "single", "baseType", "string")
			ignoreCase := sd["ignore_case"] != false
			switch algo := str(rule["scoring_algorithm"]); algo {
			case "TextEquivalence", "":
				decl.add(el("correctResponse").add(el("value").add(text(answer))))
				cond = el("stringMatch", "caseSensitive", strconv.FormatBool(!ignoreCase)).add(variable(resp), stringValue(answer))
			case "TextCloseEnough":
				c.warn("blank %d: accepts answers within an edit distance of %s in Canvas, but only exact ones (ignoring case) in QTI", i+1, str(sd["edit_distance"]))
				decl.add(el("correctResponse").add(el("value").add(text(answer))))
				cond = el("stringMatch", "caseSensitive", "false").add(variable(resp), stringValue(answer))
			case "TextContainsAnswer":
				decl.add(el("correctResponse").add(el("value").add(text(answer))))
				cond = el("patternMatch", "pattern", ".*"+literal(answer, ignoreCase)+".*").add(variable(resp))
			case "TextRegex":
				pattern, err := xsdPattern(answer)
				if err != nil {
					c.warn("blank %d: regular expression %q has no XML Schema form (%v), so the blank is left for a grader", i+1, answer, err)
				} else {
					cond = el("patternMatch", "pattern", pattern).add(variable(resp))
				}
			default:
				return fmt.Errorf("blank %d: unknown scoring %q", i+1, algo)
			}
			q.responses = append(q.responses, decl)
			interactions[bid] = el("textEntryInteraction", "responseIdentifier", resp, "expectedLength", strconv.Itoa(max(10, len(answer))))
		}
		if cond != nil {
			q.processing = append(q.processing, ifThen(cond,
				el("setOutcomeValue", "identifier", "SCORE").add(el("sum").add(variable("SCORE"), floatValue(num(share))))))
		}
	}
	used := map[string]bool{}
	c.blanks = func(id string) *node {
		used[id] = true
		return interactions[id]
	}
	c.unused = func() error {
		for _, d := range defs {
			if bid := str(field(d, "id")); !used[bid] {
				return fmt.Errorf("blank %s is not in the question text", bid)
			}
		}
		return nil
	}
	return nil
}

// answerFeedback writes feedback on particular choices.
func answerFeedback(q *item, e map[string]any, ids identifiers, multiple bool, c *converter) {
	fb, _ := e["answer_feedback"].(map[string]any)
	keys := make([]string, 0, len(fb))
	for k := range fb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		textHTML := str(fb[k])
		if strings.TrimSpace(plain(textHTML)) == "" {
			continue
		}
		cid := ids.get("choice", k)
		var chosen *node
		if multiple {
			chosen = el("member").add(identifierValue(cid), variable("RESPONSE"))
		} else {
			chosen = el("match").add(variable("RESPONSE"), identifierValue(cid))
		}
		q.processing = append(q.processing, ifThen(chosen, addFeedback(cid)))
		q.feedback = append(q.feedback, modal(cid, textHTML, c))
	}
}

// generalFeedback writes the feedback shown always, and on correct and
// incorrect answers.
func generalFeedback(q *item, e map[string]any, graded bool, c *converter) {
	fb, _ := e["feedback"].(map[string]any)
	has := func(k string) bool { return strings.TrimSpace(plain(str(fb[k]))) != "" }
	var rules []any
	if has("neutral") {
		rules = append(rules, addFeedback("general"))
		q.feedback = append(q.feedback, modal("general", str(fb["neutral"]), c))
	}
	if graded && (has("correct") || has("incorrect")) {
		full := el("gte").add(variable("SCORE"), variable("MAXSCORE"))
		if has("correct") {
			rules = append(rules, ifThen(full, addFeedback("correct")))
			q.feedback = append(q.feedback, modal("correct", str(fb["correct"]), c))
		}
		if has("incorrect") {
			rules = append(rules, ifThen(el("not").add(full), addFeedback("incorrect")))
			q.feedback = append(q.feedback, modal("incorrect", str(fb["incorrect"]), c))
		}
	}
	if len(q.feedback) == 0 {
		return
	}
	q.outcomes = append(q.outcomes, el("outcomeDeclaration", "identifier", "FEEDBACK", "cardinality", "multiple", "baseType", "identifier"))
	// Feedback on correctness depends on the score, so it comes last.
	q.processing = append(q.processing, rules...)
}

func addFeedback(id string) *node {
	return el("setOutcomeValue", "identifier", "FEEDBACK").add(el("multiple").add(variable("FEEDBACK"), identifierValue(id)))
}

func modal(id, htmlText string, c *converter) *node {
	return el("modalFeedback", "outcomeIdentifier", "FEEDBACK", "showHide", "show", "identifier", id).add(raw(div(c.convert(htmlText))))
}

func ifThen(cond *node, then ...any) *node {
	return el("responseCondition").add(el("responseIf").add(append([]any{cond}, then...)...))
}

func anyOf(conds []any) *node {
	if len(conds) == 1 {
		return conds[0].(*node)
	}
	return el("or").add(conds...)
}

func setScore(points float64) *node {
	return el("setOutcomeValue", "identifier", "SCORE").add(floatValue(num(points)))
}

func variable(id string) *node  { return el("variable", "identifier", id) }
func correctOf(id string) *node { return el("correct", "identifier", id) }
func floatValue(v string) *node { return el("baseValue", "baseType", "float").add(text(v)) }
func stringValue(v string) *node {
	return el("baseValue", "baseType", "string").add(text(v))
}
func identifierValue(v string) *node {
	return el("baseValue", "baseType", "identifier").add(text(v))
}
func defaultValue(v string) *node { return el("defaultValue").add(el("value").add(text(v))) }

func div(content string) string {
	if strings.TrimSpace(content) == "" {
		return "<div/>"
	}
	return "<div>" + content + "</div>"
}

// identifiers maps Canvas's IDs (UUIDs, which may start with a digit) to
// QTI identifiers.
type identifiers map[string]string

var ncName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// named is get, but uses name itself when it is a valid identifier not yet
// taken. Canvas's importer reads a dropdown in a question that also has
// text blanks as a text blank, whose answer is the correct identifier.
func (ids identifiers) named(prefix, canvasID, name string) string {
	if id, ok := ids[canvasID]; ok {
		return id
	}
	taken := false
	for _, id := range ids {
		taken = taken || id == name
	}
	if ncName.MatchString(name) && !taken {
		ids[canvasID] = name
		return name
	}
	return ids.get(prefix, canvasID)
}

func (ids identifiers) get(prefix, canvasID string) string {
	if id, ok := ids[canvasID]; ok {
		return id
	}
	id := prefix + "_" + regexp.MustCompile(`[^A-Za-z0-9_.-]`).ReplaceAllString(canvasID, "_")
	ids[canvasID] = id
	return id
}

// literal writes s as an XML Schema pattern matching itself, with letters
// in either case when ignoreCase is set.
func literal(s string, ignoreCase bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case strings.ContainsRune(`\|.-^?*+{}()[]$`, r):
			b.WriteString(`\` + string(r))
		case ignoreCase && strings.ToLower(string(r)) != strings.ToUpper(string(r)):
			b.WriteString("[" + strings.ToLower(string(r)) + strings.ToUpper(string(r)) + "]")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// xsdPattern translates a Canvas regular expression, which matches
// anywhere in the answer, to an XML Schema pattern, which must match all of
// it. Constructs XML Schema lacks (anchors other than at the ends,
// lookaround, backreferences, lazy quantifiers, flags, word boundaries) are
// errors.
func xsdPattern(re string) (string, error) {
	if _, err := regexp.Compile(re); err != nil {
		return "", err
	}
	anchoredStart := strings.HasPrefix(re, "^")
	body := strings.TrimPrefix(re, "^")
	anchoredEnd := strings.HasSuffix(body, "$") && !strings.HasSuffix(body, `\$`)
	body = strings.TrimSuffix(body, "$")
	if !anchoredEnd && strings.HasSuffix(re, "$") && strings.HasSuffix(body, `\`) {
		body += "$"
	}
	var b strings.Builder
	inClass := false
	for i := 0; i < len(body); i++ {
		ch := body[i]
		switch {
		case ch == '\\' && i+1 < len(body):
			next := body[i+1]
			i++
			switch {
			case strings.IndexByte("dDsSwWnrt", next) >= 0, strings.IndexByte(`\|.-^?*+{}()[]$`, next) >= 0:
				if next == '$' {
					b.WriteString(`\$`)
				} else {
					b.WriteString(`\` + string(next))
				}
			case next == 'b' || next == 'B' || next == 'A' || next == 'z' || next == 'Z' || (next >= '1' && next <= '9'):
				return "", fmt.Errorf(`\%c`, next)
			default:
				b.WriteByte(next) // an escaped ordinary character is itself
			}
		case inClass:
			if ch == ']' {
				inClass = false
			}
			b.WriteByte(ch)
		case ch == '[':
			inClass = true
			b.WriteByte(ch)
			if i+1 < len(body) && body[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
		case ch == '(' && i+1 < len(body) && body[i+1] == '?':
			if i+2 < len(body) && body[i+2] == ':' {
				b.WriteByte('(')
				i += 2
				continue
			}
			return "", fmt.Errorf("(?%c", body[min(i+2, len(body)-1)])
		case (ch == '?' || ch == '+') && i > 0 && strings.IndexByte("*+?}", body[i-1]) >= 0 && (i < 2 || body[i-2] != '\\'):
			return "", fmt.Errorf("lazy or possessive quantifier")
		case ch == '^' || ch == '$':
			return "", fmt.Errorf("anchor %c inside the expression", ch)
		default:
			b.WriteByte(ch)
		}
	}
	p := b.String()
	if !anchoredStart {
		p = ".*" + p
	}
	if !anchoredEnd {
		p += ".*"
	}
	return p, nil
}

func shuffled(e map[string]any) bool {
	props, _ := e["properties"].(map[string]any)
	rules, _ := props["shuffle_rules"].(map[string]any)
	choices, _ := rules["choices"].(map[string]any)
	return choices["shuffled"] == true
}

func field(v any, key string) any {
	m, _ := v.(map[string]any)
	return m[key]
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func num64(v any) float64 {
	f, _ := strconv.ParseFloat(str(v), 64)
	return f
}

func num(f float64) string {
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func isInteger(s string) bool {
	f, err := strconv.ParseFloat(s, 64)
	return err == nil && f == float64(int64(f))
}

func trimInt(s string) string {
	f, _ := strconv.ParseFloat(s, 64)
	return strconv.FormatInt(int64(f), 10)
}

func max0(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func anys(nodes []*node) []any {
	out := make([]any, len(nodes))
	for i, n := range nodes {
		out[i] = n
	}
	return out
}
