// Package syncer compares local content files with a Canvas course and moves
// changes in either direction.
package syncer

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/resource"
)

type Change int

const (
	Unchanged Change = iota
	LocalNew
	LocalModified
	RemoteModified
	Conflict
	LocalDeleted
	RemoteNew
	RemoteDeleted
)

func (c Change) String() string {
	return [...]string{
		Unchanged:      "unchanged",
		LocalNew:       "new locally",
		LocalModified:  "modified locally",
		RemoteModified: "modified in Canvas",
		Conflict:       "modified in both",
		LocalDeleted:   "deleted locally",
		RemoteNew:      "only in Canvas",
		RemoteDeleted:  "deleted in Canvas",
	}[c]
}

// Item is one local file or Canvas object and how it differs from the last sync.
type Item struct {
	Path   string // slash-separated, relative to the repository root
	Kind   resource.Kind
	ID     string // Canvas ID; empty for files never pushed
	Change Change

	local  []byte        // file contents; nil when the file is absent
	remote canvas.Object // listing entry; nil when absent from Canvas
}

type Syncer struct {
	Client   *canvas.Client
	CourseID string
	Root     string
	Kinds    []resource.Kind
	Out      io.Writer
	DryRun   bool
	Force    bool

	state  *State
	pruned bool // entries were dropped from state but not yet saved
}

func New(client *canvas.Client, courseID, root string, out io.Writer) (*Syncer, error) {
	state, err := LoadState(filepath.Join(root, StateFile))
	if err != nil {
		return nil, err
	}
	return &Syncer{
		Client:   client,
		CourseID: courseID,
		Root:     root,
		Kinds:    resource.Kinds,
		Out:      out,
		state:    state,
	}, nil
}

// Status lists every item that differs from the last sync, limited to paths
// when any are given (a path may be a file or a directory).
func (s *Syncer) Status(ctx context.Context, paths []string) ([]Item, error) {
	var items []Item
	for _, k := range s.Kinds {
		kindItems, err := s.kindStatus(ctx, k)
		if err != nil {
			return nil, err
		}
		for _, it := range kindItems {
			if it.Change != Unchanged && matches(paths, it.Path) {
				items = append(items, it)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, nil
}

func (s *Syncer) kindStatus(ctx context.Context, k resource.Kind) ([]Item, error) {
	objs, err := s.Client.List(ctx, s.collection(k))
	if err != nil {
		return nil, err
	}
	remote := map[string]canvas.Object{}
	for _, o := range objs {
		remote[k.ID(o)] = o
	}

	files, err := filepath.Glob(filepath.Join(s.Root, k.Dir, "*.html"))
	if err != nil {
		return nil, err
	}
	var items []Item
	onDisk := map[string]bool{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		it := Item{Path: k.Dir + "/" + filepath.Base(f), Kind: k, local: data}
		onDisk[it.Path] = true
		e := s.state.Entries[it.Path]
		if e == nil {
			it.Change = LocalNew
			items = append(items, it)
			continue
		}
		it.ID, it.remote = e.ID, remote[e.ID]
		localChanged := hash(data) != e.Hash
		switch {
		case it.remote == nil:
			it.Change = RemoteDeleted
		case resource.UpdatedAt(it.remote) != e.UpdatedAt && localChanged:
			it.Change = Conflict
		case localChanged:
			it.Change = LocalModified
		case resource.UpdatedAt(it.remote) != e.UpdatedAt:
			it.Change = RemoteModified
		}
		items = append(items, it)
	}

	tracked := map[string]bool{}
	taken := map[string]bool{}
	for p, e := range s.state.Entries {
		if e.Kind != k.Name {
			continue
		}
		tracked[e.ID], taken[p] = true, true
		if onDisk[p] {
			continue
		}
		if remote[e.ID] == nil {
			// Gone on both sides, so there is nothing left to sync.
			delete(s.state.Entries, p)
			s.pruned = true
			continue
		}
		items = append(items, Item{Path: p, Kind: k, ID: e.ID, Change: LocalDeleted, remote: remote[e.ID]})
	}

	ids := make([]string, 0, len(remote))
	for id := range remote {
		if !tracked[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		o := remote[id]
		p := k.Dir + "/" + k.Slug(o) + ".html"
		if taken[p] {
			p = k.Dir + "/" + k.Slug(o) + "-" + id + ".html"
		}
		taken[p] = true
		items = append(items, Item{Path: p, Kind: k, ID: id, Change: RemoteNew, remote: o})
	}
	return items, nil
}

// status is Status for commands that write, which also persist the removal
// of entries that are gone on both sides.
func (s *Syncer) status(ctx context.Context, paths []string) ([]Item, error) {
	items, err := s.Status(ctx, paths)
	if err != nil || !s.pruned || s.DryRun {
		return items, err
	}
	return items, s.saveState()
}

// Pull writes Canvas changes into local files. Local edits are never
// overwritten unless Force is set.
func (s *Syncer) Pull(ctx context.Context, paths []string) error {
	items, err := s.status(ctx, paths)
	if err != nil {
		return err
	}
	for _, it := range items {
		switch it.Change {
		case RemoteModified:
			err = s.pull(ctx, it)
		case RemoteNew:
			if _, statErr := os.Stat(s.abs(it.Path)); statErr == nil && !s.Force {
				s.skip(it, "an untracked local file has this name; push --force to adopt the Canvas %s, or pull --force to overwrite the file", it.Kind.Name)
				continue
			}
			err = s.pull(ctx, it)
		case Conflict, LocalDeleted:
			if !s.Force {
				s.skip(it, "%s; pull --force to replace it with the Canvas version", it.Change)
				continue
			}
			err = s.pull(ctx, it)
		case RemoteDeleted:
			s.skip(it, "deleted in Canvas; delete the file, or push --force to recreate it")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Push uploads local changes to Canvas. Edits made in Canvas since the last
// sync are never overwritten unless Force is set.
func (s *Syncer) Push(ctx context.Context, paths []string) error {
	items, err := s.status(ctx, nil)
	if err != nil {
		return err
	}
	for _, it := range items {
		if !matches(paths, it.Path) {
			continue
		}
		switch it.Change {
		case LocalNew:
			err = s.pushNew(ctx, it, items)
		case LocalModified:
			err = s.push(ctx, it, it.ID)
		case Conflict:
			if !s.Force {
				s.skip(it, "modified in Canvas since the last sync; pull first, or push --force to overwrite")
				continue
			}
			err = s.push(ctx, it, it.ID)
		case RemoteDeleted:
			if !s.Force {
				s.skip(it, "deleted in Canvas; push --force to recreate it")
				continue
			}
			err = s.push(ctx, it, "")
		case RemoteModified:
			s.skip(it, "modified in Canvas; run pull")
		case LocalDeleted:
			s.skip(it, "deleted locally; delete it in Canvas by hand")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// pushNew creates a Canvas object for an untracked file, unless one with the
// same title already exists, in which case Force adopts and overwrites it.
func (s *Syncer) pushNew(ctx context.Context, it Item, items []Item) error {
	doc, err := resource.Parse(it.local)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	title, _ := doc.Get(it.Kind.Fields[0].Key)
	for _, other := range items {
		if other.Kind.Name != it.Kind.Name || other.remote == nil || it.Kind.Title(other.remote) != title {
			continue
		}
		if other.Change != RemoteNew {
			s.skip(it, "Canvas %s %q is already tracked by %s", it.Kind.Name, title, other.Path)
			return nil
		}
		if !s.Force {
			s.skip(it, "Canvas already has a %s titled %q; push --force to adopt and overwrite it", it.Kind.Name, title)
			return nil
		}
		return s.push(ctx, it, other.ID)
	}
	return s.push(ctx, it, "")
}

// push creates (id == "") or updates a Canvas object from a local file.
func (s *Syncer) push(ctx context.Context, it Item, id string) error {
	doc, err := resource.Parse(it.local)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	body, err := it.Kind.Payload(doc)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	if id == "" {
		s.report("create", it)
	} else {
		s.report("update", it)
	}
	if s.DryRun {
		return nil
	}

	var obj canvas.Object
	if id == "" {
		obj, err = s.Client.Post(ctx, s.collection(it.Kind), body)
	} else {
		obj, err = s.Client.Put(ctx, s.collection(it.Kind)+"/"+url.PathEscape(id), body)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	s.state.Entries[it.Path] = &Entry{
		Kind:      it.Kind.Name,
		ID:        it.Kind.ID(obj),
		Hash:      hash(it.local),
		UpdatedAt: resource.UpdatedAt(obj),
	}
	return s.saveState()
}

func (s *Syncer) pull(ctx context.Context, it Item) error {
	s.report("pull", it)
	if s.DryRun {
		return nil
	}
	obj, err := s.Client.Get(ctx, s.collection(it.Kind)+"/"+url.PathEscape(it.ID))
	if err != nil {
		return err
	}
	data := it.Kind.FromRemote(obj).Render()
	file := s.abs(it.Path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	s.state.Entries[it.Path] = &Entry{
		Kind:      it.Kind.Name,
		ID:        it.ID,
		Hash:      hash(data),
		UpdatedAt: resource.UpdatedAt(obj),
	}
	return s.saveState()
}

func (s *Syncer) collection(k resource.Kind) string {
	return "/courses/" + url.PathEscape(s.CourseID) + "/" + k.Collection
}

func (s *Syncer) abs(p string) string {
	return filepath.Join(s.Root, filepath.FromSlash(p))
}

func (s *Syncer) saveState() error {
	return s.state.Save(filepath.Join(s.Root, StateFile))
}

func (s *Syncer) report(action string, it Item) {
	prefix := ""
	if s.DryRun {
		prefix = "(dry run) "
	}
	fmt.Fprintf(s.Out, "%s%-7s %s\n", prefix, action, it.Path)
}

func (s *Syncer) skip(it Item, format string, args ...any) {
	fmt.Fprintf(s.Out, "skip    %s: %s\n", it.Path, fmt.Sprintf(format, args...))
}

func matches(paths []string, p string) bool {
	if len(paths) == 0 {
		return true
	}
	for _, want := range paths {
		want = strings.TrimSuffix(path.Clean(want), "/")
		if p == want || strings.HasPrefix(p, want+"/") || want == "." {
			return true
		}
	}
	return false
}
