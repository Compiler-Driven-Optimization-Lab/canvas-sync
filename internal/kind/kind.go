// Package kind defines the interface between the syncer and each type of
// Canvas content it can sync.
package kind

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"

	"cdol-infra-canvas/internal/canvas"
)

// Kind is one type of Canvas content, stored as one local file per object.
type Kind interface {
	Spec() Spec
	// List returns every object of this kind in the course.
	List(ctx context.Context, c *canvas.Client, course string) ([]Remote, error)
	// Fetch returns the local file contents for one object.
	Fetch(ctx context.Context, c *canvas.Client, course, id string) ([]byte, error)
	// Push creates the object from local file contents when id is empty,
	// and updates it otherwise. When a create fails partway, the returned
	// Pushed carries the new ID so that a retry updates rather than
	// duplicates it.
	Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (Pushed, error)
	Delete(ctx context.Context, c *canvas.Client, course, id string) error
	// Check validates local file contents without sending anything and
	// returns the title used to match untracked files to Canvas objects.
	Check(data []byte) (title string, err error)
}

type Spec struct {
	Key        string // name in course.yml and the state file, e.g. "pages"
	Name       string // singular name used in messages
	Dir        string // default local directory
	Ext        string // local file extension, including the dot
	Markdown   bool   // whether .md files are rendered to Ext before pushing
	ModuleType string // module item type that links to this kind, e.g. "Page"
}

// Remote is a Canvas object as listed.
type Remote struct {
	ID    string
	Title string
	Slug  string // suggested filename without extension; also a page's URL
	// Version changes whenever the object's synced content changes in Canvas.
	Version string
}

type Pushed struct {
	Remote
	// Warnings report values Canvas did not keep, which it can drop
	// without returning an error.
	Warnings []string
	// Data, when non-nil, replaces the local file, for example to record
	// IDs that Canvas assigned to new quiz items.
	Data []byte
}

// Target is a kind as configured for one course.
type Target struct {
	Kind     Kind
	Dir      string
	PullOnly bool
}

func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimSuffix(b.String(), "-")
	if slug == "" {
		return "untitled"
	}
	return slug
}

// Ref identifies the Canvas object a synced file stands for.
type Ref struct {
	Kind       string // the kind's Spec().Key
	ModuleType string
	ID         string
	Slug       string
}

// Index resolves between synced files and their Canvas objects, for kinds
// whose content refers to other synced content, such as modules.
type Index interface {
	Ref(path string) (Ref, bool)
	// Find returns the path of the synced file whose object matches.
	Find(match func(Ref) bool) (string, bool)
}

// Linker is implemented by kinds that need an Index. The syncer links them
// before use and keeps the index current as it pushes and pulls, syncing
// kinds in order so that referenced content is synced first.
type Linker interface {
	Link(Index)
}

// Renderer renders Markdown with the course's settings (see package render).
type Renderer interface {
	// Render converts a Markdown page into the HTML file it stands for.
	Render(src []byte) ([]byte, error)
	// Fragment converts Markdown text to HTML, resolving file: and page:
	// links but adding no styles.
	Fragment(markdown string) (string, error)
	// Template executes a header value as a template over the course vars.
	Template(name, text string) (string, error)
}

// Compiler is implemented by kinds whose Markdown sources compile to their
// own file format rather than to an HTML page.
type Compiler interface {
	Compile(src []byte, r Renderer) ([]byte, error)
}
