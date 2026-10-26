package quiztext

import (
	"fmt"
	"strings"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/newquiz"
)

// Kind is newquiz's kind with text quizzes (quizzes/*.md) as sources.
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

// Text2qti returns the quiz as text2qti reads it, or an error listing the
// extensions it uses. Front matter, which text2qti does not read, becomes
// Quiz title: and Quiz description: lines.
func Text2qti(src []byte) ([]byte, error) {
	q, err := Parse(src)
	if err != nil {
		return nil, err
	}
	if err := Strict(q); err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(string(src), "\r\n", "\n")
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

// Strict reports the extensions a quiz uses, other than front matter, which
// Text2qti removes.
func Strict(q *Quiz) error {
	var uses []string
	for _, e := range q.Extensions {
		if e.What != "YAML front matter" {
			uses = append(uses, fmt.Sprintf("line %d: %s", e.Line, e.What))
		}
	}
	if len(uses) == 0 {
		return nil
	}
	return fmt.Errorf("not text2qti syntax:\n  %s", strings.Join(uses, "\n  "))
}
