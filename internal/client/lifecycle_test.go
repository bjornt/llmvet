package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"llmvet/internal/client"
	"llmvet/internal/llmvettest"
)

// startReview starts a client in the background and returns its id and a
// channel with its outcome once it ends.
func startReview(t *testing.T, h *llmvettest.Harness, o client.Options, ctx context.Context) (string, chan outcome) {
	t.Helper()
	var out, errOut bytes.Buffer
	o.Server, o.Stdout, o.Stderr = "unix:"+h.Client, &out, &errOut
	o.FingerprintEvery = 200 * time.Millisecond
	ch := make(chan outcome, 1)
	go func() {
		ch <- outcome{code: client.Run(ctx, o, []string{"main.."}), stdout: out.String(), stderr: errOut.String()}
	}()
	known := map[string]bool{}
	var before []map[string]any
	h.API("GET", "/api/reviews", "", &before)
	for _, r := range before {
		known[r["id"].(string)] = true
	}
	var id string
	for range 200 {
		var list []map[string]any
		h.API("GET", "/api/reviews", "", &list)
		for _, r := range list {
			if !known[r["id"].(string)] {
				id = r["id"].(string)
			}
		}
		if id != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("the review never registered")
	}
	return id, ch
}

type outcome struct {
	code           int
	stdout, stderr string
}

func wait(t *testing.T, ch chan outcome) outcome {
	t.Helper()
	select {
	case o := <-ch:
		return o
	case <-time.After(30 * time.Second):
		t.Fatal("the client didn't finish")
		return outcome{}
	}
}

func summary(t *testing.T, h *llmvettest.Harness, id string) map[string]any {
	t.Helper()
	var s map[string]any
	if rec := h.API("GET", "/api/reviews/"+id, "", &s); rec.Code != 200 {
		t.Fatalf("summary: status %d", rec.Code)
	}
	return s
}

// TestChangeWhileOpen: with the client polling (the daemon's long poll),
// a commit and then an in-place edit reach the daemon within two
// fingerprint ticks, the summary signals each, and the stack and the view
// answer with the change.
func TestChangeWhileOpen(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, ch := startReview(t, h, client.Options{}, ctx)
	tick := 400 * time.Millisecond
	// The first stack is fetched (the UI asks for it), so the summary
	// carries a fingerprint and the next stack really is a new one.
	var stack, vd map[string]any
	h.API("GET", "/api/reviews/"+id+"/stack", "", &stack)
	before := summary(t, h, id)["fingerprint"].(string)
	// A commit view nobody asked for yet is asked for now: its answer
	// travels in a poll, which must not hold the next event back.
	feat := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
	h.API("GET", "/api/reviews/"+id+"/view?v="+feat, "", &vd)

	// A commit while the review is open.
	r.Write("late.txt", "late\n")
	r.Commit("Add late", "late.txt")
	before = waitFingerprint(t, h, id, before, tick)

	// The summary signals it: the stack answers with the new commit.
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.API("GET", "/api/reviews/"+id+"/stack", "", &stack)
		if len(stack["commits"].([]any)) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stack after the commit = %v, want the new commit", stack["commits"])
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.API("GET", "/api/reviews/"+id+"/view?v=unstaged", "", &vd)
	if vd["etag"] == "" {
		t.Fatalf("view before the edit: %v", vd)
	}
	etag := vd["etag"].(string)

	// An in-place edit that keeps the line counts.
	r.Write("work.txt", "WORK\n")
	waitFingerprint(t, h, id, before, tick)
	deadline = time.Now().Add(2 * time.Second)
	for {
		h.API("GET", "/api/reviews/"+id+"/view?v=unstaged", "", &vd)
		if vd["etag"] != etag {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("view after the edit keeps the ETag %s", etag)
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case o := <-ch:
		t.Fatalf("the client ended early with %d: %q", o.code, o.stderr)
	default:
	}
	cancel()
}

// waitFingerprint returns the summary's fingerprint once it differs from
// before, failing if that takes longer than limit.
func waitFingerprint(t *testing.T, h *llmvettest.Harness, id, before string, limit time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		fp := summary(t, h, id)["fingerprint"].(string)
		if fp != before {
			return fp
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fingerprint is still %s after %s", before, limit)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDaemonRestartMidReview: comments survive the restart, the client
// reconnects and receives the decision.
func TestDaemonRestartMidReview(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	feat := head(t, r)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, ch := startReview(t, h, client.Options{}, ctx)
	comment(t, h, id, feat, "feat.txt", 2, "Why `two`?")

	h.Restart(llmvettest.Options{})
	s := summary(t, h, id)
	if s["state"] != "disconnected" && s["state"] != "open" {
		t.Fatalf("state after restart = %v", s["state"])
	}
	var comments []map[string]any
	h.API("GET", "/api/reviews/"+id+"/comments", "", &comments)
	if len(comments) != 1 || comments[0]["body"] != "Why `two`?" {
		t.Fatalf("comments after restart = %v", comments)
	}
	// The client reconnects by polling (within RetryEvery) and answers
	// the stack request the prompt needs.
	// client_connected says the client polled again; the persisted state
	// says open before that.
	for range 200 {
		if summary(t, h, id)["client_connected"] == true {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	finish(t, h, id, "submit")
	o := wait(t, ch)
	if o.code != 0 || !strings.Contains(o.stdout, "feat.txt:2 (added line)\n    two\n> Why `two`?\n") {
		t.Fatalf("outcome = %d, stdout %q, stderr %q", o.code, o.stdout, o.stderr)
	}
	if !strings.Contains(o.stdout, "Commit "+feat[:7]+" (Add feature)") {
		t.Errorf("stdout = %q", o.stdout)
	}
}

// binary is the llmvet executable TestMain builds, for tests that kill
// a real client process.
var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "llmvet-test-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "llmvet")
	build := exec.Command("go", "build", "-o", binary, "llmvet/cmd/llmvet")
	if out, err := build.CombinedOutput(); err != nil {
		panic(fmt.Sprintf("building llmvet: %v: %s", err, out))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// TestClientKilled: without its client, the review is disconnected and
// can still be finished; `--review` from the same credential gets the
// decision, and another credential can't.
func TestClientKilled(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{DisconnectAfter: 300 * time.Millisecond})
	defer h.Stop()
	cmd := exec.Command(binary, "main..")
	cmd.Env = append(os.Environ(), "LLMVET_SERVER=unix:"+h.Client)
	cmd.Dir = r.Dir
	errOut := &syncBuffer{}
	cmd.Stderr = errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var id string
	for range 200 {
		if strings.Contains(errOut.String(), " open at ") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := fmt.Sscanf(errOut.String(), "llmvet: review %s open at", &id); err != nil || id == "" {
		t.Fatalf("stderr = %q", errOut.String())
	}
	// The view loaded while the client lived stays commentable.
	var vd map[string]any
	h.API("GET", "/api/reviews/"+id+"/view?v=staged", "", &vd)
	// Killed: nothing more reaches the daemon, so it gives the client up.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var sm map[string]any
	for range 50 {
		sm = summary(t, h, id)
		if sm["state"] == "disconnected" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if sm["state"] != "disconnected" {
		t.Fatalf("state = %v, want disconnected", sm["state"])
	}
	req, _ := json.Marshal(map[string]any{"view": "staged", "etag": vd["etag"], "path": "staged.txt", "side": "new", "start_line": 1, "end_line": 1, "body": "Drop this."})
	if rec := h.API("POST", "/api/reviews/"+id+"/comments", string(req), nil); rec.Code != 201 {
		t.Fatalf("comment on a disconnected review: status %d: %s", rec.Code, rec.Body.String())
	}
	finish(t, h, id, "approve")

	reattach := exec.Command(binary, "--review", id)
	reattach.Env, reattach.Dir = cmd.Env, r.Dir
	var reout bytes.Buffer
	reerr := &syncBuffer{}
	reattach.Stdout, reattach.Stderr = &reout, reerr
	if err := reattach.Run(); err != nil {
		t.Fatalf("reattach: %v (stderr %q)", err, reerr.String())
	}
	if !strings.Contains(reout.String(), "Staged: staged.txt:1 (added line)") {
		t.Fatalf("reattach stdout = %q, stderr %q", reout.String(), reerr.String())
	}
	// Another credential can't take the review over.
	if rec := h.SocketRequest(h.Sandbox, "POST", "/v1/reviews/"+id+"/attach", "", "{}", nil); rec.StatusCode != 404 {
		t.Errorf("attach from the sandbox socket: status %d, want 404", rec.StatusCode)
	}
}

// TestInterrupted runs the client until it is interrupted, as Ctrl-C does:
// the review is aborted and nothing is printed.
func TestInterrupted(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	id, ch := startReview(t, h, client.Options{}, ctx)
	cancel()
	o := wait(t, ch)
	if o.code != 130 || o.stdout != "" {
		t.Fatalf("outcome = %d, stdout %q", o.code, o.stdout)
	}
	if s := summary(t, h, id); s["state"] != "aborted" {
		t.Errorf("state = %v, want aborted", s["state"])
	}
}

// TestDiscard: the reviewer discards the review; the client exits 130 with
// nothing on stdout.
func TestDiscard(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, tc := range []struct {
		json bool
	}{{false}, {true}} {
		id, ch := startReview(t, h, client.Options{JSON: tc.json}, ctx)
		finish(t, h, id, "discard")
		o := wait(t, ch)
		if tc.json {
			var report struct{ Decision, Text string }
			if err := json.Unmarshal([]byte(o.stdout), &report); err != nil || report.Decision != "discard" || report.Text != "" {
				t.Errorf("discard --json = %q (decision %q, text %q, err %v)", o.stdout, report.Decision, report.Text, err)
			}
		} else if o.stdout != "" {
			t.Errorf("discard without --json printed %q", o.stdout)
		}
		if o.code != 130 {
			t.Errorf("exit code = %d, want 130", o.code)
		}
	}
}

// TestServiceNotRunning: the client fails with the message from the plan,
// exit 1, or 2 with --exit-code.
func TestServiceNotRunning(t *testing.T) {
	for _, tc := range []struct {
		exitCode bool
		want     int
	}{{false, 1}, {true, 2}} {
		var out, errOut bytes.Buffer
		code := client.Run(context.Background(), client.Options{Server: "unix:" + t.TempDir() + "/missing.sock", ExitCode: tc.exitCode, Stdout: &out, Stderr: &errOut}, nil)
		if code != tc.want {
			t.Errorf("exit code = %d, want %d", code, tc.want)
		}
		for _, want := range []string{"no llmvet service at unix:", "no such file or directory", "systemctl --user enable --now llmvet.socket", "Or in a shell:   llmvet serve", "mount the service's sandbox socket and set LLMVET_SERVER"} {
			if !strings.Contains(errOut.String(), want) {
				t.Errorf("stderr lacks %q: %q", want, errOut.String())
			}
		}
		if out.Len() != 0 {
			t.Errorf("stdout = %q", out.String())
		}
	}
}

// TestApproveWithoutComments: approving with no comment prints nothing.
func TestApproveWithoutComments(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, ch := startReview(t, h, client.Options{}, ctx)
	finish(t, h, id, "approve")
	o := wait(t, ch)
	if o.code != 0 || o.stdout != "" {
		t.Fatalf("outcome = %d, stdout %q", o.code, o.stdout)
	}
}

// syncBuffer is a bytes.Buffer safe to read while another goroutine
// writes, as a test reading a process's stderr does.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// TestCommentOnNewCommitRightAfterFetch: the view of a commit just made
// is fetched as the stack is, which starts the client's signature check;
// when the check ends, the client reports a stack change with the same
// fingerprint. A comment made on that view right after is accepted.
// Reproduced 4 times in 6 commits before the fix.
func TestCommentOnNewCommitRightAfterFetch(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id, ch := startReview(t, h, client.Options{}, ctx)
	for i := range 4 {
		var stack map[string]any
		h.API("GET", "/api/reviews/"+id+"/stack", "", &stack)
		before := summary(t, h, id)["fingerprint"].(string)
		name := fmt.Sprintf("late%d.txt", i)
		r.Write(name, "late\n")
		r.Commit("Add "+name, name)
		head := strings.TrimSpace(r.Git("rev-parse", "HEAD"))
		waitFingerprint(t, h, id, before, 2*time.Second)

		// The stack and the new commit's view are fetched together, as
		// the UI does.
		var vd map[string]any
		fetched := make(chan struct{}, 2)
		go func() { h.API("GET", "/api/reviews/"+id+"/stack", "", &stack); fetched <- struct{}{} }()
		go func() { h.API("GET", "/api/reviews/"+id+"/view?v="+head, "", &vd); fetched <- struct{}{} }()
		<-fetched
		<-fetched
		etag, _ := vd["etag"].(string)
		if etag == "" {
			t.Fatalf("round %d: the commit's view: %v", i, vd)
		}

		// The signature check ends with a stack_changed for the same
		// fingerprint: the daemon fetches the stack again when asked, and
		// the commit's signature is no longer pending.
		deadline := time.Now().Add(10 * time.Second)
		for {
			h.API("GET", "/api/reviews/"+id+"/stack", "", &stack)
			if status := commitSignature(t, stack, head); status != "pending" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("round %d: the signature check's stack_changed never came: %v", i, stack["commits"])
			}
			time.Sleep(10 * time.Millisecond)
		}

		// A comment on the view fetched before that event.
		body := fmt.Sprintf(`{"view":%q,"etag":%q,"path":%q,"side":"new","start_line":1,"end_line":1,"body":"Note %d."}`, head, etag, name, i)
		var out map[string]any
		if rec := h.API("POST", "/api/reviews/"+id+"/comments", body, &out); rec.Code != 201 {
			t.Fatalf("round %d: comment on %s with the fetched view's ETag: %d %s", i, name[:len(name)-4], rec.Code, rec.Body)
		}
	}
	select {
	case o := <-ch:
		t.Fatalf("the client ended early with %d: %q", o.code, o.stderr)
	default:
	}
	cancel()
}

// commitSignature is the signature status of the commit sha in a stack
// answer, "" when it isn't listed.
func commitSignature(t *testing.T, stack map[string]any, sha string) string {
	t.Helper()
	commits, _ := stack["commits"].([]any)
	for _, c := range commits {
		m, _ := c.(map[string]any)
		if m["sha"] == sha {
			sig, _ := m["signature"].(map[string]any)
			status, _ := sig["status"].(string)
			return status
		}
	}
	return ""
}
