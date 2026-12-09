package daemon_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/diff"
	"llmvet/internal/llmvettest"
	"llmvet/internal/review"
)

const hashLen = 40

func id(c byte) string { return strings.Repeat(string(c), hashLen) }

// fakeSource is a review.Source a test fills in.
type fakeSource struct {
	stack *review.Stack
	diffs map[review.View]*review.ViewDiff
	blobs map[string][]byte
	mu    sync.Mutex
}

func (s *fakeSource) Stack(context.Context) (*review.Stack, error) { return s.stack, nil }

func (s *fakeSource) History(context.Context, string, int) ([]review.Commit, bool, error) {
	return nil, false, nil
}

func (s *fakeSource) Diff(_ context.Context, v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
	vd, ok := s.diffs[v]
	if !ok {
		return nil, errors.New("unknown view")
	}
	return vd, nil
}

func (s *fakeSource) Blobs(_ context.Context, ids []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, i := range ids {
		if b, ok := s.blobs[i]; ok {
			out[i] = b
		}
	}
	return out, nil
}

// textDiff is a diff of one file with the lines a test names.
func textDiff(v review.View, path string, lines []diff.Line) *review.ViewDiff {
	f := diff.File{Path: path, OldPath: path, Status: diff.StatusModified, Kind: diff.KindText,
		OldMode: "100644", NewMode: "100644", OldID: id('1'), NewID: id('2'), Hunks: []diff.Hunk{{
			OldStart: 1, NewStart: 1, Lines: lines,
		}}}
	for _, l := range lines {
		if l.Old != nil {
			f.Hunks[0].OldLines++
		}
		if l.New != nil {
			f.Hunks[0].NewLines++
		}
	}
	return &review.ViewDiff{View: v, Label: "fake", Description: "fake", Old: review.Version{Kind: review.VersionCommit, SHA: id('0')},
		New: review.Version{Kind: review.VersionCommit, SHA: id('3')}, ETag: `"fake:` + v.String() + `"`, Files: []diff.File{f}}
}

func blobOf(t *testing.T, content string) (string, string) {
	t.Helper()
	sum := daemon.HashBlob([]byte(content), hashLen)
	return sum, base64.StdEncoding.EncodeToString([]byte(content))
}

// fakeClient speaks the client protocol for a review, answering requests
// from a source. Tests replace answers through hooks.
type fakeClient struct {
	t   *testing.T
	h   *llmvettest.Harness
	id  string
	key string
	src *fakeSource
	mu  sync.Mutex
	// hook, when set, answers a request instead of the source.
	hook func(op string, req daemon.RequestWire) (json.RawMessage, *daemon.WireError)
}

type registration struct {
	ReviewID  string `json:"review_id"`
	ClientKey string `json:"client_key"`
	URL       string `json:"url"`
}

// register registers a review through one socket.
func register(t *testing.T, h *llmvettest.Harness, socket, scope string) registration {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"protocol": 1, "client_version": "test", "host_label": "fake",
		"repo":     map[string]string{"name": "repo", "toplevel": "/nowhere"},
		"scope":    map[string]string{"requested": scope, "base_expr": "main", "tip_expr": "HEAD"},
		"hash_len": hashLen,
	})
	var reg registration
	resp := h.SocketRequest(socket, http.MethodPost, "/v1/reviews", "", string(body), &reg)
	if resp.StatusCode != 201 {
		t.Fatalf("register: status %d", resp.StatusCode)
	}
	return reg
}

// poll sends one poll and returns the daemon's answer.
func (c *fakeClient) poll(responses string, events string) daemon.PollResult {
	c.t.Helper()
	body := `{"responses":` + orEmpty(responses) + `,"events":` + orEmpty(events) + `}`
	var out daemon.PollResult
	path := "/v1/reviews/" + c.id + "/poll"
	c.h.SocketRequest(c.h.Client, http.MethodPost, path, c.key, body, &out)
	return out
}

func orEmpty(s string) string {
	if s == "" {
		return "[]"
	}
	return s
}

// serve answers every request of one poll from the source.
func (c *fakeClient) serve(res daemon.PollResult) string {
	c.t.Helper()
	var responses []string
	for _, req := range res.Requests {
		if c.hook != nil {
			if raw, err := c.hook(req.Op, req); err == nil {
				responses = append(responses, fmt.Sprintf(`{"id":%d,"result":%s}`, req.ID, raw))
			} else {
				responses = append(responses, fmt.Sprintf(`{"id":%d,"error":%s}`, req.ID, mustJSON(err)))
			}
			continue
		}
		responses = append(responses, fmt.Sprintf(`{"id":%d,"result":%s}`, req.ID, mustJSON(c.answer(req.Op, req.Args))))
	}
	return "[" + strings.Join(responses, ",") + "]"
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// answer runs one operation against the source.
func (c *fakeClient) answer(op string, args json.RawMessage) any {
	switch op {
	case "stack":
		return struct {
			Stack *review.Stack `json:"stack"`
		}{c.src.stack}
	case "diff":
		var a struct{ View string }
		json.Unmarshal(args, &a)
		v, _ := review.ParseView(a.View, hashLen)
		return struct {
			Diff *review.ViewDiff `json:"diff"`
		}{c.src.diffs[v]}
	case "blobs":
		var a struct{ IDs []string }
		json.Unmarshal(args, &a)
		out := map[string]string{}
		for _, i := range a.IDs {
			if b, ok := c.src.blobs[i]; ok {
				out[i] = base64.StdEncoding.EncodeToString(b)
			}
		}
		return struct {
			Blobs map[string]string `json:"blobs"`
		}{out}
	}
	return nil
}

// ask runs call, which makes the daemon ask the client something, while
// the client answers every request from its source. It returns when
// call returned.
func (c *fakeClient) ask(call func()) {
	done := make(chan struct{})
	go func() { call(); close(done) }()
	pending := "[]"
	for {
		res := c.poll(pending, "")
		pending = "[]"
		if len(res.Requests) > 0 {
			pending = c.serve(res)
			continue
		}
		select {
		case <-done:
			return
		case <-time.After(10 * time.Second):
			c.t.Fatal("the daemon never finished asking")
		}
	}
}

// newFake registers a review with a fake client and source.
func newFake(t *testing.T) (*fakeClient, *fakeSource) {
	h := llmvettest.Start(t, llmvettest.Options{PollWait: 20 * time.Millisecond, DisconnectAfter: 300 * time.Millisecond})
	t.Cleanup(h.Stop)
	reg := register(t, h, h.Client, "main..")
	src := &fakeSource{stack: &review.Stack{Head: id('3'), Branch: "main", Commits: []review.Commit{{SHA: id('3'), Short: "3333333", Subject: "Subject", Signature: review.Signature{Status: review.SigNone}}}}, diffs: map[review.View]*review.ViewDiff{}, blobs: map[string][]byte{}}
	v := review.View{Kind: review.ViewStaged}
	src.diffs[v] = textDiff(v, "a.txt", []diff.Line{
		{Type: "context", Old: new(1), New: new(1), Content: "one"},
		{Type: "delete", Old: new(2), Content: "two"},
		{Type: "insert", New: new(2), Content: "2"},
		{Type: "insert", New: new(3), Content: "three"},
	})
	c := &fakeClient{t: t, h: h, id: reg.ReviewID, key: reg.ClientKey, src: src}
	return c, src
}

func TestTrustBySocket(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	trusted := register(t, h, h.Client, "main..")
	sandbox := register(t, h, h.Sandbox, "main..")
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	byID := map[string]bool{}
	for _, r := range list {
		byID[r["id"].(string)] = r["trusted"].(bool)
	}
	if !byID[trusted.ReviewID] || byID[sandbox.ReviewID] {
		t.Errorf("trusted = %v, want the client.sock review trusted and the sandbox.sock review not", byID)
	}
}

func TestBlobMismatchIsRejected(t *testing.T) {
	c, src := newFake(t)
	oid, _ := blobOf(t, "two\n")
	src.blobs[oid] = []byte("lies\n")
	var err error
	c.ask(func() {
		_, err = c.h.Daemon().Source(mustReview(t, c)).Blobs(context.Background(), []string{oid})
	})
	var we *daemon.WireError
	if !errors.As(err, &we) || we.Code != "blob_mismatch" {
		t.Fatalf("Blobs of a blob that doesn't match its id: %v, want blob_mismatch", err)
	}
	// The daemon keeps serving, and the right content is accepted.
	src.blobs[oid] = []byte("two\n")
	var got map[string][]byte
	c.ask(func() {
		got, err = c.h.Daemon().Source(mustReview(t, c)).Blobs(context.Background(), []string{oid})
	})
	if err != nil || string(got[oid]) != "two\n" {
		t.Fatalf("Blobs after the rejected one: %v, %q", err, got[oid])
	}
}

func mustReview(t *testing.T, c *fakeClient) *daemon.Review {
	r, err := c.h.Daemon().Review(c.id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMalformedDiffIsRejected(t *testing.T) {
	c, src := newFake(t)
	v := review.View{Kind: review.ViewUnstaged}
	// The header says two added lines, the hunk has one.
	bad := textDiff(v, "b.txt", []diff.Line{{Type: "insert", New: new(1), Content: "x"}})
	bad.Files[0].Hunks[0].NewLines = 2
	src.diffs[v] = bad
	var vd *review.ViewDiff
	var err error
	c.ask(func() {
		vd, err = c.h.Daemon().Source(mustReview(t, c)).Diff(context.Background(), v, review.DiffOptions{Context: 3})
	})
	var we *daemon.WireError
	if vd != nil || !errors.As(err, &we) || we.Code != "invalid_response" {
		t.Fatalf("Diff of a malformed diff: %v, %v; want invalid_response", vd, err)
	}
	// A line number that doesn't increase is refused too.
	bad = textDiff(v, "b.txt", []diff.Line{{Type: "context", Old: new(1), New: new(1), Content: "x"}, {Type: "context", Old: new(3), New: new(2), Content: "y"}})
	src.diffs[v] = bad
	c.ask(func() {
		vd, err = c.h.Daemon().Source(mustReview(t, c)).Diff(context.Background(), v, review.DiffOptions{Context: 3})
	})
	if vd != nil || !errors.As(err, &we) {
		t.Fatalf("Diff with a skipped line number: %v, %v", vd, err)
	}
	// The daemon keeps serving.
	src.diffs[v] = textDiff(v, "b.txt", []diff.Line{{Type: "insert", New: new(1), Content: "x"}})
	c.ask(func() {
		vd, err = c.h.Daemon().Source(mustReview(t, c)).Diff(context.Background(), v, review.DiffOptions{Context: 3})
	})
	if err != nil || vd == nil {
		t.Fatalf("Diff after the malformed ones: %v", err)
	}
}

func TestOversizedPollIsRefused(t *testing.T) {
	c, _ := newFake(t)
	big := bytes.Repeat([]byte("a"), 32<<20+1)
	body, _ := json.Marshal(map[string]any{"responses": string(big)})
	req, _ := http.NewRequest("POST", "http://llmvet/v1/reviews/"+c.id+"/poll", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.h.HTTP.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized poll: status %d, want 413", resp.StatusCode)
	}
	// The daemon keeps serving: the next poll answers.
	if res := c.poll("", ""); res.Requests == nil && res.Decision != nil {
		t.Errorf("poll after the oversized one: %+v", res)
	}
}

func TestCommentValidation(t *testing.T) {
	c, _ := newFake(t)
	r := mustReview(t, c)
	var vd *review.ViewDiff
	var err error
	c.ask(func() {
		vd, err = c.h.Daemon().Source(r).Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	})
	if err != nil {
		t.Fatal(err)
	}
	oid, _ := blobOf(t, "x")
	create := func(in map[string]any) int {
		b, _ := json.Marshal(in)
		return c.h.API("POST", "/api/reviews/"+c.id+"/comments", string(b), nil).Code
	}
	base := map[string]any{"view": "staged", "etag": vd.ETag, "side": "new", "start_line": 2, "end_line": 2, "body": "b"}
	if code := create(with(base, "path", "nope.txt")); code != 400 {
		t.Errorf("path not in the view: %d, want 400", code)
	}
	if code := create(with(base, "path", "a.txt")); code != 201 {
		t.Errorf("valid comment: %d, want 201", code)
	}
	if code := create(with(base, "path", "a.txt", "start_line", 9, "end_line", 9)); code != 400 {
		t.Errorf("line outside the hunks: %d, want 400", code)
	}
	if code := create(with(base, "path", "a.txt", "etag", `"gone"`)); code != 409 {
		t.Errorf("unknown etag: %d, want 409", code)
	}
	_ = oid
}

func with(m map[string]any, kv ...any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func TestUIAuth(t *testing.T) {
	c, _ := newFake(t)
	path := "/api/reviews/" + c.id
	if rec := c.h.RequestWith("GET", path, "", map[string]string{}, nil); rec.Code != 401 {
		t.Errorf("without the cookie: %d, want 401", rec.Code)
	}
	c.h.Login()
	cookie := c.h.Cookie()
	if rec := c.h.RequestWith("POST", path+"/finish", `{"decision":"discard"}`, map[string]string{"Cookie": cookie, "Origin": "http://evil.example"}, nil); rec.Code != 403 {
		t.Errorf("wrong Origin: %d, want 403", rec.Code)
	}
	if rec := c.h.RequestWith("POST", path+"/finish", `{"decision":"discard"}`, map[string]string{"Cookie": cookie}, nil); rec.Code != 403 {
		t.Errorf("no Origin on a state change: %d, want 403", rec.Code)
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "evil.example:7417"
	req.Header.Set("Cookie", cookie)
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("wrong Host: %d, want 403", rec.Code)
	}
	if rec := c.h.RequestWith("GET", path, "", map[string]string{"Cookie": cookie}, nil); rec.Code != 200 {
		t.Errorf("logged in: %d, want 200", rec.Code)
	}
}

func TestReattachNeedsTheRegisteringCredential(t *testing.T) {
	c, _ := newFake(t)
	if resp := c.h.SocketRequest(c.h.Sandbox, "POST", "/v1/reviews/"+c.id+"/attach", "", "{}", nil); resp.StatusCode != 404 {
		t.Errorf("attach from the sandbox socket: %d, want 404", resp.StatusCode)
	}
	var reg registration
	if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews/"+c.id+"/attach", "", "{}", &reg); resp.StatusCode != 200 || reg.ClientKey == "" {
		t.Fatalf("attach from the registering socket: %d", resp.StatusCode)
	}
	// The old key no longer works; the new one does.
	if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews/"+c.id+"/poll", c.key, `{}`, nil); resp.StatusCode != 404 {
		t.Errorf("poll with the old key: %d, want 404", resp.StatusCode)
	}
	c.key = reg.ClientKey
	if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews/"+c.id+"/poll", c.key, `{}`, nil); resp.StatusCode != 200 {
		t.Errorf("poll with the new key: %d, want 200", resp.StatusCode)
	}
}

func TestOpenReviewQuota(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	for i := range daemon.MaxOpenPerCredential {
		register(t, h, h.Client, "main..")
		_ = i
	}
	body, _ := json.Marshal(map[string]any{"protocol": 1, "client_version": "t", "hash_len": hashLen})
	if resp := h.SocketRequest(h.Client, "POST", "/v1/reviews", "", string(body), nil); resp.StatusCode != 429 {
		t.Errorf("over the quota: %d, want 429", resp.StatusCode)
	}
}

func TestConcurrentUse(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{PollWait: 5 * time.Millisecond})
	defer h.Stop()
	var clients []*fakeClient
	for range 2 {
		reg := register(t, h, h.Client, "main..")
		src := &fakeSource{stack: &review.Stack{Head: id('3')}, diffs: map[review.View]*review.ViewDiff{}, blobs: map[string][]byte{}}
		for _, kind := range []string{review.ViewStaged, review.ViewUnstaged} {
			v := review.View{Kind: kind}
			src.diffs[v] = textDiff(v, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "x"}})
		}
		for i := range 5 {
			b, _ := blobOf(t, fmt.Sprintf("blob %d\n", i))
			src.blobs[b] = []byte(fmt.Sprintf("blob %d\n", i))
		}
		clients = append(clients, &fakeClient{t: t, h: h, id: reg.ReviewID, key: reg.ClientKey, src: src})
	}
	// Each client answers in its own goroutine while workers hit the
	// daemon's shared paths at once.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for _, c := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pending := "[]"
			for {
				select {
				case <-stop:
					return
				default:
				}
				res := c.poll(pending, "")
				pending = "[]"
				if len(res.Requests) > 0 {
					pending = c.serve(res)
				}
			}
		}()
	}
	ids := make([]string, len(clients))
	for i, c := range clients {
		ids[i] = c.id
	}
	workers := &sync.WaitGroup{}
	for _, c := range clients {
		for range 4 {
			workers.Add(1)
			go func() {
				defer workers.Done()
				r, _ := h.Daemon().Review(c.id)
				src := h.Daemon().Source(r)
				for range 20 {
					if _, err := src.Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3}); err != nil {
						t.Errorf("diff: %v", err)
					}
					h.API("GET", "/api/reviews/"+c.id, "", nil)
				}
			}()
		}
	}
	// Workers finish first; then the clients stop.
	go func() {
		workers.Wait()
		close(stop)
	}()
	wg.Wait()
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	if len(list) != len(ids) {
		t.Errorf("reviews = %d, want %d", len(list), len(ids))
	}
}

// TestCachedViewsWhileDisconnected: a view loaded while the client was
// polling is answered from the cache, marked stale, once the client is
// away; a view never loaded then answers 503.
func TestCachedViewsWhileDisconnected(t *testing.T) {
	c, _ := newFake(t)
	r := mustReview(t, c)
	var vd *review.ViewDiff
	var st *review.Stack
	var err error
	c.ask(func() { st, err = c.h.Daemon().Source(r).Stack(context.Background()) })
	c.ask(func() {
		vd, err = c.h.Daemon().Source(r).Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	})
	if err != nil || vd == nil || st == nil || st.Stale {
		t.Fatalf("loaded while connected: stack %v stale %v, diff %v, err %v", st != nil, st != nil && st.Stale, vd != nil, err)
	}
	// The fake client stops polling: the daemon gives it up.
	for range 50 {
		if c.h.Daemon().Summary(r).State == daemon.StateDisconnected {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if state := c.h.Daemon().Summary(r).State; state != daemon.StateDisconnected {
		t.Fatalf("state = %s, want disconnected", state)
	}
	// No poll may follow, as each one reconnects the review: the checks
	// go through the UI API, which doesn't poll the client.
	var body map[string]any
	if rec := c.h.API("GET", "/api/reviews/"+c.id+"/view?v=staged", "", &body); rec.Code != 200 || body["stale"] != true {
		t.Errorf("staged view after disconnect: status %d, stale %v", rec.Code, body["stale"])
	}
	var stack map[string]any
	if rec := c.h.API("GET", "/api/reviews/"+c.id+"/stack", "", &stack); rec.Code != 200 || stack["stale"] != true {
		t.Errorf("stack after disconnect: status %d, stale %v", rec.Code, stack["stale"])
	}
	if rec := c.h.API("GET", "/api/reviews/"+c.id+"/view?v=unstaged", "", nil); rec.Code != 503 {
		t.Errorf("never-loaded view after disconnect: status %d, want 503", rec.Code)
	}

}

// TestFinishAnswersTheDecision: finish answers the UI's Decision for every
// outcome: kind, text and the --json report.
func TestFinishAnswersTheDecision(t *testing.T) {
	c, _ := newFake(t)
	var dec struct {
		Kind string          `json:"kind"`
		Text string          `json:"text"`
		JSON json.RawMessage `json:"json"`
	}
	r := mustReview(t, c)
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	c.h.API("POST", "/api/reviews/"+c.id+"/comments", `{"body":"A note."}`, nil)
	if rec := c.h.API("POST", "/api/reviews/"+c.id+"/finish", `{"decision":"submit"}`, &dec); rec.Code != 200 || dec.Kind != "submit" || dec.Text == "" {
		t.Fatalf("submit: status %d, %+v", rec.Code, dec)
	}
	if !strings.Contains(dec.Text, "> A note.") || len(dec.JSON) == 0 {
		t.Errorf("submit text = %q, json %s", dec.Text, dec.JSON)
	}
	if rec := c.h.API("POST", "/api/reviews/"+c.id+"/finish", `{"decision":"submit"}`, nil); rec.Code != 409 {
		t.Errorf("finish twice: %d, want 409", rec.Code)
	}
	other := register(t, c.h, c.h.Client, "main..")
	dec.Kind, dec.Text, dec.JSON = "", "", nil
	if rec := c.h.API("POST", "/api/reviews/"+other.ReviewID+"/finish", `{"decision":"discard"}`, &dec); rec.Code != 200 || dec.Kind != "discard" || dec.Text != "" || len(dec.JSON) == 0 {
		t.Fatalf("discard: status %d, %+v", rec.Code, dec)
	}
	var report struct{ Decision, Text string }
	if err := json.Unmarshal(dec.JSON, &report); err != nil || report.Decision != "discard" || report.Text != "" {
		t.Errorf("discard report = %s (%v)", dec.JSON, err)
	}
	if rec := c.h.API("POST", "/api/reviews/"+other.ReviewID+"/finish", `{"decision":"approve"}`, nil); rec.Code != 409 {
		t.Errorf("finish after discard: %d, want 409", rec.Code)
	}
}

// tcpRequest sends a client-protocol request over the TCP listener.
func tcpRequest(t *testing.T, addr, method, path, bearer, body string, out any) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		b, _ := io.ReadAll(resp.Body)
		json.Unmarshal(b, out)
	}
	return resp
}

func writeTokens(t *testing.T, h *llmvettest.Harness, tokens map[string]daemon.TokenRecord) {
	t.Helper()
	if err := daemon.WriteTokens(daemon.TokenPath(h.Dir), tokens); err != nil {
		t.Fatal(err)
	}
}

var registerBody = func() []byte {
	b, _ := json.Marshal(map[string]any{"protocol": 1, "client_version": "t", "hash_len": hashLen})
	return b
}()

// TestTCPTokens: a token names a credential with its trust flag; an
// unknown token is refused; a revoked token stops working and its reviews
// become disconnected with their keys dead and their comments kept.
func TestTCPTokens(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{ClientTCP: true, PollWait: 20 * time.Millisecond})
	defer h.Stop()
	addr := h.Daemon().ClientTCPAddr()
	if addr == "" {
		t.Fatal("no TCP listener")
	}
	const good, bad = "llmvet_good0000000000000000000000000000", "llmvet_bad00000000000000000000000000000"
	writeTokens(t, h, map[string]daemon.TokenRecord{
		"ci":      {Hash: daemon.HashToken(good)},
		"sandbox": {Hash: daemon.HashToken(bad), Untrusted: true},
	})
	var ci, sb registration
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews", good, string(registerBody), &ci); resp.StatusCode != 201 {
		t.Fatalf("trusted token: %d", resp.StatusCode)
	}
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews", bad, string(registerBody), &sb); resp.StatusCode != 201 {
		t.Fatalf("untrusted token: %d", resp.StatusCode)
	}
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews", "llmvet_nope", string(registerBody), nil); resp.StatusCode != 403 {
		t.Errorf("unknown token: %d, want 403", resp.StatusCode)
	}
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	trusted := map[string]bool{}
	for _, r := range list {
		trusted[r["id"].(string)] = r["trusted"].(bool)
	}
	if !trusted[ci.ReviewID] || trusted[sb.ReviewID] {
		t.Errorf("trusted = %v, want the trusted token's review trusted and the other not", trusted)
	}
	// A comment on the trusted review, then revoke the token.
	h.API("POST", "/api/reviews/"+ci.ReviewID+"/comments", `{"body":"Keep me."}`, nil)
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews/"+ci.ReviewID+"/poll", ci.ClientKey, `{}`, nil); resp.StatusCode != 200 {
		t.Fatalf("poll before the revoke: %d", resp.StatusCode)
	}
	// The file's mtime must move for the daemon to reload it.
	time.Sleep(10 * time.Millisecond)
	writeTokens(t, h, map[string]daemon.TokenRecord{"sandbox": {Hash: daemon.HashToken(bad), Untrusted: true}})
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews", good, string(registerBody), nil); resp.StatusCode != 403 {
		t.Errorf("revoked token: %d, want 403", resp.StatusCode)
	}
	var s map[string]any
	h.API("GET", "/api/reviews/"+ci.ReviewID, "", &s)
	if s["state"] != "disconnected" {
		t.Errorf("state after the revoke = %v, want disconnected", s["state"])
	}
	if resp := tcpRequest(t, addr, "POST", "/v1/reviews/"+ci.ReviewID+"/poll", ci.ClientKey, `{}`, nil); resp.StatusCode != 404 {
		t.Errorf("poll with a dead key: %d, want 404", resp.StatusCode)
	}
	var comments []map[string]any
	h.API("GET", "/api/reviews/"+ci.ReviewID+"/comments", "", &comments)
	if len(comments) != 1 || comments[0]["body"] != "Keep me." {
		t.Errorf("comments after the revoke = %v", comments)
	}
	// The other token's review is untouched.
	h.API("GET", "/api/reviews/"+sb.ReviewID, "", &s)
	if s["state"] != "open" {
		t.Errorf("the other review's state = %v", s["state"])
	}
}

// TestTCPTokensConcurrent: token use and token-file changes at once never
// mix a half-loaded table.
func TestTCPTokensConcurrent(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{ClientTCP: true})
	defer h.Stop()
	addr := h.Daemon().ClientTCPAddr()
	tokens := map[string]daemon.TokenRecord{}
	secrets := map[string]string{}
	for i := range 6 {
		secret := fmt.Sprintf("llmvet_%072d", i)
		secrets[fmt.Sprint(i)] = secret
		tokens[fmt.Sprint(i)] = daemon.TokenRecord{Hash: daemon.HashToken(secret)}
	}
	writeTokens(t, h, tokens)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for n := range 20 {
				secret := secrets[fmt.Sprint((i+n)%6)]
				resp := tcpRequest(t, addr, "POST", "/v1/reviews", secret, string(registerBody), nil)
				// 201 for a token the file holds, 403 for one it dropped,
				// 429 once the credential's quota is reached.
				if resp.StatusCode != 201 && resp.StatusCode != 403 && resp.StatusCode != 429 {
					t.Errorf("status %d with a token that exists or did", resp.StatusCode)
				}
			}
		}(i)
	}
	for n := range 20 {
		kept := map[string]daemon.TokenRecord{}
		for name, rec := range tokens {
			if name != "3" || n%2 == 1 {
				kept[name] = rec
			}
		}
		writeTokens(t, h, kept)
		time.Sleep(2 * time.Millisecond)
	}
	wg.Wait()
}

// TestSlowBodyIsCutOff: a client that dribbles a request body is cut off
// by the read timeout, and the daemon keeps serving.
func TestSlowBodyIsCutOff(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{ReadTimeout: 300 * time.Millisecond})
	defer h.Stop()
	c, err := net.Dial("unix", h.Client)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("POST /v1/reviews HTTP/1.1\r\nHost: llmvet\r\nContent-Length: 100\r\n\r\n"))
	start := time.Now()
	for range 60 {
		if _, err := c.Write([]byte("a")); err != nil {
			break
		}
		buf := make([]byte, 512)
		if n, err := c.Read(buf); n > 0 || err != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the slow body was tolerated for %s", elapsed)
	}
	var reg struct {
		ReviewID string `json:"review_id"`
	}
	if resp := h.SocketRequest(h.Client, "POST", "/v1/reviews", "", `{"protocol":1,"client_version":"t","hash_len":40}`, &reg); resp.StatusCode != 201 {
		t.Errorf("register after the slow body: %d", resp.StatusCode)
	}
}

// TestConnectionCap: a listener holds at most its cap of connections; over
// it, further ones are closed at once, and service resumes when the
// held ones go away.
func TestConnectionCap(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{MaxConnections: 2, ReadTimeout: 5 * time.Second})
	defer h.Stop()
	// The harness's start-up probe still holds a slot until the server
	// has seen it close.
	time.Sleep(100 * time.Millisecond)
	var held []net.Conn
	for range 2 {
		c, err := net.Dial("unix", h.Client)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	extra, err := net.Dial("unix", h.Client)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	_ = err
	extra.SetDeadline(time.Now().Add(3 * time.Second))
	extra.Write([]byte("POST /v1/reviews HTTP/1.1\r\nHost: llmvet\r\nContent-Length: 0\r\n\r\n"))
	buf := make([]byte, 512)
	if n, _ := extra.Read(buf); n > 0 {
		t.Fatalf("a connection over the cap was served: %q", buf[:n])
	}
	for _, c := range held {
		_ = c.Close()
	}
	time.Sleep(50 * time.Millisecond)
	var reg struct {
		ReviewID string `json:"review_id"`
	}
	if resp := h.SocketRequest(h.Client, "POST", "/v1/reviews", "", `{"protocol":1,"client_version":"t","hash_len":40}`, &reg); resp.StatusCode != 201 {
		t.Errorf("register after the held connections closed: %d", resp.StatusCode)
	}
}

// TestBadViewAndHistoryParametersAnswer400: malformed options are the
// caller's error, not the server's.
func TestBadViewAndHistoryParametersAnswer400(t *testing.T) {
	c, _ := newFake(t)
	for _, q := range []string{"context=x", "context=-1", "context=51", "whitespace=all"} {
		if rec := c.h.API("GET", "/api/reviews/"+c.id+"/view?v=staged&"+q, "", nil); rec.Code != 400 {
			t.Errorf("view with %s: %d, want 400", q, rec.Code)
		}
	}
	for _, q := range []string{"limit=0", "limit=x", "limit=201", "before=zz"} {
		if rec := c.h.API("GET", "/api/reviews/"+c.id+"/history?"+q, "", nil); rec.Code != 400 {
			t.Errorf("history with %s: %d, want 400", q, rec.Code)
		}
	}
}

// TestStrictBodies: a request body with an unknown field or trailing data
// is refused, on both the register and the poll path, and a client's
// answer with an unknown field is refused as a view error. A register body
// over 64 KiB is refused.
func TestStrictBodies(t *testing.T) {
	c, src := newFake(t)
	for _, body := range []string{
		`{"protocol":1,"client_version":"t","hash_len":40,"extra":1}`,
		`{"protocol":1,"client_version":"t","hash_len":40} {}`,
	} {
		if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews", "", body, nil); resp.StatusCode != 400 {
			t.Errorf("register with %q: %d, want 400", body, resp.StatusCode)
		}
	}
	big := `{"protocol":1,"client_version":"` + strings.Repeat("x", 65536) + `","hash_len":40}`
	if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews", "", big, nil); resp.StatusCode != 413 {
		t.Errorf("register over 64 KiB: %d, want 413", resp.StatusCode)
	}
	for _, body := range []string{`{"unknown":1}`, `{"responses":[]} {}`} {
		if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews/"+c.id+"/poll", c.key, body, nil); resp.StatusCode != 400 {
			t.Errorf("poll with %q: %d, want 400", body, resp.StatusCode)
		}
	}
	// A client's answer with an unknown field is refused.
	c.hook = func(op string, req daemon.RequestWire) (json.RawMessage, *daemon.WireError) {
		var vd *review.ViewDiff
		if op == "diff" {
			vd = src.diffs[review.View{Kind: review.ViewStaged}]
			b, _ := json.Marshal(struct {
				Diff  *review.ViewDiff `json:"diff"`
				Extra int              `json:"extra"`
			}{Diff: vd, Extra: 1})
			return b, nil
		}
		return json.RawMessage(mustJSON(c.answer(op, req.Args))), nil
	}
	r := mustReview(t, c)
	var err error
	c.ask(func() {
		_, err = c.h.Daemon().Source(r).Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	})
	var we *daemon.WireError
	if !errors.As(err, &we) || we.Code != "invalid_response" {
		t.Errorf("an answer with an unknown field: %v, want invalid_response", err)
	}
	c.hook = nil
}

// TestLoginCodesNeedATrustedCredential: a client on the sandbox socket
// can't mint a login code.
func TestLoginCodesNeedATrustedCredential(t *testing.T) {
	c, _ := newFake(t)
	if resp := c.h.SocketRequest(c.h.Sandbox, "POST", "/v1/login-code", "", "", nil); resp.StatusCode != 403 {
		t.Errorf("login code from the sandbox socket: %d, want 403", resp.StatusCode)
	}
	var out struct{ Code string }
	if resp := c.h.SocketRequest(c.h.Client, "POST", "/v1/login-code", "", "", &out); resp.StatusCode != 200 || out.Code == "" {
		t.Errorf("login code from the host socket: %d, %q", resp.StatusCode, out.Code)
	}
	// The code is one-time.
	if _, ok := c.h.Daemon().LoginCode(out.Code); !ok {
		t.Fatal("the login code was refused")
	}
	if _, ok := c.h.Daemon().LoginCode(out.Code); ok {
		t.Error("a login code was accepted twice")
	}
}

// TestStackChangedPipeline: a stack_changed event moves the fingerprint
// into the summary, marks the stack dirty and drops the cached views, so
// the next request asks the client; If-None-Match answers 304 for an
// unchanged view.
func TestStackChangedPipeline(t *testing.T) {
	c, src := newFake(t)
	r := mustReview(t, c)
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	c.ask(func() {
		_, _ = c.h.Daemon().Source(r).Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	})
	var vd map[string]any
	h := c.h
	// Only the first request reaches the client; the view is cached
	// until it reports a change.
	c.ask(func() { h.API("GET", "/api/reviews/"+c.id+"/view?v=staged", "", &vd) })
	etag := vd["etag"].(string)
	var rec *httptest.ResponseRecorder
	rec = h.RequestWith("GET", "/api/reviews/"+c.id+"/view?v=staged", "", map[string]string{"Cookie": h.Cookie(), "If-None-Match": etag}, nil)
	if rec.Code != 304 {
		t.Errorf("view with the current ETag: %d, want 304", rec.Code)
	}
	// A diff the client would answer now is not asked for before it
	// reports the change.
	edited := textDiff(review.View{Kind: review.ViewStaged}, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "edited"}})
	edited.ETag = `"edited"`
	src.diffs[review.View{Kind: review.ViewStaged}] = edited
	h.API("GET", "/api/reviews/"+c.id+"/view?v=staged", "", &vd)
	if vd["etag"] != etag {
		t.Errorf("view without a reported change = %v, want the cached %s", vd["etag"], etag)
	}
	fp := strings.Repeat("f", 64)
	c.h.SocketRequest(c.h.Client, "POST", "/v1/reviews/"+c.id+"/poll", c.key, `{"events":[{"type":"stack_changed","fingerprint":"`+fp+`"}]}`, nil)
	var s map[string]any
	h.API("GET", "/api/reviews/"+c.id, "", &s)
	if s["fingerprint"] != fp {
		t.Errorf("fingerprint = %v, want %s", s["fingerprint"], fp)
	}
	if s["stack_version"] != float64(1) {
		t.Errorf("stack_version = %v before a refetch", s["stack_version"])
	}
	// The cached view is gone: the daemon asks the client again. Answer
	// with a new diff and check it's served.
	changed := textDiff(review.View{Kind: review.ViewStaged}, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "new"}})
	changed.ETag = `"changed"`
	src.diffs[review.View{Kind: review.ViewStaged}] = changed
	c.ask(func() {
		_, _ = c.h.Daemon().Source(r).Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	})
	c.ask(func() { h.API("GET", "/api/reviews/"+c.id+"/view?v=staged", "", &vd) })
	if vd["etag"] != `"changed"` {
		t.Errorf("view after the change = %v, want the new diff", vd["etag"])
	}
	c.ask(func() {
		rec = h.RequestWith("GET", "/api/reviews/"+c.id+"/view?v=staged", "", map[string]string{"Cookie": h.Cookie(), "If-None-Match": etag}, nil)
	})
	if rec.Code != 200 {
		t.Errorf("view with an old ETag: %d, want 200", rec.Code)
	}
	// A fresh stack fetch picks up the fingerprint and bumps the version.
	src.stack.Fingerprint = fp
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	h.API("GET", "/api/reviews/"+c.id, "", &s)
	if s["stack_version"] != float64(2) {
		t.Errorf("stack_version = %v after a refetch, want 2", s["stack_version"])
	}
}

// TestPollWithDataAnswersAtOnce: a poll whose body carried an event or
// answers is answered at once, though nothing is to deliver; the client
// doesn't cut such a poll off, so a long one would hold the next event
// back for a whole poll wait.
func TestPollWithDataAnswersAtOnce(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{PollWait: 5 * time.Second, DisconnectAfter: 5 * time.Second})
	defer h.Stop()
	reg := register(t, h, h.Client, "main..")
	fp := strings.Repeat("b", 64)
	for _, body := range []string{
		`{"responses":[],"events":[{"type":"stack_changed","fingerprint":"` + fp + `"}]}`,
		`{"responses":[{"id":999,"error":{"code":"not_found","message":"gone"}}],"events":[]}`,
	} {
		start := time.Now()
		var out daemon.PollResult
		h.SocketRequest(h.Client, "POST", "/v1/reviews/"+reg.ReviewID+"/poll", reg.ClientKey, body, &out)
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Errorf("a poll carrying data answered after %s, want at once", elapsed)
		}
	}
	var s map[string]any
	h.API("GET", "/api/reviews/"+reg.ReviewID, "", &s)
	if s["fingerprint"] != fp {
		t.Errorf("fingerprint = %v, want the event's", s["fingerprint"])
	}
}

// TestAnswerBeforeChangeIsNotCached: a diff the client computed before a
// change and sent in the same poll as the event for it answers its caller
// but isn't kept in the cache, which the event emptied.
func TestAnswerBeforeChangeIsNotCached(t *testing.T) {
	c, src := newFake(t)
	r := mustReview(t, c)
	v := review.View{Kind: review.ViewStaged}
	opts := review.DiffOptions{Context: 3}
	old := src.diffs[v].ETag
	type answer struct {
		vd  *review.ViewDiff
		err error
	}
	first := make(chan answer, 1)
	go func() {
		vd, err := c.h.Daemon().Source(r).Diff(context.Background(), v, opts)
		first <- answer{vd, err}
	}()
	// The daemon asks for the view; the fake client answers with the old
	// diff and reports a change in the same poll.
	var res daemon.PollResult
	for range 100 {
		if res = c.poll("[]", ""); len(res.Requests) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(res.Requests) != 1 {
		t.Fatalf("requests = %+v, want the view's", res.Requests)
	}
	answers := c.serve(res)
	c.poll(answers, `[{"type":"stack_changed","fingerprint":"`+strings.Repeat("c", 64)+`"}]`)
	a := <-first
	if a.err != nil || a.vd == nil || a.vd.ETag != old {
		t.Fatalf("the first answer = %+v (%v), want the diff the client sent", a.vd, a.err)
	}
	// The client's diff changes with its repository.
	changed := textDiff(v, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "after the edit"}})
	changed.ETag = `"after"`
	src.diffs[v] = changed
	var second *review.ViewDiff
	c.ask(func() {
		second, _ = c.h.Daemon().Source(r).Diff(context.Background(), v, opts)
	})
	if second == nil || second.ETag != `"after"` {
		t.Errorf("the view after the change = %v, want the client asked again and the new diff served", second)
	}
}
