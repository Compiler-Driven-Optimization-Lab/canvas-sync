// Package render turns Markdown content files into the HTML files Canvas
// receives.
//
// Canvas strips <style> elements and offers courses no stylesheet, so all
// styling must be inline. Markdown supplies the prose; the renderer adds a
// configured style attribute to each element it produces, resolves file:
// and page: links and links to files in the repository, and optionally
// wraps the result in a layout that holds the hand-written Canvas markup
// (banners, navigation, footers).
package render

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/outcomes"
	"cdol-infra-canvas/internal/resource"
)

// Config is the render section of course.yml.
type Config struct {
	// Layouts is a directory of text/template files. A file's layout header
	// names one without its extension; every file there can be used as a
	// partial with {{ template "name.html" . }}.
	Layouts string `yaml:"layouts"`
	// Styles maps an element name (p, li, h2, ...) to the inline style added
	// to every such element generated from Markdown.
	Styles map[string]string `yaml:"styles"`
	// Files maps an alias to a Canvas file URL, used as file:alias in
	// Markdown links and images and as {{ file "alias" }} in layouts.
	Files map[string]string `yaml:"files"`
}

type Course struct {
	BaseURL, ID string
	Vars        map[string]any // the vars section of course.yml
	// Outcomes is the course's outcomes, for outcome:guid links and the
	// outcome and outcomes template functions; nil without an outcomes file.
	Outcomes *outcomes.Index
}

// URL is the course's address, e.g. https://canvas.example.edu/courses/1.
func (c Course) URL() string {
	return c.BaseURL + "/courses/" + c.ID
}

type Renderer struct {
	root    string
	cfg     Config
	course  Course
	md      goldmark.Markdown
	layouts *template.Template // nil without a layouts directory
	dir     string             // the rendered file's directory, see In
	files   kind.FileLinker    // nil leaves links to files as written
}

// Header keys consumed by the renderer rather than sent to Canvas.
const (
	layoutKey = "layout"
	varPrefix = "var."
)

func New(root string, cfg Config, course Course) (*Renderer, error) {
	r := &Renderer{
		root:   root,
		cfg:    cfg,
		course: course,
		md: goldmark.New(
			goldmark.WithExtensions(extension.GFM),
			// Raw HTML passes through so prose can embed Canvas markup.
			goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
		),
	}
	if cfg.Layouts == "" {
		return r, nil
	}
	dir := filepath.Join(root, filepath.FromSlash(cfg.Layouts))
	files, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		if _, err := os.Stat(dir); err != nil {
			return nil, fmt.Errorf("render.layouts: %w", err)
		}
		return r, nil
	}
	// text/template rather than html/template: layouts are trusted, and
	// html/template would rewrite URLs inside the inline styles they rely on.
	r.layouts, err = template.New("").Option("missingkey=error").Funcs(r.funcs()).ParseFiles(files...)
	if err != nil {
		return nil, fmt.Errorf("render.layouts: %w", err)
	}
	return r, nil
}

// Page is the data layouts and header values are executed with.
type Page struct {
	Title   string
	Content string            // the rendered Markdown
	Meta    map[string]string // every header value
	// Vars holds course.yml's vars, overridden by the page's front matter
	// vars and var.* header keys.
	Vars   map[string]any
	Course Course
}

// Render converts a Markdown file, which has the same header as an HTML
// file plus optional layout and vars (front matter) or var.* keys, into an
// HTML file. Header values may use the template syntax of layouts, for
// example due_at: "{{ .Vars.week3_due }}" with week3_due in course.yml.
func (r *Renderer) Render(src []byte) ([]byte, error) {
	doc, err := resource.Parse(src)
	if err != nil {
		return nil, err
	}
	page := Page{Meta: map[string]string{}, Vars: map[string]any{}, Course: r.course}
	for k, v := range r.course.Vars {
		page.Vars[k] = v
	}
	for k, v := range doc.Vars {
		page.Vars[k] = v
	}
	var layout string
	var kept []resource.KV
	for _, kv := range doc.Meta {
		switch {
		case kv.Key == layoutKey:
			layout = kv.Value
		case strings.HasPrefix(kv.Key, varPrefix):
			page.Vars[strings.TrimPrefix(kv.Key, varPrefix)] = kv.Value
		default:
			kept = append(kept, kv)
		}
	}
	for i, kv := range kept {
		if strings.Contains(kv.Value, "{{") {
			v, err := r.execute(kv.Key, kv.Value, page)
			if err != nil {
				return nil, err
			}
			kept[i].Value = v
		}
		page.Meta[kv.Key] = kept[i].Value
	}
	page.Title = page.Meta["title"]

	var md bytes.Buffer
	if err := r.md.Convert([]byte(doc.Body), &md); err != nil {
		return nil, err
	}
	if page.Content, err = r.decorate(md.String(), true); err != nil {
		return nil, err
	}

	body := page.Content
	if layout != "" {
		if r.layouts == nil || r.layouts.Lookup(layout+".html") == nil {
			return nil, fmt.Errorf("unknown layout %q", layout)
		}
		var out bytes.Buffer
		if err := r.layouts.ExecuteTemplate(&out, layout+".html", page); err != nil {
			return nil, err
		}
		body = out.String()
	}
	return resource.Doc{Meta: kept, Body: body}.Render(), nil
}

// decorate adds configured inline styles and resolves file: and page: URLs
// in HTML generated from Markdown.
// Fragment converts Markdown text to HTML, resolving file: and page: links
// but adding no styles, for content that Canvas styles itself (quizzes).
func (r *Renderer) Fragment(markdown string) (string, error) {
	var md bytes.Buffer
	if err := r.md.Convert([]byte(markdown), &md); err != nil {
		return "", err
	}
	return r.decorate(strings.TrimSuffix(md.String(), "\n"), false)
}

// In returns a renderer for a file in dir, which resolves links to
// repository files with files, or with r's when files is nil.
func (r *Renderer) In(dir string, files kind.FileLinker) kind.Renderer {
	c := *r
	c.dir = dir
	if files != nil {
		c.files = files
	}
	return &c
}

// Template executes text as a template over the course vars.
func (r *Renderer) Template(name, text string) (string, error) {
	return r.execute(name, text, Page{Vars: r.course.Vars, Course: r.course})
}

// ReadFile reads a file of the course repository by its path from the
// root, which must not lead outside it.
func (r *Renderer) ReadFile(p string) ([]byte, error) {
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return nil, fmt.Errorf("%s is not a path inside the course repository", p)
	}
	return os.ReadFile(filepath.Join(r.root, filepath.FromSlash(p)))
}

// execute runs one header value as a template.
func (r *Renderer) execute(key, text string, page Page) (string, error) {
	t, err := template.New(key).Option("missingkey=error").Funcs(r.funcs()).Parse(text)
	if err != nil {
		return "", fmt.Errorf("header %s: %w", key, err)
	}
	var out strings.Builder
	if err := t.Execute(&out, page); err != nil {
		return "", fmt.Errorf("header %s: %w", key, err)
	}
	return out.String(), nil
}

func (r *Renderer) funcs() template.FuncMap {
	return template.FuncMap{"file": r.file, "page": r.page, "outcome": r.outcome, "outcomes": r.outcomesList}
}

func (r *Renderer) decorate(fragment string, styled bool) (string, error) {
	context := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), context)
	if err != nil {
		return "", err
	}
	var walkErr error
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if err := r.decorateElement(n, styled); err != nil && walkErr == nil {
				walkErr = err
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	var out strings.Builder
	for _, n := range nodes {
		walk(n)
		if err := html.Render(&out, n); err != nil {
			return "", err
		}
	}
	return out.String(), walkErr
}

func (r *Renderer) decorateElement(n *html.Node, styled bool) error {
	style, hasStyle := r.cfg.Styles[n.Data]
	hasStyle = hasStyle && styled
	for i := range n.Attr {
		a := &n.Attr[i]
		switch a.Key {
		case "href", "src":
			if guid, ok := strings.CutPrefix(a.Val, "outcome:"); ok {
				v, err := r.outcomeLink(n, guid)
				if err != nil {
					return err
				}
				a.Val = v
				continue
			}
			v, err := r.resolve(a.Val, n.Data == "img")
			if err != nil {
				return err
			}
			a.Val = v
		case "style":
			// A style written in the Markdown's own HTML wins over the default.
			if hasStyle {
				a.Val = joinStyles(style, a.Val)
				hasStyle = false
			}
		}
	}
	if hasStyle {
		n.Attr = append(n.Attr, html.Attribute{Key: "style", Val: style})
	}
	return nil
}

func (r *Renderer) resolve(v string, image bool) (string, error) {
	switch {
	case strings.HasPrefix(v, "file:"):
		return r.file(strings.TrimPrefix(v, "file:"))
	case strings.HasPrefix(v, "page:"):
		return r.page(strings.TrimPrefix(v, "page:")), nil
	}
	return r.repoFile(v, image)
}

// repoFile resolves a link to a file in the repository, a plain file or
// synced content. A path is from the repository root, or from the
// rendered file's directory when it starts with ./ or ../. A leading
// slash may also start a Canvas path (/courses/1/pages/x), which is kept
// when no repository file has it; any other path must name one.
func (r *Renderer) repoFile(v string, image bool) (string, error) {
	u, err := url.Parse(v)
	if r.files == nil || err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.HasPrefix(v, "//") {
		return v, nil
	}
	rooted := strings.HasPrefix(u.Path, "/")
	var p string
	switch {
	case strings.HasPrefix(u.Path, "./") || strings.HasPrefix(u.Path, "../"):
		p = path.Join(r.dir, u.Path)
	default:
		p = path.Clean(strings.TrimPrefix(u.Path, "/"))
	}
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		if rooted {
			return v, nil
		}
		return "", fmt.Errorf("link %s leads outside the course repository", v)
	}
	link, ok, err := r.files(p, image)
	switch {
	case err != nil:
		return "", err
	case ok:
		if u.Fragment != "" {
			link += "#" + u.Fragment
		}
		return link, nil
	case rooted:
		return v, nil
	}
	return "", fmt.Errorf("link %s: %s is not a file or content that canvas-sync syncs (paths are from the repository root; start a path with ./ for one relative to this file)", v, p)
}

func (r *Renderer) file(alias string) (string, error) {
	u, ok := r.cfg.Files[alias]
	if !ok {
		return "", fmt.Errorf("unknown file alias %q (add it under render.files)", alias)
	}
	return u, nil
}

func (r *Renderer) page(slug string) string {
	return "/courses/" + r.course.ID + "/pages/" + slug
}

func joinStyles(base, override string) string {
	base = strings.TrimSpace(base)
	if base != "" && !strings.HasSuffix(base, ";") {
		base += ";"
	}
	return strings.TrimSpace(base + " " + override)
}

// Validate checks Styles keys, which are element names.
func (c Config) Validate() error {
	for tag := range c.Styles {
		if atom.Lookup([]byte(tag)) == 0 {
			return errors.New("render.styles: unknown element " + tag)
		}
	}
	return nil
}
