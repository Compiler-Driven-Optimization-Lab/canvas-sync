package quiztext

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// QuestionSuffix ends the names of question files: text quizzes holding
// only questions, which quizzes include with Include: lines, so that one
// question can be in several quizzes. Question files are not synced.
const QuestionSuffix = ".question.md"

// Expand replaces each Include: line's question with the questions of the
// file it names, read by read with its path from the repository root, and
// adds the file's extensions to the quiz's.
func Expand(q *Quiz, read func(path string) ([]byte, error)) error {
	var out []*Question
	for _, question := range q.Questions {
		if question.Type != Include {
			out = append(out, question)
			continue
		}
		included, err := ReadQuestions(question.Path, read)
		if err != nil {
			return fmt.Errorf("line %d: %w", question.Line, err)
		}
		for _, e := range included.Extensions {
			q.Extensions = append(q.Extensions, Extension{question.Line, fmt.Sprintf("%s (%s, line %d)", e.What, included.Title, e.Line)})
		}
		out = append(out, included.Questions...)
	}
	q.Questions = out
	return nil
}

// ReadQuestions reads and parses a question file. The result's Title is
// the file's path from the repository root, and each question's File.
func ReadQuestions(p string, read func(path string) ([]byte, error)) (*Quiz, error) {
	p, err := questionPath(p)
	if err != nil {
		return nil, err
	}
	data, err := read(p)
	if err != nil {
		return nil, err
	}
	q, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	fail := func(format string, args ...any) (*Quiz, error) {
		return nil, fmt.Errorf("%s: %s", p, fmt.Sprintf(format, args...))
	}
	if q.Front != nil || q.Title != "" || q.Description != "" || len(q.Options) > 0 {
		return fail("a question file holds questions only; quiz settings belong in the quizzes that include it")
	}
	if len(q.Questions) == 0 {
		return fail("no questions")
	}
	for _, question := range q.Questions {
		switch {
		case question.Type == Include:
			return fail("line %d: question files cannot include others", question.Line)
		case question.ID != "":
			return fail("line %d: Id: names an item of one quiz, so it belongs in the quiz, not a question file", question.Line)
		}
		question.File = p
	}
	q.Title = p
	return q, nil
}

// questionPath cleans an Include: path, which is from the repository root
// with or without a leading slash.
func questionPath(p string) (string, error) {
	clean := path.Clean(strings.TrimPrefix(strings.TrimSpace(p), "/"))
	switch {
	case p == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../"):
		return "", fmt.Errorf("include %q: expected a path from the repository root", p)
	case !strings.HasSuffix(clean, QuestionSuffix) || path.Base(clean) == QuestionSuffix:
		return "", errors.New("include " + p + ": question files are named like name" + QuestionSuffix)
	}
	return clean, nil
}

var includeLineRe = regexp.MustCompile(`(?m)^([Ii]nclude:[ \t]+)(/?)(\S.*?)[ \t]*$`)

// MoveIncludes rewrites a text quiz's Include: lines for question files
// that moved, given their new paths by moved, and reports whether any did.
func MoveIncludes(src []byte, moved func(path string) string) ([]byte, bool) {
	changed := false
	out := includeLineRe.ReplaceAllFunc(src, func(line []byte) []byte {
		m := includeLineRe.FindSubmatch(line)
		p, err := questionPath(string(m[3]))
		if err != nil {
			return line
		}
		to := moved(p)
		if to == p {
			return line
		}
		changed = true
		return []byte(string(m[1]) + string(m[2]) + to)
	})
	return out, changed
}
