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

// Spec describes a kind's files. A file's name says its kind: a page is
// name.page.html (or name.page.md, when the kind accepts Markdown), and so
// on, wherever it is in the repository. A kind with a FileName, such as a
// module's module.yml, has one file per directory instead.
type Spec struct {
	Key        string // name in course.yml and the state file, e.g. "pages"
	Name       string // singular name used in messages and by "new", e.g. "page"
	Suffix     string // marks the kind's files, e.g. "page" in name.page.html
	FileName   string // the whole file name, for one-per-directory kinds
	Ext        string // local file extension, including the dot
	Markdown   bool   // whether .md files are rendered to Ext before pushing
	ModuleType string // module item type that links to this kind, e.g. "Page"
	// Authored files are written by hand, so pull overwrites them with
	// Canvas's version only when forced.
	Authored bool
	// Link is the URL of an object within its course, with {id} or {slug}
	// standing for the object's, for content that Markdown links to by
	// path ("assignments/{id}"); empty when it cannot be linked to.
	Link string
	// Assets marks the kind of plain files (PDFs, images, slides): every
	// file under the module and unfiled directories whose name no other
	// kind matches. They are pushed, and pulled only on request.
	Assets bool
}

// Exts returns the extensions the kind's files may have.
func (s Spec) Exts() []string {
	if s.Markdown {
		return []string{s.Ext, ".md"}
	}
	return []string{s.Ext}
}

// Match reports whether a file name is one of the kind's files, and returns
// its extension.
func (s Spec) Match(name string) (ext string, ok bool) {
	if s.FileName != "" {
		return s.Ext, name == s.FileName
	}
	for _, ext := range s.Exts() {
		stem, found := strings.CutSuffix(name, "."+s.Suffix+ext)
		if found && stem != "" {
			return ext, true
		}
	}
	return "", false
}

// File returns the path of a new file for an object in dir ("" for the
// repository root), named after its slug. A one-per-directory kind's file
// goes in a new directory named after the slug.
func (s Spec) File(dir, slug string) string {
	name := slug + "." + s.Suffix + s.Ext
	if s.FileName != "" {
		name = slug + "/" + s.FileName
	}
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// Remote is a Canvas object as listed.
type Remote struct {
	ID    string
	Title string
	Slug  string // suggested filename without extension; also a page's URL
	// Version changes whenever the object's synced content changes in Canvas.
	Version string
	// Contains lists the content a module holds, in order, so that pulled
	// content can be placed in its module's directory.
	Contains []Ref
	// Path is the repository path the object belongs at, for a Located
	// kind, whose objects' place in Canvas follows their files' paths.
	Path string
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

// Relative is implemented by kinds whose files refer to other files by
// paths relative to their own directory. The kind itself works with
// repository paths; the syncer calls Relocate to convert a file's
// references from one directory to another, "" meaning repository paths.
type Relative interface {
	Relocate(data []byte, from, to string) ([]byte, error)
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
	// ReadFile reads a file of the course repository, by its slash-separated
	// path from the root, for content that includes other files.
	ReadFile(path string) ([]byte, error)
	// In returns a renderer for a file in dir ("" for the root), whose
	// links to repository files (from the root, or relative to dir when
	// they start with ./ or ../) files resolves to their Canvas URLs; a
	// nil files keeps the renderer's own.
	In(dir string, files FileLinker) Renderer
}

// Includer is implemented by kinds whose files include other files, such
// as quizzes' question files. Includable files are not synced themselves;
// the syncer checks them, and including files change when they do.
type Includer interface {
	// Includable reports whether a file name is one the kind's files can
	// include.
	Includable(name string) bool
	// CheckInclude validates an includable file, by its repository path.
	CheckInclude(path string, r Renderer) error
}

// Located is implemented by kinds whose objects' place in Canvas follows
// their files' paths, such as files in Canvas's folders. The syncer pushes
// them with PushAt, matches untracked files to Canvas objects by path
// rather than title, and treats a file whose path differs from its
// object's (Remote.Path) as modified, so that push moves the object.
//
// Their settings are git attributes of their files (in .gitattributes),
// named by Attributes, so that a pattern can set them for many files.
type Located interface {
	PushAt(ctx context.Context, c *canvas.Client, course string, f LocatedFile) (Pushed, error)
	// Attributes names the git attributes that hold an object's settings.
	Attributes() []string
	// CheckAttributes validates a file's attributes, by name; unset ones
	// are absent.
	CheckAttributes(attrs map[string]string) error
}

// Editor is implemented by kinds whose objects people other than the
// course's staff can change in Canvas, such as pages students may edit and
// discussions they may start. EditedBy returns the Canvas user ID of who
// last edited (or wrote) an object, "" when Canvas does not say.
type Editor interface {
	EditedBy(ctx context.Context, c *canvas.Client, course, id string) (string, error)
}

// LocatedFile is a file of a Located kind to push.
type LocatedFile struct {
	ID    string            // the object's, empty to create one
	Path  string            // the file's repository path
	Data  []byte            // the file's contents; nil when unchanged since the last push
	Attrs map[string]string // its settings, see Located.Attributes
}

// FileLinker resolves a link to a file of the repository, given by its
// path from the root, to its Canvas URL: a plain file's (an image's
// preview URL when image is set) or synced content's. ok is false when
// the path is neither.
type FileLinker func(path string, image bool) (url string, ok bool, err error)

// Compiler is implemented by kinds whose Markdown sources compile to their
// own file format rather than to an HTML page.
type Compiler interface {
	Compile(src []byte, r Renderer) ([]byte, error)
}
