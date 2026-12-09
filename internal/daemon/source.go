package daemon

import (
	"container/list"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"

	"llmvet/internal/review"
)

// cacheQuota bounds the cached and pinned bytes of one review.
const cacheQuota = 256 << 20

// RemoteSource is the daemon's review.Source for one review: it answers
// from its caches and asks the review's client for the rest.
type RemoteSource struct {
	d *Daemon
	r *Review
}

// Source returns the source of one review.
func (d *Daemon) Source(r *Review) review.Source { return &RemoteSource{d: d, r: r} }

// Stack returns the review's stack, asking the client for a new one when
// the client reported a change or none was ever fetched.
func (s *RemoteSource) Stack(ctx context.Context) (*review.Stack, error) {
	d, r := s.d, s.r
	if r.local != nil {
		return r.local.Stack(ctx)
	}
	d.mu.Lock()
	// A held stack answers until the client reports a change; with the
	// client away it is the last one it sent, and says so.
	if r.Stack != nil && (!r.stackDirty || r.State != StateOpen) {
		st := cloneStack(r.Stack)
		st.Stale = r.State != StateOpen
		d.mu.Unlock()
		return st, nil
	}
	gen := r.stackGen
	d.mu.Unlock()
	var res StackResult
	if err := d.ask(ctx, r, "stack", struct{}{}, &res); err != nil {
		return nil, err
	}
	st := res.Stack
	if err := validateStack(st, r.HashLen); err != nil {
		return nil, &WireError{Code: "invalid_response", Message: err.Error()}
	}
	d.mu.Lock()
	r.Stack = st
	// A change the client reported while this stack was on its way is
	// still to be fetched.
	if r.stackGen == gen {
		r.stackDirty = false
	}
	r.Fingerprint = st.Fingerprint
	r.StackVersion++
	r.bump()
	d.persist(r)
	d.mu.Unlock()
	return cloneStack(st), nil
}

// History returns older commits of the first-parent chain.
func (s *RemoteSource) History(ctx context.Context, before string, limit int) ([]review.Commit, bool, error) {
	d, r := s.d, s.r
	if r.local != nil {
		return r.local.History(ctx, before, limit)
	}
	if limit < 1 || limit > review.MaxHistoryPage {
		return nil, false, fmt.Errorf("limit %d is outside 1 to %d", limit, review.MaxHistoryPage)
	}
	if before != "" && !isID(before, r.HashLen) {
		return nil, false, fmt.Errorf("unknown commit %q", before)
	}
	var res HistoryResult
	if err := d.ask(ctx, r, "history", historyArgs{Before: before, Limit: limit}, &res); err != nil {
		return nil, false, err
	}
	if err := validateCommits(res.Commits, r.HashLen, review.MaxHistoryPage); err != nil {
		return nil, false, &WireError{Code: "invalid_response", Message: err.Error()}
	}
	return cloneCommits(res.Commits), res.More, nil
}

// Diff returns one view's diff. A commits view is immutable, so it is
// cached by view and options; an uncommitted view is cached until the
// client reports a change.
func (s *RemoteSource) Diff(ctx context.Context, v review.View, opts review.DiffOptions) (*review.ViewDiff, error) {
	d, r := s.d, s.r
	if r.local != nil {
		vd, err := r.local.Diff(ctx, v, opts)
		if err == nil && r.src.diffByETag(vd.ETag) == nil {
			r.src.putDiff(diffKey(v, opts), vd)
		}
		if err == nil {
			return cloneViewDiff(vd), nil
		}
		return nil, err
	}
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if !validView(v, r.HashLen) {
		return nil, &WireError{Code: "bad_view", Message: "unknown view"}
	}
	c := r.src
	key := diffKey(v, opts)
	// A cached view serves until the client reports a change; commits
	// views never change. With the client away it is the last one, and
	// says so.
	if vd := c.diffByView(key); vd != nil {
		d.mu.Lock()
		vd.Stale = r.State != StateOpen
		d.mu.Unlock()
		return vd, nil
	}
	d.mu.Lock()
	// A commits view can't change: its answer is kept whatever was
	// reported meanwhile. For a view that can, the guard is the one
	// that a change of content bumps.
	gen := r.viewGen
	commits := v.Kind == review.ViewCommits
	d.mu.Unlock()
	var res DiffResult
	if err := d.ask(ctx, r, "diff", diffArgs{View: v.String(), Context: opts.Context, Whitespace: opts.Whitespace}, &res); err != nil {
		return nil, err
	}
	vd := res.Diff
	if err := validateDiff(vd, r.HashLen, v); err != nil {
		return nil, &WireError{Code: "invalid_response", Message: err.Error()}
	}
	// The answer is the caller's. It is kept only if the client reported
	// no change while it was on its way: the client may have computed it
	// before the change and sent it in the poll that carries the event,
	// and keeping it would serve it as current until the next change.
	d.mu.Lock()
	if commits || r.viewGen == gen {
		c.putDiff(key, vd)
	}
	d.mu.Unlock()
	return cloneViewDiff(vd), nil
}

// Blobs returns the content of each id it has or can get.
func (s *RemoteSource) Blobs(ctx context.Context, ids []string) (map[string][]byte, error) {
	d, r := s.d, s.r
	if r.local != nil {
		return r.local.Blobs(ctx, ids)
	}
	out := map[string][]byte{}
	var missing []string
	seen := map[string]bool{}
	for _, id := range ids {
		if !isID(id, r.HashLen) {
			return nil, fmt.Errorf("unknown blob id %q", id)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if b, ok := r.src.getBlob(id); ok {
			out[id] = b
		} else {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	var res BlobsResult
	if err := d.ask(ctx, r, "blobs", blobsArgs{IDs: missing}, &res); err != nil {
		return nil, err
	}
	if len(res.Blobs) > len(missing) {
		return nil, &WireError{Code: "invalid_response", Message: "more blobs than asked for"}
	}
	wanted := map[string]bool{}
	for _, id := range missing {
		wanted[id] = true
	}
	for id, enc := range res.Blobs {
		if !wanted[id] {
			return nil, &WireError{Code: "invalid_response", Message: "a blob that wasn't asked for"}
		}
		if len(enc) > base64.StdEncoding.EncodedLen(maxBlobBytes) {
			return nil, &WireError{Code: "too_large", Message: "blob above 1 MiB"}
		}
		b, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, &WireError{Code: "invalid_response", Message: "blob is not base64"}
		}
		if HashBlob(b, r.HashLen) != id {
			// The client's content doesn't hash to the id it named: a lie
			// or a bug, either way nothing of it is kept.
			d.log.Printf("llmvet: review %s: blob %s doesn't match its id; rejected", r.ID, id)
			return nil, &WireError{Code: "blob_mismatch", Message: "blob doesn't match its id"}
		}
		r.src.putBlob(id, b)
		out[id] = append([]byte(nil), b...)
	}
	return out, nil
}

// InvalidateUncommitted drops the cached diffs of the views that can change.
func (c *cache) invalidateUncommitted() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.diffs {
		if e.diff.View.Kind != review.ViewCommits {
			c.remove(e)
		}
	}
}

// diffKey names a diff's place in the cache.
func diffKey(v review.View, opts review.DiffOptions) string {
	return fmt.Sprintf("%s:U%d:%s", v.String(), opts.Context, opts.Whitespace)
}

// wire types of the client's answers.
type (
	StackResult struct {
		Stack *review.Stack `json:"stack"`
	}
	HistoryResult struct {
		Commits []review.Commit `json:"commits"`
		More    bool            `json:"more"`
	}
	DiffResult struct {
		Diff *review.ViewDiff `json:"diff"`
	}
	BlobsResult struct {
		Blobs map[string]string `json:"blobs"` // id → base64
	}
	historyArgs struct {
		Before string `json:"before"`
		Limit  int    `json:"limit"`
	}
	diffArgs struct {
		View       string `json:"view"`
		Context    int    `json:"context"`
		Whitespace string `json:"whitespace"`
	}
	blobsArgs struct {
		IDs []string `json:"ids"`
	}
)

// strictDecode decodes JSON into v, refusing unknown fields and trailing
// data.
func strictDecode(b []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data")
	}
	return nil
}

// cacheEntry is one cached diff or blob.
type cacheEntry struct {
	key  string
	blob []byte
	diff *review.ViewDiff
	elem *list.Element
}

// cache holds what a review keeps of its client's answers. Every entry is
// immutable content, so a hit needs no check; callers get copies, never a
// pointer into it.
type cache struct {
	mu      sync.Mutex
	diffs   map[string]*cacheEntry // by view and options: the current diff
	byETag  map[string]*cacheEntry // by ETag: every diff still cached
	blobs   map[string]*cacheEntry
	pinned  map[string]bool
	bytes   int64
	quota   int64      // the cap for this cache; cacheQuota unless a test lowers it
	lru     *list.List // entries, least recently used first
	storage *store
	review  string
}

func newCache(hashLen int, pinned []string) *cache {
	c := &cache{
		diffs: map[string]*cacheEntry{}, byETag: map[string]*cacheEntry{}, blobs: map[string]*cacheEntry{},
		pinned: map[string]bool{}, lru: list.New(), quota: cacheQuota,
	}
	for _, id := range pinned {
		if isID(id, hashLen) {
			c.pinned[id] = true
		}
	}
	return c
}

func (c *cache) pinnedIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.pinned))
	for id := range c.pinned {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (c *cache) diffByView(key string) *review.ViewDiff {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.diffs[key]; ok {
		c.lru.MoveToBack(e.elem)
		return cloneViewDiff(e.diff)
	}
	return nil
}

func (c *cache) diffByETag(etag string) *review.ViewDiff {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.byETag[etag]; ok {
		c.lru.MoveToBack(e.elem)
		return cloneViewDiff(e.diff)
	}
	return nil
}

// putDiff caches a diff under its view and its ETag.
func (c *cache) putDiff(key string, vd *review.ViewDiff) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.diffs[key]; ok {
		c.remove(old)
	}
	if old, ok := c.byETag[vd.ETag]; ok {
		c.remove(old)
	}
	e := &cacheEntry{key: key, diff: cloneViewDiff(vd)}
	c.diffs[key] = e
	c.byETag[vd.ETag] = e
	c.add(e)
}

func (c *cache) getBlob(id string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.blobs[id]; ok {
		c.lru.MoveToBack(e.elem)
		return append([]byte(nil), e.blob...), true
	}
	if c.pinned[id] && c.storage != nil {
		b, err := c.storage.getBlob(c.review, id)
		if errors.Is(err, fs.ErrNotExist) || err != nil {
			return nil, false
		}
		return append([]byte(nil), b...), true
	}
	return nil, false
}

// putBlob caches a blob the daemon has verified.
func (c *cache) putBlob(id string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.blobs[id]; ok {
		c.remove(old)
	}
	e := &cacheEntry{key: id, blob: append([]byte(nil), b...)}
	c.blobs[id] = e
	c.add(e)
}

// pin marks a blob as kept for a comment: persisted, never evicted.
func (c *cache) pin(id string, b []byte) error {
	c.putBlob(id, b)
	if c.storage != nil {
		if err := c.storage.putBlob(c.review, id, b); err != nil {
			return err
		}
	}
	// Pinned once stored: a pin the daemon couldn't keep is no pin.
	c.mu.Lock()
	c.pinned[id] = true
	c.mu.Unlock()
	return nil
}

func (c *cache) add(e *cacheEntry) {
	e.elem = c.lru.PushBack(e)
	c.bytes += entrySize(e)
	for c.bytes > c.quota {
		front := c.lru.Front()
		if front == e.elem || front == nil {
			// Nothing older is evictable; the entry just added stays.
			if front == e.elem {
				return
			}
			return
		}
		old := front.Value.(*cacheEntry)
		if old.blob != nil && c.pinned[old.key] {
			c.lru.MoveToBack(old.elem)
			if c.lru.Front().Value.(*cacheEntry) == old {
				return
			}
			continue
		}
		c.remove(old)
	}
}

func (c *cache) remove(e *cacheEntry) {
	if e.elem != nil {
		c.lru.Remove(e.elem)
		e.elem = nil
	}
	c.bytes -= entrySize(e)
	switch {
	case e.diff != nil:
		delete(c.diffs, e.key)
		delete(c.byETag, e.diff.ETag)
	default:
		delete(c.blobs, e.key)
	}
}

// entrySize is what an entry costs, roughly.
func entrySize(e *cacheEntry) int64 {
	if e.diff == nil {
		return int64(len(e.blob)) + 64
	}
	n := int64(512)
	for i := range e.diff.Files {
		f := &e.diff.Files[i]
		n += int64(len(f.Path)+len(f.OldPath)) + 96
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				n += int64(len(l.Content)) + 48
			}
		}
	}
	return n
}
