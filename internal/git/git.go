// Package git runs Git commands for the client.
//
// Everything that makes a Git invocation safe against a hostile repository
// and a hostile user configuration lives here: commands are exec'd with an
// argument list (never a shell), revisions follow --end-of-options, the
// output format is pinned with flags and -c settings, the environment can't
// prompt or page, every command has a timeout and an output cap, and at most
// four run at once.
package git

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Timeout bounds every Git command. A variable only so tests can shorten it.
var Timeout = 30 * time.Second

// ErrTooLarge is returned instead of the output when a command produces more
// than its cap allows. Callers turn it into a too_large file or view.
var ErrTooLarge = errors.New("git output too large")

// DefaultOutputCap is the output cap for commands whose caller doesn't name
// one.
const DefaultOutputCap = 32 << 20

const maxStderr = 64 << 10

// pinnedArgs precede every command. core.quotePath=true keeps paths in
// non-raw output C-quoted; log.showSignature=false stops a user config from
// injecting signature text into parsed log output.
var pinnedArgs = []string{"-c", "core.quotePath=true", "-c", "log.showSignature=false"}

// pinnedEnv is appended to the process environment (later entries win).
var pinnedEnv = []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat"}

// diffFlags pin the format of every diff against user configuration and
// attributes: no colour, no external drivers or textconv, text output for
// every file, the a/ and b/ prefixes, no path rewriting relative to the
// current directory, short submodule summaries.
var diffFlags = []string{
	"--no-color", "--no-ext-diff", "--no-textconv", "--text", "-M",
	"--src-prefix=a/", "--dst-prefix=b/", "--no-relative", "--submodule=short",
}

// Runner runs Git commands in one repository.
type Runner struct {
	// Dir is the repository's top level; every command runs with -C Dir.
	Dir string
	// HashLen is the length of object ids in this repository: 40 for SHA-1,
	// 64 for SHA-256.
	HashLen int

	sem chan struct{}
}

// Open discovers the repository around dir (the process's working directory
// when empty) and returns a Runner for its top level.
func Open(ctx context.Context, dir string) (*Runner, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = wd
	}
	r := &Runner{Dir: dir, sem: make(chan struct{}, 4)}
	out, err := r.Run(ctx, 64<<10, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository (%s): %w", dir, err)
	}
	r.Dir = strings.TrimRight(string(out), "\n")
	out, err = r.Run(ctx, 64<<10, nil, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, fmt.Errorf("git rev-parse --show-object-format: %w", err)
	}
	switch strings.TrimSpace(string(out)) {
	case "sha1":
		r.HashLen = 40
	case "sha256":
		r.HashLen = 64
	default:
		return nil, fmt.Errorf("unknown object format %q", out)
	}
	return r, nil
}

// Run runs a Git command with the pinned settings and environment, writes
// input to its stdin (when not nil) and returns at most max bytes of stdout.
// It fails with ErrTooLarge when the output exceeds max, with an error
// wrapping *exec.ExitError when Git exits non-zero, and with a timeout error
// when the command hasn't finished within Timeout.
func (r *Runner) Run(ctx context.Context, max int, input []byte, args ...string) ([]byte, error) {
	var out []byte
	err := r.Stream(ctx, max, input, func(stdout io.Reader) (int, error) {
		var err error
		out, err = io.ReadAll(stdout)
		return len(out), err
	}, args...)
	return out, err
}

// Stream runs a Git command like Run and hands its stdout to read instead of
// buffering all of it. read returns how many bytes it kept: keeping more than
// max fails with ErrTooLarge, while skipping over output costs nothing but
// time. A read that returns an error ends the command.
func (r *Runner) Stream(ctx context.Context, max int, input []byte, read func(io.Reader) (int, error), args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()

	select {
	case r.sem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-r.sem }()

	full := append(append([]string{"-C", r.Dir}, pinnedArgs...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), pinnedEnv...)
	cmd.Stdin = bytes.NewReader(input)
	stderr := &limitWriter{limit: maxStderr}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}

	// Both pipes are drained here rather than by exec, so that closing a
	// pipe ends its drain. stop kills Git, drops both pipes and waits for it:
	// nothing is left for a child of Git that inherited a pipe to hold up.
	go func() { _, _ = io.Copy(stderr, stderrPipe) }()
	stop := func() {
		_ = cmd.Process.Kill()
		_ = stdout.Close()
		_ = stderrPipe.Close()
		_ = cmd.Wait()
	}

	// The read runs in the background so the deadline can end it.
	readDone := make(chan keepResult, 1)
	go func() {
		n, err := read(stdout)
		readDone <- keepResult{n: n, err: err}
	}()
	var res keepResult
	select {
	case res = <-readDone:
	case <-ctx.Done():
		stop()
		return exitError(full, ctx, ctx.Err(), stderr.String())
	}
	if res.n > max {
		stop()
		return ErrTooLarge
	}
	if res.err != nil {
		stop()
		return fmt.Errorf("git %s: %w", commandName(full), res.err)
	}
	if err := cmd.Wait(); err != nil {
		return exitError(full, ctx, err, stderr.String())
	}
	return nil
}

// keepResult is the outcome of a command's stdout read.
type keepResult struct {
	n   int
	err error
}

// exitError describes a non-zero exit: the timeout when the deadline ended
// the command, otherwise Git's exit status and what it printed on stderr.
func exitError(args []string, ctx context.Context, err error, stderr string) error {
	if ctx.Err() != nil {
		return fmt.Errorf("git %s: timed out after %s", commandName(args), Timeout)
	}
	if msg := strings.TrimSpace(stderr); msg != "" {
		return fmt.Errorf("git %s: %w: %s", commandName(args), err, msg)
	}
	return fmt.Errorf("git %s: %w", commandName(args), err)
}

// commandName names the command for error messages: the subcommand followed
// by its first non-option argument.
func commandName(args []string) string {
	var name []string
	skip := false
	for _, a := range args {
		if skip {
			skip = false
			continue
		}
		if a == "-C" || a == "-c" {
			skip = true
			continue
		}
		if !strings.HasPrefix(a, "-") {
			name = append(name, a)
			if len(name) == 2 {
				return strings.Join(name, " ")
			}
		}
	}
	return strings.Join(name, " ")
}

// limitWriter keeps at most limit bytes.
type limitWriter struct {
	limit int
	buf   bytes.Buffer
}

func (w *limitWriter) Write(p []byte) (int, error) {
	n := len(p)
	if room := w.limit - w.buf.Len(); room > 0 {
		p = p[:min(len(p), room)]
		w.buf.Write(p)
	}
	return n, nil
}

func (w *limitWriter) String() string { return w.buf.String() }

// Diff runs `git diff` with the pinned diff flags, full object ids
// (--full-index and --abbrev at the repository's hash length), context lines
// of context. options are diff options such as --cached or --patch-with-raw
// and precede --end-of-options; revisions are revisions and follow it, so a
// revision that starts with a dash is never read as an option. It fails with
// ErrTooLarge past max bytes of output.
func (r *Runner) Diff(ctx context.Context, max, context int, options, revisions []string) ([]byte, error) {
	args := []string{"diff"}
	args = append(args, diffFlags...)
	args = append(args, "--full-index", "--abbrev="+strconv.Itoa(r.HashLen), "-U"+strconv.Itoa(context))
	args = append(args, options...)
	args = append(args, "--end-of-options")
	return r.Run(ctx, max, nil, append(args, revisions...)...)
}

// ValidID reports whether s is a lowercase hex object id of the repository's
// hash length. Ids that come from the daemon are checked with it before Git
// sees them, so a crafted string can't become an option or a path.
func (r *Runner) ValidID(s string) bool {
	if len(s) != r.HashLen || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// NullID returns the all-zero object id of the repository's hash length,
// which Git uses for a missing side.
func (r *Runner) NullID() string { return strings.Repeat("0", r.HashLen) }

// SplitNUL splits a NUL-terminated list, as Git -z output. A list that
// doesn't end with NUL is incomplete and is an error.
func SplitNUL(b []byte) ([]string, error) {
	if len(b) == 0 {
		return nil, nil
	}
	if b[len(b)-1] != 0 {
		return nil, errors.New("unterminated -z record")
	}
	parts := bytes.Split(bytes.TrimSuffix(b, []byte{0}), []byte{0})
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = string(p)
	}
	return out, nil
}

// Unquote decodes a path as Git prints it with core.quotePath=true: either
// the plain bytes, or a C-style quoted string when the path holds control
// characters, a quote, a backslash or non-ASCII bytes. quoted reports which
// form it was.
func Unquote(s string) (path string, quoted bool, err error) {
	if !strings.HasPrefix(s, `"`) {
		return s, false, nil
	}
	body, ok := strings.CutPrefix(s, `"`)
	if !ok {
		return "", true, errors.New("malformed quoted path")
	}
	if body, ok = strings.CutSuffix(body, `"`); !ok {
		return "", true, errors.New("malformed quoted path")
	}
	var out []byte
	for i := 0; i < len(body); i++ { // the octal branch advances i itself
		c := body[i]
		if c != '\\' {
			if c == '"' {
				return "", true, errors.New("quote inside quoted path")
			}
			out = append(out, c)
			continue
		}
		if i+1 >= len(body) {
			return "", true, errors.New("truncated escape in quoted path")
		}
		i++
		switch c := body[i]; c {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, c)
		default:
			// Any other escaped byte follows as three octal digits.
			if i+2 >= len(body) {
				return "", true, errors.New("truncated octal escape in quoted path")
			}
			var v int
			for range 3 {
				d := body[i] - '0'
				if d > 7 {
					return "", true, errors.New("bad escape in quoted path")
				}
				v = v*8 + int(d)
				i++
			}
			i--
			if v > 255 {
				return "", true, errors.New("octal escape out of range in quoted path")
			}
			out = append(out, byte(v))
		}
	}
	return string(out), true, nil
}
