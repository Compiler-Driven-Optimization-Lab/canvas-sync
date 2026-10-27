package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"cdol-infra-canvas/internal/course"
	"cdol-infra-canvas/internal/grading"
	"cdol-infra-canvas/internal/kind"
	"cdol-infra-canvas/internal/modules"
	"cdol-infra-canvas/internal/syncer"
)

// oldDirs are the directories content lived in before it was organized by
// module, by kind.
var oldDirs = map[string]string{
	"pages": "pages", "assignments": "assignments", "discussions": "discussions",
	"quizzes": "quizzes", "classic_quizzes": "classic-quizzes", "modules": "modules",
}

func (a *app) reorganizeCmd() *cobra.Command {
	var dryRun, force bool
	cmd := &cobra.Command{
		Use:   "reorganize",
		Short: "Move a repository from directories by type to directories by module",
		Long: `Convert a course repository from the old layout, a directory per content
type (pages/, assignments/, quizzes/, modules/x.yml, ...), to the module
layout:

  modules/<module>/module.yml       the module, with items by relative path
  modules/<module>/<name>.page.html content, in its first module's directory
  unfiled/<name>.page.md            content in no module

It moves files with git mv, moves their sync state, removes item IDs from
module files, replaces assignment_group_id with group names, adds the
course's assignment groups to course.yml under grading:, and removes dir
from course.yml's content entries.

Run it when status reports everything in sync: afterwards, every tracked
file is recorded as in sync with Canvas, since the rewrites change files'
form but not their content. Needs CANVAS_TOKEN for that and for the group
names. Review the result with git status and canvas-sync check, then
commit.`,
		Example: `  canvas-sync reorganize --dry-run
  canvas-sync reorganize && canvas-sync check && canvas-sync status`,
		Args: args(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.reorganize(cmd, dryRun, force)
		},
	}
	cmd.Flags().BoolVarP(&dryRun, "dry-run", "n", false, "show the moves without making them")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "reorganize even when files have unsynced local changes")
	return cmd
}

type oldModule struct {
	path, newPath string
	doc           yaml.Node
	position      int
}

func (a *app) reorganize(cmd *cobra.Command, dryRun, force bool) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	abs := func(p string) string { return filepath.Join(a.dir, filepath.FromSlash(p)) }

	cfgPath := abs(course.File)
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return err
	}
	var cfgDoc yaml.Node
	if err := yaml.Unmarshal(raw, &cfgDoc); err != nil {
		return fmt.Errorf("%s: %w", course.File, err)
	}
	dirs := takeDirs(&cfgDoc)
	cfgData, err := encodeYAML(&cfgDoc)
	if err != nil {
		return err
	}
	cfg, err := course.Parse(cfgData)
	if err != nil {
		return fmt.Errorf("%s: %w", course.File, err)
	}
	targets, err := cfg.Targets()
	if err != nil {
		return err
	}
	client, err := a.client(cfg)
	if err != nil {
		return err
	}

	statePath := abs(syncer.StateFile)
	state, err := syncer.LoadState(statePath)
	if err != nil {
		return err
	}
	if !force {
		var dirty []string
		for p, e := range state.Entries {
			if data, err := os.ReadFile(abs(p)); err == nil && !strings.HasSuffix(p, ".md") && kind.Hash(data) != e.Hash {
				dirty = append(dirty, p)
			}
		}
		if len(dirty) > 0 {
			sort.Strings(dirty)
			return fmt.Errorf("these files have changes that are not synced; push or pull them first, or use --force:\n  %s", strings.Join(dirty, "\n  "))
		}
	}

	// Modules first: content moves into the directory of the first module,
	// in course order, that lists it.
	modDir := dirs["modules"]
	var mods []*oldModule
	files, _ := filepath.Glob(filepath.Join(abs(modDir), "*.yml"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		stem := strings.TrimSuffix(filepath.Base(f), ".yml")
		m := &oldModule{path: modDir + "/" + filepath.Base(f), newPath: "modules/" + stem + "/" + modules.File}
		if err := yaml.Unmarshal(data, &m.doc); err != nil {
			return fmt.Errorf("%s: %w", m.path, err)
		}
		if len(m.doc.Content) > 0 {
			if pos := mapValue(m.doc.Content[0], "position"); pos != nil {
				m.position, _ = strconv.Atoi(pos.Value)
			}
		}
		mods = append(mods, m)
	}
	sort.SliceStable(mods, func(i, j int) bool {
		pi, pj := mods[i].position, mods[j].position
		if (pi == 0) != (pj == 0) {
			return pj == 0
		}
		return pi < pj
	})
	home := map[string]string{}
	moves := map[string]string{}
	for _, m := range mods {
		moves[m.path] = m.newPath
		for _, n := range modules.ItemNodes(&m.doc) {
			if _, ok := home[n.Value]; !ok {
				home[n.Value] = path.Dir(m.newPath)
			}
		}
	}
	for _, t := range targets {
		spec := t.Kind.Spec()
		if spec.Key == "modules" {
			continue
		}
		dir := dirs[spec.Key]
		for _, ext := range spec.Exts() {
			matches, _ := filepath.Glob(filepath.Join(abs(dir), "*"+ext))
			for _, f := range matches {
				old := dir + "/" + filepath.Base(f)
				stem := strings.TrimSuffix(filepath.Base(f), ext)
				d, ok := home[old]
				if !ok {
					d = syncer.Unfiled
				}
				moves[old] = d + "/" + stem + "." + spec.Suffix + ext
			}
		}
	}
	if len(moves) == 0 {
		fmt.Fprintln(out, "nothing to reorganize")
		return nil
	}

	olds := make([]string, 0, len(moves))
	taken := map[string]string{}
	for old, to := range moves {
		if other, ok := taken[to]; ok {
			return fmt.Errorf("%s and %s would both move to %s; rename one first", other, old, to)
		}
		if _, err := os.Stat(abs(to)); err == nil {
			return fmt.Errorf("%s would move to %s, which exists", old, to)
		}
		taken[to] = old
		olds = append(olds, old)
	}
	sort.Strings(olds)
	moved := func(p string) string {
		if to, ok := moves[p]; ok {
			return to
		}
		return p
	}

	// Assignment group IDs become names.
	groupID := regexp.MustCompile(`(?m)^assignment_group_id:[ \t]*"?(\d+)"?[ \t]*$`)
	groups := cfg.Groups()
	rewrites := map[string][]byte{} // new path -> contents
	for _, old := range olds {
		if strings.HasSuffix(old, ".yml") && strings.HasPrefix(old, modDir+"/") {
			continue
		}
		data, err := os.ReadFile(abs(old))
		if err != nil {
			return err
		}
		if !groupID.Match(data) {
			continue
		}
		var failed error
		updated := groupID.ReplaceAllFunc(data, func(line []byte) []byte {
			id := string(groupID.FindSubmatch(line)[1])
			name, err := groups.Name(cmd.Context(), client, cfg.Canvas.CourseID, id)
			if err != nil {
				failed = err
				return line
			}
			value, _ := yaml.Marshal(name)
			return []byte("group: " + strings.TrimSpace(string(value)))
		})
		if failed != nil {
			return failed
		}
		rewrites[moves[old]] = updated
	}
	for _, m := range mods {
		data, err := rewriteModule(&m.doc, path.Dir(m.newPath), moved)
		if err != nil {
			return fmt.Errorf("%s: %w", m.path, err)
		}
		rewrites[m.newPath] = data
	}

	for _, old := range olds {
		fmt.Fprintf(out, "%-7s %s -> %s\n", prefixed(dryRun, "move"), old, moves[old])
	}
	addGrading := len(cfg.Grading.Groups) == 0 && cfg.Grading.Weighted == nil
	if addGrading {
		g, err := grading.Current(cmd.Context(), client, cfg.Canvas.CourseID)
		if err != nil {
			return err
		}
		if g.Validate() != nil {
			fmt.Fprintln(errOut, "warning: the course has assignment groups with the same name, so course.yml gets no grading section; rename them in Canvas and add one")
			addGrading = false
		} else {
			appendGrading(&cfgDoc, g)
			if cfgData, err = encodeYAML(&cfgDoc); err != nil {
				return err
			}
			fmt.Fprintf(out, "%-7s %s: grading with %d assignment groups\n", prefixed(dryRun, "add"), course.File, len(g.Groups))
		}
	}
	if dryRun {
		return nil
	}

	for _, old := range olds {
		to := moves[old]
		if err := os.MkdirAll(filepath.Dir(abs(to)), 0o755); err != nil {
			return err
		}
		if exec.Command("git", "-C", a.dir, "ls-files", "--error-unmatch", old).Run() == nil {
			if msg, err := exec.Command("git", "-C", a.dir, "mv", old, to).CombinedOutput(); err != nil {
				return fmt.Errorf("git mv %s: %v: %s", old, err, msg)
			}
		} else if err := os.Rename(abs(old), abs(to)); err != nil {
			return err
		}
		if e, ok := state.Entries[old]; ok {
			delete(state.Entries, old)
			state.Entries[to] = e
		}
	}
	for p, data := range rewrites {
		if err := os.WriteFile(abs(p), data, 0o644); err != nil {
			return err
		}
	}
	if err := state.Save(statePath); err != nil {
		return err
	}
	if err := os.WriteFile(cfgPath, cfgData, 0o644); err != nil {
		return err
	}
	for _, d := range dirs {
		os.Remove(abs(d)) // only when empty
	}

	s, err := a.open(cmd)
	if err != nil {
		return err
	}
	rebased, err := s.syncer.Rebase(cmd.Context())
	if err != nil {
		return fmt.Errorf("recording the moved files as in sync: %w", err)
	}
	fmt.Fprintf(out, "moved %d files; recorded %d rewritten files as in sync with Canvas\n", len(olds), len(rebased))
	return nil
}

func prefixed(dryRun bool, action string) string {
	if dryRun {
		return "(dry run) " + action
	}
	return action
}

// takeDirs removes dir from course.yml's content entries and returns the
// directory of every kind.
func takeDirs(doc *yaml.Node) map[string]string {
	dirs := map[string]string{}
	for k, v := range oldDirs {
		dirs[k] = v
	}
	if len(doc.Content) == 0 {
		return dirs
	}
	content := mapValue(doc.Content[0], "content")
	if content == nil || content.Kind != yaml.MappingNode {
		return dirs
	}
	for i := 0; i+1 < len(content.Content); i += 2 {
		entry := content.Content[i+1]
		if entry.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(entry.Content); j += 2 {
			if entry.Content[j].Value == "dir" {
				dirs[content.Content[i].Value] = path.Clean(entry.Content[j+1].Value)
				entry.Content = append(entry.Content[:j], entry.Content[j+2:]...)
				break
			}
		}
		if len(entry.Content) == 0 {
			entry.Style = yaml.FlowStyle
		}
	}
	// A content section that lists every kind with no settings, as init
	// used to write, says nothing: drop it, and its comment about dirs.
	empty := len(content.Content) == 2*len(oldDirs)
	for i := 1; i < len(content.Content); i += 2 {
		empty = empty && len(content.Content[i].Content) == 0
	}
	if m := doc.Content[0]; empty {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == "content" {
				m.Content = append(m.Content[:i], m.Content[i+2:]...)
				break
			}
		}
	}
	return dirs
}

func appendGrading(doc *yaml.Node, g grading.Config) {
	var n yaml.Node
	if err := n.Encode(g); err != nil {
		return
	}
	key := &yaml.Node{Kind: yaml.ScalarNode, Value: "grading",
		HeadComment: "The gradebook's assignment groups, in order, which content joins with\n\"group: <name>\". push updates Canvas to match."}
	m := doc.Content[0]
	m.Content = append(m.Content, key, &n)
}

// rewriteModule converts an old module file: items lose their IDs, refer
// to content relative to the module's new directory dir, and are written
// as plain paths when they are only content.
func rewriteModule(doc *yaml.Node, dir string, moved func(string) string) ([]byte, error) {
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("empty module file")
	}
	m := doc.Content[0]
	if items := mapValue(m, "items"); items != nil && items.Kind == yaml.SequenceNode {
		for i, it := range items.Content {
			if it.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(it.Content); j += 2 {
				if it.Content[j].Value == "id" {
					it.Content = append(it.Content[:j], it.Content[j+2:]...)
					break
				}
			}
			if c := mapValue(it, "content"); c != nil {
				c.Value = modules.Refer(dir, moved(c.Value), false)
				if len(it.Content) == 2 {
					c.HeadComment, c.LineComment = it.HeadComment, it.LineComment
					items.Content[i] = c
				}
			}
		}
	}
	if prereqs := mapValue(m, "prerequisites"); prereqs != nil && prereqs.Kind == yaml.SequenceNode {
		for _, p := range prereqs.Content {
			if _, err := strconv.ParseUint(p.Value, 10, 64); err != nil {
				p.Value = modules.Refer(dir, moved(p.Value), true)
			}
		}
	}
	return encodeYAML(doc)
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func encodeYAML(doc *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return b.Bytes(), enc.Close()
}
