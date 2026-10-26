package dupes

import "testing"

func TestNormalizeMasksImportedIDs(t *testing.T) {
	a := `<img src="/courses/4703/files/425407/preview?verifier=abc" data-api-endpoint="x/1"><a href="/courses/4703/pages/intro">`
	b := `<img src="/courses/18550/files/9082184/preview?verifier=xyz" data-api-endpoint="y/2"><a href="/courses/18550/pages/intro-2">`
	if normalize([]byte(a)) != normalize([]byte(b)) {
		t.Errorf("copies differ after normalizing:\n%s\n%s", normalize([]byte(a)), normalize([]byte(b)))
	}
	if normalize([]byte("<p>one</p>")) == normalize([]byte("<p>two</p>")) {
		t.Error("different prose compared equal")
	}
	q1 := "items:\n  - id: \"1\"\n    entry:\n      value: 6a6f713d-2521-4e7a-bee1-259011e1833a\n"
	q2 := "items:\n  - id: \"9\"\n    entry:\n      value: 0b0f713d-2521-4e7a-bee1-259011e1833a\n"
	if normalize([]byte(q1)) != normalize([]byte(q2)) {
		t.Error("quiz copies differ only in IDs but compared unequal")
	}
}

func TestKeeper(t *testing.T) {
	for name, tc := range map[string]struct {
		copies []dup
		want   int
	}{
		"only one linked":    {[]dup{{}, {inModule: true}}, 1},
		"none linked":        {[]dup{{}, {}}, 0},
		"several linked":     {[]dup{{inModule: true}, {}, {inModule: true}}, 0},
		"oldest is unlinked": {[]dup{{}, {}, {inModule: true}}, 2},
	} {
		if got := keeper(tc.copies); got != tc.want {
			t.Errorf("%s: keeper = %d, want %d", name, got, tc.want)
		}
	}
}
