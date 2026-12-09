package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"llmvet/internal/diff"
	"llmvet/internal/gittest"
)

func openSource(t *testing.T, r *gittest.Repo, scope Scope) *GitSource {
	t.Helper()
	s, err := OpenGitSourceAt(context.Background(), r.Dir, scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func fileByName(t *testing.T, files []diff.File, path string) diff.File {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("%q missing from %d files", path, len(files))
	return diff.File{}
}

// buildHistory makes a root commit, a side branch, a commit on the main line
// and a merge of the side branch into it.
func buildHistory(r *gittest.Repo) (root, side, main, merge string) {
	r.Write("a.txt", "a\n")
	root = r.Commit("root", "a.txt")
	r.Git("checkout", "-q", "-b", "side")
	r.Write("f.txt", "f\n")
	side = r.Commit("side", "f.txt")
	r.Git("checkout", "-q", "-")
	r.Write("m.txt", "m\n")
	main = r.Commit("main", "m.txt")
	r.Git("merge", "-q", "--no-ff", "side", "-m", "merge sides")
	merge = strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	return root, side, main, merge
}

func TestParseScopeAndView(t *testing.T) {
	for args, want := range map[string]Scope{
		"":              {},
		"main..":        {Requested: "main..", BaseExpr: "main", TipExpr: "HEAD"},
		"main..feature": {Requested: "main..feature", BaseExpr: "main", TipExpr: "feature"},
	} {
		got, err := ParseScope(strings.Fields(args))
		if err != nil || got != want {
			t.Errorf("ParseScope(%q) = %+v, %v; want %+v", args, got, err, want)
		}
	}
	for _, bad := range []string{"main", "main...side", "main..side..x", "..side", "a b"} {
		if _, err := ParseScope(strings.Fields(bad)); err == nil {
			t.Errorf("ParseScope(%q) accepted", bad)
		}
	}
	v, err := ParseView("staged", 40)
	if err != nil || v != (View{Kind: ViewStaged}) || v.String() != "staged" {
		t.Errorf("staged view = %+v, %v", v, err)
	}
	from, to := strings.Repeat("ab", 20), strings.Repeat("cd", 20)
	if v, err = ParseView(from+"-"+to, 40); err != nil || v.String() != from+"-"+to {
		t.Errorf("range view = %+v, %v", v, err)
	}
	if v, err = ParseView(from, 40); err != nil || v.To != from || v.String() != from {
		t.Errorf("single view = %+v, %v", v, err)
	}
	for _, bad := range []string{"", "abc", from + "-" + from, "AB" + from[2:], "unknown"} {
		if _, err := ParseView(bad, 40); err == nil {
			t.Errorf("ParseView(%q) accepted", bad)
		}
	}
	for _, o := range []DiffOptions{{Context: -1}, {Context: MaxContext + 1}, {Whitespace: "all"}} {
		if o.Validate() == nil {
			t.Errorf("%+v accepted", o)
		}
	}
}

func TestStack_NoRange(t *testing.T) {
	r := gittest.New(t)
	root, side, main, merge := buildHistory(r)
	r.Write("a.txt", "a\nstaged\n")
	r.Add("a.txt")
	r.Write("m.txt", "m\nunstaged\n")
	r.Write("new.txt", "new\n")

	s := openSource(t, r, Scope{})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Head != merge || st.Branch == "" || len(st.Commits) != 0 || st.Base != nil || !st.MoreHistory {
		t.Errorf("stack = %+v", st)
	}
	if st.Uncommitted == nil || st.Uncommitted.Staged.Files != 1 || st.Uncommitted.Unstaged.Files != 1 || st.Uncommitted.Unstaged.Untracked != 1 {
		t.Errorf("uncommitted = %+v", st.Uncommitted)
	}
	if st.Uncommitted.Staged.Added != 1 || st.Uncommitted.Unstaged.Added != 1 {
		t.Errorf("line counts = %+v", st.Uncommitted)
	}
	fp := st.Fingerprint
	_ = root
	_ = side
	_ = main

	// The fingerprint follows the working tree.
	r.Write("m.txt", "m\nunstaged\nmore\n")
	st2, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st2.Fingerprint == fp {
		t.Error("fingerprint didn't change after an edit")
	}

	// History pages below HEAD along first parents only.
	page, more, err := s.History(context.Background(), "", 2)
	if err != nil || len(page) != 2 || !more {
		t.Fatalf("History = %d commits, more %v, %v", len(page), more, err)
	}
	if page[0].SHA != merge || page[1].SHA != main || page[0].Parents[1] != side || page[1].Parents[0] != root {
		t.Errorf("page = %s, %s", page[0].Short, page[1].Short)
	}
	if page[0].Subject != "merge sides" || page[0].Stats.Files != 1 || page[1].Stats.Added != 1 || page[0].Signature.Status != SigPending {
		t.Errorf("page[0] = %+v", page[0])
	}
	page, more, err = s.History(context.Background(), main, 5)
	if err != nil || len(page) != 1 || more || page[0].SHA != root {
		t.Errorf("History(before main) = %d, %v, %v", len(page), more, err)
	}
	if _, _, err := s.History(context.Background(), "not-an-id", 5); err == nil {
		t.Error("History accepted an unknown commit")
	}
	if _, _, err := s.History(context.Background(), "", 0); err == nil {
		t.Error("History accepted limit 0")
	}
}

func TestStack_Range(t *testing.T) {
	r := gittest.New(t)
	root, side, main, merge := buildHistory(r)
	s := openSource(t, r, Scope{Requested: root + "..", BaseExpr: root, TipExpr: "HEAD"})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Base == nil || st.Base.SHA != root || st.MoreHistory {
		t.Errorf("base = %+v, more %v", st.Base, st.MoreHistory)
	}
	shas := []string{}
	for _, c := range st.Commits {
		shas = append(shas, c.SHA)
	}
	// The side branch's commit isn't on the first-parent chain.
	if !reflect.DeepEqual(shas, []string{merge, main}) || st.Commits[0].Parents[1] != side {
		t.Errorf("commits = %v", shas)
	}
	if st.Uncommitted == nil {
		t.Error("the uncommitted layers are missing although the range ends at HEAD")
	}

	// A range that ends before HEAD leaves the uncommitted layers out.
	s = openSource(t, r, Scope{Requested: "b", BaseExpr: root, TipExpr: main})
	st, err = s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Uncommitted != nil || len(st.Commits) != 1 || st.Base.SHA != root {
		t.Errorf("stack = %+v", st)
	}

	// A base that moved on doesn't show its own changes in reverse.
	moved, _ := r.GitErr("rev-parse", "HEAD")
	_ = moved
	s = openSource(t, r, Scope{BaseExpr: merge, TipExpr: "HEAD"})
	if _, err := s.Stack(context.Background()); err != nil {
		t.Fatal(err)
	}
	s = openSource(t, r, Scope{BaseExpr: "no-such-ref", TipExpr: "HEAD"})
	if _, err := s.Stack(context.Background()); err == nil {
		t.Error("an unknown base was accepted")
	}
}

func TestDiff_Commits(t *testing.T) {
	r := gittest.New(t)
	root, side, main, merge := buildHistory(r)
	s := openSource(t, r, Scope{})

	vd, err := s.Diff(context.Background(), View{Kind: ViewCommits, From: merge, To: merge}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(vd.Label, merge[:7]+" merge sides") || vd.Description != "1 commit "+merge[:7]+"; uncommitted changes not included" {
		t.Errorf("label %q, description %q", vd.Label, vd.Description)
	}
	if vd.Old != (Version{Kind: VersionCommit, SHA: main}) || vd.New != (Version{Kind: VersionCommit, SHA: merge}) || len(vd.Files) != 1 || vd.Files[0].Path != "f.txt" {
		t.Errorf("view diff = %+v", vd)
	}
	if vd.Files[0].Status != diff.StatusAdded || vd.Files[0].OldID != "" {
		t.Errorf("f.txt = %+v", vd.Files[0])
	}

	// A root commit's diff starts from the empty tree.
	vd, err = s.Diff(context.Background(), View{Kind: ViewCommits, From: root, To: root}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if vd.Old != (Version{Kind: VersionEmpty}) || len(vd.Files) != 1 || vd.Files[0].Path != "a.txt" {
		t.Errorf("root view = %+v %+v", vd.Old, vd.Files)
	}

	// A run of commits.
	vd, err = s.Diff(context.Background(), View{Kind: ViewCommits, From: root, To: merge}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if vd.Label != root[:7]+"–"+merge[:7]+" (3 commits)" || vd.Old != (Version{Kind: VersionEmpty}) || len(vd.Files) != 3 {
		t.Errorf("run view = %q, old %+v, %d files", vd.Label, vd.Old, len(vd.Files))
	}
	fileByName(t, vd.Files, "a.txt")
	fileByName(t, vd.Files, "m.txt")
	fileByName(t, vd.Files, "f.txt")

	for _, bad := range []View{
		{Kind: ViewCommits, From: side, To: merge}, // a second parent: not on the first-parent chain
		{Kind: ViewCommits, From: main, To: root},  // oldest and newest swapped
		{Kind: ViewCommits, From: strings.Repeat("0", 40), To: merge},
		{Kind: "other"},
	} {
		if _, err := s.Diff(context.Background(), bad, DiffOptions{Context: 3}); err == nil {
			t.Errorf("view %+v accepted", bad)
		}
	}
	if _, err := s.Diff(context.Background(), View{Kind: ViewStaged}, DiffOptions{Context: 99}); err == nil {
		t.Error("context 99 accepted")
	}
}

func TestDiff_UncommittedLayers(t *testing.T) {
	r := gittest.New(t)
	r.Write("tracked.txt", "one\n")
	r.Write("gone.txt", "gone\n")
	head := r.Commit("init", "tracked.txt", "gone.txt")
	r.Write("tracked.txt", "one\ntwo\n")
	r.Write("staged.txt", "staged\n")
	r.Add("tracked.txt", "staged.txt")
	r.Remove("gone.txt")
	r.Write("unstaged.txt", "unstaged\n")
	r.Write("tracked.txt", "one\ntwo\nthree\n")

	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewStaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if vd.Label != "Staged" || vd.Old != (Version{Kind: VersionCommit, SHA: head}) || vd.New != (Version{Kind: VersionIndex}) {
		t.Errorf("staged view = %+v", vd)
	}
	if f := fileByName(t, vd.Files, "tracked.txt"); f.Status != diff.StatusModified || len(f.Hunks) != 1 || f.Untracked || f.NewID == "" {
		t.Errorf("tracked.txt = %+v", f)
	}
	if f := fileByName(t, vd.Files, "staged.txt"); f.Status != diff.StatusAdded || f.NewID == "" || len(f.Hunks) != 1 {
		t.Errorf("staged.txt = %+v", f)
	}
	if len(vd.Files) != 2 {
		t.Errorf("staged view has %d files: the unstaged edit of tracked.txt and the deletion leak in", len(vd.Files))
	}

	vd, err = s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if vd.Old != (Version{Kind: VersionIndex}) || vd.New != (Version{Kind: VersionWorktree}) || !strings.Contains(vd.Description, "1 untracked file") {
		t.Errorf("unstaged view = %+v", vd)
	}
	if f := fileByName(t, vd.Files, "tracked.txt"); len(f.Hunks) != 1 || f.NewID == "" {
		t.Errorf("tracked.txt = %+v", f)
	}
	if f := fileByName(t, vd.Files, "unstaged.txt"); !f.Untracked || f.Status != diff.StatusAdded || f.Kind != diff.KindText || len(f.Hunks) != 1 || f.NewID == "" {
		t.Errorf("unstaged.txt = %+v", f)
	}
	if len(vd.Files) != 3 {
		t.Errorf("unstaged view has %d files", len(vd.Files))
	}
	// The id is the one Git gives the content.
	if want := blobID([]byte("unstaged\n"), 40); fileByName(t, vd.Files, "unstaged.txt").NewID != want {
		t.Errorf("unstaged.txt id = %s, want %s", fileByName(t, vd.Files, "unstaged.txt").NewID, want)
	}

	vd, err = s.Diff(context.Background(), View{Kind: ViewUncommitted}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if vd.Old != (Version{Kind: VersionCommit, SHA: head}) || len(vd.Files) != 4 {
		names := []string{}
		for _, f := range vd.Files {
			names = append(names, f.Path)
		}
		t.Errorf("uncommitted view: old %+v, files %v", vd.Old, names)
	}
	if f := fileByName(t, vd.Files, "gone.txt"); f.Status != diff.StatusDeleted || f.NewID != "" {
		t.Errorf("gone.txt = %+v", f)
	}
	if f := fileByName(t, vd.Files, "tracked.txt"); len(f.Hunks) != 1 || !strings.Contains(f.Hunks[0].Lines[len(f.Hunks[0].Lines)-1].Content, "three") {
		t.Errorf("tracked.txt = %+v", f)
	}

	// With context 0 only changed lines remain.
	vd, err = s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 0})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range fileByName(t, vd.Files, "tracked.txt").Hunks[0].Lines {
		if l.Type == "context" {
			t.Errorf("context line with context 0: %+v", l)
		}
	}
}

func TestDiff_BeforeFirstCommit(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Add("a.txt")
	s := openSource(t, r, Scope{})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Head != "" || st.MoreHistory || st.Uncommitted.Staged.Files != 1 {
		t.Errorf("stack = %+v", st)
	}
	for _, v := range []View{{Kind: ViewStaged}, {Kind: ViewUnstaged}, {Kind: ViewUncommitted}} {
		vd, err := s.Diff(context.Background(), v, DiffOptions{Context: 3})
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		want := 1
		if v.Kind == ViewUnstaged {
			want = 0
		}
		if len(vd.Files) != want || vd.Old.Kind != VersionEmpty && v.Kind != ViewUnstaged {
			t.Errorf("%s: %d files, old %+v", v, len(vd.Files), vd.Old)
		}
	}
}

// TestDiff_Symlinks: a symlink's content is its target path. The target is
// never opened, whether it points inside or outside the repository.
func TestDiff_Symlinks(t *testing.T) {
	r := gittest.New(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE-SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.Write("inside.txt", "inside\n")
	r.Symlink("committed-link", outside)
	r.Symlink("dir-link", t.TempDir())
	r.Commit("links", "committed-link", "dir-link", "inside.txt")
	r.Symlink("untracked-link", outside)
	r.Symlink("untracked-dir-link", filepath.Join(r.Dir, "sub"))
	if err := os.MkdirAll(r.Join("sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Write("sub/deep.txt", "deep\n")
	r.Write("inside.txt", "inside\nmore\n")

	s := openSource(t, r, Scope{})
	for _, v := range []View{{Kind: ViewUnstaged}, {Kind: ViewUncommitted}} {
		vd, err := s.Diff(context.Background(), v, DiffOptions{Context: 3})
		if err != nil {
			t.Fatal(err)
		}
		f := fileByName(t, vd.Files, "untracked-link")
		if f.Kind != diff.KindSymlink || f.NewMode != "120000" || len(f.Hunks) != 1 || f.Hunks[0].Lines[0].Content != outside || f.NewID == "" {
			t.Errorf("untracked-link = %+v", f)
		}
		d := fileByName(t, vd.Files, "untracked-dir-link")
		if d.Kind != diff.KindSymlink || len(d.Hunks) != 1 || len(d.Hunks[0].Lines) != 1 {
			t.Errorf("symlink to a directory was descended: %+v", d)
		}
		for _, f := range vd.Files {
			if f.Path == "untracked-dir-link/deep.txt" {
				t.Errorf("a file behind the directory symlink is listed: %s", f.Path)
			}
		}
		b, _ := json.Marshal(vd)
		if bytes.Contains(b, []byte("OUTSIDE-SECRET")) {
			t.Error("the content of a link target appears in the diff")
		}
	}

	// The committed link, in the view of the commit that added it.
	head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	vd, err := s.Diff(context.Background(), View{Kind: ViewCommits, From: head, To: head}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	f := fileByName(t, vd.Files, "committed-link")
	if f.Kind != diff.KindSymlink || f.OldID != "" || f.NewID == "" {
		t.Errorf("committed-link = %+v", f)
	}
	dirLink := fileByName(t, vd.Files, "dir-link")
	untracked, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	link := fileByName(t, untracked.Files, "untracked-link")
	blobs, err := s.Blobs(context.Background(), []string{f.NewID, dirLink.NewID, link.NewID})
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != 2 || string(blobs[f.NewID]) != outside || string(blobs[dirLink.NewID]) == "" || !strings.HasPrefix(string(blobs[dirLink.NewID]), "/") || string(blobs[link.NewID]) != outside {
		t.Errorf("blobs = %q; want each link's target path and nothing else", blobs)
	}
	if bytes.Contains(blobs[f.NewID], []byte("OUTSIDE-SECRET")) {
		t.Error("the content of the link target was returned as a blob")
	}
}

// TestDiff_FIFO: Git doesn't list a FIFO among untracked files, so a FIFO
// never reaches a diff and Diff returns promptly. The regular-file path,
// which an agent can swap a FIFO into, is covered by
// TestOpenRegular_RejectsSwappedFile.
func TestDiff_FIFO(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	r.Mkfifo("pipe")
	s := openSource(t, r, Scope{})
	done := make(chan *ViewDiff, 1)
	go func() {
		vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
		if err != nil {
			t.Error(err)
		}
		done <- vd
	}()
	select {
	case vd := <-done:
		if len(vd.Files) != 0 {
			t.Errorf("files = %+v; a FIFO isn't a file Git offers", vd.Files)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Diff blocked on a FIFO")
	}
}

// TestOpenRegular_RejectsSwappedFile: a regular file that becomes a FIFO
// between Lstat and the open is rejected, without blocking.
func TestOpenRegular_RejectsSwappedFile(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	w := worktreeReader{root: root, hashLen: 40}
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat("file")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.openRegular("file", info); err != nil {
		t.Fatalf("a regular file was rejected: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("mkfifo", path).Run(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.openRegular("file", info)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errNotRegular) {
			t.Errorf("a FIFO swapped in was not rejected: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("opening the FIFO blocked")
	}
}

func TestDiff_AttributesAndContentDecideBinary(t *testing.T) {
	r := gittest.New(t)
	r.Write("plain.txt", "plain\n")
	r.Write("x.bin", "abc\ndef\n")
	r.Write("nul.dat", "abc\ndef\n")
	r.Write(".gitattributes", "*.bin binary\n")
	r.Commit("init", "plain.txt", "x.bin", "nul.dat", ".gitattributes")
	r.Write("x.bin", "abc\nxyz\n") // text, marked binary by attributes
	r.Write("nul.dat", "abc\x00xyz\n")
	r.Write(".gitattributes", "*.bin binary\n*.dat -diff\n")
	r.Write("plain.txt", "plain\nmore\n")

	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "x.bin"); f.Kind != diff.KindText || f.Binary || len(f.Hunks) != 1 {
		t.Errorf("a text file marked binary by .gitattributes shows no text diff: %+v", f)
	}
	if f := fileByName(t, vd.Files, "nul.dat"); f.Kind != diff.KindBinary || !f.Binary || f.Hunks != nil || f.Size != 8 {
		t.Errorf("a file with a NUL isn't binary: %+v", f)
	}
	if f := fileByName(t, vd.Files, "plain.txt"); f.Kind != diff.KindText {
		t.Errorf("plain.txt = %+v", f)
	}
	if !contains(vd.Warnings, WarningGitAttributes) {
		t.Errorf("the staged .gitattributes change raises no warning: %v", vd.Warnings)
	}
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !contains(st.Warnings, WarningGitAttributes) {
		t.Errorf("the stack carries no warning: %v", st.Warnings)
	}
	// With the attribute committed and untouched, nothing warns.
	r.Add(".gitattributes")
	r.Commit("attributes", ".gitattributes")
	r.Write("x.bin", "abc\nxyz\n")
	vd, err = s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(vd.Warnings) != 0 {
		t.Errorf("warnings without a .gitattributes change: %v", vd.Warnings)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestDiff_HostileNames(t *testing.T) {
	r := gittest.New(t)
	names := []string{"tab\tname", `q"uote`, `back\slash`, "x b/y.txt"}
	for _, n := range names {
		r.Write(n, "one\n")
	}
	r.Commit("init", names...)
	for _, n := range names {
		r.Write(n, "one\ntwo\n")
	}
	r.Write("x b/new untracked.txt", "x\n")
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		f := fileByName(t, vd.Files, n)
		if f.OldPath != n || len(f.Hunks) != 1 || f.Hunks[0].Lines[len(f.Hunks[0].Lines)-1].Content != "two" {
			t.Errorf("%q = %+v", n, f)
		}
	}
	f := fileByName(t, vd.Files, "x b/new untracked.txt")
	if !f.Untracked || len(f.Hunks) != 1 {
		t.Errorf("untracked = %+v", f)
	}
}

func TestDiff_UntrackedKinds(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	big := make([]byte, MaxBlobBytes+1)
	for i := range big {
		big[i] = 'x'
	}
	big[len(big)-1] = '\n'
	r.Write("big.txt", string(big))
	if err := os.MkdirAll(r.Join("nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := exec.Command("git", "init", "-q", r.Join("nested"))
	if err := nested.Run(); err != nil {
		t.Fatal(err)
	}
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "big.txt"); f.Kind != diff.KindTooLarge || f.Size != int64(MaxBlobBytes+1) || f.NewID != "" || len(f.Hunks) != 0 {
		t.Errorf("big.txt = %+v", f)
	}
	if f := fileByName(t, vd.Files, "nested"); f.Kind != diff.KindNested || f.Hunks == nil {
		t.Errorf("nested = %+v", f)
	}
	if _, err := s.Blobs(context.Background(), []string{strings.Repeat("a", 40)}); err != nil {
		t.Errorf("an unknown id is an error: %v", err)
	}
}

func TestBlobs_ObjectsAndWorkingTree(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "content\n")
	r.Commit("init", "a.txt")
	id := strings.TrimSpace(r.Git("rev-parse", "HEAD:a.txt"))
	r.Write("a.txt", "working tree\n")
	s := openSource(t, r, Scope{})
	if _, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3}); err != nil {
		t.Fatal(err)
	}
	workID := blobID([]byte("working tree\n"), 40)
	blobs, err := s.Blobs(context.Background(), []string{id, workID, strings.Repeat("a", 40)})
	if err != nil {
		t.Fatal(err)
	}
	if string(blobs[id]) != "content\n" || string(blobs[workID]) != "working tree\n" {
		t.Errorf("blobs = %q", blobs)
	}
	if len(blobs) != 2 {
		t.Errorf("%d blobs, want 2: an unknown id must be left out", len(blobs))
	}
	// The file changed since: the id no longer leads to its content.
	r.Write("a.txt", "changed again\n")
	if blobs, _ = s.Blobs(context.Background(), []string{workID}); len(blobs) != 0 {
		t.Errorf("a changed file still answered its old id: %q", blobs)
	}
	for _, bad := range []string{"", "abc", strings.Repeat("A", 40), "--output=x"} {
		if _, err := s.Blobs(context.Background(), []string{bad}); err == nil {
			t.Errorf("id %q accepted", bad)
		}
	}
}

func TestDiff_ConvertedWorkingTreeFile(t *testing.T) {
	r := gittest.New(t)
	r.Write("crlf.txt", "a\r\n")
	r.Commit("init", "crlf.txt")
	r.Git("config", "core.autocrlf", "true")
	r.Write("crlf.txt", "a\r\nb\r\n")
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	f := fileByName(t, vd.Files, "crlf.txt")
	if !f.Converted || f.NewID != "" || len(f.Hunks) != 1 {
		t.Errorf("crlf.txt = %+v; want converted content without an id", f)
	}
	r.Write("filterme.txt", "x\n")
	r.Git("config", "filter.upper.clean", "tr a-z A-Z")
	r.Git("config", "filter.upper.smudge", "cat")
	r.Write(".gitattributes", "filterme.txt filter=upper\n")
	r.Add(".gitattributes", "filterme.txt")
	r.Commit("filter", ".gitattributes", "filterme.txt")
	r.Write("filterme.txt", "x\ny\n")
	vd, err = s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "filterme.txt"); !f.Converted || f.NewID != "" {
		t.Errorf("filterme.txt = %+v; want converted content without an id", f)
	}
}

// TestDiff_UnmergedPaths: a path with unresolved conflict markers is listed
// in every view. The staged view has no hunks for it; the unstaged view
// shows the working-tree file with its markers against the "ours" stage; the
// uncommitted view compares HEAD, which holds "ours", with the working tree,
// so Git itself prints that patch, as a modification.
func TestDiff_UnmergedPaths(t *testing.T) {
	r := gittest.New(t)
	r.Conflict("f.txt", "base\n", "ours\n", "theirs\n")
	r.Write("clean.txt", "clean\n")
	s := openSource(t, r, Scope{})
	ours, working := blobID([]byte("ours\n"), 40), "<<<<<<< HEAD\nours\n=======\ntheirs\n>>>>>>> theirs-branch\n"

	vd, err := s.Diff(context.Background(), View{Kind: ViewStaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("staged: %v", err)
	}
	if f := fileByName(t, vd.Files, "f.txt"); f.Status != diff.StatusUnmerged || f.Hunks != nil || f.OldID != ours {
		t.Errorf("staged f.txt = %+v, want unmerged without hunks", f)
	}

	for _, tc := range []struct {
		view   View
		status string
	}{
		{View{Kind: ViewUnstaged}, diff.StatusUnmerged},
		{View{Kind: ViewUncommitted}, diff.StatusModified},
	} {
		vd, err := s.Diff(context.Background(), tc.view, DiffOptions{Context: 3})
		if err != nil {
			t.Fatalf("%s: %v", tc.view, err)
		}
		f := fileByName(t, vd.Files, "f.txt")
		if f.Status != tc.status || f.NewID != blobID([]byte(working), 40) || f.OldID != ours {
			t.Errorf("%s: f.txt = %+v, want %s with ids of both sides", tc.view, f, tc.status)
		}
		if len(f.Hunks) != 1 || f.Hunks[0].OldStart != 1 || f.Hunks[0].OldLines != 1 || f.Hunks[0].NewLines != 5 {
			t.Errorf("%s: hunks = %+v, want one hunk turning ours into the marked file", tc.view, f.Hunks)
			continue
		}
		if lines := f.Hunks[0].Lines; lines[0].Content != "<<<<<<< HEAD" || lines[0].Type != "insert" || lines[1].Content != "ours" || lines[1].Type != "context" {
			t.Errorf("%s: hunk lines = %+v", tc.view, lines)
		}
	}
}

// TestDiff_UnmergedHostileName: the diff asked of Git for an unmerged path
// names the path with a literal pathspec, so glob characters in it are not
// patterns.
func TestDiff_UnmergedHostileName(t *testing.T) {
	for _, name := range []string{"we*ird", "new\nline", "-dash", "a[br]acket", "a\n* Unmerged path b", "u\ndiff --git a/x b/x"} {
		t.Run(name, func(t *testing.T) {
			r := gittest.New(t)
			r.Conflict(name, "base\n", "ours\n", "theirs\n")
			s := openSource(t, r, Scope{})
			vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
			if err != nil {
				t.Fatal(err)
			}
			f := fileByName(t, vd.Files, name)
			if f.Status != diff.StatusUnmerged || len(f.Hunks) != 1 || f.Hunks[0].Lines[0].Content != "<<<<<<< HEAD" {
				t.Errorf("%q = %+v, want the diff of the marked working-tree file", name, f)
			}
		})
	}
}

// TestDiff_GitlinkAtCommitInThisRepository: a submodule entry whose commit
// id exists in the parent repository names a commit object, not a blob. It
// is shown as a submodule in every view rather than failing it.
func TestDiff_GitlinkAtCommitInThisRepository(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	base := r.Commit("init", "a.txt")
	r.Git("update-index", "--add", "--cacheinfo", "160000,"+base+",sub")
	s := openSource(t, r, Scope{})
	// The submodule directory is missing from the working tree: the staged
	// view shows the entry added, the unstaged view shows it deleted, and
	// the uncommitted view, which compares HEAD with the working tree
	// through the index, shows nothing.
	for _, tc := range []struct {
		view   View
		status string
	}{
		{View{Kind: ViewStaged}, diff.StatusAdded},
		{View{Kind: ViewUnstaged}, diff.StatusDeleted},
	} {
		vd, err := s.Diff(context.Background(), tc.view, DiffOptions{Context: 3})
		if err != nil {
			t.Fatalf("%s: %v", tc.view, err)
		}
		if f := fileByName(t, vd.Files, "sub"); f.Kind != diff.KindSubmodule || f.Status != tc.status {
			t.Errorf("%s: sub = %+v, want a submodule, %s", tc.view, f, tc.status)
		}
	}
	if vd, err := s.Diff(context.Background(), View{Kind: ViewUncommitted}, DiffOptions{Context: 3}); err != nil || len(vd.Files) != 0 {
		t.Errorf("uncommitted view = %d files, %v; want none", len(vd.Files), err)
	}
	head := r.Commit("gitlink")
	vd, err := s.Diff(context.Background(), View{Kind: ViewCommits, From: head, To: head}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("commits view: %v", err)
	}
	if f := fileByName(t, vd.Files, "sub"); f.Kind != diff.KindSubmodule || f.Status != diff.StatusAdded || f.OldID != "" || f.NewID != base || len(f.Hunks) != 1 {
		t.Errorf("sub = %+v, want an added submodule with its Subproject commit hunk", f)
	}
}

// TestBlobs_NonBlobIDsAreLeftOut: an id that names a commit or a tree is
// left out, never an error.
func TestBlobs_NonBlobIDsAreLeftOut(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	head := r.Commit("init", "a.txt")
	tree := strings.TrimSpace(r.Git("rev-parse", "HEAD^{tree}"))
	blob := strings.TrimSpace(r.Git("rev-parse", "HEAD:a.txt"))
	s := openSource(t, r, Scope{})
	blobs, err := s.Blobs(context.Background(), []string{head, tree, blob, strings.Repeat("a", 40)})
	if err != nil {
		t.Fatalf("Blobs: %v", err)
	}
	if len(blobs) != 1 || string(blobs[blob]) != "a\n" {
		t.Errorf("blobs = %q; want only the blob", blobs)
	}
}

func TestSignatures_SSH(t *testing.T) {
	sshKeygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen is not installed; SSH signatures can't be tested. Install openssh-client to run this test.")
	}
	r := gittest.New(t)
	home, _ := os.LookupEnv("HOME")
	key := filepath.Join(home, "signing-key")
	if out, err := exec.Command(sshKeygen, "-q", "-t", "ed25519", "-N", "", "-C", "test@example.com", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(pub))
	signers := filepath.Join(home, "allowed_signers")
	if err := os.WriteFile(signers, []byte("test@example.com "+fields[0]+" "+fields[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A second key nobody trusts.
	other := filepath.Join(home, "other-key")
	if out, err := exec.Command(sshKeygen, "-q", "-t", "ed25519", "-N", "", "-C", "other@example.com", "-f", other).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	otherPub, _ := os.ReadFile(other + ".pub")
	otherFields := strings.Fields(string(otherPub))
	// The base is unsigned: no signing configuration exists yet.
	base := r.Commit("base")
	config, _ := os.LookupEnv("GIT_CONFIG_GLOBAL")
	signed := "[user]\n\tsigningkey = " + key + "\n[gpg]\n\tformat = ssh\n[gpg \"ssh\"]\n\tallowedSignersFile = " + signers + "\n[commit]\n\tgpgsign = true\n"
	if err := os.WriteFile(config, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}

	r.Write("a.txt", "a\n")
	r.Commit("signed", "a.txt")
	signedSHA := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	s := openSource(t, r, Scope{Requested: "base..", BaseExpr: base, TipExpr: "HEAD"})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Commits[0].Signature.Status != SigPending {
		t.Fatalf("status before the check = %q, want pending", st.Commits[0].Signature.Status)
	}
	if err := s.CheckSignatures(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if got := st.Commits[0].Signature; got.Status != SigGood || got.Signer != "test@example.com" || got.Key == "" {
		t.Errorf("signed commit: %+v; want good, test@example.com and a key", got)
	}

	// Unsigned.
	if err := os.WriteFile(config, []byte("[commit]\n\tgpgsign = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Commit("unsigned")
	if st, err = s.Stack(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckSignatures(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if got := st.Commits[0].Signature; got.Status != SigNone {
		t.Errorf("unsigned commit: %+v; want none", got)
	}

	// Signed with a key that isn't in allowedSigners.
	signed = strings.Replace(signed, fields[0]+" "+fields[1], otherFields[0]+" "+otherFields[1], 1)
	signed = strings.Replace(signed, key, other, 1)
	if err := os.WriteFile(config, []byte(signed), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Commit("unknown key")
	if st, err = s.Stack(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Git reports a key missing from allowedSigners as untrusted.
	if err := s.CheckSignatures(context.Background(), st); err != nil {
		t.Log(err)
	}
	got := st.Commits[0].Signature
	if got.Status != SigUntrusted || got.Key == "" || got.Signer != "" {
		t.Errorf("unknown key: %+v; want untrusted, with the key's fingerprint and no signer", got)
	}

	// A later stack reports the cached results without checking again.
	again, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.Commits[0].Signature.Status != got.Status || again.Commits[1].Signature.Status != SigNone || again.Commits[2].Signature.Status != SigGood {
		t.Errorf("cached signatures = %+v", []Signature{again.Commits[0].Signature, again.Commits[1].Signature, again.Commits[2].Signature})
	}
	_ = signedSHA
}

// TestSource_ConcurrentUse: every method runs at once against one source.
// Under go test -race it also checks the cache is used under one lock.
func TestSource_ConcurrentUse(t *testing.T) {
	r := gittest.New(t)
	root, _, _, _ := buildHistory(r)
	r.Write("a.txt", "a\nstaged\n")
	r.Add("a.txt")
	r.Write("m.txt", "m\nunstaged\n")
	r.Write("new.txt", "new\n")
	// A range scope: the stack has commits and a base, so CheckSignatures
	// checks and caches several commits while the other methods run.
	s := openSource(t, r, Scope{Requested: root + "..", BaseExpr: root, TipExpr: "HEAD"})
	ctx := context.Background()
	blob := strings.TrimSpace(r.Git("rev-parse", "HEAD:a.txt"))

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for range 4 {
		for _, v := range []View{{Kind: ViewStaged}, {Kind: ViewUnstaged}, {Kind: ViewCommits, From: "", To: ""}, {Kind: ViewUncommitted}} {
			wg.Add(1)
			go func(v View) {
				defer wg.Done()
				if v.Kind == ViewCommits {
					v.From, v.To = strings.TrimSpace(r.Git("rev-parse", "HEAD")), strings.TrimSpace(r.Git("rev-parse", "HEAD"))
				}
				if _, err := s.Diff(ctx, v, DiffOptions{Context: 3}); err != nil {
					errs <- err
				}
			}(v)
		}
		wg.Add(3)
		go func() {
			defer wg.Done()
			if _, err := s.Stack(ctx); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Blobs(ctx, []string{blob}); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			st, err := s.Stack(ctx)
			if err != nil {
				errs <- err
				return
			}
			if err := s.CheckSignatures(ctx, st); err != nil {
				errs <- err
			}
			if _, _, err := s.History(ctx, "", 5); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sigs) < 3 {
		t.Errorf("signature cache holds %d checks, want the stack's commits and its base", len(s.sigs))
	}
}

// TestSource_ReturnsCopies: a stack a caller holds can be changed without
// affecting what a later call returns, and signatures are cached.
func TestSource_ReturnsCopies(t *testing.T) {
	r := gittest.New(t)
	root, _, _, _ := buildHistory(r)
	s := openSource(t, r, Scope{Requested: root + "..", BaseExpr: root, TipExpr: "HEAD"})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Base == nil || len(st.Commits) == 0 {
		t.Fatalf("stack = %+v", st)
	}
	before := *st.Base
	st.Base.Subject = "changed"
	st.Base.Signature = Signature{Status: SigGood}
	st.Commits[0].Subject = "changed"
	st.Commits[0].Parents[0] = "changed"
	again, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again.Base.Subject != before.Subject || again.Base.Signature.Status != SigPending || again.Commits[0].Subject == "changed" {
		t.Errorf("a later stack reflects changes made to an earlier one: %+v", again)
	}
	if len(again.Commits[0].Parents) == 0 || again.Commits[0].Parents[0] == "changed" {
		t.Errorf("parents = %v", again.Commits[0].Parents)
	}
}

// TestHistory_RangePagesFromBase: with a range, history starts below the
// range's base, so no commit of the stack is in the first page.
func TestHistory_RangePagesFromBase(t *testing.T) {
	r := gittest.New(t)
	root, side, main, merge := buildHistory(r)
	s := openSource(t, r, Scope{Requested: main + "..", BaseExpr: main, TipExpr: "HEAD"})
	inStack := map[string]bool{merge: true, main: true}
	if st, err := s.Stack(context.Background()); err != nil || len(st.Commits) != 1 {
		t.Fatalf("stack = %d commits, %v; want the merge only", len(st.Commits), err)
	}
	page, more, err := s.History(context.Background(), "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].SHA != root || more {
		t.Fatalf("page = %d commits starting at %s, more %v; want root only", len(page), page[0].Short, more)
	}
	for _, c := range page {
		if inStack[c.SHA] {
			t.Errorf("history page holds stack commit %s", c.Short)
		}
	}
	if _, _, err := s.History(context.Background(), "not-an-id", 5); err == nil {
		t.Error("History accepted an unknown commit")
	}
	_ = side
}

// TestStack_UntrackedGitattributesWarns: an untracked .gitattributes changes
// the attributes in effect as much as a tracked change does.
func TestStack_UntrackedGitattributesWarns(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	r.Write(".gitattributes", "*.txt binary\n")
	s := openSource(t, r, Scope{})
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !contains(st.Warnings, WarningGitAttributes) {
		t.Errorf("stack warnings = %v; want %s for an untracked .gitattributes", st.Warnings, WarningGitAttributes)
	}
	if st.Uncommitted == nil || st.Uncommitted.Unstaged.Untracked != 1 {
		t.Errorf("uncommitted = %+v", st.Uncommitted)
	}
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, ".gitattributes"); f.NewID != blobID([]byte("*.txt binary\n"), 40) {
		t.Errorf(".gitattributes = %+v, want the id of its content", f)
	}
}

// TestDiff_UntrackedBinaryAndNestedPaths: an untracked binary file has the id
// of its content, and a directory holding a repository counts as an
// untracked path, not a file.
func TestDiff_UntrackedBinaryAndNestedPaths(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	r.Write("bin.dat", "a\x00b\n")
	if err := os.MkdirAll(r.Join("nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "init", "-q", r.Join("nested")).Run(); err != nil {
		t.Fatal(err)
	}
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "bin.dat"); f.Kind != diff.KindBinary || f.NewID != blobID([]byte("a\x00b\n"), 40) {
		t.Errorf("bin.dat = %+v, want a binary file with the id of its content", f)
	}
	if !strings.Contains(vd.Description, "2 untracked paths") {
		t.Errorf("description = %q; want the nested repository counted as a path", vd.Description)
	}
	st, err := s.Stack(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Uncommitted.Unstaged.Untracked != 2 {
		t.Errorf("untracked = %d, want 2 paths", st.Uncommitted.Unstaged.Untracked)
	}
	blobs, err := s.Blobs(context.Background(), []string{blobID([]byte("a\x00b\n"), 40)})
	if err != nil || len(blobs) != 1 {
		t.Errorf("Blobs of the binary file = %d, %v; want its content", len(blobs), err)
	}
}

// TestDiff_OneNestedPath: one untracked path is named in the singular.
func TestDiff_OneNestedPath(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	if err := exec.Command("git", "init", "-q", r.Join("nested")).Run(); err != nil {
		t.Fatal(err)
	}
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(vd.Description, "including 1 untracked path") {
		t.Errorf("description = %q, want one untracked path in the singular", vd.Description)
	}
}

// TestDiff_LossySymlinkTarget: a symlink target that isn't valid UTF-8 is
// marked lossy, tracked or untracked.
func TestDiff_LossySymlinkTarget(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("init", "a.txt")
	bad := "/tmp/bad\xfftarget"
	r.Symlink("link", bad)
	r.Add("link")
	r.Commit("link", "link")
	r.Remove("link")
	r.Symlink("link", "/tmp/other\xfftarget")
	r.Symlink("untracked-link", bad)
	s := openSource(t, r, Scope{})
	for _, v := range []View{{Kind: ViewUnstaged}, {Kind: ViewUncommitted}} {
		vd, err := s.Diff(context.Background(), v, DiffOptions{Context: 3})
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"link", "untracked-link"} {
			if f := fileByName(t, vd.Files, name); f.Kind != diff.KindSymlink || !f.Lossy {
				t.Errorf("%s: %s = %+v, want a lossy symlink", v, name, f)
			}
		}
	}
	head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	vd, err := s.Diff(context.Background(), View{Kind: ViewCommits, From: head, To: head}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "link"); !f.Lossy {
		t.Errorf("the committed link in its own commit: %+v, want lossy", f)
	}
}

// TestStats_ComputedOncePerCommit: a commit's metadata and stats come from
// the cache once computed, however many stacks and pages name it.
func TestStats_ComputedOncePerCommit(t *testing.T) {
	r := gittest.New(t)
	_, _, _, _ = buildHistory(r)
	s := openSource(t, r, Scope{})
	for range 3 {
		if _, err := s.Stack(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.History(context.Background(), "", 10); err != nil {
			t.Fatal(err)
		}
	}
	s.mu.Lock()
	computed, cached := s.statsComputed, len(s.commits)
	s.mu.Unlock()
	if cached == 0 || computed != cached {
		t.Errorf("stats computed %d times for %d cached commits; want once each", computed, cached)
	}
}

// TestDiff_TooLarge: a view above the source's output cap is reported as
// too large, with no files and an ETag naming the view.
func TestDiff_TooLarge(t *testing.T) {
	r := gittest.New(t)
	r.Write("big.txt", strings.Repeat("line\n", 5000))
	r.Add("big.txt")
	// A working-tree change too, so that the unstaged view has a diff.
	r.Write("big.txt", strings.Repeat("other\n", 5000))
	s := openSource(t, r, Scope{})
	s.outputCap = 1000
	for _, v := range []View{{Kind: ViewStaged}, {Kind: ViewUnstaged}} {
		vd, err := s.Diff(context.Background(), v, DiffOptions{Context: 3})
		if err != nil {
			t.Fatalf("%s: %v", v, err)
		}
		if !vd.TooLarge || len(vd.Files) != 0 || vd.ETag != `"large:`+v.String()+`"` {
			t.Errorf("%s = too large %v, %d files, etag %q", v, vd.TooLarge, len(vd.Files), vd.ETag)
		}
	}
}

// TestDiff_UnmergedDiffUnavailable: when Git can't produce the diff of an
// unmerged path's working-tree file (here it is larger than the output cap),
// the path stays unmerged without hunks and the view says so, rather than
// showing it as an empty change with no sign that something was dropped.
func TestDiff_UnmergedDiffUnavailable(t *testing.T) {
	r := gittest.New(t)
	r.Conflict("f.txt", "base\n", "ours\n", "theirs\n")
	// The diff asked of Git for the unmerged path compares "ours" with the
	// working-tree file; rewritten large, it exceeds the cap.
	r.Write("f.txt", strings.Repeat("rewritten\n", 5000))
	s := openSource(t, r, Scope{})
	s.outputCap = 1000
	ctx := context.Background()
	vd, err := s.Diff(ctx, View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("unstaged: %v", err)
	}
	if f := fileByName(t, vd.Files, "f.txt"); f.Status != diff.StatusUnmerged || f.Hunks != nil {
		t.Errorf("f.txt = %+v, want unmerged without hunks", f)
	}
	if len(vd.Warnings) != 1 || vd.Warnings[0] != WarningUnmergedDiff {
		t.Errorf("warnings = %v, want %s", vd.Warnings, WarningUnmergedDiff)
	}
	// The staged view asks Git for nothing extra.
	vd, err = s.Diff(ctx, View{Kind: ViewStaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("staged: %v", err)
	}
	if len(vd.Warnings) != 0 {
		t.Errorf("staged warnings = %v, want none", vd.Warnings)
	}
}

// TestDiff_SHA256Repository: a view round-trips on a repository whose ids
// are 64 characters, including the ids computed for working-tree files.
func TestDiff_SHA256Repository(t *testing.T) {
	r := gittest.NewWithFormat(t, "sha256")
	r.Write("a.txt", "one\n")
	r.Commit("init", "a.txt")
	r.Write("a.txt", "one\ntwo\n")
	r.Write("new.txt", "new\n")
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "a.txt"); f.OldID != blobID([]byte("one\n"), 64) || f.NewID != blobID([]byte("one\ntwo\n"), 64) || len(f.Hunks) != 1 {
		t.Errorf("a.txt = %+v", f)
	}
	if f := fileByName(t, vd.Files, "new.txt"); f.NewID != blobID([]byte("new\n"), 64) {
		t.Errorf("new.txt = %+v", f)
	}
	tree := strings.TrimSpace(r.Git("rev-parse", "HEAD^{tree}"))
	blobs, err := s.Blobs(context.Background(), []string{tree})
	if err != nil || len(blobs) != 0 {
		t.Errorf("Blobs of a tree id = %d, %v; want none", len(blobs), err)
	}
}

// TestDiff_UnmergedFollowedByAnotherChange: Git prints the combined entry of
// an unmerged path with no note and no patch, directly before the patch of
// the next entry. That patch belongs to the next entry.
func TestDiff_UnmergedFollowedByAnotherChange(t *testing.T) {
	r := gittest.New(t)
	r.Write("tracked.txt", "one\n")
	r.Commit("init", "tracked.txt")
	r.ConflictBothAdded("added.txt", "ours\n", "theirs\n")
	r.Write("tracked.txt", "one\ntwo\n")
	s := openSource(t, r, Scope{})
	vd, err := s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatal(err)
	}
	if f := fileByName(t, vd.Files, "added.txt"); f.Status != diff.StatusUnmerged || len(f.Hunks) != 1 || f.OldID != blobID([]byte("ours\n"), 40) {
		t.Errorf("added.txt = %+v, want unmerged with its diff against ours", f)
	}
	if f := fileByName(t, vd.Files, "tracked.txt"); f.Status != diff.StatusModified || len(f.Hunks) != 1 || f.Hunks[0].Lines[1].Content != "two" {
		t.Errorf("tracked.txt = %+v, want its own patch", f)
	}
}

// TestDiff_MixedConflicts: content, modify/delete, rename/rename and add/add
// conflicts from one merge appear together, as plain U entries with notes
// or as combined entries. Each view lists every unmerged path: the staged
// view without hunks; the unstaged view with the working-tree file and its
// markers against the "ours" stage where Git can diff it. The uncommitted
// view shows Git's own patches, as HEAD holds "ours".
func TestDiff_MixedConflicts(t *testing.T) {
	r := gittest.New(t)
	r.Conflicts()
	s := openSource(t, r, Scope{})
	unmerged := []string{"aa.txt", "del.txt", "mm.txt", "rn-ours.txt", "rn-theirs.txt", "rn.txt"}
	vd, err := s.Diff(context.Background(), View{Kind: ViewStaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("staged: %v", err)
	}
	if len(vd.Files) != len(unmerged) {
		t.Fatalf("staged: got %d files, want the %d unmerged paths", len(vd.Files), len(unmerged))
	}
	for _, path := range unmerged {
		if f := fileByName(t, vd.Files, path); f.Status != diff.StatusUnmerged || f.Hunks != nil {
			t.Errorf("staged: %s = %+v, want unmerged without hunks", path, f)
		}
	}

	vd, err = s.Diff(context.Background(), View{Kind: ViewUnstaged}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("unstaged: %v", err)
	}
	if len(vd.Files) != len(unmerged) {
		t.Fatalf("unstaged: got %d files, want the %d unmerged paths", len(vd.Files), len(unmerged))
	}
	for _, path := range unmerged {
		if f := fileByName(t, vd.Files, path); f.Status != diff.StatusUnmerged {
			t.Errorf("unstaged: %s = %+v, want unmerged", path, f)
		}
	}
	for _, path := range []string{"mm.txt", "aa.txt"} {
		working, err := os.ReadFile(r.Join(path))
		if err != nil {
			t.Fatal(err)
		}
		if f := fileByName(t, vd.Files, path); len(f.Hunks) != 1 || f.Hunks[0].Lines[len(f.Hunks[0].Lines)-1].Content != ">>>>>>> theirs-branch" || f.NewID != blobID(working, 40) {
			t.Errorf("unstaged: %s = %+v, want the marked working-tree file against ours, with its id", path, f)
		}
	}

	vd, err = s.Diff(context.Background(), View{Kind: ViewUncommitted}, DiffOptions{Context: 3})
	if err != nil {
		t.Fatalf("uncommitted: %v", err)
	}
	for _, path := range []string{"mm.txt", "aa.txt"} {
		if f := fileByName(t, vd.Files, path); f.Status != diff.StatusModified || len(f.Hunks) != 1 || f.Hunks[0].Lines[len(f.Hunks[0].Lines)-1].Content != ">>>>>>> theirs-branch" {
			t.Errorf("uncommitted: %s = %+v, want the marked file as a modification", path, f)
		}
	}
}

// TestFingerprint_NoticesInPlaceEdits: the fingerprint follows a change
// that the line counts don't, on a staged, an unstaged and an untracked
// path, and stays put in an unchanged repository.
func TestFingerprint_NoticesInPlaceEdits(t *testing.T) {
	r := gittest.New(t)
	r.Write("tracked.txt", "base\n")
	r.Commit("base", "tracked.txt")
	// staged.txt: in the index with one more line than HEAD, the same
	// line counts after each edit.
	r.Write("staged.txt", "base\nstaged\n")
	r.Add("staged.txt")
	// unstaged.txt: modified in the working tree, one line swapped.
	r.Write("unstaged.txt", "base\n")
	r.Write("unstaged.txt", "Basex\n")
	r.Write("untracked.txt", "one\n")

	s := openSource(t, r, Scope{})
	fingerprint := func() string {
		t.Helper()
		st, err := s.Stack(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st.Fingerprint
	}
	before := fingerprint()
	if again := fingerprint(); again != before {
		t.Fatal("the fingerprint changed in an unchanged repository")
	}
	for _, tc := range []struct{ name, path, old, new string }{
		{"staged", "staged.txt", "base\nstaged\n", "base\nSTAGED\n"},
		{"unstaged", "unstaged.txt", "Basex\n", "BASEX\n"},
		{"untracked", "untracked.txt", "one\n", "ONE\n"},
	} {
		cur := fingerprint()
		if tc.name == "staged" {
			if err := os.WriteFile(r.Join(tc.path), []byte(tc.new), 0o644); err != nil {
				t.Fatal(err)
			}
			r.Add(tc.path)
		} else {
			r.Write(tc.path, tc.new)
		}
		if after := fingerprint(); after == cur {
			t.Errorf("an in-place edit of the %s path didn't change the fingerprint", tc.name)
		}
	}
}
