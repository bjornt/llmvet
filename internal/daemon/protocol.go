package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"llmvet/internal/review"
)

// The client protocol's path prefix and version.
const clientPath = "/v1/"

// clientHandler serves the client protocol on one listener, whose socket or
// tokens name the credential of every client connecting to it.
func (d *Daemon) clientHandler(ln net.Listener) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == clientPath+"login-code" && r.Method == http.MethodPost {
			d.handleLoginCode(w, r, ln)
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, clientPath+"reviews")
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		switch {
		case rest == "" && r.Method == http.MethodPost:
			d.handleRegister(w, r, ln)
		case strings.HasSuffix(rest, "/poll") && r.Method == http.MethodPost:
			d.handlePoll(w, r, ln, strings.TrimPrefix(strings.TrimSuffix(rest, "/poll"), "/"), false)
		case strings.HasSuffix(rest, "/attach") && r.Method == http.MethodPost:
			d.handlePoll(w, r, ln, strings.TrimPrefix(strings.TrimSuffix(rest, "/attach"), "/"), true)
		case strings.HasPrefix(rest, "/") && strings.Count(rest, "/") == 1 && r.Method == http.MethodDelete:
			d.handleAbort(w, r, strings.TrimPrefix(rest, "/"))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	})
}

// writeJSON answers a request with a JSON body.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

// readBody reads a request body of at most max bytes and decodes it
// strictly into v.
func readBody(w http.ResponseWriter, r *http.Request, max int64, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		}
		return err
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		http.Error(w, "invalid request body: trailing data", http.StatusBadRequest)
		return errors.New("trailing data")
	}
	return nil
}

// protocolVersion is the one protocol this daemon speaks.
const protocolVersion = 1

// registerBody is the body of POST /v1/reviews.
type registerBody struct {
	Protocol      int    `json:"protocol"`
	ClientVersion string `json:"client_version"`
	HostLabel     string `json:"host_label"`
	Repo          struct {
		Name     string `json:"name"`
		Toplevel string `json:"toplevel"`
	} `json:"repo"`
	Scope struct {
		Requested string `json:"requested"`
		BaseExpr  string `json:"base_expr"`
		TipExpr   string `json:"tip_expr"`
	} `json:"scope"`
	Title   string `json:"title"`
	HashLen int    `json:"hash_len"`
}

// registerResult answers a registration or an attach.
type registerResult struct {
	ReviewID  string       `json:"review_id"`
	ClientKey string       `json:"client_key"`
	URL       string       `json:"url"`
	Decision  *Decision    `json:"decision"`
	State     string       `json:"state"`
	Review    reviewClaims `json:"review"`
}

// reviewClaims tells a reattaching client what it registered, so it can
// open the right repository and answer requests.
type reviewClaims struct {
	Repo    RepoInfo    `json:"repo"`
	Scope   reviewScope `json:"scope"`
	HashLen int         `json:"hash_len"`
	Title   string      `json:"title"`
}

type reviewScope struct {
	Requested string `json:"requested"`
	BaseExpr  string `json:"base_expr"`
	TipExpr   string `json:"tip_expr"`
}

// handleRegister opens a review for a client.
func (d *Daemon) handleRegister(w http.ResponseWriter, r *http.Request, ln net.Listener) {
	cred, ok := d.authenticate(w, r, ln)
	if !ok {
		return
	}
	var body registerBody
	if readBody(w, r, MaxRegisterBody, &body) != nil {
		return
	}
	if body.Protocol != protocolVersion {
		http.Error(w, fmt.Sprintf("protocol %d unsupported", body.Protocol), http.StatusBadRequest)
		return
	}
	if body.HashLen != 40 && body.HashLen != 64 {
		http.Error(w, "hash_len must be 40 or 64", http.StatusBadRequest)
		return
	}
	for name, s := range map[string]string{
		"client_version": body.ClientVersion, "repo.name": body.Repo.Name,
		"repo.toplevel": body.Repo.Toplevel, "scope.requested": body.Scope.Requested,
		"scope.base_expr": body.Scope.BaseExpr, "scope.tip_expr": body.Scope.TipExpr, "title": body.Title,
	} {
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 1024 {
			http.Error(w, name+" is too long or not UTF-8", http.StatusBadRequest)
			return
		}
	}
	if !utf8.ValidString(body.HostLabel) || utf8.RuneCountInString(body.HostLabel) > MaxHostLabel {
		http.Error(w, "host_label is too long or not UTF-8", http.StatusBadRequest)
		return
	}

	key, err := randomHex(32)
	if err != nil {
		http.Error(w, "random failure", http.StatusInternalServerError)
		return
	}
	id, err := newID('r')
	if err != nil {
		http.Error(w, "random failure", http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	open := 0
	for _, rv := range d.reviews {
		if rv.CredentialID == cred.ID && (rv.State == StateOpen || rv.State == StateDisconnected) {
			open++
		}
	}
	if open >= MaxOpenPerCredential {
		d.mu.Unlock()
		http.Error(w, fmt.Sprintf("too many open reviews (limit %d)", MaxOpenPerCredential), http.StatusTooManyRequests)
		return
	}
	now := time.Now()
	rv := &Review{
		ID: id, URL: d.URL() + "/r/" + id, Title: body.Title, CredentialID: cred.ID, CredentialName: cred.Name,
		Trusted: cred.Trusted, ClientVersion: body.ClientVersion, HostLabel: body.HostLabel,
		Repo:  RepoInfo{Name: body.Repo.Name, Toplevel: body.Repo.Toplevel},
		Scope: review.Scope(body.Scope), HashLen: body.HashLen, State: StateOpen,
		Created: now, Updated: now, lastPoll: now, keyHash: hashKey(key),
	}
	rv.init(body.HashLen)
	rv.src.storage = d.store
	d.reviews[id] = rv
	d.persist(rv)
	result := registerResult{ReviewID: id, ClientKey: key, URL: rv.URL, State: rv.State,
		Review: reviewClaims{Repo: rv.Repo, Scope: body.Scope, HashLen: body.HashLen, Title: rv.Title}}
	d.mu.Unlock()
	writeJSON(w, http.StatusCreated, result)
}

// handlePoll delivers answers and events, then hands the client its
// requests and decision, waiting up to PollWait when there is nothing
// yet. attach reattaches a client to its review with a new key.
func (d *Daemon) handlePoll(w http.ResponseWriter, r *http.Request, ln net.Listener, id string, attach bool) {
	if attach {
		d.handleAttach(w, r, ln, id)
		return
	}
	var body pollBody
	if readBody(w, r, MaxPollBody, &body) != nil {
		return
	}
	key, ok := bearerKey(r)
	if !ok {
		http.Error(w, "missing client key", http.StatusUnauthorized)
		return
	}
	d.mu.Lock()
	rv := d.reviews[id]
	if rv == nil || !rv.keyOK(key) {
		d.mu.Unlock()
		http.Error(w, "unknown review", http.StatusNotFound)
		return
	}
	d.deliverLocked(rv, &body)
	reqs, dec := rv.takeDeliverable()
	// A poll that carried answers or an event is answered at once, like
	// one that acknowledges a decision: the client won't cut it off to
	// make room for the next event, so it would wait a whole poll.
	if len(reqs) == 0 && dec == nil && !body.Ack && len(body.Responses) == 0 && len(body.Events) == 0 {
		ch := rv.addWaiter()
		d.mu.Unlock()
		select {
		case <-ch:
		case <-time.After(d.pollWait()):
		case <-r.Context().Done():
		}
		d.mu.Lock()
		rv.removeWaiter(ch)
		if rv := d.reviews[id]; rv != nil {
			rv.lastPoll = time.Now()
			reqs, dec = rv.takeDeliverable()
		}
	}
	d.mu.Unlock()
	writeJSON(w, http.StatusOK, PollResult{Requests: reqs, Decision: dec})
}

// handleAttach lets the credential that registered a review reconnect to
// it with a new key; the old key stops working. A finished review
// returns its decision at once.
func (d *Daemon) handleAttach(w http.ResponseWriter, r *http.Request, ln net.Listener, id string) {
	cred, ok := d.authenticate(w, r, ln)
	if !ok {
		return
	}
	key, err := randomHex(32)
	if err != nil {
		http.Error(w, "random failure", http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rv := d.reviews[id]
	// Another credential can't take over a review, and learns nothing
	// about it: the same answer as for an unknown review.
	if rv == nil || rv.Demo || rv.CredentialID != cred.ID {
		http.Error(w, "unknown review", http.StatusNotFound)
		return
	}
	rv.keyHash = hashKey(key)
	rv.lastPoll = time.Now()
	if rv.State == StateDisconnected {
		rv.State = StateOpen
	}
	d.persist(rv)
	writeJSON(w, http.StatusOK, registerResult{ReviewID: rv.ID, ClientKey: key, URL: rv.URL, State: rv.State,
		Decision: rv.Decision,
		Review:   reviewClaims{Repo: rv.Repo, Scope: reviewScope{Requested: rv.Scope.Requested, BaseExpr: rv.Scope.BaseExpr, TipExpr: rv.Scope.TipExpr}, HashLen: rv.HashLen, Title: rv.Title}})
}

// handleAbort marks a review aborted: the client was interrupted.
func (d *Daemon) handleAbort(w http.ResponseWriter, r *http.Request, id string) {
	key, ok := bearerKey(r)
	if !ok {
		http.Error(w, "missing client key", http.StatusUnauthorized)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rv := d.reviews[id]
	if rv == nil || !rv.keyOK(key) {
		http.Error(w, "unknown review", http.StatusNotFound)
		return
	}
	if rv.State == StateOpen || rv.State == StateDisconnected {
		rv.State = StateAborted
		rv.Decision = d.discardDecision(rv)
		rv.Finished, rv.Updated = time.Now(), time.Now()
		rv.notify()
		d.persist(rv)
	}
	w.WriteHeader(http.StatusNoContent)
}

// bearerKey reads the client key of a request.
func bearerKey(r *http.Request) (string, bool) {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) <= len(prefix) || auth[:len(prefix)] != prefix {
		return "", false
	}
	return auth[len(prefix):], true
}

// authenticate names the credential a client connection carries: the
// socket it connected to, or the token it presents on TCP. A request
// without one is refused before anything is read from it.
func (d *Daemon) authenticate(w http.ResponseWriter, r *http.Request, ln net.Listener) (credential, bool) {
	cred, err := d.credential(r, ln)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="llmvet"`)
		http.Error(w, "unauthorized: "+err.Error(), http.StatusForbidden)
		return credential{}, false
	}
	return cred, true
}

// deliverLocked applies a poll's answers and events to a review. The caller
// holds d.mu.
func (d *Daemon) deliverLocked(rv *Review, body *pollBody) {
	now := time.Now()
	rv.lastPoll = now
	if rv.State == StateDisconnected {
		rv.State = StateOpen
	}
	for i := range body.Responses {
		res := &body.Responses[i]
		req := rv.requests[res.ID]
		if req == nil {
			continue
		}
		delete(rv.requests, res.ID)
		switch {
		case res.Error != nil:
			req.err = res.Error
		case len(res.Result) > 0:
			req.result = res.Result
		default:
			req.err = &WireError{Code: "invalid_response", Message: "neither result nor error"}
		}
		if !req.abandoned {
			close(req.done)
		}
	}
	for i := range body.Events {
		if ev := &body.Events[i]; ev.Type == "stack_changed" {
			// The event reports a change of the repository's content
			// when its fingerprint differs from the last event's.
			// Not from the review's held fingerprint: the fetched
			// stack overwrites that, so the event for a commit would
			// match it. A record from before this field was kept
			// has none: its first event is taken to report a change.
			changed := rv.eventFingerprint == "" || ev.Fingerprint != rv.eventFingerprint
			rv.eventFingerprint = cut(ev.Fingerprint, 128)
			rv.Fingerprint = rv.eventFingerprint
			// Every event makes the stack dirty, so the checked
			// signatures are fetched; only a change of content drops
			// the views that can change.
			rv.stackDirty = true
			rv.stackGen++
			rv.StackEvents++
			if changed {
				rv.viewGen++
				rv.src.invalidateUncommitted()
			}
			rv.bump()
			d.persist(rv)
			if changed {
				// The change may have made comments outdated or
				// current again: work it out and store it, off the
				// poll's way.
				go d.refreshOutdated(context.Background(), d.Source(rv), rv, nil)
			}
		}
	}
	if body.Ack && rv.Decision != nil && !rv.Delivered {
		rv.Delivered, rv.Updated = true, now
		d.persist(rv)
	}
}

// takeDeliverable hands the pending requests to the client. The caller holds
// d.mu.
func (rv *Review) takeDeliverable() ([]RequestWire, *Decision) {
	var out []RequestWire
	for _, req := range rv.pending {
		if req.abandoned {
			continue
		}
		req.delivered = true
		out = append(out, RequestWire{ID: req.ID, Op: req.Op, Args: req.Args})
	}
	rv.pending = rv.pending[:0]
	if rv.Decision != nil && rv.Delivered {
		// An acknowledged decision is history; a reattaching client
		// gets it from attach.
		return out, nil
	}
	return out, rv.Decision
}

// pollBody is the body of POST /v1/reviews/{id}/poll.
type pollBody struct {
	Responses []struct {
		ID     int64           `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *WireError      `json:"error"`
	} `json:"responses"`
	Events []struct {
		Type        string `json:"type"`
		Fingerprint string `json:"fingerprint"`
	} `json:"events"`
	Ack bool `json:"ack"`
}

// PollResult is the answer to a poll.
type PollResult struct {
	Requests []RequestWire `json:"requests"`
	Decision *Decision     `json:"decision"`
}

type RequestWire struct {
	ID   int64           `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

// handleLoginCode issues a one-time login code to `llmvet open`, which
// runs on the host: only a trusted credential may ask for one.
func (d *Daemon) handleLoginCode(w http.ResponseWriter, r *http.Request, ln net.Listener) {
	cred, ok := d.authenticate(w, r, ln)
	if !ok || !cred.Trusted {
		http.Error(w, "forbidden: login codes need a trusted credential", http.StatusForbidden)
		return
	}
	code, err := randomHex(16)
	if err != nil {
		http.Error(w, "random failure", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	d.mu.Lock()
	for c, exp := range d.loginCodes {
		if now.After(exp) {
			delete(d.loginCodes, c)
		}
	}
	d.loginCodes[code] = now.Add(LoginCodeTTL)
	d.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}{Code: code, URL: d.URL()})
}

// LoginCode redeems a one-time login code: the UI posts it, the daemon
// answers with a session cookie.
func (d *Daemon) LoginCode(code string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	exp, ok := d.loginCodes[code]
	if !ok {
		return "", false
	}
	delete(d.loginCodes, code)
	if time.Now().After(exp) {
		return "", false
	}
	s, err := d.session()
	if err != nil {
		return "", false
	}
	return s, true
}

// SessionOK reports whether a session cookie was issued by this daemon.
func (d *Daemon) SessionOK(value string) bool { return d.sessionOK(value) }
