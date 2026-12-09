package daemon

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"llmvet/internal/review"
)

// maxBlobBytes is the largest blob a client may send and the daemon keeps.
const maxBlobBytes = 1 << 20

// Review states.
const (
	StateOpen         = "open"
	StateDisconnected = "disconnected"
	StateFinished     = "finished"
	StateAborted      = "aborted"
)

// Decision is what the reviewer decided, as the client receives it.
type Decision struct {
	Kind string          `json:"kind"` // submit, approve or discard
	Text string          `json:"text"`
	JSON json.RawMessage `json:"json"`
}

// RepoInfo is what the client reported about its repository, as a claim.
type RepoInfo struct {
	Name     string `json:"name"`
	Toplevel string `json:"toplevel"`
	Branch   string `json:"branch,omitempty"`
}

// Review is one review, with everything the daemon keeps about it. Its
// fields are guarded by the daemon's mutex.
type Review struct {
	ID    string
	URL   string
	Demo  bool // the in-memory demo review; never persisted
	Title string

	CredentialID   string
	CredentialName string
	Trusted        bool

	ClientVersion string
	HostLabel     string
	Repo          RepoInfo
	Scope         review.Scope
	HashLen       int

	State     string
	finishing bool // comments are closed while the decision is built
	Decision  *Decision
	Delivered bool // the client acknowledged the decision
	Created   time.Time
	Updated   time.Time
	Finished  time.Time

	Fingerprint  string
	StackVersion int
	// StackEvents counts the stack_changed events the daemon has got; the
	// UI fetches the stack again whenever it moves.
	StackEvents int

	stackDirty bool
	stackGen   int // bumped by every reported change: the stack's guard
	viewGen    int // bumped by a reported change of content: the uncommitted views' guard
	// eventFingerprint is the fingerprint of the last stack_changed event
	// the daemon got; "" until the first one.
	eventFingerprint string
	Stack            *review.Stack

	Comments        []*Comment
	CommentsVersion int
	commentsDirty   bool

	keyHash     string // SHA-256 of the current client key
	lastPoll    time.Time
	nextRequest int64
	pending     []*request
	requests    map[int64]*request
	waiters     map[chan struct{}]bool

	src *cache
	// local answers a review the daemon holds itself (the demo).
	local review.Source
}

// Summary is a review as the UI's polling sees it.
type Summary struct {
	ID                string    `json:"id"`
	URL               string    `json:"url"`
	Title             string    `json:"title,omitempty"`
	Demo              bool      `json:"demo,omitempty"`
	Repo              RepoInfo  `json:"repo"`
	Scope             ScopeInfo `json:"scope"`
	HostLabel         string    `json:"host_label"`
	Credential        string    `json:"credential"`
	Trusted           bool      `json:"trusted"`
	State             string    `json:"state"`
	ClientConnected   bool      `json:"client_connected"`
	DecisionDelivered bool      `json:"decision_delivered,omitempty"`
	DecisionKind      string    `json:"decision_kind,omitempty"`
	Fingerprint       string    `json:"fingerprint,omitempty"`
	StackVersion      int       `json:"stack_version"`
	StackEvents       int       `json:"stack_events"`
	CommentsVersion   int       `json:"comments_version"`
	Comments          int       `json:"comments"`
	Created           time.Time `json:"created"`
	Updated           time.Time `json:"updated"`
	Finished          time.Time `json:"finished,omitzero"`
	Head              string    `json:"head,omitempty"`
	Branch            string    `json:"branch,omitempty"`
}

// ScopeInfo is the scope as the UI shows it: what was typed, and what it
// resolved to in the latest stack.
type ScopeInfo struct {
	Requested string `json:"requested"`
	BaseExpr  string `json:"base_expr,omitempty"`
	TipExpr   string `json:"tip_expr,omitempty"`
	Base      string `json:"base,omitempty"`
	Head      string `json:"head,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

func (d *Daemon) summaryOf(r *Review) Summary {
	s := Summary{
		ID: r.ID, URL: r.URL, Title: r.Title, Demo: r.Demo, Repo: r.Repo,
		HostLabel: r.HostLabel, Credential: r.CredentialName, Trusted: r.Trusted,
		State: r.State, Created: r.Created, Updated: r.Updated, Finished: r.Finished,
		Fingerprint: r.Fingerprint, StackVersion: r.StackVersion, StackEvents: r.StackEvents, CommentsVersion: r.CommentsVersion,
		Comments: len(r.Comments),
	}
	s.Scope = r.scopeInfo()
	if r.Stack != nil {
		s.Head = r.Stack.Head
	}
	if r.Decision != nil {
		s.DecisionKind, s.DecisionDelivered = r.Decision.Kind, r.Delivered
	}
	s.ClientConnected = r.connected(time.Now(), d.disconnectAfter())
	return s
}

func (r *Review) scopeInfo() ScopeInfo {
	s := ScopeInfo{Requested: r.Scope.Requested, BaseExpr: r.Scope.BaseExpr, TipExpr: r.Scope.TipExpr}
	if r.Stack != nil {
		s.Head, s.Branch = r.Stack.Head, r.Stack.Branch
		if r.Stack.Base != nil {
			s.Base = r.Stack.Base.SHA
		}
	}
	return s
}

// record is a review as persisted: what a restart needs and nothing that
// is rederived (caches, liveness).
type record struct {
	ID               string        `json:"id"`
	Title            string        `json:"title,omitempty"`
	CredentialID     string        `json:"credential_id"`
	CredentialName   string        `json:"credential_name"`
	Trusted          bool          `json:"trusted"`
	ClientVersion    string        `json:"client_version"`
	HostLabel        string        `json:"host_label"`
	Repo             RepoInfo      `json:"repo"`
	Scope            review.Scope  `json:"scope"`
	HashLen          int           `json:"hash_len"`
	State            string        `json:"state"`
	Decision         *Decision     `json:"decision,omitempty"`
	Delivered        bool          `json:"delivered,omitempty"`
	Created          time.Time     `json:"created"`
	Updated          time.Time     `json:"updated"`
	Finished         time.Time     `json:"finished,omitzero"`
	Fingerprint      string        `json:"fingerprint"`
	EventFingerprint string        `json:"event_fingerprint,omitempty"`
	StackVersion     int           `json:"stack_version"`
	StackEvents      int           `json:"stack_events"`
	Stack            *review.Stack `json:"stack,omitempty"`
	Comments         []*Comment    `json:"comments"`
	CommentsVersion  int           `json:"comments_version"`
	KeyHash          string        `json:"key_hash"`
	Pinned           []string      `json:"pinned,omitempty"`
}

func (r *Review) record() record {
	return record{
		ID: r.ID, Title: r.Title, CredentialID: r.CredentialID, CredentialName: r.CredentialName, Trusted: r.Trusted,
		ClientVersion: r.ClientVersion, HostLabel: r.HostLabel, Repo: r.Repo, Scope: r.Scope, HashLen: r.HashLen,
		State: r.State, Decision: r.Decision, Delivered: r.Delivered, Created: r.Created, Updated: r.Updated,
		Finished: r.Finished, Fingerprint: r.Fingerprint, EventFingerprint: r.eventFingerprint, StackVersion: r.StackVersion, StackEvents: r.StackEvents, Stack: r.Stack,
		Comments: r.Comments, CommentsVersion: r.CommentsVersion, KeyHash: r.keyHash, Pinned: r.src.pinnedIDs(),
	}
}

func (r *Review) fromRecord(rec *record) {
	r.ID = rec.ID
	r.Title = rec.Title
	r.CredentialID = rec.CredentialID
	r.CredentialName = rec.CredentialName
	r.Trusted = rec.Trusted
	r.ClientVersion = rec.ClientVersion
	r.HostLabel = rec.HostLabel
	r.Repo = rec.Repo
	r.Scope = rec.Scope
	r.HashLen = rec.HashLen
	r.State = rec.State
	r.Decision = rec.Decision
	r.Delivered = rec.Delivered
	r.Created = rec.Created
	r.Updated = rec.Updated
	r.Finished = rec.Finished
	r.Fingerprint = rec.Fingerprint
	r.eventFingerprint = rec.EventFingerprint
	r.StackVersion, r.StackEvents = rec.StackVersion, rec.StackEvents
	r.Stack = rec.Stack
	r.Comments = rec.Comments
	r.CommentsVersion = rec.CommentsVersion
	r.keyHash = rec.KeyHash
	r.requests = map[int64]*request{}
	r.waiters = map[chan struct{}]bool{}
	r.src = newCache(rec.HashLen, rec.Pinned)
	r.src.review = r.ID
}

func (r *Review) init(hashLen int) {
	r.requests = map[int64]*request{}
	r.waiters = map[chan struct{}]bool{}
	r.src = newCache(hashLen, nil)
	r.src.review = r.ID
}

// connected reports whether the client is polling.
func (r *Review) connected(now time.Time, after time.Duration) bool {
	if r.local != nil {
		return true
	}
	return r.State == StateOpen && now.Sub(r.lastPoll) < after
}

// request is one operation the daemon asked the review's client.
type request struct {
	ID   int64           `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`

	// delivered reports whether a poll has handed the request to the client.
	delivered bool
	// done is closed with the answer, in result or err.
	done      chan struct{}
	result    json.RawMessage
	err       *WireError
	abandoned bool // the asker gave up; a late answer is dropped
}

// waiter channel: closed when the review changes in a way a poll waits for.
func (r *Review) notify() {
	for ch := range r.waiters {
		close(ch)
	}
	r.waiters = map[chan struct{}]bool{}
}

func (r *Review) addWaiter() chan struct{} {
	ch := make(chan struct{})
	r.waiters[ch] = true
	return ch
}

// removeWaiter drops a waiter that is no longer waiting.
func (r *Review) removeWaiter(ch chan struct{}) {
	if _, ok := r.waiters[ch]; ok {
		delete(r.waiters, ch)
		close(ch)
	}
}

func (r *Review) bump() {
	r.Updated = time.Now()
}

// hashKey is what the daemon keeps of a client key.
func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// keyOK reports whether key is the review's current client key.
func (r *Review) keyOK(key string) bool {
	want, err := hex.DecodeString(r.keyHash)
	if err != nil {
		return false
	}
	got := sha256.Sum256([]byte(key))
	return hmacEqual(want, got[:])
}

func hmacEqual(a, b []byte) bool { return subtle.ConstantTimeCompare(a, b) == 1 }

// Review-level errors.
var (
	ErrNotFound           = errors.New("unknown review")
	ErrForbidden          = errors.New("forbidden")
	ErrClientDisconnected = errors.New("client disconnected")
	ErrRequestTimeout     = errors.New("the client did not answer in time")
)

// WireError is an error in the client protocol, on either side.
type WireError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *WireError) Error() string { return e.Code + ": " + e.Message }

// ask sends one operation to the review's client and waits for its answer.
// out receives the decoded result.
func (d *Daemon) ask(ctx context.Context, r *Review, op string, args any, out any) error {
	raw, err := d.askRaw(ctx, r, op, args)
	if err != nil {
		return err
	}
	if err := strictDecode(raw, &out); err != nil {
		return &WireError{Code: "invalid_response", Message: err.Error()}
	}
	return nil
}

func (d *Daemon) askRaw(ctx context.Context, r *Review, op string, args any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, d.requestTimeout())
	defer cancel()
	enc, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	// Only a client that is polling can answer; the check comes after
	// the lock so a poll that just reconnected is seen.
	if r.State != StateOpen {
		d.mu.Unlock()
		return nil, ErrClientDisconnected
	}
	r.nextRequest++
	req := &request{ID: r.nextRequest, Op: op, Args: enc, done: make(chan struct{})}
	r.requests[req.ID] = req
	r.pending = append(r.pending, req)
	r.notify()
	d.mu.Unlock()
	select {
	case <-req.done:
		if req.err != nil {
			return nil, req.err
		}
		return req.result, nil
	case <-ctx.Done():
		d.mu.Lock()
		delete(r.requests, req.ID)
		req.abandoned = true
		d.mu.Unlock()
		return nil, ErrRequestTimeout
	}
}

// requestTimeout is how long the daemon waits for an answer.
func (d *Daemon) requestTimeout() time.Duration { return RequestTimeout }
