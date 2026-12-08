package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"llmvet/internal/client"
	"llmvet/internal/daemon"
	rev "llmvet/internal/review"
)

// fakeDaemon speaks just enough of the client protocol to count the
// stack_changed events a review's polls carry.
type fakeDaemon struct {
	t   *testing.T
	mu  sync.Mutex
	ids map[string]string // review id → key
	// fingerprints of the stack_changed events received, in order.
	events []string
	polls  int
	// decision ends every poll that arrives after it was set.
	decision chan *daemon.Decision
}

type decisionBody struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	JSON []byte `json:"json"`
}

func (d *fakeDaemon) handler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/reviews":
		var body struct {
			Protocol int `json:"protocol"`
			HashLen  int `json:"hash_len"`
			Scope    struct{ Requested string }
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Protocol != 1 {
			http.Error(w, "protocol", 400)
			return
		}
		d.mu.Lock()
		id := "r_" + body.Scope.Requested
		d.ids[id] = "k" + body.Scope.Requested
		d.mu.Unlock()
		writeJSONLoop(w, map[string]any{"review_id": id, "client_key": "k" + body.Scope.Requested, "url": "http://u/r/" + id})
	case r.Method == http.MethodPost && len(r.URL.Path) > 4 && r.URL.Path[len(r.URL.Path)-5:] == "/poll":
		id := r.URL.Path[len("/v1/reviews/") : len(r.URL.Path)-len("/poll")]
		d.mu.Lock()
		_, ok := d.ids[id]
		d.mu.Unlock()
		if !ok {
			http.Error(w, "unknown review", 404)
			return
		}
		var body struct {
			Events []struct {
				Type        string `json:"type"`
				Fingerprint string `json:"fingerprint"`
			} `json:"events"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		d.mu.Lock()
		for _, e := range body.Events {
			d.events = append(d.events, e.Fingerprint)
		}
		d.polls++
		dec := d.decision
		d.mu.Unlock()
		// Like the daemon, a poll with nothing to deliver waits a bit.
		if dec == nil {
			time.Sleep(20 * time.Millisecond)
		}
		out := map[string]any{"requests": []any{}}
		if dec != nil {
			out["decision"] = map[string]string{"kind": "discard"}
		}
		writeJSONLoop(w, out)
	default:
		http.Error(w, "not found", 404)
	}
}

func writeJSONLoop(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// countingSource is a Source whose fingerprint a test sets.
type countingSource struct {
	mu    sync.Mutex
	fp    string
	polls int
}

func (s *countingSource) Stack(context.Context) (*rev.Stack, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.polls++
	return &rev.Stack{Fingerprint: s.fp, Head: "e4f5a6b000000000000000000000000000000000", Commits: []rev.Commit{}}, nil
}
func (s *countingSource) History(context.Context, string, int) ([]rev.Commit, bool, error) {
	return nil, false, nil
}
func (s *countingSource) Diff(context.Context, rev.View, rev.DiffOptions) (*rev.ViewDiff, error) {
	return nil, errors.New("no diff")
}
func (s *countingSource) Blobs(context.Context, []string) (map[string][]byte, error) {
	return nil, nil
}
func (s *countingSource) set(fp string) {
	s.mu.Lock()
	s.fp = fp
	s.mu.Unlock()
}
func (s *countingSource) fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fp
}

// TestStackChangedEvents: a client tells the daemon once when the stack
// changes and never while it stays the same.
func TestStackChangedEvents(t *testing.T) {
	d := &fakeDaemon{t: t, ids: map[string]string{}}
	srv := httptest.NewServer(http.HandlerFunc(d.handler))
	defer srv.Close()
	src := &countingSource{fp: "one"}
	// NewSource lets the client run without a repository.
	started := make(chan struct{})
	go func() {
		close(started)
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := client.Start(ctx, client.Options{Server: srv.URL, Stderr: &syncWriter{}, FingerprintEvery: 20 * time.Millisecond,
		NewSource: func(context.Context, rev.Scope) (rev.Source, int, error) { return src, 40, nil }}, []string{"main.."})
	if err != nil {
		t.Fatal(err)
	}
	// The first check tells the daemon the fingerprint; an unchanged
	// repository then sends nothing over many ticks.
	time.Sleep(300 * time.Millisecond)
	d.mu.Lock()
	got := append([]string(nil), d.events...)
	d.mu.Unlock()
	if len(got) != 1 || got[0] != "one" {
		t.Errorf("events while the repository didn't change = %v, want the one initial fingerprint", got)
	}
	src.set("two")
	time.Sleep(300 * time.Millisecond)
	d.mu.Lock()
	got = append([]string(nil), d.events...)
	d.mu.Unlock()
	// Exactly one event carries the new fingerprint.
	if len(got) != 2 || got[1] != "two" {
		t.Errorf("events after a change = %v, want one with the new fingerprint", got)
	}
	// The client honours FingerprintEvery: the source was asked about
	// the stack far more often than once a second.
	src.mu.Lock()
	asked := src.polls
	src.mu.Unlock()
	if asked < 10 {
		t.Errorf("the source was asked %d times in 0.6 s at a 20 ms interval", asked)
	}
	// End the rev.
	d.mu.Lock()
	d.decision = make(chan *daemon.Decision, 1)
	d.decision <- &daemon.Decision{Kind: "discard"}
	d.mu.Unlock()
	res := s.Wait()
	if res.Err != nil || res.Decision == nil || res.Decision.Kind != "discard" {
		t.Fatalf("wait = %+v, %v", res.Decision, res.Err)
	}
}

type syncWriter struct{ mu sync.Mutex }

func (w *syncWriter) Write(p []byte) (int, error) { return len(p), nil }
