package daemon_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
	h := llmvettest.Start(t, llmvettest.Options{PollWait: 20 * time.Millisecond})
	t.Cleanup(h.Stop)
	reg := register(t, h, h.Client, "main..")
	src := &fakeSource{stack: &review.Stack{Head: id('3'), Branch: "main", Commits: []review.Commit{{SHA: id('3'), Short: "3333333", Subject: "Subject"}}}, diffs: map[review.View]*review.ViewDiff{}, blobs: map[string][]byte{}}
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
