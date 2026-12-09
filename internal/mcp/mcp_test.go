package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llmvet/internal/gittest"
	"llmvet/internal/llmvettest"
	"llmvet/internal/mcp"
)

// rpc is a JSON-RPC connection to the MCP server's stdio.
type rpc struct {
	in  io.WriteCloser
	out *bufio.Reader
}

// send writes one request or notification with the given id; id nil
// sends a notification.
func (c *rpc) send(method string, id any, params any) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	c.in.Write(append(b, '\n'))
}

// readAnswer reads the next answer, failing instead of hanging.
func (c *rpc) readAnswer(t *testing.T) (reply, error) {
	t.Helper()
	line, err := mustReadLine(t, c)
	var r reply
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal([]byte(line), &r)
}

type reply struct {
	Result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *rpc) call(method string, params any) reply {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	c.in.Write(append(b, '\n'))
	var r reply
	line, err := c.out.ReadString('\n')
	if err != nil {
		r.Error = &struct {
			Message string `json:"message"`
		}{Message: err.Error()}
		return r
	}
	if err := json.Unmarshal([]byte(line), &r); err != nil {
		r.Error = &struct {
			Message string `json:"message"`
		}{Message: err.Error()}
	}
	return r
}

func (c *rpc) notify(method string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	c.in.Write(append(b, '\n'))
}

// TestToolsAreClients: start_review registers a review with the daemon and
// returns its URL; wait_for_review returns the decision's text.
func TestToolsAreClients(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("base", "a.txt")
	r.Write("a.txt", "a\nb\n")
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	t.Setenv("LLMVET_SERVER", "unix:"+h.Client)
	t.Setenv("LLMVET_HOST_LABEL", "mcp-test")

	stdinR, stdinW, _ := os.Pipe()
	stdoutR, stdoutW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	t.Cleanup(func() { os.Stdin, os.Stdout = oldIn, oldOut })
	done := make(chan struct{})
	go func() { _ = mcp.Run(context.Background(), "test"); close(done) }()
	c := &rpc{in: stdinW, out: bufio.NewReader(stdoutR)}
	defer stdinW.Close()
	c.notify("notifications/initialized")
	start := c.call("tools/call", map[string]any{"name": "start_review", "arguments": map[string]string{}})
	if start.Error != nil || start.Result.IsError || !strings.Contains(start.Result.Content[0].Text, h.UI+"/r/") {
		t.Fatalf("start_review = %+v", start)
	}
	// Finish the review through the UI API while wait_for_review blocks.
	go func() {
		var id string
		for range 200 {
			var list []map[string]any
			h.API("GET", "/api/reviews", "", &list)
			if len(list) > 0 {
				id = list[0]["id"].(string)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		h.API("POST", "/api/reviews/"+id+"/comments", `{"body":"One note."}`, nil)
		h.API("POST", "/api/reviews/"+id+"/finish", `{"decision":"submit"}`, nil)
	}()
	wait := c.call("tools/call", map[string]any{"name": "wait_for_review"})
	if wait.Error != nil || wait.Result.IsError || !strings.Contains(wait.Result.Content[0].Text, "One note.") {
		t.Fatalf("wait_for_review = %+v", wait)
	}
	// Closing stdin ends the server.
	stdinW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the MCP server didn't stop when stdin closed")
	}
}

// startServer runs the MCP server on pipes over the harness's daemon and
// returns the connection; closing it stops the server.
func startServer(t *testing.T, h *llmvettest.Harness) *rpc {
	t.Helper()
	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("base", "a.txt")
	t.Chdir(r.Dir)
	t.Setenv("LLMVET_SERVER", "unix:"+h.Client)
	stdinR, stdinW, _ := os.Pipe()
	stdoutR, stdoutW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	t.Cleanup(func() { os.Stdin, os.Stdout = oldIn, oldOut })
	done := make(chan struct{})
	go func() { _ = mcp.Run(context.Background(), "test"); close(done) }()
	t.Cleanup(func() {
		stdinW.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the MCP server didn't stop when stdin closed")
		}
	})
	return &rpc{in: stdinW, out: bufio.NewReader(stdoutR)}
}

// TestStartReviewWithoutService: with no service at the configured
// address, start_review answers with the message that names the address and
// how to start the service, as an error.
func TestStartReviewWithoutService(t *testing.T) {
	t.Chdir(gittest.New(t).Dir)
	t.Setenv("LLMVET_SERVER", "unix:"+filepath.Join(t.TempDir(), "missing.sock"))
	stdinR, stdinW, _ := os.Pipe()
	stdoutR, stdoutW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	t.Cleanup(func() { os.Stdin, os.Stdout = oldIn, oldOut })
	go func() { _ = mcp.Run(context.Background(), "test") }()
	c := &rpc{in: stdinW, out: bufio.NewReader(stdoutR)}
	start := c.call("tools/call", map[string]any{"name": "start_review", "arguments": map[string]string{}})
	if !start.Result.IsError {
		t.Fatalf("start_review without a service = %+v, want an error", start)
	}
	text := start.Result.Content[0].Text
	for _, want := range []string{"no llmvet service at", "set by LLMVET_SERVER", "llmvet serve"} {
		if !strings.Contains(text, want) {
			t.Errorf("start_review's answer lacks %q: %q", want, text)
		}
	}
	stdinW.Close()
}

// TestCancelledWaitAbortsReview: a notifications/cancelled for the waiting
// call is read while it blocks; the review is aborted on the daemon and
// wait_for_review answers that it was aborted.
func TestCancelledWaitAbortsReview(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	c := startServer(t, h)
	c.notify("notifications/initialized")
	start := c.call("tools/call", map[string]any{"name": "start_review", "arguments": map[string]string{}})
	if start.Error != nil || start.Result.IsError {
		t.Fatalf("start_review = %+v", start)
	}
	// The wait is sent without reading its answer; then it is cancelled.
	c.send("tools/call", 7, map[string]any{"name": "wait_for_review"})
	c.send("notifications/cancelled", nil, map[string]any{"requestId": 7})
	var r reply
	if line, err := mustReadLine(t, c); err != nil || json.Unmarshal([]byte(line), &r) != nil || r.Error != nil {
		t.Fatalf("wait_for_review = %+v (%v), want an answer", r, err)
	}
	if len(r.Result.Content) == 0 || !strings.Contains(r.Result.Content[0].Text, "discarded") {
		t.Errorf("wait_for_review after a cancel = %q, want the discarded answer", r.Result.Content[0].Text)
	}
	var list []map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.API("GET", "/api/reviews", "", &list)
		if len(list) == 1 && list[0]["state"] == "aborted" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("reviews = %v, want one aborted", list)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Nothing is left in progress.
	again := c.call("tools/call", map[string]any{"name": "wait_for_review"})
	if !again.Result.IsError || !strings.Contains(again.Result.Content[0].Text, "No code review in progress") {
		t.Errorf("wait_for_review after the abort = %+v, want no review in progress", again)
	}
}

// mustReadLine reads the next line of the server's output, failing after
// a few seconds rather than hanging.
func mustReadLine(t *testing.T, c *rpc) (string, error) {
	t.Helper()
	type read struct {
		line string
		err  error
	}
	ch := make(chan read, 1)
	go func() {
		line, err := c.out.ReadString('\n')
		ch <- read{line, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return "", r.err
		}
		return r.line, nil
	case <-time.After(10 * time.Second):
		return "", errors.New("the server answered nothing for 10 s")
	}
}

// reviewStates lists each review's state.
func reviewStates(t *testing.T, h *llmvettest.Harness) []string {
	t.Helper()
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	var states []string
	for _, r := range list {
		states = append(states, r["state"].(string))
	}
	return states
}

// waitUntil polls cond for a few seconds and fails if it never holds.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s never happened", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestParallelWaitsBothAnswer: a second wait_for_review while the first
// blocks is answered once the first ends, not left hanging.
func TestParallelWaitsBothAnswer(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	c := startServer(t, h)
	c.notify("notifications/initialized")
	if r := c.call("tools/call", map[string]any{"name": "start_review"}); r.Error != nil || r.Result.IsError {
		t.Fatalf("start_review = %+v", r)
	}
	c.send("tools/call", 7, map[string]any{"name": "wait_for_review"})
	time.Sleep(100 * time.Millisecond)
	c.send("tools/call", 8, map[string]any{"name": "wait_for_review"})
	waitUntil(t, "the review's registration", func() bool { return len(reviewStates(t, h)) == 1 })
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	h.API("POST", "/api/reviews/"+list[0]["id"].(string)+"/comments", `{"body":"One note."}`, nil)
	h.API("POST", "/api/reviews/"+list[0]["id"].(string)+"/finish", `{"decision":"submit"}`, nil)
	for _, want := range []string{"One note.", "No code review in progress"} {
		r, err := c.readAnswer(t)
		if err != nil || r.Error != nil || len(r.Result.Content) == 0 {
			t.Fatalf("wait_for_review's answer = %+v (%v)", r, err)
		}
		if text := r.Result.Content[0].Text; !strings.Contains(text, want) {
			t.Errorf("an answer = %q, want it to contain %q", text, want)
		}
	}
}

// TestParallelStartsLeaveOneOpen: two start_review calls in flight
// together leave exactly one open review; the other is aborted.
func TestParallelStartsLeaveOneOpen(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	c := startServer(t, h)
	c.notify("notifications/initialized")
	c.send("tools/call", 5, map[string]any{"name": "start_review"})
	c.send("tools/call", 6, map[string]any{"name": "start_review"})
	for range 2 {
		if r, err := c.readAnswer(t); err != nil || r.Error != nil || r.Result.IsError {
			t.Fatalf("start_review's answer = %+v (%v)", r, err)
		}
	}
	waitUntil(t, "the reviews settling", func() bool {
		open := 0
		for _, st := range reviewStates(t, h) {
			if st == "open" {
				open++
			}
		}
		return open == 1
	})
	if got := reviewStates(t, h); len(got) != 2 {
		t.Errorf("reviews = %v, want two: one open and one aborted", got)
	}
}

// TestEndOfInputDuringStartLeavesNothingOpen: stdin closes while
// start_review is still registering its review; once Run returns, no
// review is left open. A socket that answers late holds the registration
// up.
func TestEndOfInputDuringStartLeavesNothingOpen(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	slow := filepath.Join(t.TempDir(), "slow.sock")
	ln, err := net.Listen("unix", slow)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			daemon, err := net.Dial("unix", h.Client)
			if err != nil {
				client.Close()
				continue
			}
			go func() {
				time.Sleep(300 * time.Millisecond)
				go io.Copy(daemon, client)
				io.Copy(client, daemon)
				daemon.Close()
			}()
		}
	}()

	r := gittest.New(t)
	r.Write("a.txt", "a\n")
	r.Commit("base", "a.txt")
	t.Chdir(r.Dir)
	t.Setenv("LLMVET_SERVER", "unix:"+slow)
	stdinR, stdinW, _ := os.Pipe()
	stdoutR, stdoutW, _ := os.Pipe()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	t.Cleanup(func() { os.Stdin, os.Stdout = oldIn, oldOut })
	done := make(chan struct{})
	go func() { _ = mcp.Run(context.Background(), "test"); close(done) }()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "start_review"}})
	stdinW.Write(append(b, '\n'))
	time.Sleep(50 * time.Millisecond)
	stdinW.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run didn't return after stdin closed")
	}
	waitUntil(t, "the late registration", func() bool { return len(reviewStates(t, h)) == 1 })
	for _, st := range reviewStates(t, h) {
		if st == "open" {
			t.Errorf("the review registered after stdin closed is %s; want aborted", st)
		}
	}
	stdoutW.Close()
	stdinR.Close()
	stdoutR.Close()
}
