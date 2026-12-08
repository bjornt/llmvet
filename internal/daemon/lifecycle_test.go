package daemon_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/diff"
	"llmvet/internal/llmvettest"
	"llmvet/internal/review"
)

// TestDemoReviewStaysOpen: the --demo review has no client, so it never
// becomes disconnected, is never persisted, and its views serve.
func TestDemoReviewStaysOpen(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{DisconnectAfter: 50 * time.Millisecond})
	defer h.Stop()
	if err := h.Daemon().AddDemoReview(h.UI); err != nil {
		t.Fatal(err)
	}
	r, err := h.Daemon().Review("r_demo")
	if err != nil {
		t.Fatal(err)
	}
	// The janitor runs once a second: give it time to look at the review.
	time.Sleep(1300 * time.Millisecond)
	s := h.Daemon().Summary(r)
	if s.State != daemon.StateOpen || !s.ClientConnected || !s.Demo {
		t.Errorf("demo summary: state %s, connected %v, demo %v", s.State, s.ClientConnected, s.Demo)
	}
	src := h.Daemon().Source(r)
	vd, err := src.Diff(context.Background(), review.View{Kind: review.ViewStaged}, review.DiffOptions{Context: 3})
	if err != nil || len(vd.Files) == 0 {
		t.Fatalf("demo staged view: %v, %d files", err, len(vd.Files))
	}
	if vd.Stale {
		t.Error("demo view is marked stale")
	}
	if _, err := src.Stack(context.Background()); err != nil {
		t.Error(err)
	}
	// The demo review is never written: no review of its id is on disk.
	if _, err := os.Stat(filepath.Join(h.Dir, "reviews", "r_demo")); !os.IsNotExist(err) {
		t.Errorf("the demo review is on disk: %v", err)
	}
	var list []map[string]any
	h.API("GET", "/api/reviews", "", &list)
	found := false
	for _, r := range list {
		if r["id"] == "r_demo" {
			found = true
		}
	}
	if !found {
		t.Error("the demo review isn't listed")
	}
}

// TestRetention: a finished review leaves memory and disk once the
// retention passed; an open one stays.
func TestRetention(t *testing.T) {
	h := llmvettest.Start(t, llmvettest.Options{Retention: 200 * time.Millisecond})
	defer h.Stop()
	var reg registration
	h.ClientRequest("POST", "/v1/reviews", string(registerBody), &reg)
	h.API("POST", "/api/reviews/"+reg.ReviewID+"/finish", `{"decision":"discard"}`, nil)
	var open registration
	h.ClientRequest("POST", "/v1/reviews", string(registerBody), &open)
	// The janitor runs every second.
	for range 10 {
		var list []map[string]any
		h.API("GET", "/api/reviews", "", &list)
		gone, kept := true, false
		for _, r := range list {
			if r["id"] == reg.ReviewID {
				gone = false
			}
			if r["id"] == open.ReviewID {
				kept = true
			}
		}
		if gone && kept {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if _, err := h.Daemon().Review(reg.ReviewID); err == nil {
		t.Error("the finished review is still held after the retention")
	}
	if _, err := h.Daemon().Review(open.ReviewID); err != nil {
		t.Errorf("the open review was removed: %v", err)
	}
	if resp := h.RequestWith("GET", "/api/reviews/"+reg.ReviewID, "", map[string]string{"Cookie": h.Cookie()}, nil); resp.Code != http.StatusNotFound {
		t.Errorf("finished review answers %d, want 404", resp.Code)
	}
}

// TestStackChangedMarksOutdated: a stack_changed event whose new diff no
// longer shows a commented line sets the comment's outdated flag, bumps
// comments_version and is persisted.
func TestStackChangedMarksOutdated(t *testing.T) {
	c, src := newFake(t)
	v := review.View{Kind: review.ViewStaged}
	// The UI loads the view before commenting on it.
	c.ask(func() { c.h.API("GET", "/api/reviews/"+c.id+"/view?v=staged", "", nil) })
	// A comment on a.txt's added line 2, which the view shows.
	c.ask(func() {
		if rec := c.h.API("POST", "/api/reviews/"+c.id+"/comments", `{"view":"staged","etag":"\"fake:staged\"","body":"Why 2?","path":"a.txt","side":"new","start_line":2,"end_line":2}`, nil); rec.Code != 201 {
			t.Fatalf("comment: %d %s", rec.Code, rec.Body)
		}
	})
	var list []map[string]any
	c.h.API("GET", "/api/reviews/"+c.id+"/comments", "", &list)
	if len(list) != 1 || list[0]["outdated"] == true {
		t.Fatalf("comments before the change = %v", list)
	}
	summary := func() map[string]any {
		var s map[string]any
		c.h.API("GET", "/api/reviews/"+c.id, "", &s)
		return s
	}
	if summary()["comments_version"] != float64(1) {
		t.Fatalf("comments_version = %v, want 1", summary()["comments_version"])
	}
	// The working tree changes so a.txt has another blob on the new side.
	changed := textDiff(v, "a.txt", []diff.Line{{Type: "insert", New: new(1), Content: "one else"}})
	changed.Files[0].NewID = id('9')
	src.diffs[v] = changed
	if res := c.poll("[]", `[{"type":"stack_changed","fingerprint":"`+strings.Repeat("e", 64)+`"}]`); len(res.Requests) != 0 {
		c.poll(c.serve(res), "")
	}
	// The daemon works the flag out off the poll's way, asking the client
	// for the commented view: serve those asks until the flag is stored.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var s map[string]any
		c.h.API("GET", "/api/reviews/"+c.id, "", &s)
		if s["comments_version"] == float64(2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("comments_version = %v, want 2 after the change", s["comments_version"])
		}
		c.ask(func() { time.Sleep(10 * time.Millisecond) })
	}
	c.h.API("GET", "/api/reviews/"+c.id+"/comments", "", &list)
	if len(list) != 1 || list[0]["outdated"] != true {
		t.Fatalf("comments after the change = %v, want outdated", list)
	}
	// The flag is persisted: a restarted daemon serves it without the
	// client.
	opts := llmvettest.Options{PollWait: 20 * time.Millisecond, DisconnectAfter: 300 * time.Millisecond}
	c.h.Restart(opts)
	c.h.Login()
	c.h.API("GET", "/api/reviews/"+c.id+"/comments", "", &list)
	if len(list) != 1 || list[0]["outdated"] != true {
		t.Errorf("comments after a restart = %v, want outdated", list)
	}
}
