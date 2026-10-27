// Package files syncs plain files, such as PDFs, images and slides, with a
// course's files in Canvas.
//
// A file's place in Canvas follows its path in the repository: a file
// under modules/ goes in the Canvas folder of the same path
// (modules/week-1/syllabus.pdf in the folder modules/week-1), and a file
// under unfiled/ in the folder of its path below unfiled/, so
// unfiled/syllabus.pdf is at the top of the course's files. Every Canvas
// file has a repository path the same way, which pull uses.
//
// Canvas replaces a file's contents by uploading a new file over it, which
// gets a new ID; Canvas points module items and links at the new file, and
// the syncer re-renders the pages that link to it.
//
// Who can see a file is set with git attributes, in .gitattributes:
//
//	modules/*/solutions/** canvas-access=hidden
//	modules/week-5/*.pdf   canvas-unlock-at=2026-11-02T08:00:00-07:00
//
// canvas-access is published (the default), hidden (only through links
// to it) or unpublished; canvas-unlock-at and canvas-lock-at are times
// (RFC 3339) when students can start and stop seeing it.
package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

// Directories whose files are synced, by repository path.
const (
	Modules = "modules"
	Unfiled = "unfiled"
)

type Kind struct{}

func New() Kind {
	return Kind{}
}

func (Kind) Spec() kind.Spec {
	return kind.Spec{Key: "files", Name: "file", ModuleType: "File", Assets: true}
}

// Synced reports whether a repository path is in a directory whose files
// are synced.
func Synced(p string) bool {
	return strings.HasPrefix(p, Modules+"/") || strings.HasPrefix(p, Unfiled+"/")
}

// Folder is the Canvas folder a repository file goes in, as a path from
// the course's root folder ("" for the root).
func Folder(p string) string {
	dir := path.Dir(p)
	if dir == Unfiled {
		return ""
	}
	return strings.TrimPrefix(dir, Unfiled+"/")
}

// RepoPath is the repository path of a Canvas file named name in the
// folder at folder, a path from the course's root folder.
func RepoPath(folder, name string) string {
	if folder == Modules || strings.HasPrefix(folder, Modules+"/") {
		return path.Join(folder, name)
	}
	return path.Join(Unfiled, folder, name)
}

func (Kind) List(ctx context.Context, c *canvas.Client, course string) ([]kind.Remote, error) {
	folders, err := c.List(ctx, coursePath(course)+"/folders")
	if err != nil {
		return nil, err
	}
	// Folders' full names start with the root folder's ("course files").
	names := map[string]string{}
	root := ""
	for _, f := range folders {
		if f["parent_folder_id"] == nil {
			root = str(f["full_name"])
		}
	}
	for _, f := range folders {
		names[str(f["id"])] = strings.TrimPrefix(strings.TrimPrefix(str(f["full_name"]), root), "/")
	}
	objs, err := c.List(ctx, coursePath(course)+"/files")
	if err != nil {
		return nil, err
	}
	out := make([]kind.Remote, 0, len(objs))
	for _, o := range objs {
		out = append(out, remote(o, names[str(o["folder_id"])]))
	}
	return out, nil
}

func remote(o canvas.Object, folder string) kind.Remote {
	name := str(o["display_name"])
	p := RepoPath(folder, name)
	return kind.Remote{ID: str(o["id"]), Title: p, Slug: name, Path: p, Version: version(o)}
}

// version changes with a file's contents, place and access. Not
// updated_at: Canvas touches that after the upload and when content links
// to the file.
func version(o canvas.Object) string {
	return kind.Hash([]byte(fmt.Sprint(o["modified_at"], "|", o["size"], "|", o["folder_id"], "|", o["display_name"],
		"|", o["locked"], "|", o["hidden"], "|", o["lock_at"], "|", o["unlock_at"])))
}

// The git attributes that set a file's access.
const (
	AccessAttr   = "canvas-access"
	UnlockAtAttr = "canvas-unlock-at"
	LockAtAttr   = "canvas-lock-at"
)

func (Kind) Attributes() []string {
	return []string{AccessAttr, UnlockAtAttr, LockAtAttr}
}

func (Kind) CheckAttributes(attrs map[string]string) error {
	switch v := attrs[AccessAttr]; v {
	case "", "published", "hidden", "unpublished":
	default:
		return fmt.Errorf("%s is published, hidden or unpublished, not %q", AccessAttr, v)
	}
	for _, name := range []string{UnlockAtAttr, LockAtAttr} {
		if v, ok := attrs[name]; ok {
			if _, err := time.Parse(time.RFC3339, v); err != nil {
				return fmt.Errorf("%s: %q is not a time like 2026-11-02T08:00:00-07:00", name, v)
			}
		}
	}
	return nil
}

// access returns the file settings attrs give, as the API takes them.
func access(attrs map[string]string) map[string]any {
	when := func(name string) any {
		if v, ok := attrs[name]; ok {
			t, _ := time.Parse(time.RFC3339, v)
			return t.UTC().Format(time.RFC3339)
		}
		return nil
	}
	return map[string]any{
		"locked":    attrs[AccessAttr] == "unpublished",
		"hidden":    attrs[AccessAttr] == "hidden",
		"unlock_at": when(UnlockAtAttr),
		"lock_at":   when(LockAtAttr),
	}
}

// sameAccess reports whether a Canvas file has the settings want.
func sameAccess(f canvas.Object, want map[string]any) bool {
	for k, v := range want {
		have := f[k]
		if t, ok := have.(string); ok {
			if parsed, err := time.Parse(time.RFC3339, t); err == nil {
				have = parsed.UTC().Format(time.RFC3339)
			}
		}
		if have == false && v == false || have == nil && v == nil {
			continue
		}
		if fmt.Sprint(have) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

func (Kind) Fetch(ctx context.Context, c *canvas.Client, course, id string) ([]byte, error) {
	f, err := c.Get(ctx, "/api/v1/files/"+url.PathEscape(id))
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	if err := c.Download(ctx, str(f["url"]), &b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (Kind) Push(ctx context.Context, c *canvas.Client, course, id string, data []byte) (kind.Pushed, error) {
	return kind.Pushed{}, errors.New("files are pushed by path")
}

// PushAt uploads a file to the folder its path gives, over the file that
// is there, and sets its access. A tracked file that has moved is moved in
// Canvas first, so that it keeps its module items; one whose contents are
// unchanged is not uploaded again.
func (k Kind) PushAt(ctx context.Context, c *canvas.Client, course string, f kind.LocatedFile) (kind.Pushed, error) {
	if err := k.CheckAttributes(f.Attrs); err != nil {
		return kind.Pushed{}, err
	}
	folder, name := Folder(f.Path), path.Base(f.Path)
	id, data := f.ID, f.Data
	if id != "" {
		current, err := c.Get(ctx, "/api/v1/files/"+url.PathEscape(id))
		var apiErr *canvas.Error
		switch {
		case errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound:
			id = "" // deleted in Canvas: upload it anew
		case err != nil:
			return kind.Pushed{}, err
		default:
			if err := move(ctx, c, course, id, current, folder, name); err != nil {
				return kind.Pushed{}, err
			}
		}
	}
	if id == "" || data != nil {
		if data == nil {
			return kind.Pushed{}, errors.New("the file's contents are needed to upload it")
		}
		up, err := c.Upload(ctx, course, folder, name, contentType(name, data), data)
		if err != nil {
			return kind.Pushed{}, err
		}
		id = str(up["id"])
	}
	// The upload's reply lacks modified_at, which the version needs.
	file, err := c.Get(ctx, "/api/v1/files/"+url.PathEscape(id))
	if err != nil {
		return kind.Pushed{Remote: kind.Remote{ID: id}}, err
	}
	if want := access(f.Attrs); !sameAccess(file, want) {
		if file, err = c.Put(ctx, "/api/v1/files/"+url.PathEscape(id), want); err != nil {
			return kind.Pushed{Remote: kind.Remote{ID: id}}, err
		}
	}
	return kind.Pushed{Remote: remote(file, folder)}, nil
}

// move puts a Canvas file in folder under name, when it is elsewhere.
func move(ctx context.Context, c *canvas.Client, course, id string, current canvas.Object, folder, name string) error {
	target, err := folderID(ctx, c, course, folder)
	if err != nil {
		return err
	}
	if str(current["folder_id"]) == target && str(current["display_name"]) == name {
		return nil
	}
	_, err = c.Put(ctx, "/api/v1/files/"+url.PathEscape(id), map[string]any{
		"parent_folder_id": target, "name": name, "on_duplicate": "overwrite",
	})
	return err
}

// folderID returns the ID of the folder at folder, creating it if needed.
func folderID(ctx context.Context, c *canvas.Client, course, folder string) (string, error) {
	byPath := coursePath(course) + "/folders/by_path"
	for _, seg := range strings.Split(folder, "/") {
		if seg != "" {
			byPath += "/" + url.PathEscape(seg)
		}
	}
	chain, err := c.List(ctx, byPath)
	var apiErr *canvas.Error
	switch {
	case err == nil && len(chain) > 0:
		return str(chain[len(chain)-1]["id"]), nil
	case err != nil && !(errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound):
		return "", err
	}
	parent := path.Dir(folder)
	if parent == "." {
		parent = ""
	}
	f, err := c.Post(ctx, coursePath(course)+"/folders", map[string]any{"name": path.Base(folder), "parent_folder_path": parent})
	if err != nil {
		return "", err
	}
	return str(f["id"]), nil
}

func (Kind) Delete(ctx context.Context, c *canvas.Client, course, id string) error {
	return c.Delete(ctx, "/api/v1/files/"+url.PathEscape(id))
}

// lfsPointer starts the text git leaves in place of a Git LFS file that
// has not been fetched.
var lfsPointer = []byte("version https://git-lfs.github.com/spec/v1\n")

// Check rejects Git LFS pointers, which would replace the file in Canvas
// with a few lines of text. Files are matched by path, so it gives no
// title.
func (Kind) Check(data []byte) (string, error) {
	if len(data) < 1024 && bytes.HasPrefix(data, lfsPointer) {
		return "", errors.New("is a Git LFS pointer, not the file; run git lfs pull")
	}
	return "", nil
}

func contentType(name string, data []byte) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return http.DetectContentType(data)
}

func coursePath(course string) string {
	return "/api/v1/courses/" + url.PathEscape(course)
}

func str(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
