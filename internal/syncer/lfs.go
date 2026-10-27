package syncer

import (
	"bufio"
	"bytes"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// lfsHashes returns the content hashes of files kept in Git LFS that are
// unchanged since they were staged, by repository path. Git stores such a
// file as a pointer whose oid is the SHA-256 of its contents, which is the
// hash the state records, so status need not read the files themselves.
// Outside git, or without LFS files, it returns nothing.
func (s *Syncer) lfsHashes() map[string]string {
	if s.noGit {
		return nil
	}
	git := func(args ...string) []byte {
		out, err := exec.Command("git", append([]string{"-C", s.Root}, args...)...).Output()
		if err != nil {
			return nil
		}
		return out
	}
	// Staged LFS files under this root, with the blob of each pointer.
	staged := git("ls-files", "-s", "-z", "--", ":(attr:filter=lfs)")
	if len(staged) == 0 {
		return nil
	}
	modified := map[string]bool{}
	for _, p := range strings.Split(string(git("diff", "--name-only", "--relative", "-z", "--", ":(attr:filter=lfs)")), "\x00") {
		modified[p] = true
	}
	var paths, blobs []string
	for _, entry := range strings.Split(string(staged), "\x00") {
		// "<mode> <blob> <stage>\t<path>"
		meta, p, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || modified[p] {
			continue
		}
		paths = append(paths, p)
		blobs = append(blobs, fields[1])
	}
	if len(blobs) == 0 {
		return nil
	}
	cmd := exec.Command("git", "-C", s.Root, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(strings.Join(blobs, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	hashes := map[string]string{}
	r := bufio.NewReader(bytes.NewReader(out))
	for _, p := range paths {
		// "<blob> blob <size>\n<contents>\n"
		header, err := r.ReadString('\n')
		if err != nil {
			break
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			break
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			break
		}
		body := make([]byte, size+1)
		if _, err := io.ReadFull(r, body); err != nil {
			break
		}
		if oid := pointerOID(body[:size]); oid != "" {
			hashes[p] = oid
		}
	}
	return hashes
}

// pointerOID returns the SHA-256 a Git LFS pointer names, or "".
func pointerOID(pointer []byte) string {
	if !bytes.HasPrefix(pointer, []byte("version https://git-lfs.github.com/spec/v1\n")) {
		return ""
	}
	for _, line := range strings.Split(string(pointer), "\n") {
		if oid, ok := strings.CutPrefix(line, "oid sha256:"); ok && len(oid) == 64 {
			return oid
		}
	}
	return ""
}
