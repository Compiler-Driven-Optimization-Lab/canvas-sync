// Package dupes reports tracked Canvas objects that share a title, which
// typically come from importing a course into one that already holds the
// same content, and suggests which copy to keep.
package dupes

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"cdol-infra-canvas/internal/canvas"
	"cdol-infra-canvas/internal/kind"
)

type dup struct {
	path     string
	id       string
	norm     string
	inModule bool
}

// Report prints each group of same-titled copies. Identical copies get a
// suggested keeper: the only copy linked from a module, else the oldest.
// Copies whose contents differ are left for review.
func Report(ctx context.Context, c *canvas.Client, course, root string, targets []kind.Target, tracked func(kind.Target) map[string]string, out io.Writer) error {
	linked, err := moduleLinks(ctx, c, course)
	if err != nil {
		return err
	}

	var drop []string
	groups := 0
	for _, t := range targets {
		spec := t.Kind.Spec()
		// Module items link pages by URL, which can differ from the filename.
		slugs := map[string]string{}
		if spec.ModuleType == "Page" {
			remotes, err := t.Kind.List(ctx, c, course)
			if err != nil {
				return err
			}
			for _, r := range remotes {
				slugs[r.ID] = r.Slug
			}
		}
		byTitle := map[string][]dup{}
		for p, id := range tracked(t) {
			if !strings.HasSuffix(p, spec.Ext) {
				continue // Markdown sources are authored, not imported
			}
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
			if err != nil {
				continue // deleted locally
			}
			title, err := t.Kind.Check(data)
			if err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			key := spec.ModuleType + ":" + id
			if spec.ModuleType == "Page" {
				key = "Page:" + slugs[id]
			}
			byTitle[title] = append(byTitle[title], dup{path: p, id: id, norm: normalize(data), inModule: linked[key]})
		}

		titles := make([]string, 0, len(byTitle))
		for title, copies := range byTitle {
			if len(copies) > 1 {
				titles = append(titles, title)
			}
		}
		sort.Strings(titles)
		for _, title := range titles {
			groups++
			copies := byTitle[title]
			sort.Slice(copies, func(i, j int) bool { return numericID(copies[i].id) < numericID(copies[j].id) })
			identical := true
			for _, cp := range copies[1:] {
				identical = identical && cp.norm == copies[0].norm
			}
			state := "contents differ, review by hand"
			keep := -1
			if identical {
				state = "identical"
				keep = keeper(copies)
			}
			fmt.Fprintf(out, "%s %q: %d copies, %s\n", spec.Key, title, len(copies), state)
			for i, cp := range copies {
				mark, where := "     ", "not in a module"
				if cp.inModule {
					where = "in a module"
				}
				if keep >= 0 {
					mark = "drop "
					if i == keep {
						mark = "keep "
					} else {
						drop = append(drop, cp.path)
					}
				}
				fmt.Fprintf(out, "  %s%-60s id %-8s %s\n", mark, cp.path, cp.id, where)
			}
		}
	}

	if groups == 0 {
		fmt.Fprintln(out, "no duplicate titles")
		return nil
	}
	if len(drop) > 0 {
		sort.Strings(drop)
		fmt.Fprintf(out, "\nTo drop the %d suggested identical copies:\n  git rm %s\n  canvas-sync push --prune --dry-run   # review, then without -n\n", len(drop), strings.Join(drop, " "))
	}
	return nil
}

func keeper(copies []dup) int {
	inModules := -1
	for i, cp := range copies {
		if cp.inModule {
			if inModules >= 0 {
				return 0 // several are linked; fall back to the oldest
			}
			inModules = i
		}
	}
	if inModules >= 0 {
		return inModules
	}
	return 0
}

// moduleLinks returns "Type:content_id" (or "Page:url") for every module item.
func moduleLinks(ctx context.Context, c *canvas.Client, course string) (map[string]bool, error) {
	base := "/api/v1/courses/" + url.PathEscape(course) + "/modules"
	modules, err := c.List(ctx, base)
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	for _, m := range modules {
		items, err := c.List(ctx, base+"/"+fmt.Sprint(m["id"])+"/items")
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			typ := fmt.Sprint(it["type"])
			if typ == "Page" {
				linked["Page:"+fmt.Sprint(it["page_url"])] = true
			} else if it["content_id"] != nil {
				linked[typ+":"+fmt.Sprint(it["content_id"])] = true
			}
		}
	}
	return linked, nil
}

// Copies made by an import differ in IDs embedded in links and in their own
// item IDs, so those are masked before comparing.
var masks = []*regexp.Regexp{
	regexp.MustCompile(`/(courses|files|assignments|quizzes|pages|users|discussion_topics)/[\w-]+`),
	regexp.MustCompile(`verifier=[\w-]+`),
	regexp.MustCompile(`data-api-endpoint="[^"]*"`),
	regexp.MustCompile(`(?m)^\s*(- )?id: .*$`),
	regexp.MustCompile(`"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"|\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`),
}

func normalize(data []byte) string {
	s := string(data)
	for _, m := range masks {
		s = m.ReplaceAllString(s, "#")
	}
	return s
}

func numericID(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return 1 << 62
	}
	return n
}
