package client

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/review"
)

// conn is one client's connection to its review.
type conn struct {
	api     *api
	id, key string
	src     review.Source
	stderr  io.Writer
	hashLen int

	mu        sync.Mutex
	sent      string     // the fingerprint the daemon last heard
	pending   string     // a fingerprint the daemon hasn't heard, or one to send again with force
	force     bool       // pending equals sent but the stack's content changed
	responses []response // answers the next poll carries
	pollCtx   context.CancelFunc
	lastErr   string
	// done is closed when the loop ends: nothing reports to stderr after it.
	done chan struct{}
	// every is how often the stack is checked for a change.
	every time.Duration
	// pollCarriesData: the outstanding poll carries answers or an event,
	// which would be lost if it were cut off.
	pollCarriesData bool
}

// wakeUp ends the outstanding poll, so the next one leaves at once.
func (c *conn) wakeUp() {
	c.mu.Lock()
	cancel, carries := c.pollCtx, c.pollCarriesData
	c.mu.Unlock()
	// A poll that carries answers or an event is left to finish: the
	// daemon may not have read its body yet. The event follows on the
	// next poll.
	if cancel != nil && !carries {
		cancel()
	}
}

// report prints an error once per distinct message.
func (c *conn) report(err error) {
	select {
	case <-c.done:
		return
	default:
	}
	c.mu.Lock()
	msg := err.Error()
	again := msg == c.lastErr
	c.lastErr = msg
	c.mu.Unlock()
	if !again {
		fmt.Fprintf(c.stderr, "llmvet: checking the repository: %v\n", err)
	}
}

// watchStack checks every FingerprintEvery whether the stack changed and
// queues an event for the daemon.
func (c *conn) watchStack(ctx context.Context, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			st, err := c.src.Stack(ctx)
			if err != nil {
				c.report(err)
				continue
			}
			c.mu.Lock()
			// Only a change the daemon hasn't heard ends a poll; an
			// event already queued or sent waits for the next one.
			changed := st.Fingerprint != c.sent && st.Fingerprint != c.pending
			c.pending = st.Fingerprint
			c.mu.Unlock()
			if changed {
				c.wakeUp()
			}
		}
	}
}

// stackChanged queues an event although the fingerprint is unchanged: the
// stack's content did (signature checks finished).
func (c *conn) stackChanged(fingerprint string) {
	c.mu.Lock()
	c.pending, c.force = fingerprint, true
	c.mu.Unlock()
	c.wakeUp()
}

// loop polls until a decision arrives, reconnecting while the daemon is
// away, and gives up after retryFor. It returns no decision when ctx ends.
func (c *conn) loop(ctx context.Context, retryFor time.Duration) (*daemon.Decision, error) {
	defer close(c.done)
	go c.watchStack(ctx, c.every)
	lost := false
	var until time.Time
	for {
		dec, err := c.pollOnce(ctx)
		switch {
		case err == nil:
			lost = false
			if dec != nil {
				return dec, nil
			}
		case ctx.Err() != nil:
			return nil, nil
		case errors.Is(err, context.Canceled):
			// The poll was ended to leave room for an event.
		case errors.Is(err, ErrUnknownReview), isRefused(err):
			return nil, err
		default:
			if !lost {
				fmt.Fprintln(c.stderr, "llmvet: lost connection to the service, retrying")
				lost = true
				until = time.Now().Add(retryFor)
			}
			if time.Now().After(until) {
				return nil, fmt.Errorf("no answer from the service for %s: %w", retryFor, err)
			}
			select {
			case <-ctx.Done():
				return nil, nil
			case <-time.After(RetryEvery):
			}
		}
	}
}

// isRefused reports an error the daemon chose; retrying won't help.
func isRefused(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status < 500
}

// pollOnce sends the answers and events queued, waits for the daemon's
// requests or decision, answers the requests and returns the decision.
func (c *conn) pollOnce(ctx context.Context) (*daemon.Decision, error) {
	c.mu.Lock()
	body := pollBody{Responses: c.responses}
	c.responses = nil
	if c.pending != "" && (c.pending != c.sent || c.force) {
		body.Events = append(body.Events, event{Type: "stack_changed", Fingerprint: c.pending})
	}
	sent, pending, force := c.sent, c.pending, c.force
	c.pending, c.force = "", false
	// The event leaves with this poll, cancelled or not: the daemon
	// reads the body first.
	if len(body.Events) > 0 {
		c.sent = body.Events[len(body.Events)-1].Fingerprint
	}
	pctx, cancel := context.WithCancel(ctx)
	c.pollCtx = cancel
	c.pollCarriesData = len(body.Responses) > 0 || len(body.Events) > 0
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		c.pollCtx, c.pollCarriesData = nil, false
		c.mu.Unlock()
	}()

	res, err := c.api.poll(pctx, c.id, c.key, body)
	if err != nil {
		// Nothing was delivered: the answers and the event wait for the
		// next poll. A poll this client ended itself to make room for
		// an event was read by the daemon first, so its body is spent.
		if (len(body.Responses) > 0 || len(body.Events) > 0) && !errors.Is(err, context.Canceled) {
			c.mu.Lock()
			c.responses = append(body.Responses, c.responses...)
			c.sent, c.pending, c.force = sent, pending, force
			c.mu.Unlock()
		}
		return nil, err
	}
	var next []response
	for _, req := range res.Requests {
		next = append(next, c.answer(ctx, req))
	}
	c.mu.Lock()
	c.responses = append(c.responses, next...)
	c.mu.Unlock()
	return res.Decision, nil
}

// answer runs one operation against the repository.
func (c *conn) answer(ctx context.Context, req requestWire) response {
	resp := response{ID: req.ID}
	result, err := c.run(ctx, req)
	switch {
	case err == nil:
		resp.Result = result
	case errors.Is(err, context.Canceled):
		resp.Error = &daemon.WireError{Code: "cancelled", Message: "the client was interrupted"}
	case notFound(err):
		resp.Error = &daemon.WireError{Code: "not_found", Message: err.Error()}
	default:
		resp.Error = &daemon.WireError{Code: "source_error", Message: err.Error()}
	}
	return resp
}

// notFound reports an error that says the thing asked for doesn't exist
// in the repository.
func notFound(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "unknown revision") || strings.Contains(msg, "not a first-parent ancestor") ||
		strings.Contains(msg, "not found") || strings.Contains(msg, "unknown commit")
}

func (c *conn) run(ctx context.Context, req requestWire) (json.RawMessage, error) {
	switch req.Op {
	case "stack":
		st, err := c.src.Stack(ctx)
		if err != nil {
			return nil, err
		}
		// The answer is encoded before the signature check runs: the
		// check changes the stack.
		raw, err := json.Marshal(struct {
			Stack *review.Stack `json:"stack"`
		}{Stack: st})
		if err != nil {
			return nil, err
		}
		// Signatures are checked in the background: they are slow, and
		// the UI shows them as pending until the check finishes.
		go c.checkSignatures(ctx, st)
		return raw, nil
	case "history":
		var args struct {
			Before string `json:"before"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return nil, err
		}
		commits, more, err := c.src.History(ctx, args.Before, args.Limit)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Commits []review.Commit `json:"commits"`
			More    bool            `json:"more"`
		}{Commits: commits, More: more})
	case "diff":
		var args struct {
			View       string `json:"view"`
			Context    int    `json:"context"`
			Whitespace string `json:"whitespace"`
		}
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return nil, err
		}
		v, err := review.ParseView(args.View, c.hashLen)
		if err != nil {
			return nil, err
		}
		vd, err := c.src.Diff(ctx, v, review.DiffOptions{Context: args.Context, Whitespace: args.Whitespace})
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Diff *review.ViewDiff `json:"diff"`
		}{Diff: vd})
	case "blobs":
		var args struct {
			IDs []string `json:"ids"`
		}
		if err := json.Unmarshal(req.Args, &args); err != nil {
			return nil, err
		}
		blobs, err := c.src.Blobs(ctx, args.IDs)
		if err != nil {
			return nil, err
		}
		enc := make(map[string]string, len(blobs))
		for id, b := range blobs {
			enc[id] = base64.StdEncoding.EncodeToString(b)
		}
		return json.Marshal(struct {
			Blobs map[string]string `json:"blobs"`
		}{Blobs: enc})
	}
	return nil, fmt.Errorf("unknown operation %q", strconv.Quote(req.Op))
}

// checkSignatures checks a stack's signatures and tells the daemon to
// fetch the stack again when they are in.
func (c *conn) checkSignatures(ctx context.Context, st *review.Stack) {
	g, ok := c.src.(*review.GitSource)
	if !ok {
		return
	}
	pending := 0
	for _, c := range st.Commits {
		if c.Signature.Status == review.SigPending {
			pending++
		}
	}
	if err := g.CheckSignatures(context.WithoutCancel(ctx), st); err != nil {
		c.report(err)
	}
	still := 0
	for _, cm := range st.Commits {
		if cm.Signature.Status == review.SigPending {
			still++
		}
	}
	// Only checks that finished change what the UI shows; a stack whose
	// checks are still running doesn't end a poll.
	if still < pending {
		c.stackChanged(st.Fingerprint)
	}
}

// abort tells the daemon the client was interrupted.
func (c *conn) abort(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return c.api.abort(ctx, c.id, c.key)
}

// ack tells the daemon the decision reached the agent.
func ack(ctx context.Context, a *api, id, key string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = a.poll(ctx, id, key, pollBody{Ack: true})
}
