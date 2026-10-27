package quiztext

import (
	"fmt"
	"strings"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
)

// Kind is newquiz's kind with text quizzes (name.quiz.md) as sources.
type Kind struct {
	*newquiz.Kind
}

func New() Kind {
	return Kind{newquiz.New()}
}

func (k Kind) Spec() kind.Spec {
	s := k.Kind.Spec()
	s.Markdown = true
	return s
}

func (k Kind) Compile(src []byte, r kind.Renderer) ([]byte, error) {
	return Compile(src, r)
}

// Includable reports whether name is a question file's.
func (Kind) Includable(name string) bool {
	return strings.HasSuffix(name, QuestionSuffix) && name != QuestionSuffix
}

// CheckInclude checks that a question file's questions compile.
func (Kind) CheckInclude(path string, r kind.Renderer) error {
	q, err := ReadQuestions(path, r.ReadFile)
	if err != nil {
		return err
	}
	_, err = Build(&Quiz{Title: path, Options: map[string]bool{}, Questions: q.Questions}, r)
	return err
}

// Text2qti returns the quiz as text2qti reads it, or an error listing the
// extensions it uses. Front matter, which text2qti does not read, becomes
// Quiz title: and Quiz description: lines, and Include: lines the question
// files they name, read by read.
func Text2qti(src []byte, read func(path string) ([]byte, error)) ([]byte, error) {
	q, err := Parse(src)
	if err != nil {
		return nil, err
	}
	includes := map[int]string{} // line number -> question file
	for _, question := range q.Questions {
		if question.Type == Include {
			includes[question.Line] = question.Path
		}
	}
	if err := Expand(q, read); err != nil {
		return nil, err
	}
	if err := Strict(q); err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	for line, p := range includes {
		clean, _ := questionPath(p) // Expand checked it
		data, err := read(clean)
		if err != nil {
			return nil, err
		}
		lines[line-1] = strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	}
	text := strings.Join(lines, "\n")
	if q.Front == nil {
		return []byte(text), nil
	}
	_, body, _ := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	var b strings.Builder
	if q.Title == "" {
		if t, _ := q.Front["title"].(string); t != "" {
			b.WriteString("Quiz title: " + t + "\n")
		}
	}
	if q.Description == "" {
		if d, _ := q.Front["instructions"].(string); d != "" {
			writeBlock(&b, "Quiz description:", d)
		}
	}
	b.WriteString(body)
	return []byte(b.String()), nil
}

// Strict reports the extensions a quiz uses, other than front matter and
// Include: lines, which Text2qti removes. Call Expand first, so that the
// included questions are checked too.
func Strict(q *Quiz) error {
	var uses []string
	for _, e := range q.Extensions {
		if e.What != "YAML front matter" && e.What != extLabels["include"] {
			uses = append(uses, fmt.Sprintf("line %d: %s", e.Line, e.What))
		}
	}
	if len(uses) == 0 {
		return nil
	}
	return fmt.Errorf("not text2qti syntax:\n  %s", strings.Join(uses, "\n  "))
}
