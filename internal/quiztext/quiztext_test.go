package quiztext

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/render"
)

func renderer(t *testing.T) *render.Renderer {
	t.Helper()
	r, err := render.New(t.TempDir(), render.Config{Files: map[string]string{"diagram": "/courses/1/files/9/preview"}},
		render.Course{BaseURL: "https://canvas.example.edu", ID: "1", Vars: map[string]any{"due": "2026-12-10T23:59:00-07:00"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const sample = `---
title: Gem5 basics
published: false
due_at: "{{ .Vars.due }}"
---
Quiz description: Answer every question.

                  Show your work.

Shuffle answers: true

Title: Predictors
Points: 0.5
1.  Which predictor had the fewest mispredictions?
...   General feedback.
a)  ` + "`LocalBP()`" + `
*b) ` + "`TAGE()`" + `
...  TAGE is the best here.
c)  ` + "`BiModeBP()`" + `
+   Well done.
-   Look at stats.txt.

2.  The sky is blue.
*a) True
b)  False

3.  Which are caches? ![diagram](file:diagram)
[*] L1D
[ ] TLB
[*] L2

4.  What is $\sqrt{2}$?
=   1.4142 +- 0.0001

5.  Miss rate?
=   0.028695 +- 10%

6.  How many cores?
=   [2, 8]

7.  Speedup to four significant digits?
=   1.345 sig 4

8.  Who maintains gem5?
*   The gem5 community
*   gem5 community

9.  Explain execute-in-execute.

    Use complete sentences.
____
!   Execution happens in the execute stage.

10. Upload your patch.
^^^^

11. The file is [[~3: src/cpu/o3/FuncUnitConfig.py]]; IntMul takes [[3]] cycles,
    IntDiv [[contains: 20]], and the tool is [[select: *build | cmake | scons]].
    Ignore ` + "`[[not a blank]]`" + `.

Title: Amdahl
12. What is the speedup when F=` + "`F`" + ` and n=` + "`n`" + `?
Formula: 1 / (1 - F + F / n)
Var: F [0, 1] 2
Var: n [1, 100] 0
Answers: 5 +- 1%
`

func build(t *testing.T, src string) newquiz.File {
	t.Helper()
	q, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Build(q, renderer(t))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func entry(f newquiz.File, i int) map[string]any { return f.Items[i].Entry }

func TestBuild(t *testing.T) {
	f := build(t, sample)
	if f.Title != "Gem5 basics" || f.DueAt != "2026-12-10T23:59:00-07:00" || f.Published {
		t.Errorf("quiz = %+v", f)
	}
	if !strings.Contains(f.Instructions, "<p>Show your work.</p>") || f.Settings["shuffle_answers"] != true {
		t.Errorf("instructions/settings = %q %v", f.Instructions, f.Settings)
	}
	if f.PointsPossible != 11.5 {
		t.Errorf("points = %v", f.PointsPossible)
	}

	wantSlugs := []string{"choice", "true-false", "multi-answer", "numeric", "numeric", "numeric", "numeric", "rich-fill-blank", "essay", "file-upload", "rich-fill-blank", "formula"}
	for i, want := range wantSlugs {
		if got := entry(f, i)["interaction_type_slug"]; got != want {
			t.Errorf("item %d slug = %v, want %s", i+1, got, want)
		}
	}

	choice := entry(f, 0)
	choices := choice["interaction_data"].(map[string]any)["choices"].([]any)
	correct := choices[1].(map[string]any)["id"]
	if choice["scoring_data"].(map[string]any)["value"] != correct || choice["title"] != "Predictors" || f.Items[0].PointsPossible != 0.5 {
		t.Errorf("choice = %v", choice)
	}
	if choices[1].(map[string]any)["item_body"] != "<p><code>TAGE()</code></p>" {
		t.Errorf("choice body = %v", choices[1])
	}
	if choice["answer_feedback"].(map[string]any)[correct.(string)] != "<p>TAGE is the best here.</p>" {
		t.Errorf("answer feedback = %v", choice["answer_feedback"])
	}
	fb := choice["feedback"].(map[string]any)
	if fb["neutral"] != "<p>General feedback.</p>" || fb["correct"] != "<p>Well done.</p>" || fb["incorrect"] != "<p>Look at stats.txt.</p>" {
		t.Errorf("feedback = %v", fb)
	}

	if entry(f, 1)["scoring_data"].(map[string]any)["value"] != true {
		t.Error("true/false answer is not true")
	}
	if got := len(entry(f, 2)["scoring_data"].(map[string]any)["value"].([]any)); got != 2 {
		t.Errorf("multi-answer has %d correct", got)
	}
	if !strings.Contains(entry(f, 2)["item_body"].(string), `src="/courses/1/files/9/preview"`) {
		t.Errorf("image alias not resolved: %v", entry(f, 2)["item_body"])
	}
	if !strings.Contains(entry(f, 3)["item_body"].(string), `class="equation_image" title="\sqrt{2}"`) {
		t.Errorf("math not rendered: %v", entry(f, 3)["item_body"])
	}
	for i, want := range []map[string]any{
		{"type": "marginOfError", "value": "1.4142", "margin": "0.0001", "margin_type": "absolute"},
		{"type": "marginOfError", "value": "0.028695", "margin": "10", "margin_type": "percent"},
		{"type": "withinARange", "start": "2", "end": "8"},
		{"type": "preciseResponse", "value": "1.345", "precision": "4", "precision_type": "significantDigits"},
	} {
		got := entry(f, 3+i)["scoring_data"].(map[string]any)["value"].([]any)[0].(map[string]any)
		for k, v := range want {
			if got[k] != v {
				t.Errorf("numeric %d %s = %v, want %v", i+4, k, got[k], v)
			}
		}
	}

	short := entry(f, 7)["scoring_data"].(map[string]any)["value"].([]any)[0].(map[string]any)
	if short["scoring_algorithm"] != "TextRegex" || !strings.Contains(entry(f, 7)["item_body"].(string), `<span id="blank_`) {
		t.Errorf("short answer = %v", entry(f, 7))
	}
	if entry(f, 8)["scoring_data"].(map[string]any)["value"] != "Execution happens in the execute stage." ||
		!strings.Contains(entry(f, 8)["item_body"].(string), "<p>Use complete sentences.</p>") {
		t.Errorf("essay = %v", entry(f, 8))
	}

	fill := entry(f, 10)
	body := fill["item_body"].(string)
	blanks := fill["interaction_data"].(map[string]any)["blanks"].([]any)
	scores := fill["scoring_data"].(map[string]any)["value"].([]any)
	if len(blanks) != 4 || len(scores) != 4 || strings.Count(body, `<span id="blank_`) != 4 || !strings.Contains(body, "<code>[[not a blank]]</code>") {
		t.Fatalf("fill = %v", fill)
	}
	for i, b := range blanks {
		id := b.(map[string]any)["id"].(string)
		if !strings.Contains(body, `blank_`+id) || scores[i].(map[string]any)["id"] != id {
			t.Errorf("blank %d id %s does not line up", i, id)
		}
	}
	for i, alg := range []string{"TextCloseEnough", "TextEquivalence", "TextContainsAnswer", "Equivalence"} {
		if got := scores[i].(map[string]any)["scoring_algorithm"]; got != alg {
			t.Errorf("blank %d algorithm = %v, want %s", i, got, alg)
		}
	}
	dropdown := blanks[3].(map[string]any)
	if dropdown["answer_type"] != "dropdown" || scores[3].(map[string]any)["scoring_data"].(map[string]any)["value"] != dropdown["choices"].([]any)[0].(map[string]any)["id"] {
		t.Errorf("dropdown = %v / %v", dropdown, scores[3])
	}

	formula := entry(f, 11)
	if !strings.Contains(formula["item_body"].(string), "F=`F` and n=`n`") {
		t.Errorf("formula variables not marked: %v", formula["item_body"])
	}
	fv := formula["scoring_data"].(map[string]any)["value"].(map[string]any)
	sols := fv["generated_solutions"].([]any)
	if len(sols) != 5 || fv["answer_count"] != "5" || fv["numeric"].(map[string]any)["margin_type"] != "percent" {
		t.Fatalf("formula = %v", fv)
	}
	for _, s := range sols {
		in := s.(map[string]any)["inputs"].([]any)
		F, n := in[0].(map[string]any)["value"].(float64), in[1].(map[string]any)["value"].(float64)
		want := formatSolution(1/(1-F+F/n), false)
		if s.(map[string]any)["output"] != want {
			t.Errorf("solution for F=%v n=%v is %v, want %s", F, n, s.(map[string]any)["output"], want)
		}
	}
}

func TestBuildIsDeterministic(t *testing.T) {
	r := renderer(t)
	a, err := Compile([]byte(sample), r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Compile([]byte(sample), r)
	if string(a) != string(b) {
		t.Error("compiling twice gives different files")
	}
}

func TestParseErrors(t *testing.T) {
	for name, src := range map[string]string{
		"two correct":       "Quiz title: x\n1.  q\n*a) a\n*b) b\n",
		"no response":       "Quiz title: x\n1.  q\n",
		"text region":       "Quiz title: x\nText: hello\n",
		"group":             "Quiz title: x\nGROUP\n",
		"unknown line":      "Quiz title: x\nhello\n",
		"blank and choices": "Quiz title: x\n1.  [[a]]\n*a) a\nb)  b\n",
		"undeclared var":    "Quiz title: x\n1.  q\nFormula: a + b\nVar: a [0, 1] 0\n",
		"bad numeric":       "Quiz title: x\n1.  q\n=   abc\n",
		"executable code":   "Quiz title: x\n```{.python .run}\nprint(1)\n```\n",
		"orphan choice":     "Quiz title: x\n*a) a\n",
		"match without ->":  "Quiz title: x\n1.  q\nMatch: a b\n",
		"empty category":    "Quiz title: x\n1.  q\nCategory: A\nCategory: B\n    b\n",
		"misnumbered order": "Quiz title: x\n1.  q\n1)  a\n3)  b\n",
		"one choice order":  "Quiz title: x\n1.  q\n1)  a\n",
		"stray distractor":  "Quiz title: x\n1.  q\n*a) a\nb)  b\nDistractor: c\n",
		"mixed types":       "Quiz title: x\n1.  q\nMatch: a -> b\n1)  c\n",
		"points on include": "Quiz title: x\nPoints: 2\nInclude: bank/a.question.md\n",
		"unknown setting":   "Quiz title: x\n---\nshuffled: true\n---\n1.  q\n*a) a\nb)  b\n",
		"shuffle an essay":  "Quiz title: x\n---\nshuffle: true\n---\n1.  q\n____\n",
		"shuffle an order":  "Quiz title: x\n---\nshuffle: false\n---\n1.  q\n1)  a\n2)  b\n",
		"words of a choice": "Quiz title: x\n---\nmax_words: 10\n---\n1.  q\n*a) a\nb)  b\n",
		"backward limit":    "Quiz title: x\n---\nmin_words: 10\nmax_words: 5\n---\n1.  q\n____\n",
		"files of an essay": "Quiz title: x\n---\nmax_files: 2\n---\n1.  q\n____\n",
		"bad scoring":       "Quiz title: x\n---\nscoring: most\n---\n1.  q\n[*] a\n[ ] b\n",
		"scoring an essay":  "Quiz title: x\n---\nscoring: partial\n---\n1.  q\n____\n",
		"points of true":    "Quiz title: x\n---\nanswer_points: {a: 1}\n---\n1.  q\n*a) True\nb)  False\n",
		"no such choice":    "Quiz title: x\n---\nanswer_points: {c: 1}\n---\n1.  q\n*a) a\nb)  b\n",
		"settings at end":   "Quiz title: x\n1.  q\n____\n---\nscoring: partial\n---\n",
		"unclosed settings": "Quiz title: x\n---\nscoring: partial\n1.  q\n____\n",
		"unclosed comment":  "Quiz title: x\n<!-- note\n1.  q\n____\n",
		"text after -->":    "Quiz title: x\n<!-- note --> 1.  q\n____\n",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestComments(t *testing.T) {
	q, err := Parse([]byte(`Quiz title: x
<!-- a note -->
<!---->
<!--
1.  not a question
*a) a
-->
% a text2qti comment
COMMENT
2.  nor this
END_COMMENT
1.  q
<!-- between a question and its answers -->
*a) a
b)  b
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(q.Questions) != 1 || q.Questions[0].Text != "q" || len(q.Questions[0].Choices) != 2 {
		t.Errorf("questions = %+v", q.Questions)
	}
}

func TestFormulaEvaluation(t *testing.T) {
	for src, want := range map[string]float64{
		"1 + 2 * 3":            7,
		"-2 ^ 2":               -4,
		"2 ^ 3 ^ 2":            512,
		"sqrt(16) + abs(-1)":   5,
		"max(1, 4, 2) / 2":     2,
		"pi":                   math.Pi,
		"(1 + 2) * (3 - 1)":    6,
		"log(1000) + ln(e)":    4,
		"1e3 / 4":              250,
		"pow(2, 10) - 2 * 2.5": 1019,
	} {
		e, err := parseExpr(src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, err := e.eval(nil)
		if err != nil || math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %v (%v), want %v", src, got, err, want)
		}
	}
	for _, bad := range []string{"1 +", "foo(1)", "(1", "1 2"} {
		if _, err := parseExpr(bad); err == nil {
			t.Errorf("parseExpr(%q) succeeded", bad)
		}
	}
	if got := formatSolution(9.4123, true); got != "9.41*10^0" {
		t.Errorf("formatSolution = %s", got)
	}
	if got := formatSolution(12.06, true); got != "1.21*10^1" {
		t.Errorf("formatSolution = %s", got)
	}
}

// Converting a compiled quiz back to text and compiling again must give
// the same items.
func TestConvertRoundTrip(t *testing.T) {
	for name, src := range map[string]string{"sample": sample, "arranged": arranged, "scored": scored} {
		t.Run(name, func(t *testing.T) { roundTrip(t, src) })
	}
}

func roundTrip(t *testing.T, src string) {
	r := renderer(t)
	f := build(t, src)
	text, err := Convert(f)
	if err != nil {
		t.Fatal(err)
	}
	q, err := Parse(text)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	again, err := Build(q, r)
	if err != nil {
		t.Fatalf("%v\n%s", err, text)
	}
	if len(again.Items) != len(f.Items) {
		t.Fatalf("%d items, want %d\n%s", len(again.Items), len(f.Items), text)
	}
	for i := range f.Items {
		if a, b := masked(f.Items[i]), masked(again.Items[i]); a != b {
			t.Errorf("item %d changed in the round trip:\n%s\n---\n%s", i+1, a, b)
		}
	}
	text2, _ := Convert(again)
	if string(text2) != string(text) {
		t.Errorf("converting twice differs:\n%s\n---\n%s", text, text2)
	}
}

// masked renders an item with its generated IDs and solutions hidden and
// whitespace collapsed: IDs and solutions are seeded by the question's text,
// and converting rewraps lines, neither of which changes the question.
func masked(it newquiz.Item) string {
	data, _ := json.Marshal(it)
	s := uuidRe.ReplaceAllString(string(data), "#")
	s = regexp.MustCompile(`"generated_solutions":\[.*?\]\}\]`).ReplaceAllString(s, "")
	return strings.Join(strings.Fields(strings.ReplaceAll(s, `\n`, " ")), " ")
}

// Essays and uploads as Canvas returns them convert to their settings, and
// options the format cannot express keep the item verbatim.
func TestConvertCanvasSettings(t *testing.T) {
	essay := func(data map[string]any) newquiz.Item {
		d := map[string]any{"essay": nil, "file_upload": false, "rce": true, "spell_check": false, "user_response": map[string]any{"value": map[string]any{}},
			"word_count": false, "word_limit_enabled": true, "word_limit_max": 100, "word_limit_min": nil}
		for k, v := range data {
			d[k] = v
		}
		return newquiz.Item{EntryType: "Item", PointsPossible: 1, Entry: map[string]any{
			"interaction_type_slug": "essay", "item_body": "<p>Explain.</p>", "interaction_data": d, "scoring_data": map[string]any{"value": ""},
			"properties": map[string]any{"rich_content_editor": false, "show_word_count": false, "spell_check": false, "word_limit": true, "word_limit_max": 100, "word_limit_min": 0},
		}}
	}
	upload := newquiz.Item{EntryType: "Item", PointsPossible: 1, Entry: map[string]any{
		"interaction_type_slug": "file-upload", "item_body": "<p>Upload.</p>", "interaction_data": map[string]any{"files_count": "1", "restrict_count": false},
		"properties": map[string]any{"allowed_types": "", "restrict_types": false}, "scoring_data": map[string]any{"value": ""},
	}}
	text, err := Convert(newquiz.File{Title: "Q", Items: []newquiz.Item{essay(nil), essay(map[string]any{"file_upload": true}), upload}})
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nmax_words: 100\n---\n1.  Explain.\n____\n"
	if s := string(text); !strings.Contains(s, want) || strings.Count(s, "```item") != 1 || !strings.Contains(s, "3.  Upload.\n^^^^\n") || strings.Contains(s, "max_files") {
		t.Errorf("converted:\n%s", s)
	}
}

func TestToMarkdown(t *testing.T) {
	for in, want := range map[string]string{
		`<p><span style="font-weight: 400;">Plain&nbsp;text</span> with <strong>bold</strong>.</p>`:                                                "Plain text with **bold**.",
		`<ul><li>one</li><li>two <code>x</code></li></ul>`:                                                                                         "- one\n- two `x`",
		`<p>1. not a list, $5 and [brackets]</p>`:                                                                                                  "1\\. not a list, \\$5 and \\[brackets\\]",
		`<table style="width: 15%"><tbody><tr><td><strong>Instr</strong></td><td>Latency</td></tr><tr><td>ADD</td><td>4</td></tr></tbody></table>`: "| **Instr** | Latency |\n| --- | --- |\n| ADD | 4 |",
		`<table><tr><td colspan="2">wide</td></tr></table>`:                                                                                        `<table><tbody><tr><td colspan="2">wide</td></tr></tbody></table>`,
		`<p><img class="equation_image" data-equation-content="x^2" src="/equation_images/x"></p>`:                                                 "$x^2$",
	} {
		if got := toMarkdown(in); got != want {
			t.Errorf("toMarkdown(%s)\n got %q\nwant %q", in, got, want)
		}
	}
}

// arranged has a question of each type that arranges answers.
const arranged = `Quiz title: Arranging

1.  Match each level to its latency.
...  Latency grows with size.
Match: L1 -> 1 ns
Match: L2 -> 4 ns
Match: L3 -> 4 ns
Distractor: 1 s

2.  Classify each component.
Category: Hardware
    L1 cache
    TLB
Category: Software
    Scheduler
Distractor: Coffee

3.  Order from fastest to slowest.
Top label: Fastest
Bottom label: Slowest
1)  L1 **cache**
2)  L2 cache
3)  DRAM

4.  Order these.
1)  a
2)  b
`

func TestBuildArranged(t *testing.T) {
	f := build(t, arranged)
	if len(f.Items) != 4 {
		t.Fatalf("%d items", len(f.Items))
	}
	m := entry(f, 0)
	data := m["interaction_data"].(map[string]any)
	if got := data["answers"]; !reflect.DeepEqual(got, []any{"1 ns", "1 s", "4 ns"}) {
		t.Errorf("matching answers = %v", got)
	}
	prompts := data["questions"].([]any)
	value := m["scoring_data"].(map[string]any)["value"].(map[string]any)
	if len(prompts) != 3 || value[prompts[2].(map[string]any)["id"].(string)] != "4 ns" || m["scoring_algorithm"] != "PartialDeep" {
		t.Errorf("matching = %v", m)
	}
	if d := m["scoring_data"].(map[string]any)["edit_data"].(map[string]any)["distractors"]; !reflect.DeepEqual(d, []any{"1 s"}) {
		t.Errorf("matching distractors = %v", d)
	}

	c := entry(f, 1)
	cd := c["interaction_data"].(map[string]any)
	items := cd["distractors"].(map[string]any)
	order := cd["category_order"].([]any)
	cv := c["scoring_data"].(map[string]any)["value"].([]any)
	hardware := cv[0].(map[string]any)["scoring_data"].(map[string]any)["value"].([]any)
	if len(items) != 4 || len(order) != 2 || cv[0].(map[string]any)["id"] != order[0] || len(hardware) != 2 ||
		items[hardware[1].(string)].(map[string]any)["item_body"] != "TLB" {
		t.Errorf("categorization = %v", c)
	}

	o := entry(f, 2)
	choices := o["interaction_data"].(map[string]any)["choices"].(map[string]any)
	ov := o["scoring_data"].(map[string]any)["value"].([]any)
	props := o["properties"].(map[string]any)
	if len(ov) != 3 || choices[ov[0].(string)].(map[string]any)["item_body"] != "<p>L1 <strong>cache</strong></p>" ||
		props["top_label"] != "Fastest" || props["include_labels"] != true {
		t.Errorf("ordering = %v", o)
	}
	if entry(f, 3)["properties"].(map[string]any)["include_labels"] != false {
		t.Error("labels included without labels")
	}
}

func TestInclude(t *testing.T) {
	root := t.TempDir()
	write := func(p, data string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := render.New(root, render.Config{}, render.Course{})
	if err != nil {
		t.Fatal(err)
	}
	write("bank/caches/amat.question.md", "Points: 2\n1.  AMAT in ns?\n=   6 +- 0.5\n\n2.  Explain.\n____\n")
	write("bank/order.question.md", "1.  Order.\n1)  a\n2)  b\n")
	src := "---\ntitle: Q\n---\n1.  First?\n*a) yes\nb)  no\n\nInclude: bank/caches/amat.question.md\nInclude: /bank/order.question.md\n"
	q, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	f, err := Build(q, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Items) != 4 || f.Items[1].PointsPossible != 2 || f.Items[3].Entry["interaction_type_slug"] != "ordering" || f.PointsPossible != 5 {
		t.Errorf("items = %+v", f.Items)
	}
	for i, it := range f.Items {
		if it.Position != i+1 {
			t.Errorf("item %d has position %d", i+1, it.Position)
		}
	}
	write("bank/nested.question.md", "Include: bank/plain.question.md\n")
	write("bank/settings.question.md", "Quiz title: x\n1.  q\n____\n")
	write("bank/id.question.md", "Id: 5\n1.  q\n____\n")
	write("bank/broken.question.md", "1.  q\n*a) a\n*b) b\n")
	for include, want := range map[string]string{
		"bank/missing.question.md":  "no such file",
		"bank/quiz.quiz.md":         "named like name.question.md",
		"../outside.question.md":    "from the repository root",
		"bank/nested.question.md":   "cannot include others",
		"bank/settings.question.md": "questions only",
		"bank/id.question.md":       "belongs in the quiz",
		"bank/broken.question.md":   "bank/broken.question.md: line 1",
	} {
		q, err := Parse([]byte("Quiz title: Q\nInclude: " + include + "\n"))
		if err == nil {
			_, err = Build(q, r)
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("include %s: %v, want %q", include, err, want)
		}
	}
	if err := (Kind{}).CheckInclude("bank/broken.question.md", r); err == nil {
		t.Error("CheckInclude passed a broken question file")
	}
	if !(Kind{}).Includable("amat.question.md") || (Kind{}).Includable("quiz.quiz.md") {
		t.Error("Includable")
	}
}

// scored sets each scoring option.
const scored = `---
title: Scored
---
---
answer_points: {b: 1, c: 0.5}
---
Points: 2
1.  Which is closest to the core?
*a) L1
b)  L2
c)  L3

---
scoring: all-or-nothing
---
2.  Which are caches?
[*] L1D
[ ] TLB
[*] L2

---
answer_points: {a: 1.5}
---
Points: 2
3.  Pick.
*a) Right
b)  Wrong

---
scoring: all-or-nothing
---
4.  Match.
Match: a -> x
Match: b -> y

---
shuffle: true
---
5.  Pick one.
*a) Right
b)  Wrong

---
shuffle: true
---
6.  The [[select: *L1 | L2]] cache is the [[select: *smallest | largest]].

---
min_words: 50
max_words: 200
word_count: true
spell_check: true
rich_text: false
---
7.  Explain.
____

---
max_files: 3
---
8.  Upload your traces.
^^^^ zip
`

func TestBuildSettings(t *testing.T) {
	f := build(t, scored)
	choice := entry(f, 0)
	values := choice["scoring_data"].(map[string]any)["values"].([]any)
	var points []float64
	for _, v := range values {
		points = append(points, v.(map[string]any)["points"].(float64))
	}
	if choice["scoring_algorithm"] != "VaryPointsByAnswer" || !reflect.DeepEqual(points, []float64{2, 1, 0.5}) ||
		choice["properties"].(map[string]any)["vary_points_by_answer"] != true {
		t.Errorf("choice = %v", choice)
	}
	if got := entry(f, 1)["scoring_algorithm"]; got != "AllOrNothing" {
		t.Errorf("multiple answers scoring = %v", got)
	}
	if got := entry(f, 3)["scoring_algorithm"]; got != "DeepEquals" {
		t.Errorf("matching scoring = %v", got)
	}
	if got := entry(build(t, sample), 2)["scoring_algorithm"]; got != "PartialScore" {
		t.Errorf("default multiple answers scoring = %v", got)
	}

	if got := entry(f, 4)["properties"]; !reflect.DeepEqual(got, map[string]any{"shuffle_rules": map[string]any{"choices": map[string]any{"shuffled": true, "to_lock": []any{}}}, "vary_points_by_answer": false}) {
		t.Errorf("shuffled choice properties = %v", got)
	}
	dropdown := map[string]any{"children": map[string]any{"choices": map[string]any{"shuffled": true}}}
	if got := entry(f, 5)["properties"]; !reflect.DeepEqual(got, map[string]any{"shuffle_rules": map[string]any{"blanks": map[string]any{"children": map[string]any{"0": dropdown, "1": dropdown}}}}) {
		t.Errorf("shuffled dropdown properties = %v", got)
	}
	essay := entry(f, 6)["interaction_data"].(map[string]any)
	if essay["word_limit_enabled"] != true || essay["word_limit_min"] != 50 || essay["word_limit_max"] != 200 ||
		essay["word_count"] != true || essay["spell_check"] != true || essay["rce"] != false {
		t.Errorf("essay data = %v", essay)
	}
	if got := entry(f, 7)["interaction_data"]; !reflect.DeepEqual(got, map[string]any{"files_count": 3, "restrict_count": true}) {
		t.Errorf("upload data = %v", got)
	}

	// A question file's first --- block is its first question's.
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "q.question.md"), []byte("---\nscoring: all-or-nothing\n---\n1.  q\n[*] a\n[ ] b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := render.New(root, render.Config{}, render.Course{})
	q, err := Parse([]byte("Quiz title: Q\nInclude: q.question.md\n"))
	if err != nil {
		t.Fatal(err)
	}
	f, err = Build(q, r)
	if err != nil || f.Items[0].Entry["scoring_algorithm"] != "AllOrNothing" {
		t.Errorf("question file settings: %v, %v", err, f.Items)
	}
}

func TestDefaultTitle(t *testing.T) {
	for text, want := range map[string]string{
		"Explain [the cache](/courses/1/pages/caches).":   "Explain the cache.",
		"See ![a diagram](img/x.png) and `code` **here**": "See a diagram and code here",
		"[[64]] bytes per line":                           "64 bytes per line",
		"":                                                "Question",
	} {
		if got := defaultTitle(text); got != want {
			t.Errorf("defaultTitle(%q) = %q, want %q", text, got, want)
		}
	}
}

// A question file's ./ links are relative to it, not to the quiz.
func TestIncludedQuestionLinks(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bank", "caches"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bank", "caches", "q.question.md"), []byte("1.  See ![x](./fig.png).\n____\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, _ := render.New(root, render.Config{}, render.Course{})
	var asked []string
	quizR := r.In("modules/week-1", func(p string, image bool) (string, bool, error) {
		asked = append(asked, p)
		return "/courses/1/files/3/preview", true, nil
	})
	q, err := Parse([]byte("Quiz title: Q\n1.  Own ![y](./own.png)\n____\n\nInclude: bank/caches/q.question.md\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Build(q, quizR); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(asked) != "[modules/week-1/own.png bank/caches/fig.png]" {
		t.Errorf("resolved %v", asked)
	}
}

func TestOutcomesFrontMatter(t *testing.T) {
	for front, want := range map[string]string{
		"outcomes: [co1, co2]": "[co1 co2]",
		"outcomes: co1, co2":   "[co1 co2]",
	} {
		f := build(t, "---\ntitle: Q\n"+front+"\n---\n1.  Why?\n____\n")
		if fmt.Sprint(f.Outcomes) != want {
			t.Errorf("%s: outcomes %v", front, f.Outcomes)
		}
		text, err := Convert(f)
		if err != nil || !strings.Contains(string(text), "outcomes:\n    - co1\n    - co2\n") {
			t.Errorf("converted:\n%s", text)
		}
	}
}
