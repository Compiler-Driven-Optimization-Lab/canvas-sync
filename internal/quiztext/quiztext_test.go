package quiztext

import (
	"encoding/json"
	"math"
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

func TestExtensionsAndExport(t *testing.T) {
	q, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	err = Strict(q)
	if err == nil {
		t.Fatal("sample uses extensions but Strict passed")
	}
	for _, want := range []string{"numerical answer 1.345 sig 4", "fill in multiple blanks", "Formula: line", "Var: line", "Answers: line"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Strict error lacks %q:\n%v", want, err)
		}
	}

	plain := "---\ntitle: Plain\n---\n1.  What is 2+3?\na)  6\n*b) 5\n\n2.  Explain.\n____\n"
	out, err := Text2qti([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	if want := "Quiz title: Plain\n1.  What is 2+3?\na)  6\n*b) 5\n\n2.  Explain.\n____\n"; string(out) != want {
		t.Errorf("export:\n%s", out)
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
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("%s: no error", name)
		}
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
	r := renderer(t)
	f := build(t, sample)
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
