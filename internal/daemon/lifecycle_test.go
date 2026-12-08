package daemon_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"llmvet/internal/daemon"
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
