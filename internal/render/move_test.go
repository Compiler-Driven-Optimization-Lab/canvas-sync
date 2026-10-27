package render

import "testing"

func TestMoveLinks(t *testing.T) {
	moves := map[string]string{
		"modules/week-1/syllabus.pdf": "modules/week-1/docs/syllabus.pdf",
		"unfiled/logo.png":            "unfiled/img/logo.png",
		"modules/week-1/page.page.md": "modules/week-2/page.page.md",
	}
	moved := func(p string) string {
		if to, ok := moves[p]; ok {
			return to
		}
		return p
	}
	src := "See [it](./syllabus.pdf#p2), ![logo](unfiled/logo.png \"Logo\") and [root](/unfiled/logo.png).\n" +
		"[stays](./notes.pdf) [web](https://example.com/syllabus.pdf) [here](#top)\n" +
		"`[code](./syllabus.pdf)` <img src=\"unfiled/logo.png\">\n" +
		"```\n[fenced](./syllabus.pdf)\n```\n" +
		"[ref]: <unfiled/logo.png>\n"

	// Targets moved; the page did not.
	got, changed := MoveLinks([]byte(src), "modules/week-1", "modules/week-1", moved)
	want := "See [it](./docs/syllabus.pdf#p2), ![logo](unfiled/img/logo.png \"Logo\") and [root](/unfiled/img/logo.png).\n" +
		"[stays](./notes.pdf) [web](https://example.com/syllabus.pdf) [here](#top)\n" +
		"`[code](./syllabus.pdf)` <img src=\"unfiled/img/logo.png\">\n" +
		"```\n[fenced](./syllabus.pdf)\n```\n" +
		"[ref]: <unfiled/img/logo.png>\n"
	if !changed || string(got) != want {
		t.Errorf("targets moved:\n%s\nwant:\n%s", got, want)
	}

	// The page moved; its ./ links follow, root links stay.
	got, changed = MoveLinks([]byte("[a](./notes.pdf) [b](unfiled/x.png) [c](../week-1/lab.assignment.md)\n"), "modules/week-1", "modules/week-2", moved)
	if want := "[a](../week-1/notes.pdf) [b](unfiled/x.png) [c](../week-1/lab.assignment.md)\n"; !changed || string(got) != want {
		t.Errorf("page moved:\n%s\nwant:\n%s", got, want)
	}

	if _, changed := MoveLinks([]byte("[a](./notes.pdf)\n"), "modules/week-1", "modules/week-1", moved); changed {
		t.Error("changed a file with nothing moved")
	}
}
