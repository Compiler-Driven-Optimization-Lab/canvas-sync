package quiztext

import (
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
