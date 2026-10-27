package files

import (
	"strings"
	"testing"
)

func TestPathsAndFolders(t *testing.T) {
	for p, folder := range map[string]string{
		"modules/week-1/syllabus.pdf":   "modules/week-1",
		"modules/week-1/img/figure.png": "modules/week-1/img",
		"modules/notes.pdf":             "modules",
		"unfiled/syllabus.pdf":          "",
		"unfiled/images/logo.png":       "images",
	} {
		if got := Folder(p); got != folder {
			t.Errorf("Folder(%s) = %q, want %q", p, got, folder)
		}
		name := p[strings.LastIndex(p, "/")+1:]
		if got := RepoPath(folder, name); got != p {
			t.Errorf("RepoPath(%q, %s) = %s, want %s", folder, name, got, p)
		}
	}
	if Synced("bank/a.pdf") || Synced("syllabus.pdf") || !Synced("unfiled/a.pdf") || !Synced("modules/w/a.pdf") {
		t.Error("Synced is wrong")
	}
}

func TestCheckRejectsLFSPointers(t *testing.T) {
	pointer := "version https://git-lfs.github.com/spec/v1\noid sha256:4d7a\nsize 12345\n"
	if _, err := (Kind{}).Check([]byte(pointer)); err == nil || !strings.Contains(err.Error(), "git lfs pull") {
		t.Errorf("Check(pointer) = %v", err)
	}
	if _, err := (Kind{}).Check([]byte("%PDF-1.4\n")); err != nil {
		t.Error(err)
	}
}

func TestAccessAttributes(t *testing.T) {
	k := Kind{}
	for _, ok := range []map[string]string{nil, {AccessAttr: "hidden"}, {AccessAttr: "unpublished", UnlockAtAttr: "2026-11-02T08:00:00-07:00"}} {
		if err := k.CheckAttributes(ok); err != nil {
			t.Errorf("CheckAttributes(%v) = %v", ok, err)
		}
	}
	for _, bad := range []map[string]string{{AccessAttr: "secret"}, {AccessAttr: "set"}, {LockAtAttr: "next week"}} {
		if err := k.CheckAttributes(bad); err == nil {
			t.Errorf("CheckAttributes(%v) passed", bad)
		}
	}
	want := access(map[string]string{AccessAttr: "hidden", UnlockAtAttr: "2026-11-02T08:00:00-07:00"})
	if want["hidden"] != true || want["locked"] != false || want["unlock_at"] != "2026-11-02T15:00:00Z" || want["lock_at"] != nil {
		t.Errorf("access = %v", want)
	}
	canvas := map[string]any{"hidden": true, "locked": false, "unlock_at": "2026-11-02T15:00:00Z", "lock_at": nil}
	if !sameAccess(canvas, want) {
		t.Error("sameAccess is false for the same settings")
	}
	canvas["hidden"] = false
	if sameAccess(canvas, want) {
		t.Error("sameAccess is true for different settings")
	}
}
