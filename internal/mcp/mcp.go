// Package mcp implements a minimal MCP (Model Context Protocol) stdio server
// that exposes the llmvet code-review tools.
//
// The MCP server is a client of the llmvet daemon, running where the
// repository is. Two tools are exposed:
//
//   - start_review: registers a review with the daemon and returns the
//     URL immediately.
//   - wait_for_review: blocks until the human reviewer submits, approves,
//     or discards, then returns the decision's text.
//
// The split exists because Claude Code currently does not surface MCP
// progress notifications (see anthropics/claude-code#51713), so the only way
// to get the review URL in front of the user is to return it as the result
// of a regular, non-blocking tool call. wait_for_review also emits a
// `notifications/progress` message carrying the URL when the client supplied
// a progressToken, so harnesses that do surface progress will display it
// during the wait.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"

	"llmvet/internal/client"
)

// Run starts the MCP stdio server and blocks until stdin is closed or ctx is
// cancelled. It returns nil on clean shutdown.
func Run(ctx context.Context, version string) error {
	s := &mcpServer{version: version, calls: map[string]context.CancelFunc{}}
	return s.run(ctx)
}

type mcpServer struct {
	version string
	mu      sync.Mutex
	enc     *json.Encoder

	pending *pendingReview
	// calls holds the cancel of each tool call in flight, by request id.
	calls map[string]context.CancelFunc
	// tools is held through a tool call's body, so two calls never share
	// the pending review; calls is the set of calls in flight, which
	// run's end waits for.
	tools   sync.Mutex
	callsWG sync.WaitGroup
}

// pendingReview is the review started by start_review and awaited by
// wait_for_review.
type pendingReview struct {
	url     string
	session *client.Session
	cancel  context.CancelFunc
}

// JSON-RPC 2.0 types
type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonrpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonrpcError   `json:"error,omitempty"`
}

type jsonrpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCP protocol types

type initializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    capabilities `json:"capabilities"`
	ServerInfo      serverInfo   `json:"serverInfo"`
}

type capabilities struct {
	Tools *toolsCap `json:"tools,omitempty"`
}

type toolsCap struct{}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type toolsListResult struct {
	Tools []toolDef `json:"tools"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Meta      *callMeta      `json:"_meta,omitempty"`
}

type callMeta struct {
	ProgressToken json.RawMessage `json:"progressToken,omitempty"`
}

type progressParams struct {
	ProgressToken json.RawMessage `json:"progressToken"`
	Progress      float64         `json:"progress"`
	Message       string          `json:"message,omitempty"`
}

type jsonrpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type toolCallResult struct {
	Content []contentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func (s *mcpServer) run(ctx context.Context) error {
	s.enc = json.NewEncoder(os.Stdout)

	scanner := bufio.NewScanner(os.Stdin)
	// MCP messages can be large (diffs, etc.), allow up to 10MB lines.
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		var req jsonrpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			s.sendError(nil, -32700, "parse error")
			continue
		}

		if err := s.handle(ctx, &req); err != nil {
			return err
		}
	}

	// Input's end: a call still in flight is cancelled, which aborts its
	// review rather than leaving it waiting for the reviewer. The calls
	// are waited for, so one that installs a review after that is caught
	// too.
	s.mu.Lock()
	for _, cancel := range s.calls {
		cancel()
	}
	s.mu.Unlock()
	s.callsWG.Wait()
	s.mu.Lock()
	if s.pending != nil {
		s.pending.session.Abort()
	}
	s.mu.Unlock()
	if err := scanner.Err(); err != nil && err != io.EOF {
		return err
	}
	return nil
}

// handle answers one message. A tool call runs off the read loop, so a
// notifications/cancelled for it is read while it blocks; the call ends
// with the server's context too.
func (s *mcpServer) handle(ctx context.Context, req *jsonrpcRequest) error {
	switch req.Method {
	case "initialize":
		s.sendResult(req.ID, initializeResult{
			ProtocolVersion: "2025-06-18",
			Capabilities:    capabilities{Tools: &toolsCap{}},
			ServerInfo:      serverInfo{Name: "llmvet", Version: s.version},
		})

	case "notifications/initialized":
		// Client acknowledgement — nothing to do.

	case "notifications/cancelled":
		var params struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if req.Params != nil && json.Unmarshal(req.Params, &params) == nil {
			s.mu.Lock()
			cancel := s.calls[string(params.RequestID)]
			s.mu.Unlock()
			if cancel != nil {
				cancel()
			}
		}

	case "tools/list":
		s.sendResult(req.ID, toolsListResult{Tools: toolDefs()})

	case "tools/call":
		var params toolCallParams
		if req.Params != nil {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				s.sendError(req.ID, -32602, "invalid params")
				return nil
			}
		}
		if params.Name != "start_review" && params.Name != "wait_for_review" {
			s.sendError(req.ID, -32602, fmt.Sprintf("unknown tool: %s", params.Name))
			return nil
		}
		var progressToken json.RawMessage
		if params.Meta != nil {
			progressToken = params.Meta.ProgressToken
		}
		callCtx, cancel := context.WithCancel(ctx)
		id := string(req.ID)
		s.mu.Lock()
		s.calls[id] = cancel
		s.mu.Unlock()
		s.callsWG.Add(1)
		go func() {
			defer func() {
				cancel()
				s.mu.Lock()
				delete(s.calls, id)
				s.mu.Unlock()
				s.callsWG.Done()
			}()
			s.tools.Lock()
			defer s.tools.Unlock()
			var result toolCallResult
			if params.Name == "start_review" {
				// The review outlives this call: it runs on the
				// server's context until wait_for_review ends it.
				result = s.startReview(ctx)
			} else {
				result = s.waitForReview(callCtx, progressToken)
			}
			s.sendResult(req.ID, result)
		}()

	case "ping":
		s.sendResult(req.ID, map[string]any{})

	default:
		if req.ID != nil {
			s.sendError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method))
		}
		// Notifications with unknown methods are silently ignored per spec.
	}
	return nil
}

func toolDefs() []toolDef {
	emptySchema := map[string]any{
		"type":       "object",
		"properties": map[string]any{},
	}
	return []toolDef{
		{
			Name: "start_review",
			Description: "Start a code review with llmvet. " +
				"Registers the repository's uncommitted changes with the llmvet service and returns the review's URL immediately. " +
				"After calling this tool you MUST display the returned review URL to the user as plain text in your response, " +
				"so they can open it in their browser. " +
				"Then you MUST call `wait_for_review` next, unless the user has told you to do otherwise — " +
				"that is the tool that blocks until the human reviewer leaves comments or approves the changes. " +
				"Use this when the user asks to review changes, run a code review, or requests human-in-the-loop review.",
			InputSchema: emptySchema,
		},
		{
			Name: "wait_for_review",
			Description: "Block until the human reviewer leaves comments on or approves the changes in the review started by `start_review`. " +
				"Returns the reviewer's text: comments to address one by one, an approval with notes (no changes required), or a message saying the review was discarded. " +
				"Call this immediately after `start_review`.",
			InputSchema: emptySchema,
		},
	}
}

// startReview registers a review with the daemon and returns its URL at
// once; the client loop runs in the background for wait_for_review.
func (s *mcpServer) startReview(parentCtx context.Context) toolCallResult {
	// Supersede any prior pending review so it doesn't leak.
	s.mu.Lock()
	if s.pending != nil {
		s.pending.session.Abort()
		s.pending = nil
	}
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(parentCtx)
	session, err := client.Start(ctx, client.Options{Version: s.version}, nil)
	if err != nil {
		cancel()
		text := fmt.Sprintf("Failed to start the review: %v", err)
		if msg, ok := client.Unreachable(os.Getenv("LLMVET_SERVER"), err); ok {
			text = msg
		}
		return toolCallResult{
			Content: []contentBlock{{Type: "text", Text: text}},
			IsError: true,
		}
	}
	s.mu.Lock()
	s.pending = &pendingReview{url: session.URL, session: session, cancel: cancel}
	s.mu.Unlock()

	text := fmt.Sprintf(
		"Code review open at %s. Show this URL to the user. "+
			"Now call `wait_for_review` to wait for the reviewer to leave comments or approve the changes "+
			"(unless the user has asked you to do otherwise).",
		session.URL,
	)
	return toolCallResult{Content: []contentBlock{{Type: "text", Text: text}}}
}

// waitForReview returns the decision of the most recently started review.
// If progressToken is set, a notifications/progress message carrying the
// review URL is emitted first, for harnesses that surface progress.
func (s *mcpServer) waitForReview(ctx context.Context, progressToken json.RawMessage) toolCallResult {
	s.mu.Lock()
	p := s.pending
	s.mu.Unlock()
	if p == nil {
		return toolCallResult{
			Content: []contentBlock{{Type: "text", Text: "No code review in progress. Call `start_review` first."}},
			IsError: true,
		}
	}
	if len(progressToken) > 0 {
		s.sendNotification("notifications/progress", progressParams{
			ProgressToken: progressToken,
			Message:       fmt.Sprintf("Review open at %s", p.url),
		})
	}
	// The watcher ends the review if the agent cancels the call; it
	// stops with the call itself.
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			p.session.Abort()
		case <-watchDone:
		}
	}()
	res := p.session.Wait()
	close(watchDone)
	s.mu.Lock()
	if s.pending == p {
		s.pending = nil
	}
	s.mu.Unlock()
	p.cancel()
	if res.Err != nil {
		return toolCallResult{
			Content: []contentBlock{{Type: "text", Text: fmt.Sprintf("The review failed: %v", res.Err)}},
			IsError: true,
		}
	}
	dec := res.Decision
	if dec == nil {
		return toolCallResult{Content: []contentBlock{{Type: "text", Text: "The code review was aborted by the reviewer."}}}
	}
	switch dec.Kind {
	case "submit", "approve":
		text := dec.Text
		if text == "" {
			text = "The code review was approved with no comments. No changes needed."
		}
		return toolCallResult{Content: []contentBlock{{Type: "text", Text: text}}}
	default:
		return toolCallResult{Content: []contentBlock{{Type: "text", Text: "The code review was discarded by the reviewer."}}}
	}
}

func (s *mcpServer) sendResult(id json.RawMessage, result any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enc.Encode(jsonrpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func (s *mcpServer) sendNotification(method string, params any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enc.Encode(jsonrpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

func (s *mcpServer) sendError(id json.RawMessage, code int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.enc.Encode(jsonrpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonrpcError{Code: code, Message: message},
	})
}
