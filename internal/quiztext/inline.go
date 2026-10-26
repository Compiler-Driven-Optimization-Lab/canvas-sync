package quiztext

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
)

// span is a piece of question text that Markdown must not see.
type span struct {
	math bool   // LaTeX math; otherwise a [[blank]]
	text string // the inner text
}

// placeholder survives Markdown untouched; restore swaps it back.
func placeholder(i int) string { return fmt.Sprintf("QZXSPAN%dX", i) }

var placeholderRe = regexp.MustCompile(`QZXSPAN(\d+)X`)

// protect replaces inline math ($...$, as text2qti finds it) and [[blanks]]
// outside code and HTML comments with placeholders.
func protect(md string) (string, []span) {
	var out strings.Builder
	var spans []span
	add := func(s span) {
		out.WriteString(placeholder(len(spans)))
		spans = append(spans, s)
	}
	lines := strings.SplitAfter(md, "\n")
	fence := ""
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if fence != "" {
			out.WriteString(line)
			if strings.HasPrefix(trimmed, fence) && strings.TrimSpace(strings.TrimLeft(trimmed, fence[:1])) == "" {
				fence = ""
			}
			continue
		}
		if f := fenceDelim(trimmed); f != "" {
			fence = f
			out.WriteString(line)
			continue
		}
		scanLine(line, &out, add)
	}
	return out.String(), spans
}

func fenceDelim(s string) string {
	for _, c := range []string{"`", "~"} {
		n := len(s) - len(strings.TrimLeft(s, c))
		if n >= 3 {
			return strings.Repeat(c, n)
		}
	}
	return ""
}

func scanLine(line string, out *strings.Builder, add func(span)) {
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			out.WriteString(line[i : i+2])
			i += 2
			continue
		case c == '`':
			n := len(line[i:]) - len(strings.TrimLeft(line[i:], "`"))
			delim := line[i : i+n]
			if end := closingTicks(line, i+n, delim); end >= 0 {
				out.WriteString(line[i : end+n])
				i = end + n
				continue
			}
			out.WriteString(delim)
			i += n
			continue
		case strings.HasPrefix(line[i:], "<!--"):
			if end := strings.Index(line[i:], "-->"); end >= 0 {
				out.WriteString(line[i : i+end+3])
				i += end + 3
				continue
			}
		case strings.HasPrefix(line[i:], "[["):
			if end := strings.Index(line[i+2:], "]]"); end >= 0 {
				add(span{text: line[i+2 : i+2+end]})
				i += end + 4
				continue
			}
		case c == '$':
			if end := closingDollar(line, i); end > 0 {
				add(span{math: true, text: line[i+1 : end]})
				i = end + 1
				continue
			}
			if strings.HasPrefix(line[i:], "$$") {
				// text2qti skips runs of $ rather than reading math.
				n := len(line[i:]) - len(strings.TrimLeft(line[i:], "$"))
				out.WriteString(line[i : i+n])
				i += n
				continue
			}
		}
		out.WriteByte(c)
		i++
	}
}

func closingTicks(line string, from int, delim string) int {
	for j := from; j < len(line); {
		k := strings.Index(line[j:], delim)
		if k < 0 {
			return -1
		}
		k += j
		after := k + len(delim)
		if after < len(line) && line[after] == '`' {
			j = after + len(line[after:]) - len(strings.TrimLeft(line[after:], "`"))
			continue
		}
		return k
	}
	return -1
}

// closingDollar returns the index of the $ closing math opened at i: the
// opening $ is followed by a non-space, the closing one preceded by a
// non-space and not followed by another $, with no unescaped $ between.
func closingDollar(line string, i int) int {
	if i+1 >= len(line) || strings.ContainsRune(" \t\n$", rune(line[i+1])) {
		return -1
	}
	for j := i + 1; j < len(line); j++ {
		switch line[j] {
		case '\\':
			j++
		case '\n':
			return -1
		case '$':
			if strings.ContainsRune(" \t", rune(line[j-1])) || (j+1 < len(line) && line[j+1] == '$') {
				return -1
			}
			return j
		}
	}
	return -1
}

// restore replaces placeholders in rendered HTML.
func restore(htmlText string, spans []span, render func(i int, s span) string) string {
	return placeholderRe.ReplaceAllStringFunc(htmlText, func(m string) string {
		i, _ := strconv.Atoi(placeholderRe.FindStringSubmatch(m)[1])
		if i >= len(spans) {
			return m
		}
		return render(i, spans[i])
	})
}

func findBlanks(md string) []span {
	_, spans := protect(md)
	var blanks []span
	for _, s := range spans {
		if !s.math {
			blanks = append(blanks, s)
		}
	}
	return blanks
}

// equation renders LaTeX the way Canvas's equation editor does.
func equation(latex string) string {
	esc := html.EscapeString(latex)
	src := "/equation_images/" + uriComponent(uriComponent(latex)) + "?scale=1"
	return `<img class="equation_image" title="` + esc + `" src="` + src + `" alt="LaTeX: ` + esc + `" data-equation-content="` + esc + `" data-ignore-a11y-check="">`
}

// uriComponent escapes like JavaScript's encodeURIComponent.
func uriComponent(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// blank is a parsed [[...]] specification.
type blank struct {
	kind     string // exact, close, contains, regex, select
	answer   string
	distance int
	choices  []*Answer // select
}

func parseBlank(text string) (blank, error) {
	text = strings.TrimSpace(text)
	prefix, rest, found := strings.Cut(text, ":")
	if found {
		rest = strings.TrimSpace(rest)
		switch p := strings.TrimSpace(prefix); {
		case p == "contains":
			return blank{kind: "contains", answer: rest}, nil
		case p == "regex":
			if _, err := regexp.Compile(rest); err != nil {
				return blank{}, fmt.Errorf("[[regex: %s]]: %w", rest, err)
			}
			return blank{kind: "regex", answer: rest}, nil
		case p == "select":
			b := blank{kind: "select"}
			correct := 0
			for _, c := range strings.Split(rest, "|") {
				c = strings.TrimSpace(c)
				a := &Answer{Text: strings.TrimSpace(strings.TrimPrefix(c, "*")), Correct: strings.HasPrefix(c, "*")}
				if a.Correct {
					correct++
				}
				b.choices = append(b.choices, a)
			}
			if len(b.choices) < 2 || correct != 1 {
				return blank{}, fmt.Errorf("[[select: %s]] needs two or more choices, one marked *", rest)
			}
			return b, nil
		case strings.HasPrefix(p, "~"):
			d, err := strconv.Atoi(p[1:])
			if err != nil || d < 1 {
				return blank{}, fmt.Errorf("[[%s]]: ~ needs a positive edit distance", text)
			}
			return blank{kind: "close", answer: rest, distance: d}, nil
		}
	}
	if text == "" {
		return blank{}, fmt.Errorf("empty [[]] blank")
	}
	return blank{kind: "exact", answer: text}, nil
}
