package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolate keeps the user's Git configuration out of the test: a temporary
// HOME and no global or system config.
func isolate(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_COUNT", "GIT_CONFIG"} {
		os.Unsetenv(k)
	}
}

// git runs Git in dir with a test identity; it fails the test on error.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.com"}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOpen_FindsToplevelAndHashLength(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	sub := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	r, err := Open(context.Background(), sub)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if r.Dir != root {
		t.Errorf("Dir = %q, want %q", r.Dir, root)
	}
	if r.HashLen != 40 {
		t.Errorf("HashLen = %d, want 40 for SHA-1", r.HashLen)
	}
	if !r.ValidID(strings.Repeat("ab", 20)) {
		t.Error("40 hex chars rejected")
	}
	for _, bad := range []string{"", "ABC", strings.Repeat("a", 39), strings.Repeat("a", 64), "--output=x", "zz" + strings.Repeat("a", 38)} {
		if r.ValidID(bad) {
			t.Errorf("ValidID(%q) accepted", bad)
		}
	}
}

func TestOpen_SHA256Repository(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q", "--object-format=sha256")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if r.HashLen != 64 {
		t.Errorf("HashLen = %d, want 64 for SHA-256", r.HashLen)
	}
}

func TestOpen_OutsideRepository(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	if _, err := Open(context.Background(), dir); err == nil {
		t.Fatal("Open succeeded outside a repository")
	}
}

func TestRun_ReportsExitCodeAndStderr(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Run(context.Background(), 1<<20, nil, "rev-parse", "--verify", "--end-of-options", "HEAD^{commit}")
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("err = %v, want an *exec.ExitError", err)
	}
}

// TestRun_DoesNotTakeUserConfig shows pinned settings winning over a
// repository's configuration: colour and external diff drivers named there
// never reach the output.
func TestRun_DoesNotTakeUserConfig(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	driver := filepath.Join(t.TempDir(), "driver")
	mustWrite(t, driver, "#!/bin/sh\necho EXTERNAL-DIFF-DRIVER-RAN\n")
	git(t, root, "config", "color.diff", "always")
	git(t, root, "config", "color.ui", "always")
	git(t, root, "config", "diff.external", driver)
	git(t, root, "config", "diff.noprefix", "true")
	git(t, root, "config", "core.pager", driver)
	mustWrite(t, filepath.Join(root, "f"), "one\n")
	git(t, root, "add", "f")
	git(t, root, "commit", "-qm", "init")
	mustWrite(t, filepath.Join(root, "f"), "one\ntwo\n")

	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Diff(context.Background(), 1<<20, 3, nil, nil)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	got := string(out)
	for _, unwanted := range []string{"\x1b[", "EXTERNAL-DIFF-DRIVER-RAN"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("output contains %q:\n%s", unwanted, got)
		}
	}
	for _, wanted := range []string{"diff --git a/f b/f", "index ", "--- a/f", "+++ b/f"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("output lacks %q:\n%s", wanted, got)
		}
	}
}

// TestRun_TextDiffDespiteAttributes: a .gitattributes line that marks a file
// binary can't turn the diff into "Binary files differ".
func TestRun_TextDiffDespiteAttributes(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	mustWrite(t, filepath.Join(root, ".gitattributes"), "*.bin binary\n")
	mustWrite(t, filepath.Join(root, "x.bin"), "abc\ndef\n")
	git(t, root, "add", ".gitattributes", "x.bin")
	git(t, root, "commit", "-qm", "init")
	mustWrite(t, filepath.Join(root, "x.bin"), "abc\nxyz\n")

	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Diff(context.Background(), 1<<20, 3, nil, nil)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "Binary files") || !strings.Contains(got, "-def") || !strings.Contains(got, "+xyz") {
		t.Errorf("want the text hunks of x.bin, got:\n%s", got)
	}
}

func TestRun_RevisionsAreNeverOptions(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	mustWrite(t, filepath.Join(root, "f"), "x\n")
	git(t, root, "add", "f")
	git(t, root, "commit", "-qm", "init")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	// A revision that looks like an option is rejected by Git as a revision,
	// not treated as the option --output.
	outFile := filepath.Join(root, "looted")
	_, err = r.Diff(context.Background(), 1<<20, 3, nil, []string{"--output=" + outFile})
	if err == nil {
		t.Fatal("a revision starting with a dash was accepted")
	}
	if _, statErr := os.Stat(outFile); statErr == nil {
		t.Errorf("revision was parsed as --output and wrote %s", outFile)
	}
}

func TestRun_OutputCap(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	mustWrite(t, filepath.Join(root, "f"), strings.Repeat("line\n", 10000))
	git(t, root, "add", "f")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Run(context.Background(), 1000, nil, "diff", "--cached", "--no-color")
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
	out, err := r.Run(context.Background(), 1<<20, nil, "diff", "--cached", "--no-color")
	if err != nil || len(out) < 50000 {
		t.Errorf("err = %v, len = %d; want the full output under a higher cap", err, len(out))
	}
}

// TestRun_Timeout: a command that never finishes is killed at the timeout.
func TestRun_Timeout(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	slow := filepath.Join(t.TempDir(), "slow")
	mustWrite(t, slow, "#!/bin/sh\nsleep 60\n")
	if err := os.Chmod(slow, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "alias.hang", "!"+slow)
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	old := Timeout
	Timeout = 300 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	start := time.Now()
	_, err = r.Run(context.Background(), 1<<20, nil, "hang")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want a timeout", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the hung command kept running %s", time.Since(start))
	}
}

func TestRun_ConcurrencyLimit(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if cap(r.sem) != 4 {
		t.Errorf("concurrency limit = %d, want 4", cap(r.sem))
	}
}

func TestRun_EnvironmentIsPinned(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	// A shell alias shows the environment Git runs with.
	git(t, root, "config", "alias.env", "!env")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GIT_OPTIONAL_LOCKS", "1")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Run(context.Background(), 1<<20, nil, "env")
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	got := string(out)
	for _, wanted := range []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat"} {
		if !strings.Contains(got, wanted) {
			t.Errorf("environment lacks %s:\n%s", wanted, got)
		}
	}
}

func TestSplitNUL(t *testing.T) {
	got, err := SplitNUL([]byte("a\x00b c\x00"))
	if err != nil || len(got) != 2 || got[0] != "a" || got[1] != "b c" {
		t.Errorf("SplitNUL = %q, %v", got, err)
	}
	if _, err := SplitNUL([]byte("a\x00b")); err == nil {
		t.Error("unterminated record accepted")
	}
	if got, err := SplitNUL(nil); err != nil || len(got) != 0 {
		t.Errorf("SplitNUL(nil) = %q, %v", got, err)
	}
}

func TestUnquotePath(t *testing.T) {
	cases := map[string]string{
		`"a\tb\"c\\d"`:         "a\tb\"c\\d",
		`"\303\251\302\250"`:   "\303\251\302\250",
		`"\a\b\f\n\r\t\v\177"`: "\a\b\f\n\r\t\v\x7f",
	}
	for in, want := range cases {
		got, quoted, err := Unquote(in)
		if err != nil || !quoted || got != want {
			t.Errorf("Unquote(%q) = %q, %v, %v; want %q", in, got, quoted, err, want)
		}
	}
	got, quoted, err := Unquote("plain")
	if err != nil || quoted || got != "plain" {
		t.Errorf("Unquote(plain) = %q, %v, %v", got, quoted, err)
	}
	for _, bad := range []string{`"unterminated`, `"x" trailing`, `"\400"`, `"\9"`} {
		if _, _, err := Unquote(bad); err == nil {
			t.Errorf("Unquote(%q) accepted", bad)
		}
	}
}
