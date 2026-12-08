package daemon

import (
	"errors"
	"sort"

	"llmvet/internal/review"
)

// ErrUnknownReview is the answer to a request naming a review that isn't
// held, or that the caller may not see.
var ErrUnknownReview = errors.New("unknown review")

// Review returns the review an id names. The pointer is a handle for the
// daemon's other methods; its fields are guarded by the daemon's mutex.
func (d *Daemon) Review(id string) (*Review, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.reviews[id]
	if r == nil {
		return nil, ErrUnknownReview
	}
	return r, nil
}

// Summaries lists every review, open ones first and newest first.
func (d *Daemon) Summaries() []Summary {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Summary, 0, len(d.reviews))
	for _, r := range d.reviews {
		out = append(out, d.summaryOf(r))
	}
	rank := func(s Summary) int {
		switch s.State {
		case StateOpen, StateDisconnected:
			return 0
		case StateFinished:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i].Created.After(out[j].Created)
	})
	return out
}

// Summary returns one review's polling data.
func (d *Daemon) Summary(r *Review) Summary {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.summaryOf(r)
}

// Blob returns a file version the review holds, for the UI.
func (d *Daemon) Blob(r *Review, oid string) ([]byte, bool) {
	if !isID(oid, r.HashLen) {
		return nil, false
	}
	return r.src.getBlob(oid)
}

// AddDemo adds an in-memory review, such as the one --demo serves.
func (d *Daemon) AddDemo(r *Review) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reviews[r.ID] = r
}

// NewReview builds an in-memory review answered by a Source the daemon
// holds itself, as the demo does: it has no client and is never
// disconnected.
func NewReview(id, url, title string, cred credential, hashLen int, src review.Source) *Review {
	r := &Review{ID: id, URL: url, Title: title, Demo: true, CredentialID: cred.ID, CredentialName: cred.Name,
		Trusted: cred.Trusted, State: StateOpen, HashLen: hashLen, local: src}
	r.init(hashLen)
	return r
}
