package render

import (
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Link destinations in Markdown source: inline links and images
// ([text](dest "title"), with dest optionally in <>), reference
// definitions ([id]: dest), and href and src attributes of raw HTML.
var (
	inlineDest = regexp.MustCompile(`\]\(\s*(<[^>\n]*>|[^)\s]+)`)
	refDest    = regexp.MustCompile(`(?m)^ {0,3}\[[^\]\n]+\]:\s*(<[^>\n]*>|\S+)`)
	attrDest   = regexp.MustCompile(`\s(?:href|src)\s*=\s*"([^"]*)"`)
	fence      = regexp.MustCompile("^ {0,3}(```|~~~)")
	codeSpan   = regexp.MustCompile("`+[^`\n]*`+")
)

// MoveLinks rewrites the links of Markdown source to files that moved.
// The source was in oldDir and is now in newDir (the same when it did not
// move); moved maps a file's old repository path to its new one, and
// returns paths that did not move unchanged. Links keep their form: a ./
// or ../ link stays relative, now to newDir, and a path from the root
// stays one. Code blocks and code spans are left alone. It reports whether
// anything changed.
func MoveLinks(src []byte, oldDir, newDir string, moved func(string) string) ([]byte, bool) {
	lines := strings.SplitAfter(string(src), "\n")
	inFence := ""
	changed := false
	for i, line := range lines {
		if m := fence.FindStringSubmatch(line); m != nil {
			switch {
			case inFence == "":
				inFence = m[1]
			case inFence == m[1]:
				inFence = ""
			}
			continue
		}
		if inFence != "" {
			continue
		}
		// Code spans are masked so their text is not taken for links.
		masked := codeSpan.ReplaceAllStringFunc(line, func(s string) string { return strings.Repeat("\x00", len(s)) })
		var spans [][2]int
		for _, re := range []*regexp.Regexp{inlineDest, refDest, attrDest} {
			for _, m := range re.FindAllStringSubmatchIndex(masked, -1) {
				spans = append(spans, [2]int{m[2], m[3]})
			}
		}
		sort.Slice(spans, func(a, b int) bool { return spans[a][0] < spans[b][0] })
		var out strings.Builder
		last := 0
		for _, sp := range spans {
			start, end := sp[0], sp[1]
			if start < last {
				continue
			}
			dest := line[start:end]
			bracketed := strings.HasPrefix(dest, "<")
			if bracketed {
				dest = strings.TrimSuffix(strings.TrimPrefix(dest, "<"), ">")
			}
			repl, ok := moveLink(dest, oldDir, newDir, moved)
			if !ok {
				continue
			}
			if bracketed {
				repl = "<" + repl + ">"
			}
			out.WriteString(line[last:start])
			out.WriteString(repl)
			last = end
		}
		if last > 0 {
			out.WriteString(line[last:])
			lines[i] = out.String()
			changed = true
		}
	}
	return []byte(strings.Join(lines, "")), changed
}

// moveLink returns dest rewritten for a moved target or a moved source,
// and whether it changed. It reads dest as the renderer does.
func moveLink(dest, oldDir, newDir string, moved func(string) string) (string, bool) {
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" || strings.HasPrefix(dest, "//") {
		return "", false
	}
	relative := strings.HasPrefix(u.Path, "./") || strings.HasPrefix(u.Path, "../")
	rooted := strings.HasPrefix(u.Path, "/")
	var p string
	if relative {
		p = path.Join(oldDir, u.Path)
	} else {
		p = path.Clean(strings.TrimPrefix(u.Path, "/"))
	}
	if !filepath.IsLocal(filepath.FromSlash(p)) {
		return "", false
	}
	target := moved(p)
	if target == p && (!relative || oldDir == newDir) {
		return "", false
	}
	var np string
	switch {
	case relative:
		rel, err := filepath.Rel(filepath.FromSlash(dirOrDot(newDir)), filepath.FromSlash(target))
		if err != nil {
			return "", false
		}
		np = filepath.ToSlash(rel)
		if !strings.HasPrefix(np, "../") {
			np = "./" + np
		}
	case rooted:
		np = "/" + target
	default:
		np = target
	}
	if np == u.Path {
		return "", false
	}
	nu := *u
	nu.Path, nu.RawPath = np, ""
	out := nu.String()
	if !strings.Contains(dest, "%") {
		// Keep the source's unescaped spelling (spaces in <> links).
		if unescaped, err := url.PathUnescape(out); err == nil {
			out = unescaped
		}
	}
	return out, true
}

func dirOrDot(dir string) string {
	if dir == "" {
		return "."
	}
	return dir
}
