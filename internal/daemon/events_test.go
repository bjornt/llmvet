package daemon_test

import (
	"context"
	"encoding/json"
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

// TestCommitViewAnsweredWithEventIsCached: a commit view's answer that
// arrives in the poll carrying a stack_changed with a new fingerprint is
// cached: the second request doesn't reach the client, and a comment
// made with its ETag is accepted.
func TestCommitViewAnsweredWithEventIsCached(t *testing.T) {
	c, src := newFake(t)
	r := mustReview(t, c)
	v := review.View{Kind: review.ViewCommits, From: id('1'), To: id('3')}
	opts := review.DiffOptions{Context: 3}
	src.diffs[v] = textDiff(v, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "one"}})
	asks := countAsks(c)

	// The daemon asks for the view; the answer reaches it in the poll
	// that reports a new commit.
	first := make(chan *review.ViewDiff, 1)
	go func() {
		vd, _ := c.h.Daemon().Source(r).Diff(context.Background(), v, opts)
		first <- vd
	}()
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
	c.poll(c.serve(res), `[{"type":"stack_changed","fingerprint":"`+strings.Repeat("a", 64)+`"}]`)
	vd := <-first
	if vd == nil {
		t.Fatal("the first request got no answer")
	}
	if asks("diff") != 1 {
		t.Fatalf("the client was asked %d times, want 1", asks("diff"))
	}

	c.ask(func() { c.h.API("GET", "/api/reviews/"+c.id+"/view?v="+v.String(), "", nil) })
	if n := asks("diff"); n != 1 {
		t.Errorf("the client was asked %d times in all, want 1: the commit view is immutable", n)
	}
	// A comment on the view's line is accepted right away.
	var out map[string]any
	body := `{"view":"` + v.String() + `","etag":` + mustJSON(vd.ETag) + `,"path":"a.txt","side":"new","start_line":1,"end_line":1,"body":"Note."}`
	var rec *httptest.ResponseRecorder
	c.ask(func() { rec = c.h.API("POST", "/api/reviews/"+c.id+"/comments", body, &out) })
	if rec.Code != 201 {
		t.Errorf("a comment on the answered view: %d %s, want 201", rec.Code, rec.Body)
	}
}

// TestUncommittedViewAnsweredWithSignaturesEventIsCached: an uncommitted
// view's answer that arrives with a stack_changed whose fingerprint equals
// the last event's (the signatures were checked, nothing else changed) is
// cached: a comment with its ETag is accepted, and the stack is fetched
// again on the next request, moving stack_version.
func TestUncommittedViewAnsweredWithSignaturesEventIsCached(t *testing.T) {
	c, _ := newFake(t)
	r := mustReview(t, c)
	v := review.View{Kind: review.ViewStaged}
	opts := review.DiffOptions{Context: 3}
	asks := countAsks(c)
	same := `[{"type":"stack_changed","fingerprint":"` + strings.Repeat("b", 64) + `"}]`
	c.poll("[]", same)
	// A first stack fetch, so the next one can be seen to move the
	// version.
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	version := stackVersion(t, c)

	// The daemon asks for the emptied view; the answer arrives with the
	// signatures-only event.
	first := make(chan *review.ViewDiff, 1)
	go func() {
		vd, _ := c.h.Daemon().Source(r).Diff(context.Background(), v, opts)
		first <- vd
	}()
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
	c.poll(c.serve(res), same)
	vd := <-first
	if vd == nil {
		t.Fatal("the first request got no answer")
	}

	// The second request is answered from the cache: only the first
	// reached the client.
	c.ask(func() { c.h.API("GET", "/api/reviews/"+c.id+"/view?v="+v.String(), "", nil) })
	if n := asks("diff"); n != 1 {
		t.Errorf("the client was asked %d times in all, want 1", n)
	}
	var out map[string]any
	body := `{"view":"staged","etag":` + mustJSON(vd.ETag) + `,"path":"a.txt","side":"new","start_line":2,"end_line":2,"body":"Note."}`
	var rec *httptest.ResponseRecorder
	c.ask(func() { rec = c.h.API("POST", "/api/reviews/"+c.id+"/comments", body, &out) })
	if rec.Code != 201 {
		t.Errorf("a comment on the answered view: %d %s, want 201", rec.Code, rec.Body)
	}
	// The signatures are fetched with the next stack.
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	if got := stackVersion(t, c); got != version+1 {
		t.Errorf("stack_version = %d after the signatures-only event, want %d", got, version+1)
	}
}

// TestStackFetchedDuringSignaturesEventStaysDirty: a stack on its way when
// a signatures-only event arrives is stored, but the stack stays dirty and
// the next request asks the client.
func TestStackFetchedDuringSignaturesEventStaysDirty(t *testing.T) {
	c, _ := newFake(t)
	r := mustReview(t, c)
	asks := countAsks(c)
	same := `[{"type":"stack_changed","fingerprint":"` + strings.Repeat("c", 64) + `"}]`
	c.poll("[]", same)
	first := make(chan *review.Stack, 1)
	go func() {
		st, _ := c.h.Daemon().Source(r).Stack(context.Background())
		first <- st
	}()
	var res daemon.PollResult
	for range 100 {
		if res = c.poll("[]", ""); len(res.Requests) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The event arrives before the stack's answer.
	c.poll("[]", same)
	c.poll(c.serve(res), "")
	if st := <-first; st == nil {
		t.Fatal("the first stack request got no answer")
	}
	if n := asks("stack"); n != 1 {
		t.Fatalf("the client was asked %d times for the stack", n)
	}
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	if n := asks("stack"); n != 2 {
		t.Errorf("the client was asked %d times in all, want 2: the stack stays dirty", n)
	}
}

// TestEventMatchingHeldStackEmptiesViews: an event whose fingerprint is
// the one the fetched stack stored, but not the last event's, reports a
// change: the uncommitted views are dropped.
func TestEventMatchingHeldStackEmptiesViews(t *testing.T) {
	c, src := newFake(t)
	r := mustReview(t, c)
	v := review.View{Kind: review.ViewStaged}
	opts := review.DiffOptions{Context: 3}
	asks := countAsks(c)
	event := func(fp string) string {
		return `[{"type":"stack_changed","fingerprint":"` + fp + `"}]`
	}
	c.poll("[]", event(strings.Repeat("d", 64)))
	// The stack the client answers with carries another fingerprint,
	// which the daemon holds as the review's.
	held := strings.Repeat("e", 64)
	src.stack.Fingerprint = held
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Stack(context.Background()) })
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Diff(context.Background(), v, opts) })
	if asks("diff") != 1 {
		t.Fatalf("the client was asked %d times, want 1", asks("diff"))
	}

	// The event's fingerprint equals the held one, not the last event's.
	c.poll("[]", event(held))
	c.ask(func() { _, _ = c.h.Daemon().Source(r).Diff(context.Background(), v, opts) })
	if n := asks("diff"); n != 2 {
		t.Errorf("the client was asked %d times in all, want 2: the view was dropped", n)
	}
}

// countAsks makes the fake client count the requests it answers, by
// operation, and returns the counter.
func countAsks(c *fakeClient) func(op string) int {
	var mu sync.Mutex
	n := map[string]int{}
	c.hook = func(op string, req daemon.RequestWire) (json.RawMessage, *daemon.WireError) {
		mu.Lock()
		n[op]++
		mu.Unlock()
		raw, _ := json.Marshal(c.answer(op, req.Args))
		return raw, nil
	}
	return func(op string) int {
		mu.Lock()
		defer mu.Unlock()
		return n[op]
	}
}

// stackVersion is the summary's stack_version.
func stackVersion(t *testing.T, c *fakeClient) int {
	t.Helper()
	var s map[string]any
	c.h.API("GET", "/api/reviews/"+c.id, "", &s)
	if v, ok := s["stack_version"].(float64); ok {
		return int(v)
	}
	t.Fatalf("summary has no stack_version: %v", s)
	return 0
}

// TestSummaryCountsStackEvents: every stack_changed event the daemon gets
// is counted in the summary, a signatures-only one too, so the UI can
// fetch the stack again; the count survives a restart.
func TestSummaryCountsStackEvents(t *testing.T) {
	c, _ := newFake(t)
	count := func() int {
		t.Helper()
		var s map[string]any
		c.h.API("GET", "/api/reviews/"+c.id, "", &s)
		n, ok := s["stack_events"].(float64)
		if !ok {
			t.Fatalf("the summary has no stack_events: %v", s)
		}
		return int(n)
	}
	if got := count(); got != 0 {
		t.Fatalf("stack_events = %d before any event", got)
	}
	same := `[{"type":"stack_changed","fingerprint":"` + strings.Repeat("f", 64) + `"}]`
	c.poll("[]", same)
	c.poll("[]", same)
	if got := count(); got != 2 {
		t.Errorf("stack_events = %d after two events, want 2", got)
	}
	opts := llmvettest.Options{PollWait: 20 * time.Millisecond, DisconnectAfter: 300 * time.Millisecond}
	c.h.Restart(opts)
	c.h.Login()
	if got := count(); got != 2 {
		t.Errorf("stack_events = %d after a restart, want 2", got)
	}
}
