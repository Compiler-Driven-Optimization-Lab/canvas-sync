// Package syncer compares local content files with a Canvas course and moves
// changes in either direction.
//
// Content files may be anywhere in the repository; a file's name says its
// kind (see kind.Spec). Content pulled from Canvas is written into the
// directory of the first module that lists it, or into Unfiled.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
)

// Unfiled is the directory pulled content that no module lists goes in.
const Unfiled = "unfiled"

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
	files, err := s.Files()
	if err != nil {
		return nil, err
	}
	remotes := make([][]kind.Remote, len(s.Targets))
	for i, t := range s.Targets {
		if remotes[i], err = t.Kind.List(ctx, s.Client, s.CourseID); err != nil {
			return nil, fmt.Errorf("listing %s: %w", t.Kind.Spec().Key, err)
		}
	}
	fresh := s.place(remotes)
	var items []Item
	for i, t := range s.Targets {
		targetItems, err := s.targetStatus(t, remotes[i], files[t.Kind.Spec().Key], fresh)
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

// place chooses the paths that pull writes untracked Canvas objects to,
// keyed by kind and ID: a module's file goes in a new directory under
// modules/, and content in the directory of the first module that lists it,
// or in Unfiled.
func (s *Syncer) place(remotes [][]kind.Remote) map[string]string {
	tracked := map[string]string{}
	taken := map[string]bool{}
	for p, e := range s.state.Entries {
		tracked[e.Kind+"/"+e.ID] = p
		taken[p] = true
	}
	fresh := map[string]string{}
	claim := func(spec kind.Spec, dir string, r kind.Remote) string {
		p := spec.File(dir, r.Slug)
		if taken[p] {
			p = spec.File(dir, r.Slug+"-"+r.ID)
		}
		taken[p] = true
		fresh[spec.Key+"/"+r.ID] = p
		return p
	}
	home := map[kind.Ref]string{}
	for i, t := range s.Targets {
		spec := t.Kind.Spec()
		if spec.Key != "modules" {
			continue
		}
		for _, r := range remotes[i] {
			p, ok := tracked[spec.Key+"/"+r.ID]
			if !ok {
				p = claim(spec, "modules", r)
			}
			for _, c := range r.Contains {
				if _, ok := home[c]; !ok {
					home[c] = path.Dir(p)
				}
			}
		}
	}
	for i, t := range s.Targets {
		spec := t.Kind.Spec()
		if spec.Key == "modules" {
			continue
		}
		for _, r := range remotes[i] {
			if _, ok := tracked[spec.Key+"/"+r.ID]; ok {
				continue
			}
			c := kind.Ref{ModuleType: spec.ModuleType, ID: r.ID}
			if spec.ModuleType == "Page" {
				c = kind.Ref{ModuleType: "Page", Slug: r.Slug}
			}
			dir, ok := home[c]
			if !ok {
				dir = Unfiled
			}
			claim(spec, dir, r)
		}
	}
	return fresh
}

func (s *Syncer) targetStatus(t kind.Target, remotes []kind.Remote, files []string, fresh map[string]string) ([]Item, error) {
	spec := t.Kind.Spec()
	remote := map[string]*kind.Remote{}
	for i := range remotes {
		remote[remotes[i].ID] = &remotes[i]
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
	for p, e := range s.state.Entries {
		if e.Kind != spec.Key {
			continue
		}
		tracked[e.ID] = true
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
	var pulled []Item
	var freshPaths []string
	for _, id := range ids {
		p := fresh[spec.Key+"/"+id]
		pulled = append(pulled, Item{Path: p, Target: t, ID: id, Change: RemoteNew, remote: remote[id]})
		freshPaths = append(freshPaths, p)
	}
	if ignored, err = s.ignored(freshPaths); err != nil {
		return nil, err
	}
	for _, it := range pulled {
		if !ignored[it.Path] {
			items = append(items, it)
		}
	}
	return items, nil
}

// Files finds every content file in the repository, outside directories
// whose names start with a dot, keyed by kind. A kind that accepts Markdown
// may have foo.page.md in place of foo.page.html, but not both.
func (s *Syncer) Files() (map[string][]string, error) {
	files := map[string][]string{}
	stems := map[string]string{}
	err := s.walk(func(p, name string) error {
		for _, t := range s.Targets {
			spec := t.Kind.Spec()
			ext, ok := spec.Match(name)
			if !ok {
				continue
			}
			stem := strings.TrimSuffix(p, ext)
			if other, ok := stems[stem]; ok {
				return fmt.Errorf("%s and %s describe the same %s; keep one", other, p, spec.Name)
			}
			stems[stem] = p
			files[spec.Key] = append(files[spec.Key], p)
		}
		return nil
	})
	return files, err
}

// walk calls fn with the repository path and name of every file outside
// directories whose names start with a dot.
func (s *Syncer) walk(fn func(p, name string) error) error {
	return filepath.WalkDir(s.Root, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if abs != s.Root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(s.Root, abs)
		if err != nil {
			return err
		}
		return fn(filepath.ToSlash(rel), d.Name())
	})
}

// includable reports whether a file name is one that a kind's files
// include, such as a quiz's question file.
func (s *Syncer) includable(name string) bool {
	for _, t := range s.Targets {
		if in, ok := t.Kind.(kind.Includer); ok && in.Includable(name) {
			return true
		}
	}
	return false
}

// checkIncludes checks every includable file that is not ignored.
func (s *Syncer) checkIncludes() []error {
	var problems []error
	for _, t := range s.Targets {
		in, ok := t.Kind.(kind.Includer)
		if !ok || s.Render == nil {
			continue
		}
		var paths []string
		if err := s.walk(func(p, name string) error {
			if in.Includable(name) {
				paths = append(paths, p)
			}
			return nil
		}); err != nil {
			return []error{err}
		}
		ignored, _ := s.ignored(paths)
		for _, p := range paths {
			if ignored[p] {
				continue
			}
			if err := in.CheckInclude(p, s.Render); err != nil {
				problems = append(problems, err)
			}
		}
	}
	return problems
}

// dir returns the directory of a repository path, "" for the root.
func dir(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

// load reads a local file in the form the kind pushes: Markdown rendered
// into the file it stands for (an HTML page, or the kind's own format for a
// kind.Compiler), and a kind.Relative file's references made repository
// paths.
func (s *Syncer) load(p string, k kind.Kind) ([]byte, error) {
	data, err := os.ReadFile(s.abs(p))
	if err != nil {
		return nil, err
	}
	if r, ok := k.(kind.Relative); ok {
		return r.Relocate(data, dir(p), "")
	}
	if !isMarkdown(p, k.Spec()) {
		return data, nil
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
			if it.Target.Kind.Spec().Authored && !s.Force {
				s.skip(it, "modified in Canvas; pull --force to rewrite the file from Canvas (dropping its comments), or push --force to restore the repository's version")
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
	k := it.Target.Kind
	data, err := k.Fetch(ctx, s.Client, s.CourseID, it.ID)
	if err == nil {
		if r, ok := k.(kind.Relative); ok {
			data, err = r.Relocate(data, "", dir(it.Path))
		}
	}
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
	loaded, err := s.load(it.Path, k)
	if err != nil {
		return fmt.Errorf("%s: %w", it.Path, err)
	}
	s.state.Entries[it.Path] = &Entry{
		Kind:    k.Spec().Key,
		ID:      it.ID,
		Hash:    kind.Hash(loaded),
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
// headers, Markdown rendering, quiz compilation (question files included),
// and that modules refer to files that exist. It returns one error per
// problem, and warns about content a module's directory holds but the
// module does not list, and about files there whose names give no kind.
func (s *Syncer) Check() []error {
	files, err := s.Files()
	if err != nil {
		return []error{err}
	}
	var problems []error
	linkable := map[string]bool{} // files a module item can be
	content := map[string]bool{}  // every content file
	moduleSet := map[string]bool{}
	type moduleFile struct {
		path string
		data []byte
	}
	var moduleFiles []moduleFile
	for _, t := range s.Targets {
		spec := t.Kind.Spec()
		ignored, _ := s.ignored(files[spec.Key])
		for _, p := range files[spec.Key] {
			if ignored[p] {
				continue
			}
			content[p] = true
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
	problems = append(problems, s.checkIncludes()...)
	listed := map[string]bool{}
	for _, m := range moduleFiles {
		refs, prereqs, err := modules.References(m.data)
		if err != nil {
			continue // reported above
		}
		for _, c := range refs {
			listed[c] = true
			if !linkable[c] {
				problems = append(problems, fmt.Errorf("%s: item %s is not a synced file that a module can list", m.path, c))
			}
		}
		for _, p := range prereqs {
			if !moduleSet[p] {
				problems = append(problems, fmt.Errorf("%s: prerequisite %s is not a module", m.path, p))
			}
		}
	}
	for _, m := range moduleFiles {
		d := dir(m.path)
		entries, _ := os.ReadDir(s.abs(d))
		for _, e := range entries {
			p := path.Join(d, e.Name())
			switch {
			case e.IsDir() || p == m.path || listed[p] || s.includable(e.Name()):
			case content[p]:
				s.warn("%s is in %s/ but its module.yml does not list it", p, d)
			case slices.Contains([]string{".md", ".html", ".yml", ".yaml"}, path.Ext(p)):
				s.warn("%s is not synced: its name gives no kind (name it like intro.page.md or lab.assignment.md)", p)
			}
		}
	}
	return problems
}
