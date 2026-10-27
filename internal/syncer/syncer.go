// Package syncer compares local content files with a Canvas course and moves
// changes in either direction.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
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
	Target kind.Target
	ID     string // Canvas ID; empty for files never pushed
	Change Change

	local  []byte       // contents to push (rendered for Markdown); nil when absent
	remote *kind.Remote // nil when absent from Canvas
	order  int          // the target's position, the order items are synced in
}

type Syncer struct {
	Client   *canvas.Client
	CourseID string
	Root     string
	Targets  []kind.Target
	Render   kind.Renderer // nil rejects Markdown files
	Out      io.Writer
	Warn     io.Writer // warnings; Out when nil
	DryRun   bool
	Force    bool
	Prune    bool // let push delete Canvas objects whose files were deleted

	state      *State
	stateDirty bool     // entries were dropped from state but not yet saved
	noGit      bool     // no git repository, so nothing is ignored
	refs       refIndex // synced files with a Canvas object, for kind.Linker
}

// refIndex implements kind.Index.
type refIndex map[string]kind.Ref

func (x refIndex) Ref(path string) (kind.Ref, bool) {
	r, ok := x[path]
	return r, ok
}

func (x refIndex) Find(match func(kind.Ref) bool) (string, bool) {
	paths := make([]string, 0, len(x))
	for p := range x {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		if match(x[p]) {
			return p, true
		}
	}
	return "", false
}

func ref(k kind.Kind, id, slug string) kind.Ref {
	spec := k.Spec()
	return kind.Ref{Kind: spec.Key, ModuleType: spec.ModuleType, ID: id, Slug: slug}
}

func New(client *canvas.Client, courseID, root string, targets []kind.Target, out io.Writer) (*Syncer, error) {
	state, err := LoadState(filepath.Join(root, StateFile))
	if err != nil {
		return nil, err
	}
	s := &Syncer{
		Client:   client,
		CourseID: courseID,
		Root:     root,
		Targets:  targets,
		Out:      out,
		state:    state,
		refs:     refIndex{},
	}
	for _, t := range targets {
		if l, ok := t.Kind.(kind.Linker); ok {
			l.Link(s.refs)
		}
	}
	return s, nil
}

// Status lists every item that differs from the last sync, limited to paths
// when any are given (a path may be a file or a directory).
func (s *Syncer) Status(ctx context.Context, paths []string) ([]Item, error) {
	clear(s.refs)
	var items []Item
	for i, t := range s.Targets {
		targetItems, err := s.targetStatus(ctx, t)
		if err != nil {
			return nil, err
		}
		for _, it := range targetItems {
			it.order = i
			if it.Change != Unchanged && matches(paths, it.Path) {
				items = append(items, it)
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	return items, nil
}

// Tracked returns every tracked file of the given target with its Canvas ID.
func (s *Syncer) Tracked(t kind.Target) map[string]string {
	out := map[string]string{}
	for p, e := range s.state.Entries {
		if e.Kind == t.Kind.Spec().Key {
			out[p] = e.ID
		}
	}
	return out
}

func (s *Syncer) targetStatus(ctx context.Context, t kind.Target) ([]Item, error) {
	spec := t.Kind.Spec()
	remotes, err := t.Kind.List(ctx, s.Client, s.CourseID)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", spec.Key, err)
	}
	remote := map[string]*kind.Remote{}
	for i := range remotes {
		remote[remotes[i].ID] = &remotes[i]
	}

	files, err := s.localFiles(t)
	if err != nil {
		return nil, err
	}
	// Ignored files are left alone: not pushed, never reported deleted (so
	// prune cannot delete their objects) and not pulled.
	var candidates []string
	candidates = append(candidates, files...)
	for p, e := range s.state.Entries {
		if e.Kind == spec.Key {
			candidates = append(candidates, p)
		}
	}
	ignored, err := s.ignored(candidates)
	if err != nil {
		return nil, err
	}
	var items []Item
	onDisk := map[string]bool{}
	for _, p := range files {
		if ignored[p] {
			continue
		}
		data, err := s.load(p, t.Kind)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		it := Item{Path: p, Target: t, local: data}
		onDisk[p] = true
		e := s.state.Entries[p]
		if e == nil {
			it.Change = LocalNew
			items = append(items, it)
			continue
		}
		it.ID, it.remote = e.ID, remote[e.ID]
		if it.remote != nil {
			s.refs[p] = ref(t.Kind, e.ID, it.remote.Slug)
		}
		localChanged := kind.Hash(data) != e.Hash
		switch {
		case it.remote == nil:
			it.Change = RemoteDeleted
		case it.remote.Version != e.Version && localChanged:
			it.Change = Conflict
		case localChanged:
			it.Change = LocalModified
		case it.remote.Version != e.Version:
			it.Change = RemoteModified
		}
		items = append(items, it)
	}

	tracked := map[string]bool{}
	taken := map[string]bool{}
	for p, e := range s.state.Entries {
		if e.Kind != spec.Key {
			continue
		}
		tracked[e.ID], taken[p] = true, true
		if onDisk[p] || ignored[p] {
			continue
		}
		if r := remote[e.ID]; r != nil {
			s.refs[p] = ref(t.Kind, e.ID, r.Slug)
		} else {
			// Gone on both sides, so there is nothing left to sync.
			delete(s.state.Entries, p)
			s.stateDirty = true
			continue
		}
		items = append(items, Item{Path: p, Target: t, ID: e.ID, Change: LocalDeleted, remote: remote[e.ID]})
	}

	ids := make([]string, 0, len(remote))
	for id := range remote {
		if !tracked[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var fresh []Item
	var freshPaths []string
	for _, id := range ids {
		r := remote[id]
		p := t.Dir + "/" + r.Slug + spec.Ext
		if taken[p] {
			p = t.Dir + "/" + r.Slug + "-" + id + spec.Ext
		}
		taken[p] = true
		fresh = append(fresh, Item{Path: p, Target: t, ID: id, Change: RemoteNew, remote: r})
		freshPaths = append(freshPaths, p)
	}
	if ignored, err = s.ignored(freshPaths); err != nil {
		return nil, err
	}
	for _, it := range fresh {
		if !ignored[it.Path] {
			items = append(items, it)
		}
	}
	return items, nil
}

// localFiles lists a target's files. A kind that accepts Markdown may have
// foo.md in place of foo.html, but not both.
func (s *Syncer) localFiles(t kind.Target) ([]string, error) {
	spec := t.Kind.Spec()
	exts := []string{spec.Ext}
	if spec.Markdown {
		exts = append(exts, ".md")
	}
	var files []string
	stems := map[string]string{}
	for _, ext := range exts {
		matches, err := filepath.Glob(filepath.Join(s.Root, filepath.FromSlash(t.Dir), "*"+ext))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			p := t.Dir + "/" + filepath.Base(m)
			stem := strings.TrimSuffix(p, ext)
			if other, ok := stems[stem]; ok {
				return nil, fmt.Errorf("%s and %s describe the same %s; keep one", other, p, spec.Name)
			}
			stems[stem] = p
			files = append(files, p)
		}
	}
	return files, nil
}

// load reads a local file, rendering Markdown into the file it stands for:
// an HTML page, or the kind's own format for a kind.Compiler.
func (s *Syncer) load(p string, k kind.Kind) ([]byte, error) {
	data, err := os.ReadFile(s.abs(p))
	if err != nil || !isMarkdown(p, k.Spec()) {
		return data, err
	}
	if s.Render == nil {
		return nil, errors.New("markdown rendering is not configured")
	}
	if c, ok := k.(kind.Compiler); ok {
		return c.Compile(data, s.Render)
	}
	return s.Render.Render(data)
}

func isMarkdown(p string, spec kind.Spec) bool {
	return spec.Markdown && strings.HasSuffix(p, ".md")
}

// Pull writes Canvas changes into local files. Local edits are never
// overwritten unless Force is set.
func (s *Syncer) Pull(ctx context.Context, paths []string) error {
	items, err := s.status(ctx, paths)
	if err != nil {
		return err
	}
	for _, it := range items {
		md := isMarkdown(it.Path, it.Target.Kind.Spec())
		switch it.Change {
		case RemoteModified, Conflict:
			if md {
				s.skip(it, "modified in Canvas, but generated from Markdown; edit the .md file, or push --force to overwrite the Canvas edit")
				continue
			}
			if it.Change == Conflict && !s.Force {
				s.skip(it, "modified in both; pull --force to replace it with the Canvas version")
				continue
			}
			err = s.pull(ctx, it)
		case RemoteNew:
			if _, statErr := os.Stat(s.abs(it.Path)); statErr == nil && !s.Force {
				s.skip(it, "an untracked local file has this name; push --force to adopt the Canvas %s, or pull --force to overwrite the file", it.Target.Kind.Spec().Name)
				continue
			}
			err = s.pull(ctx, it)
		case LocalDeleted:
			if md || !s.Force {
				s.skip(it, "deleted locally; push --prune to delete it in Canvas, or pull --force to restore it")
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
		if it.Target.PullOnly {
			if it.Change != RemoteNew && it.Change != RemoteModified {
				s.skip(it, "%s are pull-only in course.yml", it.Target.Kind.Spec().Key)
			}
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
			if !s.Force {
				s.skip(it, "modified in Canvas; run pull, or push --force to restore the repository's version")
				continue
			}
			err = s.push(ctx, it, it.ID)
		case LocalDeleted:
			err = s.delete(ctx, it)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// status is Status for commands that write. It orders items by target, so
// that content is synced before modules that refer to it, and persists the
// removal of entries that are gone on both sides.
func (s *Syncer) status(ctx context.Context, paths []string) ([]Item, error) {
	items, err := s.Status(ctx, paths)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].order < items[j].order })
	if !s.stateDirty || s.DryRun {
		return items, nil
	}
	return items, s.saveState()
}

// pushNew creates a Canvas object for an untracked file, unless one with the
// same title already exists, in which case Force adopts and overwrites it.
func (s *Syncer) pushNew(ctx context.Context, it Item, items []Item) error {
	spec := it.Target.Kind.Spec()
	title, err := it.Target.Kind.Check(it.local)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	for _, other := range items {
		if other.Target.Kind.Spec().Key != spec.Key || other.remote == nil || other.remote.Title != title {
			continue
		}
		if other.Change != RemoteNew {
			s.skip(it, "Canvas %s %q is already tracked by %s", spec.Name, title, other.Path)
			return nil
		}
		if !s.Force {
			s.skip(it, "Canvas already has a %s titled %q; push --force to adopt and overwrite it", spec.Name, title)
			return nil
		}
		return s.push(ctx, it, other.ID)
	}
	return s.push(ctx, it, "")
}

// push creates (id == "") or updates a Canvas object from a local file.
func (s *Syncer) push(ctx context.Context, it Item, id string) error {
	k := it.Target.Kind
	if _, err := k.Check(it.local); err != nil {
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

	res, err := k.Push(ctx, s.Client, s.CourseID, id, it.local)
	for _, w := range res.Warnings {
		s.warn("%s: %s", it.Path, w)
	}
	if err != nil {
		if res.ID == "" {
			res.ID = id
		}
		if s.state.Entries[it.Path] == nil && res.ID != "" {
			// Created or adopted but incomplete: track it with no hash, so
			// the file counts as modified and the next push finishes the job.
			s.state.Entries[it.Path] = &Entry{Kind: k.Spec().Key, ID: res.ID}
			if saveErr := s.saveState(); saveErr != nil {
				return saveErr
			}
		}
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	pushed := it.local
	if res.Data != nil && !isMarkdown(it.Path, k.Spec()) {
		if err := os.WriteFile(s.abs(it.Path), res.Data, 0o644); err != nil {
			return err
		}
		pushed = res.Data
	}
	s.state.Entries[it.Path] = &Entry{Kind: k.Spec().Key, ID: res.ID, Hash: kind.Hash(pushed), Version: res.Version}
	s.refs[it.Path] = ref(k, res.ID, res.Slug)
	return s.saveState()
}

func (s *Syncer) delete(ctx context.Context, it Item) error {
	if !s.Prune {
		s.skip(it, "deleted locally; push --prune to delete it in Canvas")
		return nil
	}
	if e := s.state.Entries[it.Path]; e != nil && e.Version != it.remote.Version && !s.Force {
		s.skip(it, "modified in Canvas since the last sync; push --prune --force to delete it anyway")
		return nil
	}
	s.report("delete", it)
	if s.DryRun {
		return nil
	}
	if err := it.Target.Kind.Delete(ctx, s.Client, s.CourseID, it.ID); err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	delete(s.state.Entries, it.Path)
	delete(s.refs, it.Path)
	return s.saveState()
}

func (s *Syncer) pull(ctx context.Context, it Item) error {
	s.report("pull", it)
	if s.DryRun {
		return nil
	}
	data, err := it.Target.Kind.Fetch(ctx, s.Client, s.CourseID, it.ID)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	file := s.abs(it.Path)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(file, data, 0o644); err != nil {
		return err
	}
	s.state.Entries[it.Path] = &Entry{
		Kind:    it.Target.Kind.Spec().Key,
		ID:      it.ID,
		Hash:    kind.Hash(data),
		Version: it.remote.Version,
	}
	s.refs[it.Path] = ref(it.Target.Kind, it.ID, it.remote.Slug)
	return s.saveState()
}

func (s *Syncer) abs(p string) string {
	return filepath.Join(s.Root, filepath.FromSlash(p))
}

func (s *Syncer) saveState() error {
	s.stateDirty = false
	return s.state.Save(filepath.Join(s.Root, StateFile))
}

func (s *Syncer) report(action string, it Item) {
	prefix := ""
	if s.DryRun {
		prefix = "(dry run) "
	}
	fmt.Fprintf(s.Out, "%s%-7s %s\n", prefix, action, it.Path)
}

func (s *Syncer) warn(format string, args ...any) {
	w := s.Warn
	if w == nil {
		w = s.Out
	}
	fmt.Fprintf(w, "warning: "+format+"\n", args...)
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

// Check validates every local file offline, without contacting Canvas:
// headers, Markdown rendering, quiz compilation, and that modules refer to
// files that exist. It returns one error per problem.
func (s *Syncer) Check() []error {
	var problems []error
	linkable := map[string]bool{} // files a module item can be
	moduleSet := map[string]bool{}
	type moduleFile struct {
		path string
		data []byte
	}
	var moduleFiles []moduleFile
	for _, t := range s.Targets {
		spec := t.Kind.Spec()
		files, err := s.localFiles(t)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		ignored, _ := s.ignored(files)
		for _, p := range files {
			if ignored[p] {
				continue
			}
			data, err := s.load(p, t.Kind)
			if err == nil {
				_, err = t.Kind.Check(data)
			}
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", p, err))
				continue
			}
			if spec.ModuleType != "" {
				linkable[p] = true
			}
			if spec.Key == "modules" {
				moduleSet[p] = true
				moduleFiles = append(moduleFiles, moduleFile{p, data})
			}
		}
	}
	for _, m := range moduleFiles {
		content, prereqs, err := modules.References(m.data)
		if err != nil {
			continue // reported above
		}
		for _, c := range content {
			if !linkable[c] {
				problems = append(problems, fmt.Errorf("%s: item %s is not a synced file that a module can list", m.path, c))
			}
		}
		for _, p := range prereqs {
			if !moduleSet[p] {
				problems = append(problems, fmt.Errorf("%s: prerequisite %s is not a module file", m.path, p))
			}
		}
	}
	return problems
}
