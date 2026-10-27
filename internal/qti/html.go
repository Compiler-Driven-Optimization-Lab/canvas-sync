package qti

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// QTI 2.1 bodies are a subset of XHTML: these elements, with only id, class,
// xml:lang and label attributes plus the ones listed here, and no styles.
var (
	inline = []string{"a", "abbr", "acronym", "b", "big", "cite", "code", "dfn", "em", "i", "kbd", "q", "samp", "small", "span", "strong", "sub", "sup", "tt", "var"}
	void   = []string{"br", "img", "hr"}
	// Blocks whose content is inline only.
	textBlocks = []string{"p", "h1", "h2", "h3", "h4", "h5", "h6", "pre", "address", "dt", "caption"}
	// Blocks that hold blocks and inline content alike.
	flowBlocks = []string{"div", "li", "dd", "td", "th"}
	structural = map[string][]string{ // containers and the children they take
		"ul": {"li"}, "ol": {"li"}, "dl": {"dt", "dd"},
		"table": {"caption", "colgroup", "col", "thead", "tbody", "tfoot", "tr"},
		"thead": {"tr"}, "tbody": {"tr"}, "tfoot": {"tr"}, "tr": {"td", "th"}, "colgroup": {"col"},
	}
	attrsAllowed = map[string][]string{
		"a": {"href"}, "img": {"src", "alt", "width", "height", "longdesc"}, "q": {"cite"},
		"td": {"rowspan", "colspan", "headers", "scope", "abbr"}, "th": {"rowspan", "colspan", "headers", "scope", "abbr"},
		"col": {"span"}, "colgroup": {"span"}, "table": {"summary"},
	}
	// Elements written as another: QTI has no sectioning elements, and its
	// blockquote takes only blocks.
	renamed = map[string]string{
		"section": "div", "article": "div", "aside": "div", "header": "div", "footer": "div", "main": "div",
		"nav": "div", "figure": "div", "figcaption": "div", "center": "div", "blockquote": "div",
	}
	// Elements left out with their content, since QTI cannot hold them.
	dropped = []string{"script", "style", "iframe", "video", "audio", "svg", "math", "object", "embed", "canvas", "form", "input", "button", "select", "textarea", "noscript", "link", "meta", "template"}
)

// converter turns Canvas HTML into a QTI body fragment.
type converter struct {
	base     *url.URL              // absolute URL that relative links resolve against
	blanks   func(id string) *node // the interaction for a fill-in blank's span
	unused   func() error          // reports blanks the text did not hold
	vars     []string              // formula variables, written `name` in text
	warnings *[]string
	where    string // the item, for warnings
}

var blankID = regexp.MustCompile(`^blank_(.+)$`)

func (c *converter) convert(src string) string {
	nodes, err := html.ParseFragment(strings.NewReader(src), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err != nil {
		c.warn("unreadable HTML, written as text")
		return escapeText(plain(src))
	}
	var b strings.Builder
	for _, n := range nodes {
		c.node(&b, n, false)
	}
	return b.String()
}

func (c *converter) warn(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if c.where != "" {
		msg = c.where + ": " + msg
	}
	if !slices.Contains(*c.warnings, msg) {
		*c.warnings = append(*c.warnings, msg)
	}
}

// node writes n. inlineOnly is set where only inline content is allowed,
// so that blocks are unwrapped.
func (c *converter) node(b *strings.Builder, n *html.Node, inlineOnly bool) {
	switch n.Type {
	case html.TextNode:
		c.text(b, n.Data)
		return
	case html.ElementNode:
	default:
		return
	}
	tag := n.Data
	if r, ok := renamed[tag]; ok {
		tag = r
	}
	if tag == "span" && c.blanks != nil {
		if m := blankID.FindStringSubmatch(attr(n, "id")); m != nil {
			if in := c.blanks(m[1]); in != nil {
				in.write(b, "")
				return
			}
		}
	}
	switch {
	case slices.Contains(dropped, tag):
		if !slices.Contains([]string{"script", "style", "link", "meta", "noscript", "template"}, tag) {
			c.warn("left out a <%s>, which QTI cannot hold", tag)
		}
		return
	case tag == "hr" && inlineOnly:
		return
	case tag == "img" && attr(n, "src") == "":
		return
	case slices.Contains(void, tag):
		c.open(b, n, tag)
		b.WriteString("/>")
		return
	case tag == "a" && hasAncestor(n, "a"):
		c.children(b, n, inlineOnly)
		return
	case slices.Contains(inline, tag):
		c.open(b, n, tag)
		b.WriteString(">")
		c.children(b, n, true)
		b.WriteString("</" + tag + ">")
		return
	case !isBlock(tag):
		// Unknown or presentational elements (u, s, font, mark, ...) give
		// way to their content.
		c.children(b, n, inlineOnly)
		return
	case inlineOnly:
		c.children(b, n, true)
		b.WriteString(" ")
		return
	}
	if kids, ok := structural[tag]; ok {
		c.open(b, n, tag)
		b.WriteString(">")
		wrap := kids[0]
		children := n
		if tag == "table" {
			wrap = ""
			children = tableOrder(n)
		}
		for k := children.FirstChild; k != nil; k = k.NextSibling {
			switch {
			case k.Type == html.ElementNode && slices.Contains(kids, k.Data):
				c.node(b, k, false)
			case k.Type == html.TextNode && strings.TrimSpace(k.Data) == "":
			case wrap != "":
				b.WriteString("<" + wrap + ">")
				c.node(b, k, false)
				b.WriteString("</" + wrap + ">")
			}
		}
		b.WriteString("</" + tag + ">")
		return
	}
	c.open(b, n, tag)
	b.WriteString(">")
	c.children(b, n, slices.Contains(textBlocks, tag))
	b.WriteString("</" + tag + ">")
}

func (c *converter) children(b *strings.Builder, n *html.Node, inlineOnly bool) {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.node(b, k, inlineOnly)
	}
}

func (c *converter) open(b *strings.Builder, n *html.Node, tag string) {
	b.WriteString("<" + tag)
	allowed := append([]string{"class"}, attrsAllowed[tag]...)
	hasAlt := false
	for _, a := range n.Attr {
		if a.Namespace != "" || !slices.Contains(allowed, a.Key) {
			continue
		}
		v := a.Val
		switch a.Key {
		case "href", "src", "longdesc", "cite":
			v = c.absolute(v)
		case "width", "height", "rowspan", "colspan", "span":
			if !regexp.MustCompile(`^\d+%?$`).MatchString(v) {
				continue
			}
		case "alt":
			hasAlt = true
		}
		b.WriteString(" " + a.Key + `="` + escapeAttr(v) + `"`)
	}
	if tag == "img" && !hasAlt {
		b.WriteString(` alt=""`)
	}
}

func (c *converter) absolute(v string) string {
	u, err := url.Parse(v)
	if err != nil || c.base == nil || u.IsAbs() || strings.HasPrefix(v, "#") {
		return v
	}
	return c.base.ResolveReference(u).String()
}

// text writes text, turning a formula's `name` into the variable's value.
func (c *converter) text(b *strings.Builder, s string) {
	for _, v := range c.vars {
		parts := strings.Split(s, "`"+v+"`")
		if len(parts) == 1 {
			continue
		}
		for i, p := range parts {
			if i > 0 {
				el("printedVariable", "identifier", v).write(b, "")
			}
			c.text(b, p)
		}
		return
	}
	b.WriteString(escapeText(s))
}

func isBlock(tag string) bool {
	_, ok := structural[tag]
	return ok || slices.Contains(textBlocks, tag) || slices.Contains(flowBlocks, tag)
}

func hasAncestor(n *html.Node, tag string) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == tag {
			return true
		}
	}
	return false
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// tableOrder returns a copy of a table with its parts in the order XHTML
// requires (HTML allows tfoot after tbody), and rows outside a section in
// a tbody.
func tableOrder(t *html.Node) *html.Node {
	order := []string{"caption", "colgroup", "col", "thead", "tfoot", "tbody"}
	rank := func(k *html.Node) int {
		if k.Type != html.ElementNode {
			return -1
		}
		if k.Data == "tr" {
			return len(order) - 1
		}
		return slices.Index(order, k.Data)
	}
	out := &html.Node{Type: html.ElementNode, Data: "table"}
	for r := range order {
		var loose *html.Node
		for k := t.FirstChild; k != nil; k = k.NextSibling {
			if rank(k) != r {
				continue
			}
			kc := *k
			kc.Parent, kc.PrevSibling, kc.NextSibling = nil, nil, nil
			if k.Data == "tr" {
				if loose == nil {
					loose = &html.Node{Type: html.ElementNode, Data: "tbody"}
					out.AppendChild(loose)
				}
				loose.AppendChild(&kc)
				continue
			}
			out.AppendChild(&kc)
		}
	}
	return out
}
