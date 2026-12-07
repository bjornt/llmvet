// Package diff parses `git diff --patch-with-raw -z` output into files.
//
// Every file's metadata (paths, modes, blob ids, status) comes from the raw
// entry Git prints for it; the patch text that follows must describe the same
// file, and a patch that doesn't is an error. Paths in patch headers are
// C-quoted by Git when they hold special characters; they are decoded and
// compared with the raw entry, never used as the file's name.
package diff

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"llmvet/internal/git"
)

// Status values used in File.Status.
const (
	StatusModified = "modified"
	StatusAdded    = "added"
	StatusDeleted  = "deleted"
	StatusRenamed  = "renamed"
	StatusCopied   = "copied"
)

// Kinds of file, used in File.Kind. Git's modes decide symlink, submodule and
// text; the reader of the content turns a text file into binary, special,
// too_large or nested.
const (
	KindText      = "text"
	KindBinary    = "binary"
	KindSymlink   = "symlink"
	KindSubmodule = "submodule"
	KindSpecial   = "special"
	KindTooLarge  = "too_large"
	KindNested    = "nested" // an untracked directory holding a repository
)

// Modes Git prints in raw entries and in patches.
const (
	modeMissing = "000000"
	modeSymlink = "120000"
	modeGitlink = "160000"
)

// binaryCheckBytes is how many bytes are inspected for a NUL byte when
// deciding whether content is binary: Git's own heuristic.
const binaryCheckBytes = 8000

// File describes one file changed by a diff.
type File struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path"`
	Status  string `json:"status"`

	OldMode string `json:"old_mode,omitempty"`
	NewMode string `json:"new_mode,omitempty"`

	// OldID and NewID are the blob ids of each side, as Git names them: the
	// object id for content in a commit or the index, and the id of the
	// content itself for a working-tree file. Empty when the side is missing
	// or has no id (a converted or oversized working-tree file).
	OldID string `json:"old_oid,omitempty"`
	NewID string `json:"new_oid,omitempty"`

	// Kind says what the file is; see the Kind constants.
	Kind string `json:"kind"`
	// Binary is Kind == KindBinary, kept for the current frontend.
	Binary bool `json:"binary,omitempty"`
	// Size is the file's size in bytes, for binary, too_large and special files.
	Size      int64 `json:"size,omitempty"`
	Lossy     bool  `json:"lossy,omitempty"`
	Untracked bool  `json:"untracked,omitempty"`
	// Converted marks a working-tree side whose content Git converted for the
	// diff (line endings, a filter), so the raw file differs from the diff.
	Converted bool   `json:"converted,omitempty"`
	Hunks     []Hunk `json:"hunks"`
}

// Hunk is one @@-delimited block of changes within a file.
type Hunk struct {
	OldStart int    `json:"old_start"`
	OldLines int    `json:"old_lines"`
	NewStart int    `json:"new_start"`
	NewLines int    `json:"new_lines"`
	Section  string `json:"section,omitempty"`
	Lines    []Line `json:"lines"`
}

// Line is one line within a hunk. Old and New are nil where the line does not
// exist on that side (insert has no Old, delete has no New).
type Line struct {
	Type    string `json:"type"`
	Old     *int   `json:"old"`
	New     *int   `json:"new"`
	Content string `json:"content"`
}

// RawEntry is one record of `git diff --raw -z`.
type RawEntry struct {
	OldMode string
	NewMode string
	OldID   string // empty for a missing side
	NewID   string
	Status  string // Git's letter: A, C, D, M, R, T or U
	Path    string // the path on the new side
	OldPath string // the path on the old side; equals Path unless Status is R or C
}

var hunkHeaderRE = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?: (.*))?$`)

// SplitRaw splits the output of `git diff --raw -z`, optionally followed by
// patch text as `--patch-with-raw -z` prints it, into its raw entries and
// whatever follows them. With both formats, Git ends the raw entries with an
// empty record before the first patch.
func SplitRaw(out []byte) ([]RawEntry, []byte, error) {
	var entries []RawEntry
	i := 0
	for i < len(out) && out[i] == ':' {
		end := bytes.IndexByte(out[i:], 0)
		if end < 0 {
			return nil, nil, errors.New("unterminated raw entry")
		}
		fields := strings.Fields(string(out[i : i+end]))
		if len(fields) != 5 || !strings.HasPrefix(fields[0], ":") || !isStatus(fields[4]) {
			return nil, nil, fmt.Errorf("malformed raw entry %q", out[i:i+end])
		}
		status := fields[4][:1]
		e := RawEntry{
			OldMode: strings.TrimPrefix(fields[0], ":"),
			NewMode: fields[1],
			Status:  status,
		}
		var err error
		if e.OldID, err = rawID(fields[2]); err != nil {
			return nil, nil, err
		}
		if e.NewID, err = rawID(fields[3]); err != nil {
			return nil, nil, err
		}
		next := i + end + 1
		if e.OldPath, next, err = cstring(out, next); err != nil {
			return nil, nil, err
		}
		if status == "R" || status == "C" {
			if e.Path, next, err = cstring(out, next); err != nil {
				return nil, nil, err
			}
		} else {
			e.Path = e.OldPath
		}
		entries = append(entries, e)
		i = next
	}
	if i < len(out) {
		// The empty record that separates the raw entries from the patches.
		if out[i] != 0 {
			return nil, nil, errors.New("raw entries end without a separator")
		}
		i++
	}
	return entries, out[i:], nil
}

// isStatus reports whether s is a raw status letter, optionally followed by
// a similarity score as R100 is.
func isStatus(s string) bool {
	return s != "" && strings.ContainsAny(s[:1], "ACDMRTU") && strings.Trim(s[1:], "0123456789") == ""
}

// rawID validates an object id from a raw entry; the all-zero id of a
// missing side becomes empty.
func rawID(s string) (string, error) {
	if len(s) < 7 || !isHex(s) {
		return "", fmt.Errorf("bad object id %q in raw entry", s)
	}
	if strings.Trim(s, "0") == "" {
		return "", nil
	}
	return s, nil
}

func isHex(s string) bool {
	for i := range len(s) {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// cstring reads the NUL-terminated string starting at b[i].
func cstring(b []byte, i int) (string, int, error) {
	if i >= len(b) {
		return "", 0, errors.New("raw entry lacks a path")
	}
	end := bytes.IndexByte(b[i:], 0)
	if end < 0 {
		return "", 0, errors.New("unterminated path in raw entry")
	}
	if end == 0 {
		return "", 0, errors.New("empty path in raw entry")
	}
	return string(b[i : i+end]), i + end + 1, nil
}

// Parse parses `git diff --patch-with-raw -z` output into files, one per raw
// entry, each checked against its patch. Empty output yields an empty slice.
func Parse(out []byte) ([]File, error) {
	raw, patch, err := SplitRaw(out)
	if err != nil {
		return nil, err
	}
	files := make([]File, 0, len(raw))
	if len(raw) == 0 {
		if len(patch) != 0 {
			return nil, errors.New("patch text without raw entries")
		}
		return files, nil
	}
	lines := splitLines(patch)
	start := 0
	for i := range raw {
		if start >= len(lines) || !strings.HasPrefix(lines[start], "diff --git ") {
			return nil, fmt.Errorf("no patch for raw entry %q", raw[i].Path)
		}
		end := start + 1
		for end < len(lines) && !strings.HasPrefix(lines[end], "diff --git ") {
			end++
		}
		f, err := parseFile(&raw[i], lines[start:end])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", raw[i].Path, err)
		}
		files = append(files, f)
		start = end
	}
	if start != len(lines) {
		return nil, fmt.Errorf("%d patches for %d raw entries", start+1, len(raw))
	}
	return files, nil
}

// splitLines splits patch text into lines without their newlines.
func splitLines(patch []byte) []string {
	if len(patch) == 0 {
		return nil
	}
	s := string(patch)
	if strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	return strings.Split(s, "\n")
}

// IsBinary applies Git's heuristic: a NUL byte in the first 8000 bytes.
func IsBinary(data []byte) bool {
	if len(data) > binaryCheckBytes {
		data = data[:binaryCheckBytes]
	}
	return bytes.IndexByte(data, 0) >= 0
}

func parseFile(e *RawEntry, lines []string) (File, error) {
	f := File{
		Path:    e.Path,
		OldPath: e.Path,
		Status:  statusName(e.Status),
		OldMode: e.OldMode,
		NewMode: e.NewMode,
		OldID:   e.OldID,
		NewID:   e.NewID,
		Kind:    kindOf(e),
		Hunks:   []Hunk{},
	}
	if e.Status == "R" || e.Status == "C" {
		f.OldPath = e.OldPath
	}
	if err := checkHeader(lines[0], e); err != nil {
		return f, err
	}

	i := 1
	for i < len(lines) {
		line := lines[i]
		switch {
		case strings.HasPrefix(line, "old mode "):
			if err := checkMode(line[len("old mode "):], e.OldMode); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "new mode "):
			if err := checkMode(line[len("new mode "):], e.NewMode); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "new file mode "):
			if e.OldMode != modeMissing {
				return f, errors.New(`"new file mode" on a file with an old side`)
			}
			if err := checkMode(line[len("new file mode "):], e.NewMode); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "deleted file mode "):
			if e.NewMode != modeMissing {
				return f, errors.New(`"deleted file mode" on a file with a new side`)
			}
			if err := checkMode(line[len("deleted file mode "):], e.OldMode); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "index "):
			if err := checkIndex(line, e); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "similarity index "), strings.HasPrefix(line, "dissimilarity index "):
			// Informational.
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "copy from "):
			if e.Status != "R" && e.Status != "C" {
				return f, errors.New("rename header on a file that isn't renamed")
			}
			if err := checkName(line, e.OldPath); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "copy to "):
			if e.Status != "R" && e.Status != "C" {
				return f, errors.New("rename header on a file that isn't renamed")
			}
			if err := checkName(line, e.Path); err != nil {
				return f, err
			}
		case strings.HasPrefix(line, "Binary files "):
			f.Kind = KindBinary
			f.Binary = true
			i++
			continue
		case line == "GIT binary patch":
			f.Kind = KindBinary
			f.Binary = true
			i = len(lines)
			continue
		case strings.HasPrefix(line, "--- "):
			return parseBody(f, e, lines[i:])
		default:
			return f, fmt.Errorf("unexpected header line %q", line)
		}
		i++
	}
	return f, nil
}

func statusName(s string) string {
	switch s {
	case "A":
		return StatusAdded
	case "C":
		return StatusCopied
	case "D":
		return StatusDeleted
	case "R":
		return StatusRenamed
	default: // M, T (type change), U (unmerged)
		return StatusModified
	}
}

// kindOf decides the kind from Git's modes; content decides between text
// and binary.
func kindOf(e *RawEntry) string {
	mode := e.NewMode
	if mode == modeMissing {
		mode = e.OldMode
	}
	switch mode {
	case modeSymlink:
		return KindSymlink
	case modeGitlink:
		return KindSubmodule
	default:
		return KindText
	}
}

func checkMode(line, want string) error {
	if got := strings.TrimSpace(line); got != want {
		return fmt.Errorf("mode %s doesn't match the raw entry's %s", got, want)
	}
	return nil
}

// checkHeader verifies a `diff --git a/… b/…` line against the raw entry.
// Git quotes each name separately, prefix included, when the path needs it.
func checkHeader(line string, e *RawEntry) error {
	old, new := e.Path, e.Path
	if e.Status == "R" || e.Status == "C" {
		old, new = e.OldPath, e.Path
	}
	rest, ok := strings.CutPrefix(line, "diff --git ")
	if !ok {
		return errors.New("malformed diff --git line")
	}
	var err error
	if rest, err = prefixedName(rest, "a/", old); err != nil {
		return err
	}
	if rest, ok = strings.CutPrefix(rest, " "); !ok {
		return errors.New("malformed diff --git line")
	}
	if rest, err = prefixedName(rest, "b/", new); err != nil {
		return err
	}
	if rest != "" {
		return errors.New("text after the names in the diff --git line")
	}
	return nil
}

// prefixedName checks that s starts by naming prefix+want, quoted or plain,
// and returns what follows.
func prefixedName(s, prefix, want string) (string, error) {
	if strings.HasPrefix(s, `"`) {
		value, rest, err := quotedToken(s)
		if err != nil {
			return "", err
		}
		if value != prefix+want {
			return "", fmt.Errorf("names %q, the raw entry %s%s", value, prefix, want)
		}
		return rest, nil
	}
	if want == "" || !strings.HasPrefix(s, prefix+want) {
		return "", fmt.Errorf("names %q, the raw entry %s%s", s, prefix, want)
	}
	return s[len(prefix)+len(want):], nil
}

// quotedToken decodes a C-quoted string at the start of s and returns what
// follows it.
func quotedToken(s string) (value, rest string, err error) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			value, _, err = git.Unquote(s[:i+1])
			return value, s[i+1:], err
		}
	}
	return "", "", errors.New("unterminated quoted path")
}

// checkName verifies a `rename from`, `rename to`, `copy from` or `copy to`
// line against the raw entry's path.
func checkName(line, want string) error {
	// The line is `rename from <path>`, `rename to <path>`, `copy from <path>`
	// or `copy to <path>`. The kind and the verb are cut off once each, and
	// the rest is the path as it is, spaces included.
	kind, rest, _ := strings.Cut(line, " ")
	verb, name, ok := strings.Cut(rest, " ")
	if !ok || verb != "from" && verb != "to" {
		return errors.New("malformed rename or copy header")
	}
	if err := headerName(name, want); err != nil {
		return fmt.Errorf("%s %s: %w", kind, verb, err)
	}
	return nil
}

// headerName verifies that a header line names want, as the plain bytes or
// C-quoted. Git follows a plain name that contains spaces with a tab in ---
// and +++ lines, so a trailing tab is accepted.
func headerName(s, want string) error {
	if s == "" {
		return errors.New("names no path")
	}
	if s[0] == '"' {
		value, rest, err := quotedToken(s)
		if err != nil || rest != "" {
			return errors.New("is a malformed quoted name")
		}
		if value != want {
			return fmt.Errorf("names %q, the raw entry %q", value, want)
		}
		return nil
	}
	if s != want && s != want+"\t" {
		return fmt.Errorf("names %q, the raw entry %q", s, want)
	}
	return nil
}

// checkIndex verifies the `index <old>..<new>` line against the raw entry's
// ids: an id the raw entry names must be the one the index line names. A raw
// entry without an id (a missing side, or working-tree content, which isn't
// in the object store) leaves the line unchecked. Shorter ids are
// abbreviations Git prints elsewhere and can't be compared.
func checkIndex(line string, e *RawEntry) error {
	ids, _, _ := strings.Cut(strings.TrimPrefix(line, "index "), " ")
	old, new, ok := strings.Cut(ids, "..")
	if !ok {
		return errors.New("malformed index line")
	}
	if len(old) < 40 || len(new) < 40 {
		return nil
	}
	if e.OldID != "" && old != e.OldID {
		return fmt.Errorf("index line names %s, the raw entry %s", old, e.OldID)
	}
	if e.NewID != "" && new != e.NewID {
		return fmt.Errorf("index line names %s, the raw entry %s", new, e.NewID)
	}
	return nil
}

// parseBody handles the ---/+++ pair and the hunks that follow. It consumes
// the rest of the file's lines: the caller split the patch per file.
func parseBody(f File, e *RawEntry, lines []string) (File, error) {
	if err := checkSide(lines[0], "--- ", "a/", e.OldPath, e.Status == "A"); err != nil {
		return f, err
	}
	if len(lines) < 2 {
		return f, errors.New("patch ends after ---")
	}
	if err := checkSide(lines[1], "+++ ", "b/", e.Path, e.Status == "D"); err != nil {
		return f, err
	}
	i := 2
	for i < len(lines) && strings.HasPrefix(lines[i], "@@") {
		h, n, err := parseHunk(lines[i:])
		if err != nil {
			return f, err
		}
		f.Hunks = append(f.Hunks, h)
		i += n
	}
	if i != len(lines) {
		return f, fmt.Errorf("unexpected line %q", lines[i])
	}
	// Content that isn't valid UTF-8 is sent with the invalid bytes replaced
	// by U+FFFD, and the file is marked so.
	for h := range f.Hunks {
		for l := range f.Hunks[h].Lines {
			if c := f.Hunks[h].Lines[l].Content; !utf8.ValidString(c) {
				f.Hunks[h].Lines[l].Content = strings.ToValidUTF8(c, "\uFFFD")
				f.Lossy = true
			}
		}
	}
	return f, nil
}

// checkSide verifies a `--- a/…` or `+++ b/…` line. /dev/null is allowed only
// when the side is missing.
func checkSide(line, prefix, dir, want string, missing bool) error {
	name, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return fmt.Errorf("expected %q line, got %q", prefix, line)
	}
	if name == "/dev/null" {
		if !missing {
			return errors.New("/dev/null names a side that exists")
		}
		return nil
	}
	if err := headerName(name, dir+want); err != nil {
		return fmt.Errorf("%q: %w", name, err)
	}
	return nil
}

func parseHunk(lines []string) (Hunk, int, error) {
	h := Hunk{Lines: []Line{}}
	m := hunkHeaderRE.FindStringSubmatch(lines[0])
	if m == nil {
		return h, 0, fmt.Errorf("malformed hunk header: %q", lines[0])
	}
	h.OldStart, _ = strconv.Atoi(m[1])
	h.OldLines = 1
	if m[2] != "" {
		h.OldLines, _ = strconv.Atoi(m[2])
	}
	h.NewStart, _ = strconv.Atoi(m[3])
	h.NewLines = 1
	if m[4] != "" {
		h.NewLines, _ = strconv.Atoi(m[4])
	}
	h.Section = m[5]

	oldNo, newNo := h.OldStart, h.NewStart
	i := 1
	for i < len(lines) {
		line := lines[i]
		if line == "" {
			return h, i, errors.New("empty line in hunk")
		}
		switch line[0] {
		case '@':
			if strings.HasPrefix(line, "@@") {
				return h, i, nil
			}
			return h, i, fmt.Errorf("unexpected line %q", line)
		case '\\':
			// "\ No newline at end of file" annotates the previous line.
		case ' ':
			o, n := oldNo, newNo
			h.Lines = append(h.Lines, Line{Type: "context", Old: &o, New: &n, Content: line[1:]})
			oldNo++
			newNo++
		case '-':
			o := oldNo
			h.Lines = append(h.Lines, Line{Type: "delete", Old: &o, Content: line[1:]})
			oldNo++
		case '+':
			n := newNo
			h.Lines = append(h.Lines, Line{Type: "insert", New: &n, Content: line[1:]})
			newNo++
		default:
			return h, i, fmt.Errorf("unexpected line %q", line)
		}
		i++
	}
	return h, i, nil
}
