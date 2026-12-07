package diff

import (
	"bytes"
	"context"
	"fmt"
	"llmvet/internal/git"
	"os"
	"slices"
	"strings"
)

// maxUntrackedBytes caps how much of an untracked file is read.
const maxUntrackedBytes = 1 << 20

// Diff is the top-level response shape returned by /api/diff: the JSON the
// current frontend reads.
type Diff struct {
	Staged    bool     `json:"staged"`
	Files     []File   `json:"files"`
	Untracked []string `json:"untracked,omitempty"`
}

// Interim, deleted in phase 2: Run reads untracked files itself and the
// server maps its result to /api/diff. review.Source reads the working tree
// through os.Root instead; it replaces Run, and Diff goes with it.
//
// Run shells out to `git diff` (or `git diff --cached` when staged is true)
// and parses the result. When staged is false, untracked regular files are
// included as added files.
func Run(staged bool) (*Diff, error) {
	ctx := context.Background()
	r, err := git.Open(ctx, "")
	if err != nil {
		return nil, err
	}
	options := []string{"--patch-with-raw", "-z"}
	var revisions []string
	if staged {
		options = append(options, "--cached")
	}
	out, err := r.Diff(ctx, git.DefaultOutputCap, 3, options, revisions)
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}

	var untracked []string
	if !staged {
		list, err := r.Run(ctx, git.DefaultOutputCap, nil, "ls-files", "--others", "--exclude-standard", "-z")
		if err != nil {
			return nil, fmt.Errorf("git ls-files: %w", err)
		}
		paths, err := git.SplitNUL(list)
		if err != nil {
			return nil, fmt.Errorf("git ls-files: %w", err)
		}
		for _, p := range paths {
			info, err := os.Lstat(p)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			content, err := os.ReadFile(p)
			if err != nil || len(content) > maxUntrackedBytes {
				continue
			}
			out = appendUntracked(out, r, p, fileMode(info), content)
			untracked = append(untracked, p)
		}
	}

	files, err := Parse(out)
	if err != nil {
		return nil, err
	}
	for i := range files {
		files[i].Untracked = slices.Contains(untracked, files[i].Path)
	}
	return &Diff{Staged: staged, Files: files, Untracked: untracked}, nil
}

// fileMode returns Git's mode for a regular file.
func fileMode(info os.FileInfo) string {
	if info.Mode().Perm()&0o111 != 0 {
		return "100755"
	}
	return "100644"
}

// appendUntracked adds an untracked file to patch-with-raw output: its raw
// entry goes before the separator that ends the raw entries, its patch
// after the patches.
func appendUntracked(out []byte, r *git.Runner, path, mode string, content []byte) []byte {
	null := r.NullID()
	record := fmt.Sprintf(":000000 %s %s %s A\x00%s\x00", mode, null, null, path)

	var patch strings.Builder
	fmt.Fprintf(&patch, "diff --git a/%s b/%s\nnew file mode %s\n", path, path, mode)
	if IsBinary(content) {
		fmt.Fprintf(&patch, "Binary files /dev/null and b/%s differ\n", path)
	} else {
		lines := strings.Split(string(content), "\n")
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		fmt.Fprintf(&patch, "--- /dev/null\n+++ b/%s\n", path)
		if len(lines) > 0 {
			fmt.Fprintf(&patch, "@@ -0,0 +1,%d @@\n", len(lines))
			for _, l := range lines {
				patch.WriteString("+")
				patch.WriteString(l)
				patch.WriteString("\n")
			}
		}
	}

	joined := make([]byte, 0, len(out)+len(record)+1+patch.Len())
	term := bytes.Index(out, []byte{0, 0})
	if term < 0 {
		// No tracked changes: Git printed nothing, so the file's entry is the
		// whole raw section and needs the empty record that ends it.
		joined = append(append(joined, record...), 0)
	} else {
		// The first entry ends with its own NUL; the record goes after it,
		// before the empty one.
		joined = append(append(append(joined, out[:term+1]...), record...), out[term+1:]...)
	}
	return append(joined, patch.String()...)
}
