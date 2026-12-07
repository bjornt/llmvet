package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

// bigStagedDiff returns a repository whose staged diff is far larger than a
// pipe buffer.
func bigStagedDiff(t *testing.T) *Runner {
	t.Helper()
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	mustWrite(t, filepath.Join(root, "f"), strings.Repeat("line\n", 100000))
	git(t, root, "add", "f")
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// TestReadAllStopsAtCap: readAll, which Run reads through, stops one byte
// past the cap, fails with ErrTooLarge and returns no partial output.
func TestReadAllStopsAtCap(t *testing.T) {
	cr := &countingReader{r: bytes.NewReader(bytes.Repeat([]byte("x"), 10000))}
	out, err := readAll(cr, 100)
	if !errors.Is(err, ErrTooLarge) || out != nil {
		t.Errorf("readAll = %d bytes, %v; want nil and ErrTooLarge", len(out), err)
	}
	if cr.n != 101 {
		t.Errorf("read %d bytes, want 101: the cap and one byte more", cr.n)
	}
	cr = &countingReader{r: bytes.NewReader([]byte("abc"))}
	if out, err := readAll(cr, 100); err != nil || string(out) != "abc" {
		t.Errorf("readAll under the cap = %q, %v", out, err)
	}
}

// TestRun_OversizedOutputReturnsNoPartialOutput: an output above the cap
// yields ErrTooLarge and nothing else.
func TestRun_OversizedOutputReturnsNoPartialOutput(t *testing.T) {
	r := bigStagedDiff(t)
	out, err := r.Run(context.Background(), 1000, nil, "diff", "--cached", "--no-color")
	if !errors.Is(err, ErrTooLarge) || out != nil {
		t.Errorf("Run = %d bytes, %v; want nil and ErrTooLarge", len(out), err)
	}
}

// processesMentioning returns the ids of processes whose command line holds
// needle. /proc/<pid>/cmdline separates arguments with NUL, so a needle
// with an argument boundary must hold one ("sleep\x00987654", not
// "sleep 987654").
func processesMentioning(needle string) []int {
	var pids []int
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		cmdline, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && bytes.Contains(cmdline, []byte(needle)) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// killLeftovers ends whatever a test started and couldn't finish.
func killLeftovers(needle string) {
	for _, pid := range processesMentioning(needle) {
		_ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run()
	}
}

// TestRun_TimeoutKillsChildProcesses: a clean filter that never finishes is
// ended with the Git command that ran it. Nothing of it survives the
// timeout.
func TestRun_TimeoutKillsChildProcesses(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	// A sleep no other process on the machine is likely to run.
	filter := filepath.Join(t.TempDir(), "slow-filter")
	mustWrite(t, filter, "#!/bin/sh\nsleep 987654\n")
	if err := os.Chmod(filter, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killLeftovers("sleep\x00987654") })
	mustWrite(t, filepath.Join(root, ".gitattributes"), "f filter=slow\n")
	mustWrite(t, filepath.Join(root, "f"), "one\n")
	git(t, root, "add", "f", ".gitattributes")
	git(t, root, "commit", "-qm", "init")
	// The filter is configured only once the files are in the repository, so
	// that adding them doesn't run it.
	git(t, root, "config", "filter.slow.clean", filter)
	git(t, root, "config", "filter.slow.smudge", filter)
	mustWrite(t, filepath.Join(root, "f"), "one\ntwo\n")

	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	old := Timeout
	Timeout = 500 * time.Millisecond
	t.Cleanup(func() { Timeout = old })
	_, err = r.Run(context.Background(), 1<<20, nil, "diff", "--no-color")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v, want a timeout: the filter must have run", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if pids := processesMentioning("sleep\x00987654"); len(pids) == 0 {
			return
		} else if time.Now().After(deadline) {
			t.Errorf("the filter's processes %v survived the timeout", pids)
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestStream_ReaderStoppingEarlyEndsCommand: a reader that returns before
// the output ends doesn't wait for the command; it is ended at once and the
// reader's result stands.
func TestStream_ReaderStoppingEarlyEndsCommand(t *testing.T) {
	r := bigStagedDiff(t)
	old := Timeout
	Timeout = 5 * time.Second
	t.Cleanup(func() { Timeout = old })
	start := time.Now()
	err := r.Stream(context.Background(), 1<<20, nil, func(rd io.Reader) (int, error) {
		_, err := io.CopyN(io.Discard, rd, 16)
		return 0, err
	}, "diff", "--cached", "--no-color")
	if err != nil {
		t.Errorf("Stream = %v, want the reader's own result (nil)", err)
	}
	if elapsed := time.Since(start); elapsed >= Timeout/2 {
		t.Errorf("Stream took %s after its reader stopped; want it to end the command at once", elapsed)
	}
}

// TestStream_ReaderStoppingEarlyKillsChildProcesses: a reader that returns
// before the output ends ends the command whole, even when Git itself has
// already exited by then: a child that an alias left in the background
// doesn't survive. The reader's result stands; Git's exit status is not
// consulted.
func TestStream_ReaderStoppingEarlyKillsChildProcesses(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	// A sleep no other process on the machine is likely to run. The alias
	// exits with a failure status once it has printed its output.
	spawner := filepath.Join(t.TempDir(), "spawner")
	mustWrite(t, spawner, "#!/bin/sh\nsleep 987655 &\necho hello\nexit 3\n")
	if err := os.Chmod(spawner, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { killLeftovers("sleep\x00987655") })
	git(t, root, "config", "alias.spawn", "!"+spawner)
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	read := func(rd io.Reader) (int, error) {
		_, err := io.ReadFull(rd, make([]byte, 2))
		return 0, err
	}
	for range 5 {
		if err := r.Stream(context.Background(), 1<<20, nil, read, "spawn"); err != nil {
			t.Errorf("Stream = %v, want the reader's own result (nil), not the alias's exit status", err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			if pids := processesMentioning("sleep\x00987655"); len(pids) == 0 {
				break
			} else if time.Now().After(deadline) {
				t.Errorf("the alias's child %v survived a reader that stopped early", pids)
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// openFDs counts the process's open file descriptors.
func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// TestStream_ReleasesPipes: a command's pipes are closed when Stream is done
// with them, whichever way it ended. Hundreds of commands leave the process
// with no more file descriptors than it had. The garbage collector is paused
// so that it can't close a leaked pipe and hide the leak.
func TestStream_ReleasesPipes(t *testing.T) {
	r := bigStagedDiff(t)
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	ctx := context.Background()
	before := openFDs(t)
	for range 100 {
		for _, tc := range []struct {
			args []string
			fail bool
		}{
			{[]string{"rev-parse", "--show-toplevel"}, false},
			{[]string{"rev-parse", "--verify", "--quiet", "--end-of-options", "no-such-revision"}, true},
			{[]string{"diff", "--cached", "--no-color"}, true}, // too large
		} {
			_, err := r.Run(ctx, 1000, nil, tc.args...)
			if (err != nil) != tc.fail {
				t.Errorf("Run(%v) = %v; want failure %v", tc.args, err, tc.fail)
			}
		}
		// A reader that stops early ends its command too.
		if err := r.Stream(ctx, 1<<20, nil, func(rd io.Reader) (int, error) {
			_, err := io.CopyN(io.Discard, rd, 16)
			return 0, err
		}, "diff", "--cached", "--no-color"); err != nil {
			t.Errorf("Stream = %v", err)
		}
	}
	if after := openFDs(t); after > before {
		t.Errorf("%d open file descriptors after 400 commands, %d before", after, before)
	}
}

// TestRun_ReportsCancelledAndTimedOut: a command ended by the caller's
// cancellation says so; only the deadline is a timeout.
func TestRun_ReportsCancelledAndTimedOut(t *testing.T) {
	r := bigStagedDiff(t)
	slow := filepath.Join(t.TempDir(), "slow")
	mustWrite(t, slow, "#!/bin/sh\nsleep 60\n")
	if err := os.Chmod(slow, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, r.Dir, "config", "alias.hang", "!"+slow)
	old := Timeout
	Timeout = 5 * time.Second
	t.Cleanup(func() { Timeout = old })
	t.Cleanup(func() { killLeftovers("sleep\x0060") })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := r.Run(ctx, 1<<20, nil, "hang"); done <- err }()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "cancelled") || strings.Contains(err.Error(), "timed out") {
			t.Errorf("a cancelled command: %v, want it reported as cancelled", err)
		}
	case <-time.After(Timeout + time.Second):
		t.Fatal("a cancelled command ran on")
	}
	Timeout = 200 * time.Millisecond
	_, err := r.Run(context.Background(), 1<<20, nil, "hang")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("a command past the deadline: %v, want it reported as timed out", err)
	}
}

// TestRun_StderrIsDrainedBeforeReporting: what a failed command printed is
// reported whole, up to the limit, even when it is more than a pipe buffer.
func TestRun_StderrIsDrainedBeforeReporting(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	noise := filepath.Join(t.TempDir(), "noise")
	mustWrite(t, noise, "#!/bin/sh\nhead -c 300000 /dev/zero | tr '\\0' 'E' >&2\nexit 1\n")
	if err := os.Chmod(noise, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "alias.noisy", "!"+noise)
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Run(context.Background(), 1<<20, nil, "noisy")
	if err == nil {
		t.Fatal("the noisy command succeeded")
	}
	// The message holds the first maxStderr bytes of stderr: with 300000
	// written, nearly all of the limit is E.
	if n := strings.Count(err.Error(), "E"); n < maxStderr-1000 {
		t.Errorf("err reports %d of the command's stderr bytes up to its %d-byte limit; the rest was still in the pipe: %v", n, maxStderr, err)
	}
}

func TestCommandName(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"diff", "--no-color", "--end-of-options", "--output=x"}, "diff --output=x"},
		{[]string{"-C", "/repo", "-c", "core.quotePath=true", "rev-parse", "--verify", "--quiet", "--end-of-options", "HEAD^{commit}"}, "rev-parse HEAD^{commit}"},
		{[]string{"-C", "/repo", "cat-file", "--batch"}, "cat-file"},
		{[]string{"-C", "/repo", "log", "--max-count=1"}, "log"},
	} {
		if got := commandName(tc.args); got != tc.want {
			t.Errorf("commandName(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}

// TestRun_FifthCommandWaitsForASlot: eight commands that each take a while
// finish in two rounds of four, not all at once. The lower bound can only be
// missed by running more than four at a time, never by a slow machine.
func TestRun_FifthCommandWaitsForASlot(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	git(t, root, "init", "-q")
	slow := filepath.Join(t.TempDir(), "slow")
	mustWrite(t, slow, "#!/bin/sh\nsleep 0.4\n")
	if err := os.Chmod(slow, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, root, "config", "alias.slow", "!"+slow)
	r, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	done := make(chan error, 8)
	for range 8 {
		go func() {
			_, err := r.Run(context.Background(), 1<<20, nil, "slow")
			done <- err
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Fatalf("a slow command: %v", err)
		}
	}
	if elapsed := time.Since(start); elapsed < 750*time.Millisecond {
		t.Errorf("eight 0.4-second commands finished in %s; more than four ran at once", elapsed)
	}
}
