// Package quiztext reads quizzes written in the plain-text format of
// text2qti (https://github.com/gpoore/text2qti) and compiles them to New
// Quizzes files (package newquiz), so questions are written as content and
// the item structure, IDs and HTML are generated.
//
// The format is text2qti's, with these extensions, which text2qti itself
// does not accept (see Quiz.Extensions and canvas-sync quiz check --text2qti):
//
//   - YAML front matter with the quiz's Canvas settings
//   - fill in multiple blanks: [[answer]] in question text, with
//     [[~2: answer]] (within an edit distance), [[contains: answer]],
//     [[regex: pattern]] and [[select: *right | wrong]] (a dropdown)
//   - formula questions: Formula:, Var: and Answers: lines
//   - Id: before a question or text region, naming the Canvas item it is;
//     text regions become stimuli, which must already exist in Canvas
//   - file types for uploads (^^^^ pdf, zip) and several numerical answers
//   - numerical answers to significant digits or decimal places
//     (= 1.345 sig 4, = 1.35 dp 2) and exact decimals (= 1.5)
//   - matching (Match: prompt -> answer), categorization (Category: with
//     its items indented below) and ordering (1), 2), ... in order)
//     questions, with Distractor: lines for wrong answers or items
//   - a --- block of YAML before a question, setting its options
//     (see Settings)
//   - Include: lines naming question files (name.question.md) by their path
//     from the repository root, whose questions take the line's place
//   - ```item blocks holding a New Quizzes item verbatim, for questions the
//     format cannot express and for stimuli and bank entries
package quiztext

import (
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/newquiz"
	"cdol-infra-canvas/internal/resource"
)

type Quiz struct {
	Front       map[string]any // YAML front matter; nil without
	Title       string         // Quiz title:
	Description string         // Quiz description:, Markdown
	Options     map[string]bool
	Questions   []*Question
	// Extensions lists every use of syntax that text2qti lacks.
	Extensions []Extension
}

type Extension struct {
	Line int
	What string
}

// Question types.
const (
	Choice   = "choice"
	Multi    = "multi-answer"
	Short    = "short-answer"
	Numeric  = "numeric"
	Essay    = "essay"
	Upload   = "file-upload"
	Formula  = "formula"
	Fill     = "fill-blanks"
	Matching = "matching"
	Category = "categorization"
	Ordering = "ordering"
	Verbatim = "item"
	Stimulus = "stimulus" // a text region
	Include  = "include"  // an Include: line, before Build replaces it
)

type Question struct {
	Line   int
	ID     string // Id:, the Canvas item; required for stimuli
	Title  string
	Points float64
	Text   string // Markdown
	Type   string

	Choices []*Answer // Choice and Multi
	Answers []string  // Short
	Numeric []*NumericAnswer
	Types   string // Upload: allowed file types, comma-separated
	Formula *FormulaAnswer
	Item    *newquiz.Item // Verbatim

	Matches     []Match   // Matching
	Categories  []*Group  // Category
	Distractors []string  // Matching answers or Category items that are wrong
	Order       []string  // Ordering: the choices in order, Markdown
	Labels      [2]string // Ordering: the top and bottom labels
	Settings    *Settings // from a --- block; nil without
	Path        string    // Include: the question file, from the repository root
	File        string    // the question file this came from; empty for the quiz's own

	Feedback  string // ... after the question text
	Correct   string // +
	Incorrect string // -
	Solution  string // !; an essay's grader notes
}

// Match pairs a matching question's prompt with its answer, both plain
// text.
type Match struct {
	Prompt, Answer string
}

// Group is a category and the items that belong in it, plain text.
type Group struct {
	Name  string
	Items []string
}

type Answer struct {
	Text     string
	Correct  bool
	Feedback string
}

// NumericAnswer mirrors a New Quizzes numeric scoring value.
type NumericAnswer struct {
	Type          string // exactResponse, marginOfError, withinARange, preciseResponse
	Value         string
	Margin        string
	MarginType    string // absolute, percent
	Start, End    string
	Precision     string
	PrecisionType string // significantDigits, decimalPlaces
}

type FormulaAnswer struct {
	Expr       string
	Vars       []Var
	Count      int
	Margin     string
	MarginType string // absolute, percent; empty for exact answers
	Scientific bool
}

type Var struct {
	Name      string
	Min, Max  float64
	Precision int
}

type mode int

const (
	single    mode = iota // the rest of the line
	paragraph             // one paragraph, wrapped lines indented at least two spaces
	multiPara             // paragraphs indented to the text's start
	noContent             // nothing after the marker
)

type pattern struct {
	name string
	re   *regexp.Regexp
	mode mode
	ext  bool
}

func pat(name, re string, m mode) pattern {
	if m == noContent {
		return pattern{name: name, re: regexp.MustCompile(`^(?:` + re + `)[ \t]*$`), mode: m}
	}
	return pattern{name: name, re: regexp.MustCompile(`^(?:` + re + `)[ \t]+`), mode: m}
}

func ext(p pattern) pattern {
	p.ext = true
	return p
}

// patterns follow text2qti's start_patterns, in its order.
var patterns = []pattern{
	pat("question", `\d+\.`, multiPara),
	pat("mctf_correct", `\*[a-zA-Z]\)`, multiPara),
	pat("mctf_incorrect", `[a-zA-Z]\)`, multiPara),
	pat("multans_correct", `\[\*\]`, multiPara),
	pat("multans_incorrect", `\[ ?\]`, multiPara),
	pat("shortans", `\*`, single),
	pat("feedback", `\.\.\.`, multiPara),
	pat("correct_feedback", `\+`, multiPara),
	pat("incorrect_feedback", `-`, multiPara),
	pat("solution", `!`, multiPara),
	pat("essay", `___+`, noContent),
	pat("upload", `\^\^\^+`, noContent),
	ext(pat("upload_types", `\^\^\^+`, single)),
	pat("numerical", `=`, single),
	pat("question_title", `[Tt]itle:`, paragraph),
	pat("question_points", `[Pp]oints:`, single),
	ext(pat("item_id", `[Ii]d:`, single)),
	pat("text_title", `[Tt]ext [Tt]itle:`, paragraph),
	pat("text", `[Tt]ext:`, multiPara),
	pat("quiz_title", `[Qq]uiz [Tt]itle:`, paragraph),
	pat("quiz_description", `[Qq]uiz description:`, multiPara),
	pat("start_group", `GROUP`, noContent),
	pat("end_group", `END_GROUP`, noContent),
	pat("group_pick", `[Pp]ick:`, single),
	pat("group_points", `[Pp]oints per question:`, single),
	pat("shuffle answers", `[Ss]huffle answers:`, single),
	pat("show correct answers", `[Ss]how correct answers:`, single),
	pat("one question at a time", `[Oo]ne question at a time:`, single),
	pat("can't go back", `[Cc]an't go back:`, single),
	ext(pat("formula", `[Ff]ormula:`, single)),
	ext(pat("var", `[Vv]ar:`, single)),
	ext(pat("answers", `[Aa]nswers:`, single)),
	ext(pat("match", `[Mm]atch:`, single)),
	ext(pat("category", `[Cc]ategory:`, single)),
	ext(pat("distractor", `[Dd]istractor:`, single)),
	ext(pat("order", `\d+\)`, multiPara)),
	ext(pat("top_label", `[Tt]op label:`, single)),
	ext(pat("bottom_label", `[Bb]ottom label:`, single)),
	ext(pat("include", `[Ii]nclude:`, single)),
}

var extLabels = map[string]string{
	"formula":      "Formula: line",
	"var":          "Var: line",
	"answers":      "Answers: line",
	"upload_types": "file types after ^^^^",
	"item_id":      "Id: line",
	"match":        "matching question",
	"category":     "categorization question",
	"distractor":   "Distractor: line",
	"order":        "ordering question",
	"top_label":    "Top label: line",
	"bottom_label": "Bottom label: line",
	"include":      "Include: line",
}

var quizOptions = []string{"shuffle answers", "show correct answers", "one question at a time", "can't go back"}

// Parse reads a text quiz.
func Parse(src []byte) (*Quiz, error) {
	return parse(src, true)
}

// parse reads a text quiz, or with front false a question file, where a
// --- block on the first line is the first question's settings.
func parse(src []byte, front bool) (*Quiz, error) {
	text := strings.ReplaceAll(strings.TrimPrefix(string(src), "\uFEFF"), "\r\n", "\n")
	q := &Quiz{Options: map[string]bool{}}
	p := &parser{quiz: q}

	lines := strings.Split(text, "\n")
	first := 0
	if front && len(lines) > 0 && isFence(lines[0]) {
		end := -1
		for i := 1; i < len(lines); i++ {
			if isFence(lines[i]) {
				end = i
				break
			}
		}
		if end < 0 {
			return nil, errors.New("unterminated front matter")
		}
		var node yaml.Node
		if err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &node); err != nil {
			return nil, fmt.Errorf("front matter: %w", err)
		}
		front, err := resource.Plain(&node)
		if err != nil {
			return nil, fmt.Errorf("front matter: %w", err)
		}
		if q.Front, _ = front.(map[string]any); q.Front == nil {
			q.Front = map[string]any{}
		}
		q.Extensions = append(q.Extensions, Extension{1, "YAML front matter"})
		first = end + 1
	}

	if err := p.run(lines, first); err != nil {
		return nil, err
	}
	return q, nil
}

type parser struct {
	quiz     *Quiz
	q        *Question
	last     *Answer // the latest choice, which ... feedback follows
	title    string  // Title: for the next question
	points   string  // Points: for the next question
	id       string  // Id: for the next question or text region
	settings *Settings
	attrLine int
}

// Settings are a question's options, set in a --- block of YAML before it.
type Settings struct {
	// Scoring is "partial" (the default) or "all-or-nothing", for multiple
	// answers and matching questions.
	Scoring string `yaml:"scoring,omitempty"`
	// AnswerPoints gives multiple choice answers, by letter, the points
	// they are worth: the correct one the question's points unless given,
	// the others none.
	AnswerPoints map[string]float64 `yaml:"answer_points,omitempty"`
	// Shuffle shuffles the choices of a multiple choice, multiple answers
	// or fill-in-the-blank dropdown question, or the prompts or items of a
	// matching or categorization question, for each student. Unset, the
	// quiz's Shuffle answers option decides.
	Shuffle *bool `yaml:"shuffle,omitempty"`
	// Essay options: a word limit, a word count shown as students type,
	// spell checking and the rich content editor (on unless set false).
	MinWords   int   `yaml:"min_words,omitempty"`
	MaxWords   int   `yaml:"max_words,omitempty"`
	WordCount  bool  `yaml:"word_count,omitempty"`
	SpellCheck bool  `yaml:"spell_check,omitempty"`
	RichText   *bool `yaml:"rich_text,omitempty"`
	// MaxFiles limits how many files a file upload question accepts.
	MaxFiles int `yaml:"max_files,omitempty"`
}

func (s *Settings) empty() bool {
	return s == nil || reflect.ValueOf(*s).IsZero()
}

// shuffle is whether a question shuffles, given the quiz's option.
func (s *Settings) shuffle(quiz bool) bool {
	if s == nil || s.Shuffle == nil {
		return quiz
	}
	return *s.Shuffle
}

func isFence(line string) bool {
	return strings.TrimRight(line, " \t") == "---"
}

// settingsBlock reads a --- block of question settings starting at line i.
func (p *parser) settingsBlock(lines []string, i int) (int, error) {
	num := i + 1
	j := i + 1
	for j < len(lines) && !isFence(lines[j]) {
		j++
	}
	if j == len(lines) {
		return 0, &lineError{num, errors.New("unterminated --- block")}
	}
	if p.settings != nil {
		return 0, &lineError{num, errors.New("a question has one --- block")}
	}
	var set Settings
	dec := yaml.NewDecoder(strings.NewReader(strings.Join(lines[i+1:j], "\n")))
	dec.KnownFields(true)
	if err := dec.Decode(&set); err != nil && !errors.Is(err, io.EOF) {
		return 0, &lineError{num, fmt.Errorf("question settings (%s): %w", strings.Join(settingKeys, ", "), err)}
	}
	p.settings, p.attrLine = &set, num
	p.quiz.Extensions = append(p.quiz.Extensions, Extension{num, "--- block of question settings"})
	return j + 1, nil
}

type lineError struct {
	line int
	err  error
}

func (e *lineError) Error() string { return fmt.Sprintf("line %d: %v", e.line, e.err) }

func (p *parser) run(lines []string, first int) error {
	for i := first; i < len(lines); {
		line, num := lines[i], i+1
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "" || strings.HasPrefix(line, "%"):
			i++
			continue
		case strings.TrimRight(line, " \t") == "COMMENT":
			j := i + 1
			for j < len(lines) && strings.TrimSpace(lines[j]) != "END_COMMENT" {
				j++
			}
			if j == len(lines) {
				return &lineError{num, errors.New("COMMENT without END_COMMENT")}
			}
			i = j + 1
			continue
		case isFence(line):
			next, err := p.settingsBlock(lines, i)
			if err != nil {
				return err
			}
			i = next
			continue
		case strings.HasPrefix(line, "```"):
			next, err := p.fence(lines, i)
			if err != nil {
				return err
			}
			i = next
			continue
		}

		matched := false
		for _, pt := range patterns {
			loc := pt.re.FindStringIndex(line)
			if loc == nil {
				continue
			}
			matched = true
			text := strings.TrimSpace(line[loc[1]:])
			next := i + 1
			switch pt.mode {
			case multiPara:
				text, next = gather(lines, i, width(line[:loc[1]]), true)
			case paragraph:
				text, next = gatherTitle(lines, i, text)
			}
			var items []string
			if pt.name == "category" {
				items, next = indented(lines, i+1)
			}
			if pt.ext {
				p.quiz.Extensions = append(p.quiz.Extensions, Extension{num, extLabels[pt.name]})
			}
			if err := p.apply(pt.name, text, num); err != nil {
				return &lineError{num, err}
			}
			switch pt.name {
			case "category":
				g := p.q.Categories[len(p.q.Categories)-1]
				g.Items = items
			case "order":
				n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(line[:loc[1]]), ")"))
				if want := len(p.q.Order); n != want {
					return &lineError{num, fmt.Errorf("number ordering choices 1), 2), ... in their order; expected %d)", want)}
				}
			}
			i = next
			break
		}
		if !matched {
			return &lineError{num, fmt.Errorf("unrecognized line %q", line)}
		}
	}
	if err := p.finish(len(lines)); err != nil {
		return err
	}
	if p.title != "" || p.points != "" || p.id != "" || p.settings != nil {
		return &lineError{p.attrLine, errors.New("Title:, Points:, Id: and --- blocks must come before a question")}
	}
	return nil
}

// indented reads the non-blank lines from i that are indented, trimmed,
// such as a category's items. It returns them and the index of the next
// line.
func indented(lines []string, i int) ([]string, int) {
	var out []string
	for ; i < len(lines); i++ {
		line := lines[i]
		if strings.TrimSpace(line) == "" || (line[0] != ' ' && line[0] != '\t') {
			break
		}
		out = append(out, strings.TrimSpace(line))
	}
	return out, i
}

// fence reads a ```item block holding a verbatim New Quizzes item.
func (p *parser) fence(lines []string, i int) (int, error) {
	line, num := lines[i], i+1
	delim := line[:len(line)-len(strings.TrimLeft(line, "`"))]
	if info := strings.TrimSpace(line[len(delim):]); info != "item" {
		return 0, &lineError{num, fmt.Errorf("code blocks at the start of a line must be ```item blocks; indent code that belongs to a question (text2qti's executable blocks are not supported)")}
	}
	j := i + 1
	for j < len(lines) && strings.TrimRight(lines[j], " \t") != delim {
		j++
	}
	if j == len(lines) {
		return 0, &lineError{num, errors.New("unterminated ```item block")}
	}
	var item newquiz.Item
	dec := yaml.NewDecoder(strings.NewReader(strings.Join(lines[i+1:j], "\n")))
	dec.KnownFields(true)
	if err := dec.Decode(&item); err != nil {
		return 0, &lineError{num, fmt.Errorf("item block: %w", err)}
	}
	if err := p.start(num, ""); err != nil {
		return 0, &lineError{num, err}
	}
	p.q.Type, p.q.Item = Verbatim, &item
	p.quiz.Extensions = append(p.quiz.Extensions, Extension{num, "```item block"})
	return j + 1, nil
}

func (p *parser) apply(name, text string, line int) error {
	q := p.q
	needQ := func() error {
		if q == nil {
			return errors.New("this must follow a question")
		}
		return nil
	}
	setType := func(t string) error {
		if err := needQ(); err != nil {
			return err
		}
		if q.Type != "" && q.Type != t {
			return fmt.Errorf("a %s question cannot also be %s", q.Type, t)
		}
		q.Type = t
		return nil
	}

	switch name {
	case "quiz_title":
		p.quiz.Title = text
	case "quiz_description":
		p.quiz.Description = text
	case "shuffle answers", "show correct answers", "one question at a time", "can't go back":
		v, err := strconv.ParseBool(text)
		if err != nil {
			return fmt.Errorf("%s: expected true or false", name)
		}
		p.quiz.Options[name] = v
	case "question_title":
		p.title, p.attrLine = text, line
	case "question_points":
		p.points, p.attrLine = text, line
	case "item_id":
		p.id, p.attrLine = text, line
	case "question":
		return p.start(line, text)
	case "mctf_correct", "mctf_incorrect":
		if err := setType(Choice); err != nil {
			return err
		}
		p.last = &Answer{Text: text, Correct: name == "mctf_correct"}
		q.Choices = append(q.Choices, p.last)
	case "multans_correct", "multans_incorrect":
		if err := setType(Multi); err != nil {
			return err
		}
		p.last = &Answer{Text: text, Correct: name == "multans_correct"}
		q.Choices = append(q.Choices, p.last)
	case "shortans":
		if err := setType(Short); err != nil {
			return err
		}
		q.Answers = append(q.Answers, text)
	case "feedback":
		if err := needQ(); err != nil {
			return err
		}
		if p.last != nil {
			p.last.Feedback = text
		} else {
			q.Feedback = text
		}
	case "correct_feedback":
		if err := needQ(); err != nil {
			return err
		}
		q.Correct = text
	case "incorrect_feedback":
		if err := needQ(); err != nil {
			return err
		}
		q.Incorrect = text
	case "solution":
		if err := needQ(); err != nil {
			return err
		}
		q.Solution = text
	case "essay":
		return setType(Essay)
	case "upload":
		return setType(Upload)
	case "upload_types":
		if err := setType(Upload); err != nil {
			return err
		}
		q.Types = strings.Join(strings.Fields(strings.ReplaceAll(text, ",", " ")), ",")
	case "numerical":
		if err := setType(Numeric); err != nil {
			return err
		}
		n, extended, err := parseNumeric(text)
		if err != nil {
			return err
		}
		if extended {
			p.quiz.Extensions = append(p.quiz.Extensions, Extension{line, "numerical answer " + text})
		}
		if len(q.Numeric) > 0 {
			p.quiz.Extensions = append(p.quiz.Extensions, Extension{line, "several numerical answers"})
		}
		q.Numeric = append(q.Numeric, n)
	case "formula":
		if err := setType(Formula); err != nil {
			return err
		}
		if _, err := parseExpr(text); err != nil {
			return fmt.Errorf("formula: %w", err)
		}
		p.formula().Expr = text
	case "var":
		if err := needQ(); err != nil {
			return err
		}
		v, err := parseVar(text)
		if err != nil {
			return err
		}
		f := p.formula()
		f.Vars = append(f.Vars, v)
	case "answers":
		if err := needQ(); err != nil {
			return err
		}
		return parseAnswers(text, p.formula())
	case "text_title":
		if err := p.start(line, ""); err != nil {
			return err
		}
		p.q.Type, p.q.Title = Stimulus, text
	case "text":
		if q == nil || q.Type != Stimulus || q.Text != "" {
			if err := p.start(line, ""); err != nil {
				return err
			}
			p.q.Type = Stimulus
		}
		p.q.Text = text
	case "match":
		if err := setType(Matching); err != nil {
			return err
		}
		prompt, answer, ok := strings.Cut(text, "->")
		prompt, answer = strings.TrimSpace(prompt), strings.TrimSpace(answer)
		if !ok || prompt == "" || answer == "" {
			return errors.New(`expected "Match: <prompt> -> <answer>"`)
		}
		q.Matches = append(q.Matches, Match{prompt, answer})
	case "category":
		if err := setType(Category); err != nil {
			return err
		}
		q.Categories = append(q.Categories, &Group{Name: text})
	case "distractor":
		if err := needQ(); err != nil {
			return err
		}
		q.Distractors = append(q.Distractors, text)
	case "order":
		if err := setType(Ordering); err != nil {
			return err
		}
		q.Order = append(q.Order, text)
	case "top_label", "bottom_label":
		if err := setType(Ordering); err != nil {
			return err
		}
		q.Labels[map[string]int{"top_label": 0, "bottom_label": 1}[name]] = text
	case "include":
		if p.title != "" || p.points != "" || p.id != "" || p.settings != nil {
			return errors.New("Title:, Points:, Id: and --- blocks belong in the question file, not before Include:")
		}
		if err := p.start(line, ""); err != nil {
			return err
		}
		p.q.Type, p.q.Path = Include, text
	case "start_group", "end_group", "group_pick", "group_points":
		return errors.New("question groups become item banks in New Quizzes, which the API cannot create; add the bank in Canvas")
	}
	return nil
}

func (p *parser) formula() *FormulaAnswer {
	if p.q.Formula == nil {
		p.q.Formula = &FormulaAnswer{Count: 10}
	}
	return p.q.Formula
}

// start finishes the current question and begins the next.
func (p *parser) start(line int, text string) error {
	if err := p.finish(line); err != nil {
		return err
	}
	q := &Question{Line: line, ID: p.id, Title: p.title, Points: 1, Text: text, Settings: p.settings}
	if p.points != "" {
		pts, err := strconv.ParseFloat(p.points, 64)
		if err != nil || pts <= 0 {
			return fmt.Errorf("points must be a positive number, not %q", p.points)
		}
		if pts*2 != math.Trunc(pts*2) {
			p.quiz.Extensions = append(p.quiz.Extensions, Extension{p.attrLine, "points that are not a whole or half number"})
		}
		q.Points = pts
	}
	p.title, p.points, p.id, p.last, p.settings = "", "", "", nil, nil
	p.q = q
	p.quiz.Questions = append(p.quiz.Questions, q)
	return nil
}

// finish validates the current question.
func (p *parser) finish(line int) error {
	q := p.q
	if q == nil {
		return nil
	}
	fail := func(format string, args ...any) error {
		return &lineError{q.Line, fmt.Errorf(format, args...)}
	}
	blanks := len(findBlanks(q.Text))
	if blanks > 0 {
		if q.Type != "" {
			return fail("a %s question cannot also have [[blanks]]", q.Type)
		}
		q.Type = Fill
		p.quiz.Extensions = append(p.quiz.Extensions, Extension{q.Line, "fill in multiple blanks"})
	}
	if len(q.Distractors) > 0 && q.Type != Matching && q.Type != Category {
		return fail("Distractor: lines belong in matching and categorization questions")
	}
	if err := q.checkSettings(); err != nil {
		return &lineError{q.Line, err}
	}
	correct := 0
	for _, c := range q.Choices {
		if c.Correct {
			correct++
		}
	}
	switch q.Type {
	case "":
		return fail("question needs answers, a response line (____, ^^^^, =) or [[blanks]]")
	case Stimulus:
		if q.ID == "" {
			return fail("a text region becomes a New Quizzes stimulus, which the API cannot create: add it in Canvas and pull, which gives it an Id: line")
		}
	case Choice:
		if len(q.Choices) < 2 || correct != 1 {
			return fail("a multiple choice question needs at least two choices and exactly one marked correct with *")
		}
	case Multi:
		if len(q.Choices) < 2 || correct < 1 {
			return fail("a multiple answers question needs at least two choices and one marked [*]")
		}
	case Matching:
		if len(q.Matches) == 0 {
			return fail("a matching question needs Match: lines")
		}
	case Category:
		for _, g := range q.Categories {
			if len(g.Items) == 0 {
				return fail("category %q needs its items on indented lines below it", g.Name)
			}
		}
	case Ordering:
		if len(q.Order) < 2 {
			return fail("an ordering question needs at least two choices, 1), 2), ...")
		}
	case Formula:
		f := q.Formula
		if f.Expr == "" {
			return fail("a formula question needs a Formula: line")
		}
		expr, _ := parseExpr(f.Expr)
		for _, name := range expr.vars() {
			if !hasVar(f.Vars, name) {
				return fail("formula uses %s, which has no Var: line", name)
			}
		}
	}
	p.q = nil
	return nil
}

func hasVar(vars []Var, name string) bool {
	for _, v := range vars {
		if v.Name == name {
			return true
		}
	}
	return false
}

// gather reads a multi-paragraph value: the rest of line i, then every line
// indented to at least indent (tabs counting as four spaces), with blank
// lines between. It returns the text and the index of the next line.
func gather(lines []string, i, indent int, multi bool) (string, int) {
	_, rest, _ := cutWidth(lines[i], indent)
	text := []string{strings.TrimSpace(rest)}
	pad := strings.Repeat(" ", indent)
	j := i + 1
	for ; j < len(lines); j++ {
		line := strings.ReplaceAll(lines[j], "\t", "    ")
		if strings.TrimSpace(line) == "" {
			if !multi {
				break
			}
			text = append(text, "")
			continue
		}
		if !strings.HasPrefix(line, pad) {
			break
		}
		text = append(text, strings.TrimRight(line[indent:], " \t"))
	}
	for len(text) > 1 && text[len(text)-1] == "" {
		text = text[:len(text)-1]
	}
	return strings.Join(text, "\n"), j
}

// gatherTitle reads a one-paragraph title whose wrapped lines are indented
// by at least two spaces.
func gatherTitle(lines []string, i int, first string) (string, int) {
	text := []string{first}
	j := i + 1
	for ; j < len(lines); j++ {
		line := strings.ReplaceAll(lines[j], "\t", "    ")
		if strings.TrimSpace(line) == "" || !strings.HasPrefix(line, "  ") {
			break
		}
		text = append(text, strings.TrimSpace(line))
	}
	return strings.Join(text, " "), j
}

// width is the display width of s with tabs expanded to four columns.
func width(s string) int {
	return len(expandTabs(s))
}

func expandTabs(s string) string {
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := 4 - col%4
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

func cutWidth(line string, w int) (string, string, bool) {
	line = expandTabs(line)
	if len(line) < w {
		return line, "", false
	}
	return line[:w], line[w:], true
}

var numberRe = regexp.MustCompile(`^[+-]?(?:\d[\d_]*)?\.?\d*(?:[eE][+-]?\d+)?$`)

func number(s string) (string, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), "_", "")
	if s == "" || !numberRe.MatchString(s) {
		return "", fmt.Errorf("%q is not a number", s)
	}
	if _, err := strconv.ParseFloat(s, 64); err != nil {
		return "", fmt.Errorf("%q is not a number", s)
	}
	return s, nil
}

// parseNumeric reads a numerical answer. extended reports forms text2qti
// lacks.
func parseNumeric(text string) (n *NumericAnswer, extended bool, err error) {
	switch {
	case strings.HasPrefix(text, "["):
		if !strings.HasSuffix(text, "]") || !strings.Contains(text, ",") {
			return nil, false, errors.New(`expected "[<min>, <max>]"`)
		}
		lo, hi, _ := strings.Cut(text[1:len(text)-1], ",")
		start, err1 := number(lo)
		end, err2 := number(hi)
		if err := errors.Join(err1, err2); err != nil {
			return nil, false, err
		}
		a, _ := strconv.ParseFloat(start, 64)
		b, _ := strconv.ParseFloat(end, 64)
		if a > b {
			return nil, false, errors.New("range minimum is above its maximum")
		}
		return &NumericAnswer{Type: "withinARange", Start: start, End: end}, false, nil
	case strings.Contains(text, "+-"):
		v, m, _ := strings.Cut(text, "+-")
		value, err := number(v)
		if err != nil {
			return nil, false, err
		}
		m = strings.TrimSpace(m)
		kind := "absolute"
		if strings.HasSuffix(m, "%") {
			kind, m = "percent", strings.TrimSuffix(m, "%")
		}
		margin, err := number(m)
		if err != nil {
			return nil, false, err
		}
		if f, _ := strconv.ParseFloat(margin, 64); f == 0 {
			return &NumericAnswer{Type: "exactResponse", Value: value}, false, nil
		}
		return &NumericAnswer{Type: "marginOfError", Value: value, Margin: margin, MarginType: kind}, false, nil
	}
	fields := strings.Fields(text)
	if len(fields) == 3 && (fields[1] == "sig" || fields[1] == "dp") {
		value, err := number(fields[0])
		if err != nil {
			return nil, false, err
		}
		digits, err := strconv.Atoi(fields[2])
		if err != nil || digits < 0 {
			return nil, false, fmt.Errorf("%q is not a number of digits", fields[2])
		}
		kind := "significantDigits"
		if fields[1] == "dp" {
			kind = "decimalPlaces"
		}
		return &NumericAnswer{Type: "preciseResponse", Value: value, Precision: fields[2], PrecisionType: kind}, true, nil
	}
	value, err := number(text)
	if err != nil {
		return nil, false, fmt.Errorf(`expected "<integer>", "<number> +- <margin>", "[<min>, <max>]" or "<number> sig|dp <digits>"`)
	}
	// text2qti accepts only integers here.
	return &NumericAnswer{Type: "exactResponse", Value: value}, strings.ContainsAny(value, ".eE"), nil
}

var varRe = regexp.MustCompile(`^([A-Za-z_]\w*)\s*\[\s*([^,\]]+)\s*,\s*([^\]]+)\]\s*(\d+)?$`)

func parseVar(text string) (Var, error) {
	m := varRe.FindStringSubmatch(text)
	if m == nil {
		return Var{}, errors.New(`expected "Var: <name> [<min>, <max>] <decimal places>"`)
	}
	lo, err1 := number(m[2])
	hi, err2 := number(m[3])
	if err := errors.Join(err1, err2); err != nil {
		return Var{}, err
	}
	v := Var{Name: m[1]}
	v.Min, _ = strconv.ParseFloat(lo, 64)
	v.Max, _ = strconv.ParseFloat(hi, 64)
	if v.Min > v.Max {
		return Var{}, errors.New("variable minimum is above its maximum")
	}
	if m[4] != "" {
		v.Precision, _ = strconv.Atoi(m[4])
	}
	return v, nil
}

// parseAnswers reads "Answers: <count> [+- <margin>[%]] [sci]".
func parseAnswers(text string, f *FormulaAnswer) error {
	fields := strings.Fields(text)
	if len(fields) > 0 && fields[len(fields)-1] == "sci" {
		f.Scientific = true
		fields = fields[:len(fields)-1]
	}
	if len(fields) != 1 && !(len(fields) == 3 && fields[1] == "+-") {
		return errors.New(`expected "Answers: <count> [+- <margin>[%]] [sci]"`)
	}
	n, err := strconv.Atoi(fields[0])
	if err != nil || n < 1 || n > 200 {
		return errors.New("answer count must be between 1 and 200")
	}
	f.Count = n
	if len(fields) == 3 {
		m, kind := fields[2], "absolute"
		if strings.HasSuffix(m, "%") {
			m, kind = strings.TrimSuffix(m, "%"), "percent"
		}
		if f.Margin, err = number(m); err != nil {
			return err
		}
		f.MarginType = kind
	}
	return nil
}

var settingKeys = []string{"scoring", "answer_points", "shuffle", "min_words", "max_words", "word_count", "spell_check", "rich_text", "max_files"}

// checkSettings checks that a question's settings suit its type.
func (q *Question) checkSettings() error {
	set := q.Settings
	if set == nil {
		return nil
	}
	switch set.Scoring {
	case "":
	case "partial", "all-or-nothing":
		if q.Type != Multi && q.Type != Matching {
			return errors.New("scoring applies to multiple answers and matching questions")
		}
	default:
		return fmt.Errorf("scoring is partial or all-or-nothing, not %q", set.Scoring)
	}
	trueFalse := q.Type == Choice && isTrueFalse(q.Choices)
	if set.Shuffle != nil && (trueFalse || !contains([]string{Choice, Multi, Fill, Matching, Category}, q.Type)) {
		return errors.New("shuffle applies to multiple choice, multiple answers, fill-in-the-blank, matching and categorization questions")
	}
	if (set.MinWords != 0 || set.MaxWords != 0 || set.WordCount || set.SpellCheck || set.RichText != nil) && q.Type != Essay {
		return errors.New("min_words, max_words, word_count, spell_check and rich_text apply to essay questions")
	}
	if set.MinWords < 0 || set.MaxWords < 0 || set.MaxWords != 0 && set.MaxWords < set.MinWords {
		return fmt.Errorf("the word limit, %d to %d words, is not a range", set.MinWords, set.MaxWords)
	}
	if set.MaxFiles != 0 && q.Type != Upload {
		return errors.New("max_files applies to file upload questions")
	}
	if set.MaxFiles < 0 {
		return errors.New("max_files cannot be negative")
	}
	if len(set.AnswerPoints) == 0 {
		return nil
	}
	if q.Type != Choice || trueFalse {
		return errors.New("answer_points applies to multiple choice questions")
	}
	for letter, pts := range set.AnswerPoints {
		if i := choiceIndex(letter); i < 0 || i >= len(q.Choices) {
			return fmt.Errorf("answer_points: %q is not one of the question's choices, a) to %c)", letter, 'a'+len(q.Choices)-1)
		}
		if pts < 0 {
			return fmt.Errorf("answer_points: %s is worth %v; points cannot be negative", letter, pts)
		}
	}
	return nil
}

// choiceIndex is the position of a choice's letter, or -1.
func choiceIndex(letter string) int {
	if len(letter) != 1 || letter[0] < 'a' || letter[0] > 'z' {
		return -1
	}
	return int(letter[0] - 'a')
}
