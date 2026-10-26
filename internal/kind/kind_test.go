package kind

import "testing"

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Lab 1: Slurm Basics": "lab-1-slurm-basics",
		"  --Hello--  ":       "hello",
		"???":                 "untitled",
	} {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
