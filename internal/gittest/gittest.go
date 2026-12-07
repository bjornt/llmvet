// Package gittest builds real Git repositories for tests.
//
// Git behaviour is tested against temporary repositories, never against
// mocked Git output. Every repository is isolated from the user's
// configuration: HOME, GIT_CONFIG_GLOBAL and GIT_CONFIG_NOSYSTEM point at
// temporary values.
package gittest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Repo is a temporary Git repository.
type Repo struct {
	// Dir is the repository's top level.
	Dir string
	t   *testing.T
}

// Isolate keeps the user's Git configuration and attributes out of the rest
// of the test: a temporary HOME, no global or system config, and none of
// the variables that would redirect Git elsewhere.
func Isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_COUNT", "GIT_CONFIG", "GIT_ATTR_SYSTEM", "GIT_ATTR_GLOBAL", "GIT_SSH_COMMAND"} {
		os.Unsetenv(k)
	}
}

// New creates an empty SHA-1 repository and isolates the process from the
// user's Git configuration for the rest of the test.
func New(t *testing.T) *Repo {
	t.Helper()
	return NewWithFormat(t, "")
}

// NewWithFormat creates an empty repository with the object format "sha256";
// any other value gives SHA-1.
func NewWithFormat(t *testing.T, format string) *Repo {
	t.Helper()
	Isolate(t)
	r := &Repo{Dir: t.TempDir(), t: t}
	if format == "sha256" {
		r.Git("init", "-q", "--object-format=sha256")
	} else {
		r.Git("init", "-q")
	}
	r.Git("config", "user.name", "Test")
	r.Git("config", "user.email", "test@example.com")
	return r
}

// Git runs a Git command in the repository and returns its stdout. It fails
// the test when the command fails.
func (r *Repo) Git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.Dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// GitErr runs a Git command and returns its combined output and error.
func (r *Repo) GitErr(args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", r.Dir}, args...)...).CombinedOutput()
	return string(out), err
}

// Write writes a file relative to the top level, creating directories.
func (r *Repo) Write(path, content string) {
	r.t.Helper()
	full := r.Join(path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// Remove deletes a file in the working tree and leaves the index alone.
func (r *Repo) Remove(path string) {
	r.t.Helper()
	if err := os.Remove(r.Join(path)); err != nil {
		r.t.Fatal(err)
	}
}

// Symlink creates a symlink at path pointing at target.
func (r *Repo) Symlink(path, target string) {
	r.t.Helper()
	if err := os.Symlink(target, r.Join(path)); err != nil {
		r.t.Fatal(err)
	}
}

// Mkfifo creates a FIFO at path.
func (r *Repo) Mkfifo(path string) {
	r.t.Helper()
	// The test imports no dependency for this; mknod through the shell is
	// the smallest way to make a FIFO.
	if err := exec.Command("mkfifo", r.Join(path)).Run(); err != nil {
		r.t.Fatal(err)
	}
}

// ConflictBothAdded leaves path unmerged with no base version: each branch
// adds it with different content, and merging stops with conflict markers.
func (r *Repo) ConflictBothAdded(path, ours, theirs string) {
	r.t.Helper()
	base := strings.TrimSpace(r.Git("symbolic-ref", "--quiet", "--short", "HEAD"))
	r.Git("checkout", "-q", "-b", "ours-branch")
	r.Write(path, ours)
	r.Commit("ours", path)
	r.Git("checkout", "-q", base)
	r.Git("checkout", "-q", "-b", "theirs-branch")
	r.Write(path, theirs)
	r.Commit("theirs", path)
	r.Git("checkout", "-q", "ours-branch")
	if _, err := r.GitErr("merge", "theirs-branch"); err == nil {
		r.t.Fatal("the merge succeeded; the test needs a conflict")
	}
}

// Conflict leaves path unmerged: both the current branch and a new branch
// change it, and merging the new branch stops with Git's conflict markers in
// the working-tree file. The index then holds the base, "ours" and "theirs"
// versions as stages 1, 2 and 3. The current branch is checked out again.
func (r *Repo) Conflict(path, base, ours, theirs string) {
	r.t.Helper()
	branch := strings.TrimSpace(r.Git("symbolic-ref", "--quiet", "--short", "HEAD"))
	r.Write(path, base)
	r.Commit("base", path)
	r.Git("checkout", "-q", "-b", "theirs-branch")
	r.Write(path, theirs)
	r.Commit("theirs", path)
	r.Git("checkout", "-q", branch)
	r.Write(path, ours)
	r.Commit("ours", path)
	if _, err := r.GitErr("merge", "theirs-branch"); err == nil {
		r.t.Fatal("the merge succeeded; the test needs a conflict")
	}
}

// Conflicts leaves four kinds of conflict unresolved from one merge, so that
// a diff against the index or a commit lists each as a plain U entry with a
// note, and one against the working tree lists some as combined entries
// and the rest the same way: content in mm.txt, modify/delete in del.txt,
// rename/rename in rn.txt (renamed to rn-ours.txt and rn-theirs.txt) and
// add/add in aa.txt. The current branch holds "ours".
func (r *Repo) Conflicts() {
	r.t.Helper()
	base := strings.TrimSpace(r.Git("symbolic-ref", "--quiet", "--short", "HEAD"))
	r.Write("mm.txt", "mm\n")
	r.Write("del.txt", "del\n")
	r.Write("rn.txt", "one\ntwo\nthree\nfour\n")
	r.Commit("base", "mm.txt", "del.txt", "rn.txt")
	r.Git("checkout", "-q", "-b", "theirs-branch")
	r.Write("mm.txt", "mm\ntheirs\n")
	r.Git("rm", "-q", "del.txt")
	r.Git("mv", "rn.txt", "rn-theirs.txt")
	r.Write("rn-theirs.txt", "one\ntwo\nthree\nfour\ntheirs\n")
	r.Write("aa.txt", "theirs\n")
	r.Commit("theirs", "mm.txt", "rn-theirs.txt", "aa.txt")
	r.Git("checkout", "-q", base)
	r.Write("mm.txt", "mm\nours\n")
	r.Write("del.txt", "del\nours\n")
	r.Git("mv", "rn.txt", "rn-ours.txt")
	r.Write("rn-ours.txt", "one\ntwo\nthree\nfour\nours\n")
	r.Write("aa.txt", "ours\n")
	r.Commit("ours", "mm.txt", "del.txt", "rn-ours.txt", "aa.txt")
	if _, err := r.GitErr("merge", "theirs-branch"); err == nil {
		r.t.Fatal("the merge succeeded; the test needs conflicts")
	}
}

// Join resolves path under the top level.
func (r *Repo) Join(path string) string { return filepath.Join(r.Dir, filepath.FromSlash(path)) }

// Add stages paths.
func (r *Repo) Add(paths ...string) { r.Git(append([]string{"add", "--"}, paths...)...) }

// Commit stages every path given and commits with message.
func (r *Repo) Commit(message string, paths ...string) string {
	r.t.Helper()
	r.Add(paths...)
	r.Git("commit", "-q", "--allow-empty", "-m", message)
	return strings.TrimSpace(r.Git("rev-parse", "HEAD"))
}
