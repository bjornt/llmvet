package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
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
