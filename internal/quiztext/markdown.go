package quiztext

import (
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// toMarkdown converts Canvas HTML to Markdown, keeping content and dropping
// presentation (spans and their styles). Elements without a Markdown form,
// such as tables, are kept as HTML.
func toMarkdown(fragment string) string {
	context := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), context)
	if err != nil {
		return fragment
	}
	var blocks []string
	var inline strings.Builder
	flush := func() {
		if s := strings.TrimSpace(inline.String()); s != "" {
			blocks = append(blocks, guardStart(s))
		}
		inline.Reset()
	}
	for _, n := range nodes {
		if isBlock(n) {
			flush()
			if b := block(n); b != "" {
				blocks = append(blocks, b)
			}
		} else {
			inlineMD(n, &inline)
		}
	}
	flush()
	return strings.Join(blocks, "\n\n")
}

var blockTags = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Ul: true, atom.Ol: true, atom.Pre: true, atom.Blockquote: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Hr: true, atom.Table: true,
}

func isBlock(n *html.Node) bool {
	return n.Type == html.ElementNode && blockTags[n.DataAtom]
}

func block(n *html.Node) string {
	switch n.DataAtom {
	case atom.P, atom.Div:
		var parts []string
		var b strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if isBlock(c) {
				if s := strings.TrimSpace(b.String()); s != "" {
					parts = append(parts, guardStart(s))
				}
				b.Reset()
				parts = append(parts, block(c))
				continue
			}
			inlineMD(c, &b)
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			parts = append(parts, guardStart(s))
		}
		return strings.Join(parts, "\n\n")
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		return strings.Repeat("#", int(n.Data[1]-'0')) + " " + inlineChildren(n)
	case atom.Ul, atom.Ol:
		var items []string
		i := 1
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.DataAtom != atom.Li {
				continue
			}
			marker := "- "
			if n.DataAtom == atom.Ol {
				marker = strconv.Itoa(i) + ". "
				i++
			}
			items = append(items, listItem(c, marker))
		}
		return strings.Join(items, "\n")
	case atom.Pre:
		code := textContent(n)
		fence := "```"
		if strings.Contains(code, "```") {
			fence = "~~~"
		}
		return fence + "\n" + strings.TrimRight(code, "\n") + "\n" + fence
	case atom.Blockquote:
		inner := toMarkdown(renderChildren(n))
		return "> " + strings.ReplaceAll(inner, "\n", "\n> ")
	case atom.Hr:
		return "***"
	case atom.Table:
		if t, ok := table(n); ok {
			return t
		}
	}
	return raw(n)
}

// table writes a simple table, one whose cells hold only inline content and
// span one row and column, as a Markdown table with its first row as the
// header. Other tables stay HTML.
func table(n *html.Node) (string, bool) {
	var rows [][]string
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			switch {
			case c.Type == html.TextNode && strings.TrimSpace(c.Data) == "":
			case c.DataAtom == atom.Thead || c.DataAtom == atom.Tbody || c.DataAtom == atom.Tfoot:
				if !walk(c) {
					return false
				}
			case c.DataAtom == atom.Tr:
				var row []string
				for cell := c.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type == html.TextNode && strings.TrimSpace(cell.Data) == "" {
						continue
					}
					if cell.DataAtom != atom.Td && cell.DataAtom != atom.Th || attr(cell, "colspan") != "" || attr(cell, "rowspan") != "" {
						return false
					}
					for x := cell.FirstChild; x != nil; x = x.NextSibling {
						if isBlock(x) && x.DataAtom != atom.P {
							return false
						}
					}
					text := strings.ReplaceAll(inlineChildren(cell), "|", "\\|")
					row = append(row, strings.Join(strings.Fields(text), " "))
				}
				rows = append(rows, row)
			default:
				return false
			}
		}
		return true
	}
	if !walk(n) || len(rows) == 0 {
		return "", false
	}
	width := len(rows[0])
	for _, r := range rows {
		if len(r) != width || width == 0 {
			return "", false
		}
	}
	var b strings.Builder
	line := func(cells []string) { b.WriteString("| " + strings.Join(cells, " | ") + " |\n") }
	line(rows[0])
	sep := make([]string, width)
	for i := range sep {
		sep[i] = "---"
	}
	line(sep)
	for _, r := range rows[1:] {
		line(r)
	}
	return strings.TrimSuffix(b.String(), "\n"), true
}

func listItem(li *html.Node, marker string) string {
	pad := strings.Repeat(" ", len(marker))
	var lines []string
	var b strings.Builder
	for c := li.FirstChild; c != nil; c = c.NextSibling {
		if isBlock(c) {
			if s := strings.TrimSpace(b.String()); s != "" {
				lines = append(lines, s)
			}
			b.Reset()
			lines = append(lines, block(c))
			continue
		}
		inlineMD(c, &b)
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		lines = append(lines, s)
	}
	text := strings.Join(lines, "\n")
	return marker + strings.ReplaceAll(text, "\n", "\n"+pad)
}

func inlineChildren(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inlineMD(c, &b)
	}
	return strings.TrimSpace(b.String())
}

var spaceRe = regexp.MustCompile(`[ \t\n\r\x{00a0}]+`)

func inlineMD(n *html.Node, b *strings.Builder) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(escape(spaceRe.ReplaceAllString(n.Data, " ")))
		return
	case html.CommentNode:
		return
	case html.ElementNode:
	default:
		return
	}
	switch n.DataAtom {
	case atom.Strong, atom.B:
		wrap(b, "**", inlineChildren(n))
	case atom.Em, atom.I:
		wrap(b, "*", inlineChildren(n))
	case atom.Code:
		code := textContent(n)
		delim := "`"
		if strings.Contains(code, "`") {
			delim = "`` "
			b.WriteString(delim + code + " ``")
			return
		}
		b.WriteString(delim + code + delim)
	case atom.A:
		href := attr(n, "href")
		if href == "" {
			b.WriteString(inlineChildren(n))
			return
		}
		b.WriteString("[" + inlineChildren(n) + "](" + href + ")")
	case atom.Img:
		if latex := attr(n, "data-equation-content"); latex != "" && strings.Contains(attr(n, "class"), "equation_image") {
			b.WriteString("$" + latex + "$")
			return
		}
		b.WriteString("![" + attr(n, "alt") + "](" + attr(n, "src") + ")")
	case atom.Br:
		b.WriteString("<br>")
	case atom.Span, atom.Font:
		if strings.HasPrefix(attr(n, "id"), "blank_") {
			b.WriteString(raw(n))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			inlineMD(c, b)
		}
	default:
		if isBlock(n) {
			b.WriteString(block(n))
			return
		}
		b.WriteString(raw(n))
	}
}

func wrap(b *strings.Builder, delim, text string) {
	if text == "" {
		return
	}
	b.WriteString(delim + text + delim)
}

// escape protects characters Markdown, text2qti and the [[blank]] and $math$
// syntax would otherwise read.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_[]$<", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func textContent(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(textContent(c))
	}
	return b.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func raw(n *html.Node) string {
	var b strings.Builder
	html.Render(&b, n)
	return b.String()
}

func renderChildren(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		html.Render(&b, c)
	}
	return b.String()
}

var startRe = regexp.MustCompile(`^(?:[-+#>]|\d+[.)])`)

// guardStart escapes a paragraph's first character when Markdown would
// otherwise read the paragraph as a list, heading or quote.
func guardStart(s string) string {
	if startRe.MatchString(s) {
		if s[0] >= '0' && s[0] <= '9' {
			i := strings.IndexAny(s, ".)")
			return s[:i] + "\\" + s[i:]
		}
		return "\\" + s
	}
	return s
}
