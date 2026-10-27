package qti

import (
	"regexp"
	"strings"
	"testing"

	"cdol-infra-canvas/internal/newquiz"
)

func TestExport12EveryType(t *testing.T) {
	src := strings.Replace(sample, "---\ntitle: Caches\n---\n", "---\ntitle: Caches\n---\nShuffle answers: true\n", 1) + `
---
answer_points: {b: 0.5}
shuffle: false
---
14. Which is closest?
*a) L1
b)  L2

---
max_words: 100
spell_check: true
---
15. Explain [the cache](/courses/1/pages/caches).
____

---
shuffle: true
---
16. Match.
Match: a -> x
Match: b -> y

17. Exactly?
=   42
`
	p := exportWith(t, Export12, src)
	if len(p.Files) != 3 {
		t.Fatalf("files: %d", len(p.Files))
	}
	for name, data := range p.Files {
		wellFormed(t, name, data)
	}
	id := hashID("Caches")
	doc := string(p.Files[id+"/"+id+".xml"])
	if doc == "" {
		t.Fatalf("no assessment at %s/%s.xml", id, id)
	}
	items := regexp.MustCompile(`(?s)<item .*?</item>`).FindAllString(doc, -1)
	if len(items) != 17 {
		t.Fatalf("%d items", len(items))
	}
	for n, wants := range map[int][]string{
		1: {"<fieldentry>multiple_choice_question</fieldentry>", `<render_choice shuffle="Yes">`, `<displayfeedback feedbacktype="Response" linkrefid="`,
			`<itemfeedback ident="correct_fb">`, `<itemfeedback ident="general_fb">`, `<itemfeedback ident="general_incorrect_fb">`, `<setvar action="Set" varname="SCORE">100</setvar>`},
		2:  {"true_false_question", `<varequal respident="response1">false_choice</varequal>`},
		3:  {"multiple_answers_question", "<fieldentry>PartialScore</fieldentry>", `rcardinality="Multiple"`, "<not>"},
		4:  {"numerical_question", `<varequal respident="response1" margintype="absolute" margin="0.5">6</varequal>`, `<vargte respident="response1">5.5</vargte>`, `<varlte respident="response1">6.5</varlte>`},
		5:  {`precisiontype="significantDigits" precision="4">0.028695</varequal>`, `<vargt respident="response1">0.02869</vargt>`, `<varlte respident="response1">0.0287</varlte>`},
		6:  {`<vargte respident="response1">2</vargte>`, `<varlte respident="response1">8</varlte>`},
		7:  {"fill_in_multiple_blanks_question", `answer_type="dropdown"`, `levenshtein_distance="2" ignore_case="true"`, `scoring_algorithm="TextContainsAnswer"`, `<setvar action="Add" varname="SCORE">25.00</setvar>`},
		8:  {"essay_question", "<fieldentry>They take more bus cycles.</fieldentry>", `rce="Yes" word_count="No" spell_check="No" word_limit_enabled="No"`},
		9:  {"file_upload_question"},
		10: {"calculated_question", `<answer_tolerance margin_type="percent">1%</answer_tolerance>`, `<formulas decimal_places="4" scientific_notation="false">`, "<formula>1 / (1 - F + F / n)</formula>", `<var name="F" scale="2">`, "<var_set ident="},
		11: {"matching_question", "<fieldentry>PartialDeep</fieldentry>", `ident="distractor_0"`, `<setvar action="Add" varname="SCORE">50.00</setvar>`},
		12: {"categorization_question", "<fieldentry>all_or_nothing</fieldentry>", `rcardinality="Multiple"`},
		13: {"ordering_question", `rcardinality="Ordered"`, `<material position="top">`, `<ims_render_object shuffle="No">`, `varname="ORDERSCORE"`},
		14: {`<render_choice shuffle="No">`, `correctanswer="Yes"`, `<setvar action="Set" varname="SCORE">0.5</setvar>`},
		16: {`<render_choice shuffle="Yes">`},
		17: {`<varequal respident="response1">42</varequal>`, `<vargte respident="response1">42</vargte>`, `<varlte respident="response1">42</varlte>`},
		15: {`spell_check="Yes" word_limit_enabled="Yes" word_limit_max="100"`, `href="https://canvas.example.edu/courses/1/pages/caches"`},
	} {
		for _, want := range wants {
			if !strings.Contains(items[n-1], want) {
				t.Errorf("item %d lacks %s:\n%s", n, want, items[n-1])
			}
		}
	}
	if strings.Contains(items[6], `id="blank_`) || !regexp.MustCompile(`Lines are \[[0-9a-f-]+\] bytes`).MatchString(items[6]) {
		t.Errorf("blanks were not written as [id]:\n%s", items[6])
	}
	meta := string(p.Files[id+"/assessment_meta.xml"])
	for _, want := range []string{"<title>Caches</title>", "<shuffle_answers>true</shuffle_answers>", "<quiz_identifierref>" + id + "</quiz_identifierref>", "Answer &lt;b&gt;every&lt;/b&gt; question."} {
		if !strings.Contains(meta, want) {
			t.Errorf("meta lacks %s:\n%s", want, meta)
		}
	}
	m := string(p.Files["imsmanifest.xml"])
	if !strings.Contains(m, `<resource identifier="`+id+`" type="imsqti_xmlv1p2">`) || !strings.Contains(m, `<dependency identifierref="`+id+`_meta"/>`) {
		t.Errorf("manifest:\n%s", m)
	}
	if len(p.Warnings) != 0 {
		t.Errorf("warnings = %q", p.Warnings)
	}
}

func TestExport12StimulusAndWarnings(t *testing.T) {
	f := newquiz.File{Title: "Q", Items: []newquiz.Item{
		{EntryType: "BankEntry", Entry: map[string]any{}},
		{EntryType: "Stimulus", Entry: map[string]any{"title": "Passage", "body": "<p>Read this.</p>"}},
		{EntryType: "Item", PointsPossible: 1, Entry: map[string]any{"interaction_type_slug": "hot-spot", "item_body": "<p>Click.</p>"}},
		{EntryType: "Item", PointsPossible: 1, Entry: map[string]any{"interaction_type_slug": "file-upload", "item_body": "<p>Upload.</p>",
			"interaction_data": map[string]any{"files_count": 2, "restrict_count": true}, "properties": map[string]any{"allowed_types": "pdf", "restrict_types": true}}},
	}}
	p, err := Export12(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) != 4 || !strings.Contains(p.Warnings[0], "item bank") || !strings.Contains(p.Warnings[1], "hot-spot") {
		t.Errorf("warnings = %q", p.Warnings)
	}
	id := hashID("Q")
	if doc := string(p.Files[id+"/"+id+".xml"]); !strings.Contains(doc, "text_only_question") || strings.Count(doc, "<item ") != 2 ||
		!strings.Contains(doc, "<material>\n            <mattext texttype=\"text/html\">&lt;p&gt;Read this.") {
		t.Errorf("assessment:\n%s", doc)
	}
	if _, err := Export12(newquiz.File{Title: "Q"}, Options{}); err == nil {
		t.Error("an empty quiz exported")
	}
}

func TestPlainNumber(t *testing.T) {
	for in, want := range map[string]string{"9.41*10^0": "9.41", "1.23*10^1": "12.3", "5*10^-3": "0.005", "4.1916": "4.1916"} {
		if got := plainNumber(in); got != want {
			t.Errorf("plainNumber(%q) = %q, want %q", in, got, want)
		}
	}
}
