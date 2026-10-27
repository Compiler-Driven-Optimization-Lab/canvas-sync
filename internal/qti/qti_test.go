package qti

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/quiztext"
	"cdol-infra-canvas/internal/render"
)

// sample uses every question type the text format has.
const sample = `---
title: Caches
---
Quiz description: Answer <b>every</b> question.

Title: Levels
1.  Which level is closest to the core?
...  Think about latency.
*a) L1
...  Right, L1 is per core.
b)  DRAM
+   Well done.
-   Look again.

2.  DRAM keeps its contents without power.
a)  True
*b) False

3.  Which are caches?
[*] L1D
[ ] TLB
[*] L2

4.  AMAT in ns?
=   6 +- 0.5

5.  Miss rate?
=   0.028695 sig 4

6.  How many cores?
=   [2, 8]

7.  Lines are [[64]] bytes, the policy is [[select: *LRU | FIFO]],
    the file is [[~2: config.py]] and the output [[contains: hits]].

8.  Why are larger lines slower to fill?
____
!   They take more bus cycles.

9.  Upload your patch.
^^^^

Title: Amdahl
10. What is the speedup when F=` + "`F`" + ` and n=` + "`n`" + `?
Formula: 1 / (1 - F + F / n)
Var: F [0, 1] 2
Var: n [1, 100] 0
Answers: 5 +- 1%

11. Match each level to its latency.
Match: L1 -> 1 ns
Match: DRAM -> 100 ns
Distractor: 1 s

12. Classify each component.
Category: Hardware
    TLB
Category: Software
    Scheduler
Distractor: Coffee

13. Order from fastest to slowest.
Top label: Fastest
1)  L1
2)  DRAM
`

func export(t *testing.T, src string) *Package {
	t.Helper()
	return exportWith(t, Export, src)
}

func exportWith(t *testing.T, export func(newquiz.File, Options) (*Package, error), src string) *Package {
	t.Helper()
	r, err := render.New(t.TempDir(), render.Config{Styles: map[string]string{"p": "margin: 0"}}, render.Course{BaseURL: "https://canvas.example.edu", ID: "1"})
	if err != nil {
		t.Fatal(err)
	}
	data, err := quiztext.Compile([]byte(src), r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := newquiz.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := export(f, Options{BaseURL: "https://canvas.example.edu"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func wellFormed(t *testing.T, name string, data []byte) {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(data))
	for {
		_, err := d.Token()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatalf("%s is not well-formed: %v\n%s", name, err, data)
		}
	}
}

func TestExportEveryType(t *testing.T) {
	p := export(t, sample)
	if len(p.Files) != 15 { // manifest, test, 13 items
		t.Fatalf("files: %d", len(p.Files))
	}
	for name, data := range p.Files {
		wellFormed(t, name, data)
		if strings.Contains(string(data), "style=") {
			t.Errorf("%s keeps a style attribute, which QTI 2.1 does not allow", name)
		}
	}
	item := func(n string) string { return string(p.Files["items/item-"+n+".xml"]) }
	for n, wants := range map[string][]string{
		"1": {`<choiceInteraction responseIdentifier="RESPONSE" shuffle="false" maxChoices="1">`, `<modalFeedback outcomeIdentifier="FEEDBACK" showHide="show" identifier="general">`,
			`identifier="correct"`, `identifier="incorrect"`, `<gte>`, `<value>1</value>`},
		"2": {`<simpleChoice identifier="true">True</simpleChoice>`, "<value>false</value>"},
		"3": {`maxChoices="0"`, `cardinality="multiple"`, `<mapping lowerBound="0" upperBound="1" defaultValue="0">`, `mappedValue="0.5"`, `mappedValue="-0.5"`, `<mapResponse identifier="RESPONSE"/>`},
		"4": {`<equal toleranceMode="absolute" tolerance="0.5 0.5">`, `<correctResponse>`},
		"5": {`<equalRounded roundingMode="significantFigures" figures="4">`},
		"6": {`<gte>`, `<lte>`, "<value>5</value>"},
		"7": {`<textEntryInteraction responseIdentifier="RESPONSE_1"`, `<inlineChoiceInteraction responseIdentifier="RESPONSE_2" shuffle="false">`,
			`<inlineChoice identifier="LRU">LRU</inlineChoice>`, `<stringMatch caseSensitive="false">`, `pattern=".*[hH][iI][tT][sS].*"`, "0.25"},
		"8": {`<rubricBlock view="scorer">`, `<extendedTextInteraction`, "bus cycles"},
		"9": {`baseType="file"`, `<uploadInteraction responseIdentifier="RESPONSE"/>`},
		"10": {`<templateDeclaration identifier="F"`, `<randomFloat min="0.00" max="1.00"/>`, `<randomInteger min="1" max="100"/>`,
			`<printedVariable identifier="F"/>`, `<setCorrectResponse identifier="RESPONSE">`, `<equal toleranceMode="relative" tolerance="1 1">`},
		"11": {`baseType="directedPair"`, `<value>prompt_2 answer_3</value>`, `<simpleAssociableChoice identifier="answer_2" matchMax="2">1 s</simpleAssociableChoice>`,
			`mappedValue="0.5"`, `<mapResponse identifier="RESPONSE"/>`},
		"12": {`<matchInteraction responseIdentifier="RESPONSE" shuffle="true" maxAssociations="3">`, `matchMax="0">Software</simpleAssociableChoice>`, `<match>`},
		"13": {`cardinality="ordered"`, `<orderInteraction responseIdentifier="RESPONSE" shuffle="true">`, `<prompt>Top: Fastest.</prompt>`},
	} {
		for _, want := range wants {
			if !strings.Contains(item(n), want) {
				t.Errorf("item %s lacks %s:\n%s", n, want, item(n))
			}
		}
	}
	if !strings.Contains(item("7"), "<textEntryInteraction") || strings.Contains(item("7"), `id="blank_`) {
		t.Errorf("blanks were not replaced:\n%s", item("7"))
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "edit distance of 2") {
		t.Errorf("warnings = %q", p.Warnings)
	}
	test := string(p.Files["assessment.xml"])
	for _, want := range []string{`<rubricBlock view="candidate"><div><p>Answer <b>every</b> question.</p></div></rubricBlock>`, `<assessmentItemRef identifier="item-10" href="items/item-10.xml">`,
		`<weight identifier="WEIGHT" value="1"/>`, `visible="false"`} {
		if !strings.Contains(test, want) {
			t.Errorf("test lacks %s:\n%s", want, test)
		}
	}
	m := string(p.Files["imsmanifest.xml"])
	if !strings.Contains(m, `type="imsqti_test_xmlv2p1"`) || strings.Count(m, `type="imsqti_item_xmlv2p1"`) != 13 ||
		!strings.Contains(m, `<interactionType>textEntryInteraction</interactionType>`) ||
		strings.Count(m, `<interactionType>orderInteraction</interactionType>`) != 2 ||
		strings.Count(m, `<qtiMetadata xmlns="http://www.imsglobal.org/xsd/imsqti_v2p1">`) != 1 {
		t.Errorf("manifest:\n%s", m)
	}

	var buf bytes.Buffer
	if err := p.Zip(&buf); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(z.File) != 15 || z.File[0].Name != "imsmanifest.xml" {
		t.Errorf("zip: %v, %d files", err, len(z.File))
	}
}

func TestExportVaryPoints(t *testing.T) {
	p := export(t, "Quiz title: Q\n---\nanswer_points: {b: 1}\n---\nPoints: 2\n1.  Pick.\n*a) right\nb)  close\nc)  wrong\n")
	item := string(p.Files["items/item-1.xml"])
	for _, want := range []string{`<mapping defaultValue="0">`, `mappedValue="2"/>`, `mappedValue="1"/>`, `mappedValue="0"/>`, `<mapResponse identifier="RESPONSE"/>`} {
		if !strings.Contains(item, want) {
			t.Errorf("item lacks %s:\n%s", want, item)
		}
	}
}

func TestExportSkipsBankEntries(t *testing.T) {
	f := newquiz.File{Title: "Q", Items: []newquiz.Item{
		{EntryType: "BankEntry", Entry: map[string]any{}},
		{EntryType: "Stimulus", Entry: map[string]any{"title": "Passage", "body": "<p>Read this.</p>"}},
	}}
	p, err := Export(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "item bank") {
		t.Errorf("warnings = %q", p.Warnings)
	}
	if got := string(p.Files["items/item-1.xml"]); !strings.Contains(got, "<p>Read this.</p>") || strings.Contains(got, "responseDeclaration") {
		t.Errorf("stimulus item:\n%s", got)
	}
	if _, err := Export(newquiz.File{Title: "Q"}, Options{}); err == nil {
		t.Error("an empty quiz exported")
	}
}

func TestConvertHTML(t *testing.T) {
	var warnings []string
	c := &converter{base: mustURL(t, "https://canvas.example.edu/"), warnings: &warnings}
	for in, want := range map[string]string{
		`<p style="color: red" id="x" data-a="1">Hi <u>there</u></p>`:                         `<p>Hi there</p>`,
		`<span><p>one</p><p>two</p></span>`:                                                   `<span>one two </span>`,
		`<img src="/courses/1/files/2/preview">`:                                              `<img src="https://canvas.example.edu/courses/1/files/2/preview" alt=""/>`,
		`<img alt="no source">`:                                                               ``,
		`<blockquote>quoted</blockquote>`:                                                     `<div>quoted</div>`,
		`<ul>loose<li>item</li></ul>`:                                                         `<ul><li>loose</li><li>item</li></ul>`,
		`<table><tbody><tr><td>b</td></tr></tbody><tfoot><tr><td>f</td></tr></tfoot></table>`: `<table><tfoot><tr><td>f</td></tr></tfoot><tbody><tr><td>b</td></tr></tbody></table>`,
		`<p>a<iframe src="x"></iframe>b</p>`:                                                  `<p>ab</p>`,
		`<p>x &lt; y &amp; z</p>`:                                                             `<p>x &lt; y &amp; z</p>`,
	} {
		if got := c.convert(in); got != want {
			t.Errorf("convert(%q) = %q, want %q", in, got, want)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "<iframe>") {
		t.Errorf("warnings = %q", warnings)
	}
}

func TestXSDPattern(t *testing.T) {
	for in, want := range map[string]string{
		`\ *n\ *\/\ *\(\ *n\ *\+\ *1\ *\)\ *`: `.* *n */ *\( *n *\+ *1 *\) *.*`,
		`^\s*(?:yes|y)\s*$`:                   `\s*(yes|y)\s*`,
		`^[^0-9]+\d$`:                         `[^0-9]+\d`,
		`cost\$`:                              `.*cost\$.*`,
	} {
		got, err := xsdPattern(in)
		if err != nil || got != want {
			t.Errorf("xsdPattern(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`\bword\b`, `(?i)yes`, `a+?`, `(a)\1`, `a^b`} {
		if got, err := xsdPattern(in); err == nil {
			t.Errorf("xsdPattern(%q) = %q, want an error", in, got)
		}
	}
}

func TestSolutionRounding(t *testing.T) {
	for _, tc := range []struct {
		outputs []string
		mode    string
		figures int
	}{
		{[]string{"9.41*10^0", "1.23*10^1"}, "significantFigures", 3},
		{[]string{"0.00*10^0"}, "significantFigures", 3},
		{[]string{"5.5", "1.2345", "7"}, "decimalPlaces", 4},
	} {
		var sols []any
		for _, o := range tc.outputs {
			sols = append(sols, map[string]any{"output": o})
		}
		mode, figures, ok := solutionRounding(sols)
		if !ok || mode != tc.mode || figures != tc.figures {
			t.Errorf("%v: %s %d %t", tc.outputs, mode, figures, ok)
		}
	}
	if _, _, ok := solutionRounding(nil); ok {
		t.Error("no solutions gave a rounding")
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
