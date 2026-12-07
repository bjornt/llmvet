package diff

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"llmvet/internal/git"
	"llmvet/internal/gittest"
)

// ip returns a pointer to n. Test helper for nullable line-number fields.
func ip(n int) *int { return &n }

// diffOutput runs a real `git diff --patch-with-raw -z` in the repository.
func diffOutput(t *testing.T, r *gittest.Repo, options, revisions []string) []byte {
	t.Helper()
	g, err := git.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := g.Diff(context.Background(), git.DefaultOutputCap, 3, append([]string{"--patch-with-raw", "-z"}, options...), revisions)
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	return out
}

var staged = []string{"--cached"}

func TestParse(t *testing.T) {
	fillers := func(n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			b.WriteString(strings.Repeat("f", i) + "\n")
		}
		return b.String()
	}
	cases := []struct {
		name string
		// build prepares the repository; it starts with nothing committed.
		build    func(r *gittest.Repo)
		options  []string
		want     []File
		wantKind string // Kind expected on every file when set
	}{
		{
			name: "empty diff",
			build: func(r *gittest.Repo) {
				r.Write("a.txt", "x\n")
				r.Commit("init", "a.txt")
			},
			want: []File{},
		},
		{
			name: "modified file",
			build: func(r *gittest.Repo) {
				r.Write("src/foo.txt", "line one\nold second\nline three\n")
				r.Commit("init", "src/foo.txt")
				r.Write("src/foo.txt", "line one\nnew second\nline three\n")
			},
			want: []File{{
				Path: "src/foo.txt", OldPath: "src/foo.txt", Status: StatusModified, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3,
					Lines: []Line{
						{Type: "context", Old: ip(1), New: ip(1), Content: "line one"},
						{Type: "delete", Old: ip(2), Content: "old second"},
						{Type: "insert", New: ip(2), Content: "new second"},
						{Type: "context", Old: ip(3), New: ip(3), Content: "line three"},
					},
				}},
			}},
		},
		{
			name:    "added file",
			options: staged,
			build: func(r *gittest.Repo) {
				r.Write("tracked.txt", "x\n")
				r.Commit("init", "tracked.txt")
				r.Write("new.txt", "hello\nworld\n")
				r.Add("new.txt")
			},
			want: []File{{
				Path: "new.txt", OldPath: "new.txt", Status: StatusAdded, Kind: KindText,
				OldMode: "000000", NewMode: "100644",
				Hunks: []Hunk{{
					OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 2,
					Lines: []Line{
						{Type: "insert", New: ip(1), Content: "hello"},
						{Type: "insert", New: ip(2), Content: "world"},
					},
				}},
			}},
		},
		{
			name: "deleted file",
			build: func(r *gittest.Repo) {
				r.Write("gone.txt", "bye\nworld\n")
				r.Commit("init", "gone.txt")
				r.Remove("gone.txt")
			},
			want: []File{{
				Path: "gone.txt", OldPath: "gone.txt", Status: StatusDeleted, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 1, OldLines: 2, NewStart: 0, NewLines: 0,
					Lines: []Line{
						{Type: "delete", Old: ip(1), Content: "bye"},
						{Type: "delete", Old: ip(2), Content: "world"},
					},
				}},
			}},
		},
		{
			name:    "renamed without changes",
			options: staged,
			build: func(r *gittest.Repo) {
				r.Write("old.txt", "same\n")
				r.Commit("init", "old.txt")
				r.Git("mv", "old.txt", "new.txt")
			},
			want: []File{{
				Path: "new.txt", OldPath: "old.txt", Status: StatusRenamed, Kind: KindText,
				OldMode: "100644", NewMode: "100644",
				Hunks: []Hunk{},
			}},
		},
		{
			name:    "renamed with content changes",
			options: staged,
			build: func(r *gittest.Repo) {
				r.Write("old.txt", "keep\nwas\n")
				r.Commit("init", "old.txt")
				r.Git("mv", "old.txt", "new.txt")
				r.Write("new.txt", "keep\nnow\n")
				r.Add("new.txt")
			},
			want: []File{{
				Path: "new.txt", OldPath: "old.txt", Status: StatusRenamed, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2,
					Lines: []Line{
						{Type: "context", Old: ip(1), New: ip(1), Content: "keep"},
						{Type: "delete", Old: ip(2), Content: "was"},
						{Type: "insert", New: ip(2), Content: "now"},
					},
				}},
			}},
		},
		{
			name:    "copied file",
			options: []string{"--cached", "--find-copies-harder"},
			build: func(r *gittest.Repo) {
				r.Write("src.txt", "x\ny\n")
				r.Commit("init", "src.txt")
				r.Write("dst.txt", "x\ny\n")
				r.Add("dst.txt")
			},
			want: []File{{
				Path: "dst.txt", OldPath: "src.txt", Status: StatusCopied, Kind: KindText,
				Hunks: []Hunk{},
			}},
		},
		{
			name: "binary file keeps text hunks for the reader to classify",
			build: func(r *gittest.Repo) {
				r.Write("img.png", "ab\x00cd\n")
				r.Commit("init", "img.png")
				r.Write("img.png", "ab\x00ef\n")
			},
			want: []File{{
				Path: "img.png", OldPath: "img.png", Status: StatusModified, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1,
					Lines: []Line{
						{Type: "delete", Old: ip(1), Content: "ab\x00cd"},
						{Type: "insert", New: ip(1), Content: "ab\x00ef"},
					},
				}},
			}},
		},
		{
			name: "multiple hunks in one file",
			build: func(r *gittest.Repo) {
				r.Write("file.txt", "a\nb\nc\n"+fillers(20)+"x\ny\nz\n")
				r.Commit("init", "file.txt")
				r.Write("file.txt", "a\nB\nc\n"+fillers(20)+"x\nY\nz\n")
			},
			want: []File{{
				Path: "file.txt", OldPath: "file.txt", Status: StatusModified, Kind: KindText,
				Hunks: []Hunk{
					{
						OldStart: 1, OldLines: 5, NewStart: 1, NewLines: 5,
						Lines: []Line{
							{Type: "context", Old: ip(1), New: ip(1), Content: "a"},
							{Type: "delete", Old: ip(2), Content: "b"},
							{Type: "insert", New: ip(2), Content: "B"},
							{Type: "context", Old: ip(3), New: ip(3), Content: "c"},
							{Type: "context", Old: ip(4), New: ip(4), Content: "f"},
							{Type: "context", Old: ip(5), New: ip(5), Content: "ff"},
						},
					},
					{
						OldStart: 22, OldLines: 5, NewStart: 22, NewLines: 5,
						Section: strings.Repeat("f", 18),
						Lines: []Line{
							{Type: "context", Old: ip(22), New: ip(22), Content: strings.Repeat("f", 19)},
							{Type: "context", Old: ip(23), New: ip(23), Content: strings.Repeat("f", 20)},
							{Type: "context", Old: ip(24), New: ip(24), Content: "x"},
							{Type: "delete", Old: ip(25), Content: "y"},
							{Type: "insert", New: ip(25), Content: "Y"},
							{Type: "context", Old: ip(26), New: ip(26), Content: "z"},
						},
					},
				},
			}},
		},
		{
			name:    "multiple files",
			options: staged,
			build: func(r *gittest.Repo) {
				r.Write("a.txt", "old\n")
				r.Commit("init", "a.txt")
				r.Write("a.txt", "new\n")
				r.Write("b.txt", "brand new\n")
				r.Add("a.txt", "b.txt")
			},
			want: []File{
				{
					Path: "a.txt", OldPath: "a.txt", Status: StatusModified, Kind: KindText,
					Hunks: []Hunk{{
						OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1,
						Lines: []Line{
							{Type: "delete", Old: ip(1), Content: "old"},
							{Type: "insert", New: ip(1), Content: "new"},
						},
					}},
				},
				{
					Path: "b.txt", OldPath: "b.txt", Status: StatusAdded, Kind: KindText,
					OldMode: "000000", NewMode: "100644",
					Hunks: []Hunk{{
						OldStart: 0, OldLines: 0, NewStart: 1, NewLines: 1,
						Lines: []Line{
							{Type: "insert", New: ip(1), Content: "brand new"},
						},
					}},
				},
			},
		},
		{
			name: "no newline at end of file marker is skipped",
			build: func(r *gittest.Repo) {
				r.Write("no_nl.txt", "old")
				r.Commit("init", "no_nl.txt")
				r.Write("no_nl.txt", "new")
			},
			want: []File{{
				Path: "no_nl.txt", OldPath: "no_nl.txt", Status: StatusModified, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1,
					Lines: []Line{
						{Type: "delete", Old: ip(1), Content: "old"},
						{Type: "insert", New: ip(1), Content: "new"},
					},
				}},
			}},
		},
		{
			name: "hunk header carries section heading",
			build: func(r *gittest.Repo) {
				var b strings.Builder
				b.WriteString("package main\n\nfunc main() {\n")
				for i := range 19 {
					b.WriteString("\tv" + string(rune('a'+i)) + " := " + string(rune('0'+i%10)) + "\n")
				}
				b.WriteString("\ta := 1\n\tb := 2\n\tc := 3\n\te := 5\n\tf := 6\n}\n")
				r.Write("main.go", b.String())
				r.Commit("init", "main.go")
				r.Write("main.go", strings.Replace(b.String(), "\tc := 3\n", "\tc := 3\n\td := 4\n", 1))
			},
			want: []File{{
				Path: "main.go", OldPath: "main.go", Status: StatusModified, Kind: KindText,
				Hunks: []Hunk{{
					OldStart: 23, OldLines: 6, NewStart: 23, NewLines: 7, Section: "func main() {",
					Lines: []Line{
						{Type: "context", Old: ip(23), New: ip(23), Content: "\ta := 1"},
						{Type: "context", Old: ip(24), New: ip(24), Content: "\tb := 2"},
						{Type: "context", Old: ip(25), New: ip(25), Content: "\tc := 3"},
						{Type: "insert", New: ip(26), Content: "\td := 4"},
						{Type: "context", Old: ip(26), New: ip(27), Content: "\te := 5"},
						{Type: "context", Old: ip(27), New: ip(28), Content: "\tf := 6"},
						{Type: "context", Old: ip(28), New: ip(29), Content: "}"},
					},
				}},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gittest.New(t)
			tc.build(r)
			got, err := Parse(diffOutput(t, r, tc.options, nil))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			// Modes and blob ids come from Git and vary per run; clear them
			// and compare the rest.
			for i := range got {
				got[i].OldMode, got[i].NewMode, got[i].OldID, got[i].NewID = "", "", "", ""
			}
			for i := range tc.want {
				tc.want[i].OldMode, tc.want[i].NewMode = "", ""
			}
			if !reflect.DeepEqual(got, tc.want) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(tc.want, "", "  ")
				t.Errorf("mismatch\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
			}
		})
	}
}

// TestParseRecordsModesAndIDs: the raw entry's modes and blob ids reach the
// file, and a missing side has none.
func TestParseRecordsModesAndIDs(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "x\n")
	r.Commit("init", "a.txt")
	r.Write("b.sh", "#!/bin/sh\n")
	r.Add("b.sh")
	files, err := Parse(diffOutput(t, r, staged, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1 (b.sh)", len(files))
	}
	f := files[0]
	if f.OldMode != "000000" || f.NewMode != "100644" || f.OldID != "" || len(f.NewID) != 40 {
		t.Errorf("modes and ids = %s %s %q %q", f.OldMode, f.NewMode, f.OldID, f.NewID)
	}
	if f.NewID != strings.TrimSpace(r.Git("rev-parse", ":b.sh")) {
		t.Errorf("NewID = %s, want the staged blob's id", f.NewID)
	}
}

// TestParseEmptyReturnsNonNil: callers always get an empty slice, never nil,
// so the JSON they send holds `"files": []`.
func TestParseEmptyReturnsNonNil(t *testing.T) {
	files, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if files == nil {
		t.Fatal(`Parse(nil) returned nil; want non-nil empty slice`)
	}
}

// TestParseHostileNames: paths with a tab, a quote, a backslash and an
// embedded " b/" keep their exact name, taken from the raw entry.
func TestParseHostileNames(t *testing.T) {
	r := gittest.New(t)
	names := []string{"tab\tname", `q"uote`, `back\slash`, "x b/y.txt", "dir b/x c/z.txt"}
	for _, n := range names {
		r.Write(n, "one\n")
	}
	r.Commit("init", names...)
	for i, n := range names {
		r.Write(n, "one\ntwo "+string(rune('A'+i))+"\n")
	}
	files, err := Parse(diffOutput(t, r, nil, nil))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(files) != len(names) {
		t.Fatalf("got %d files, want %d", len(files), len(names))
	}
	for _, f := range files {
		want := f.Path
		if f.OldPath != want || f.Status != StatusModified || len(f.Hunks) != 1 {
			t.Errorf("%+v", f)
			continue
		}
		last := f.Hunks[0].Lines[len(f.Hunks[0].Lines)-1]
		if last.Type != "insert" || !strings.HasPrefix(last.Content, "two ") {
			t.Errorf("%q: hunks = %+v", want, f.Hunks)
		}
	}
}

// TestParseRejectsPatchForAnotherFile: when a patch doesn't describe its raw
// entry, the whole diff fails rather than showing content under another name.
func TestParseRejectsMismatchedPatch(t *testing.T) {
	r := gittest.New(t)
	r.Write("secret.txt", "top\nsecret\ncode\n")
	r.Write("innocent.txt", "top\ninnocent\ncode\n")
	r.Commit("init", "secret.txt", "innocent.txt")
	r.Write("secret.txt", "top\nsecret\ncode\nmore\n")
	r.Write("innocent.txt", "top\ninnocent\ncode\nmore\n")
	out := diffOutput(t, r, nil, nil)

	good, err := Parse(out)
	if err != nil || len(good) != 2 {
		t.Fatalf("Parse of the real output: %v, %d files", err, len(good))
	}

	// A raw entry naming innocent.txt for the patch of secret.txt.
	forged := replaceOnce(string(out), "secret.txt\x00", "innocent.txt\x00")
	if forged == string(out) {
		t.Fatal("test setup: raw entry not found")
	}
	if _, err := Parse([]byte(forged)); err == nil {
		t.Error("a patch shown under another file's name was accepted")
	}

	// A patch whose --- line names another file.
	forged = replaceOnce(string(out), "--- a/secret.txt\n", "--- a/innocent.txt\n")
	if _, err := Parse([]byte(forged)); err == nil {
		t.Error("a patch naming another file in --- was accepted")
	}

	// Patch text without a raw entry.
	if _, err := Parse(append(out, "diff --git a/x b/x\n"...)); err == nil {
		t.Error("patch text without a raw entry was accepted")
	}
}

func replaceOnce(s, old, new string) string {
	i := strings.Index(s, old)
	if i < 0 {
		return s
	}
	return s[:i] + new + s[i+len(old):]
}

func TestParseMarksLossyContent(t *testing.T) {
	r := gittest.New(t)
	r.Write("bin.txt", "abc\n")
	r.Commit("init", "bin.txt")
	r.Write("bin.txt", "a\xffb\n")
	files, err := Parse(diffOutput(t, r, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !files[0].Lossy {
		t.Fatalf("files = %+v, want one lossy file", files)
	}
	got := files[0].Hunks[0].Lines[1].Content
	if got != "a\uFFFDb" {
		t.Errorf("insert content = %q, want the invalid byte replaced", got)
	}
}

func TestSplitRaw(t *testing.T) {
	id1, id2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	in := ":100644 100644 " + id1 + " " + id2 + " M\x00plain\x00:100644 100644 " + id1 + " " + id2 + " R100\x00old\x00new\x00\x00diff --git a/plain b/plain\n"
	entries, patch, err := SplitRaw([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Path != "plain" || entries[1].OldPath != "old" || entries[1].Path != "new" || entries[1].Status != "R" {
		t.Errorf("entries = %+v", entries)
	}
	if string(patch) != "diff --git a/plain b/plain\n" {
		t.Errorf("patch = %q", patch)
	}
	for _, bad := range []string{"x", ":\x00", ":1 2 3 4 MM\x00p\x00", ":100644 100644 abc def M\x00p", ":100644 100644 abc def M\x00p\x00junk"} {
		if _, _, err := SplitRaw([]byte(bad)); err == nil {
			t.Errorf("SplitRaw(%q) accepted", bad)
		}
	}
	if e, rest, err := SplitRaw(nil); err != nil || e != nil || rest != nil {
		t.Errorf("SplitRaw(nil) = %v, %v, %v", e, rest, err)
	}
}

// TestParse_RenameAndCopyNames: the header lines `rename from`, `rename to`,
// `copy from` and `copy to` name a path exactly as the raw entry does, even
// when the path itself contains a kind and verb (`rename to evil`), or
// starts or ends with a space.
func TestParse_RenameAndCopyNames(t *testing.T) {
	weird := []string{"rename to evil", "copy to x", "trail ", " lead"}
	for _, tc := range []struct {
		kind   string
		status string
		opts   []string
	}{
		{"renamed", StatusRenamed, []string{"--cached"}},
		{"copied", StatusCopied, []string{"--cached", "--find-copies-harder"}},
	} {
		for _, side := range []string{"old", "new"} {
			t.Run(tc.kind+"/"+side, func(t *testing.T) {
				r := gittest.New(t)
				// Distinct contents make rename and copy detection pair each
				// weird name with other<i> and nothing else.
				content := func(i int) string { return fmt.Sprintf("same %d\n", i) }
				// With the weird names on the old side, they are what the
				// commit holds; on the new side, they are the destination.
				initial := weird
				if side == "new" {
					initial = make([]string, len(weird))
					for i := range weird {
						initial[i] = fmt.Sprintf("other%d", i)
					}
				}
				for i, w := range initial {
					r.Write(w, content(i))
				}
				r.Commit("init", initial...)
				for i := range weird {
					other := fmt.Sprintf("other%d", i)
					switch {
					case side == "old" && tc.kind == "renamed":
						r.Git("mv", "--", weird[i], other)
					case side == "new" && tc.kind == "renamed":
						r.Git("mv", "--", other, weird[i])
					case side == "old":
						// weird[i] is the source of a new copy.
						r.Write(other, content(i))
						r.Add(other)
					default:
						// other is the source; the copy is the weird name.
						r.Write(weird[i], content(i))
						r.Add(weird[i])
					}
				}
				files, err := Parse(diffOutput(t, r, tc.opts, nil))
				if err != nil {
					t.Fatalf("Parse: %v", err)
				}
				if len(files) != len(weird) {
					t.Fatalf("got %d files, want %d", len(files), len(weird))
				}
				// Git orders the entries by path, so each file is matched
				// by its new name.
				for i, w := range weird {
					old, new := w, fmt.Sprintf("other%d", i)
					if side == "new" {
						old, new = new, old
					}
					f := fileByPath(t, files, new)
					if f.Status != tc.status || f.OldPath != old {
						t.Errorf("file %q = %s from %q, want %s from %q", new, f.Status, f.OldPath, tc.status, old)
					}
				}
			})
		}
	}
}

// fileByPath returns the file named path.
func fileByPath(t *testing.T, files []File, path string) File {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("%q missing from %d files", path, len(files))
	return File{}
}

// TestParse_UnmergedPaths: `git diff --cached` lists a path with unresolved
// conflict markers as a U entry followed by `* Unmerged path <path>` rather
// than a patch. It becomes a file with status unmerged and no hunks.
func TestParse_UnmergedPaths(t *testing.T) {
	r := gittest.New(t)
	r.Conflict("f.txt", "base\n", "ours\n", "theirs\n")
	files, err := Parse(diffOutput(t, r, staged, nil))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1", len(files))
	}
	for _, name := range []string{"f.txt"} {
		f := fileByPath(t, files, name)
		want := strings.TrimSpace(r.Git("rev-parse", ":2:"+name))
		if f.Status != StatusUnmerged || f.Hunks != nil || f.OldPath != name || f.OldID != want {
			t.Errorf("%s = %+v, want unmerged without hunks and the stage-2 id %s", name, f, want)
		}
	}
}

// TestSplitRaw_UnmergedEntries: the combined entry `git diff` prints for an
// unmerged path carries every stage; it is one entry, marked unmerged.
func TestSplitRaw_UnmergedEntries(t *testing.T) {
	id1, id2, id3 := strings.Repeat("1", 40), strings.Repeat("2", 40), strings.Repeat("3", 40)
	zeros := strings.Repeat("0", 40)
	in := "::100644 100755 100644 " + id1 + " " + id2 + " " + zeros + " MM\x00f\x00"
	entries, rest, err := SplitRaw([]byte(in))
	if err != nil || len(entries) != 1 || len(rest) != 0 {
		t.Fatalf("SplitRaw = %+v, %q, %v", entries, rest, err)
	}
	e := entries[0]
	want := []Stage{{"100644", id1}, {"100755", id2}}
	if !e.Unmerged || !reflect.DeepEqual(e.Stages, want) || e.Path != "f" || e.OldID != id1 || e.NewMode != "100644" || e.Status != "U" {
		t.Errorf("entry = %+v, want unmerged with stages %+v", e, want)
	}
	for name, bad := range map[string]string{
		"a result id in place of the null": "::100644 100755 100644 " + id1 + " " + id2 + " " + id3 + " MM\x00f\x00",
		"a status that isn't one":          "::100644 100755 100644 " + id1 + " " + id2 + " " + zeros + " MX\x00f\x00",
		"one status letter":                "::100644 100755 100644 " + id1 + " " + id2 + " " + zeros + " M\x00f\x00",
	} {
		if _, _, err := SplitRaw([]byte(bad)); err == nil {
			t.Errorf("SplitRaw accepted %s", name)
		}
	}
}

// TestParse_MoreHostileNames: a newline, invalid UTF-8, a leading dash and
// a name spelled like a patch header all keep their exact name.
func TestParse_MoreHostileNames(t *testing.T) {
	r := gittest.New(t)
	names := []string{"new\nline", "bad\xffutf8", "-dash", "diff --git a/x b/y"}
	for _, n := range names {
		r.Write(n, "one\n")
	}
	r.Commit("init", names...)
	for _, n := range names {
		r.Write(n, "one\ntwo\n")
	}
	files, err := Parse(diffOutput(t, r, nil, nil))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for _, n := range names {
		f := fileByPath(t, files, n)
		if f.OldPath != n || f.Status != StatusModified || len(f.Hunks) != 1 || f.Hunks[0].Lines[1].Content != "two" {
			t.Errorf("%q = %+v", n, f)
		}
	}
}

// TestParse_SHA256Repository: a diff round-trips with 64-character ids.
func TestParse_SHA256Repository(t *testing.T) {
	r := gittest.NewWithFormat(t, "sha256")
	r.Write("a.txt", "one\n")
	r.Commit("init", "a.txt")
	r.Write("a.txt", "one\ntwo\n")
	files, err := Parse(diffOutput(t, r, nil, nil))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	f := fileByPath(t, files, "a.txt")
	want := strings.TrimSpace(r.Git("rev-parse", "HEAD:a.txt"))
	if len(want) != 64 || f.OldID != want || len(f.NewID) != 0 || len(f.Hunks) != 1 {
		t.Errorf("a.txt = %+v, want the 64-character id %s", f, want)
	}
}

// TestParse_SubmoduleModeOnlyAndEmptyFiles: a gitlink change shows its
// Subproject commit lines, a mode-only change has no hunks, and files going
// from empty to content and back parse.
func TestParse_SubmoduleModeOnlyAndEmptyFiles(t *testing.T) {
	r := gittest.New(t)
	r.Write("f.txt", "x\n")
	r.Write("was-empty.txt", "")
	r.Write("now-empty.txt", "content\n")
	first := r.Commit("init", "f.txt", "was-empty.txt", "now-empty.txt")
	r.Git("update-index", "--add", "--cacheinfo", "160000,"+first+",sub")
	// Committed without `git add`, which can't add a gitlink that has no
	// working-tree directory.
	r.Git("commit", "-qm", "gitlink")
	second := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	r.Git("update-index", "--add", "--cacheinfo", "160000,"+second+",sub")
	r.Write("f.txt", "x\n")
	if err := os.Chmod(r.Join("f.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Git("update-index", "--chmod=+x", "f.txt")
	r.Write("was-empty.txt", "now full\n")
	r.Write("now-empty.txt", "")
	r.Add("was-empty.txt", "now-empty.txt")
	files, err := Parse(diffOutput(t, r, staged, nil))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	sub := fileByPath(t, files, "sub")
	lines := sub.Hunks[0].Lines
	if sub.Kind != KindSubmodule || sub.Status != StatusModified || sub.OldID != first || sub.NewID != second || len(sub.Hunks) != 1 || len(lines) != 2 || lines[0].Type != "delete" || lines[0].Content != "Subproject commit "+first || lines[1].Type != "insert" || lines[1].Content != "Subproject commit "+second {
		t.Errorf("sub = %+v, want the gitlink moving from %s to %s", sub, first, second)
	}
	if f := fileByPath(t, files, "f.txt"); f.OldMode != "100644" || f.NewMode != "100755" || f.Status != StatusModified || len(f.Hunks) != 0 {
		t.Errorf("mode-only change = %+v", f)
	}
	if f := fileByPath(t, files, "was-empty.txt"); len(f.Hunks) != 1 || f.Hunks[0].Lines[0].Type != "insert" {
		t.Errorf("empty to content = %+v", f.Hunks)
	}
	if f := fileByPath(t, files, "now-empty.txt"); len(f.Hunks) != 1 || f.Hunks[0].Lines[0].Type != "delete" {
		t.Errorf("content to empty = %+v", f.Hunks)
	}
}

// TestParse_MixedConflicts: one merge leaves content, modify/delete,
// rename/rename and add/add conflicts. Against the index Git prints a plain
// U entry and a note for each; against the working tree a combined entry
// with neither for the content and add/add conflicts, and a plain entry
// with a note for the others. The two kinds appear together, and only the
// plain entry takes a note. Against a commit the paths are ordinary
// changes, as HEAD holds "ours".
func TestParse_MixedConflicts(t *testing.T) {
	r := gittest.New(t)
	r.Conflicts()
	unmerged := []string{"aa.txt", "del.txt", "mm.txt", "rn-ours.txt", "rn-theirs.txt", "rn.txt"}
	for name, options := range map[string][]string{"staged": staged, "unstaged": nil} {
		files, err := Parse(diffOutput(t, r, options, nil))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if len(files) != len(unmerged) {
			t.Fatalf("%s: got %d files, want the %d unmerged paths", name, len(files), len(unmerged))
		}
		for _, path := range unmerged {
			if f := fileByPath(t, files, path); f.Status != StatusUnmerged || f.Hunks != nil {
				t.Errorf("%s: %s = %+v, want unmerged without hunks", name, path, f)
			}
		}
	}
	files, err := Parse(diffOutput(t, r, nil, []string{"HEAD"}))
	if err != nil {
		t.Fatalf("uncommitted: Parse: %v", err)
	}
	if len(files) != 4 {
		t.Fatalf("uncommitted: got %d files, want mm.txt, aa.txt, rn-ours.txt and rn-theirs.txt", len(files))
	}
	// del.txt equals HEAD, which its stage-2 entry holds, so it isn't
	// listed; the files Git lists carry the conflict markers.
	for _, path := range []string{"mm.txt", "aa.txt", "rn-ours.txt"} {
		if f := fileByPath(t, files, path); f.Status != StatusModified || len(f.Hunks) != 1 {
			t.Errorf("uncommitted: %s = %+v, want the marked file as a modification", path, f)
		}
	}
	for _, path := range []string{"mm.txt", "aa.txt"} {
		if lines := fileByPath(t, files, path).Hunks[0].Lines; lines[len(lines)-1].Content != ">>>>>>> theirs-branch" {
			t.Errorf("uncommitted: %s = %+v, want the file's markers", path, lines)
		}
	}
	if f := fileByPath(t, files, "rn-theirs.txt"); f.Status != StatusAdded || len(f.Hunks) != 1 {
		t.Errorf("uncommitted: rn-theirs.txt = %+v, want an added file", f)
	}
}

// TestParse_UnmergedNoteHostileName: an unmerged path whose name holds a
// line shaped like another note or a patch header takes its whole note.
// The line is part of the name, not the start of what follows.
func TestParse_UnmergedNoteHostileName(t *testing.T) {
	for _, name := range []string{"a\n* Unmerged path b", "u\ndiff --git a/x b/x"} {
		r := gittest.New(t)
		r.Conflict(name, "base\n", "ours\n", "theirs\n")
		files, err := Parse(diffOutput(t, r, staged, nil))
		if err != nil {
			t.Errorf("%q: Parse: %v", name, err)
			continue
		}
		if len(files) != 1 || files[0].Status != StatusUnmerged || files[0].Hunks != nil || files[0].Path != name {
			t.Errorf("%q: files = %+v, want the one unmerged path", name, files)
		}
	}
}

// TestParse_RejectsForeignUnmergedNote: a plain unmerged entry is followed by
// exactly its own note. The note of another path is an error, also for an
// entry whose name is shaped like a note, and so is no note at all.
func TestParse_RejectsForeignUnmergedNote(t *testing.T) {
	id := strings.Repeat("a", 40)
	entry := ":100644 100644 " + id + " " + id + " U\x00"
	sep := "\x00" // the empty record between the raw entries and the notes
	if files, err := Parse([]byte(entry + "X\x00" + sep + "* Unmerged path X\n")); err != nil || len(files) != 1 || files[0].Status != StatusUnmerged {
		t.Errorf("an entry followed by its own note: files = %+v, %v", files, err)
	}
	for _, bad := range []string{
		entry + "X\x00" + sep + "* Unmerged path Y\n",
		entry + "X\x00" + sep,
		entry + "* Unmerged path Y\x00" + sep + "* Unmerged path Y\n",
		entry + "* Unmerged path Y\x00" + sep + "* Unmerged path Y extra\n",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse accepted %q", bad)
		}
	}
}
