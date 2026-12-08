package daemon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"llmvet/internal/diff"
	"llmvet/internal/prompt"
	"llmvet/internal/review"
)

// Comment is one reviewer comment, anchored to lines of one side of a file
// in one view. The overall comment has no View and no Path.
type Comment struct {
	ID        string       `json:"id"`
	View      *review.View `json:"view"`
	ViewLabel string       `json:"view_label,omitempty"`
	ETag      string       `json:"etag,omitempty"`
	// Commits and Root describe a commit view for its label.
	Commits   int            `json:"commits,omitempty"`
	Root      bool           `json:"root,omitempty"`
	Path      string         `json:"path,omitempty"`
	OldPath   string         `json:"old_path,omitempty"`
	Side      string         `json:"side,omitempty"`
	StartLine int            `json:"start_line,omitempty"`
	EndLine   int            `json:"end_line,omitempty"`
	Version   review.Version `json:"version,omitempty"`
	OID       string         `json:"oid,omitempty"`
	Anchor    []string       `json:"anchor_text,omitempty"`
	LineKinds string         `json:"line_kinds,omitempty"`
	Outdated  bool           `json:"outdated,omitempty"`
	Body      string         `json:"body"`
	Created   time.Time      `json:"created"`
	Updated   time.Time      `json:"updated"`
}

// CommentInput is what the UI sends to create a comment.
type CommentInput struct {
	View      *string `json:"view"`
	ETag      string  `json:"etag"`
	Path      string  `json:"path"`
	Side      string  `json:"side"`
	StartLine int     `json:"start_line"`
	EndLine   int     `json:"end_line"`
	Body      string  `json:"body"`
}

// APIError is an error the UI API answers with a status.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return e.Message }

func badRequest(format string, a ...any) error {
	return &APIError{Status: 400, Message: fmt.Sprintf(format, a...)}
}

// ErrNoComments: submit needs at least one comment.
var errNoComments = &APIError{Status: 400, Message: "submit needs at least one comment"}

const maxCommentBody = 64 << 10

// CreateComment adds a comment. A comment can only be made on lines the
// reviewer saw: the view's diff must still be the one the ETag names, and
// the lines must be in its shown hunks.
func (d *Daemon) CreateComment(r *Review, in CommentInput) (*Comment, error) {
	if len(in.Body) > maxCommentBody || strings.TrimSpace(in.Body) == "" {
		return nil, badRequest("the comment's body is empty or longer than %d bytes", maxCommentBody)
	}
	d.mu.Lock()
	// Every way out of the locked section releases it once.
	locked := true
	defer func() {
		if locked {
			d.mu.Unlock()
		}
	}()
	if r.State == StateFinished || r.State == StateAborted || r.finishing {
		return nil, &APIError{Status: 409, Message: "the review is finished"}
	}
	now := time.Now()
	var c *Comment
	if in.View == nil {
		if r.overall() != nil {
			return nil, &APIError{Status: 409, Message: "the review already has an overall comment"}
		}
		c = &Comment{ID: newCommentID(), Body: in.Body, Created: now, Updated: now}
	} else {
		v, err := parseView(*in.View, r.HashLen)
		if err != nil {
			return nil, badRequest("%v", err)
		}
		vd := r.src.diffByETag(in.ETag)
		if vd == nil || vd.View != v {
			return nil, &APIError{Status: 409, Message: "view changed"}
		}
		c, err = anchorComment(vd, v, in, r.Stack, now)
		if err != nil {
			return nil, err
		}
		c.ID = newCommentID()
	}
	r.Comments = append(r.Comments, c)
	r.CommentsVersion++
	r.bump()
	d.persist(r)
	out := cloneComment(c)
	locked = false
	d.mu.Unlock()
	go d.pinBlob(r, c.ID)
	return out, nil
}

// pinBlob fetches the blob a comment is anchored to and pins it to the
// review, so the lines stay readable after the client is gone.
func (d *Daemon) pinBlob(r *Review, id string) {
	d.mu.Lock()
	var oid string
	for _, c := range r.Comments {
		if c.ID == id {
			oid = c.OID
		}
	}
	d.mu.Unlock()
	if oid == "" {
		return
	}
	c := &Comment{ID: id, OID: oid}
	src := d.Source(r)
	ctx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()
	blobs, err := src.Blobs(ctx, []string{c.OID})
	if err != nil {
		d.log.Printf("llmvet: review %s: comment %s: pinning its blob: %v", r.ID, c.ID, err)
		return
	}
	b, ok := blobs[c.OID]
	if !ok {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := r.src.pin(c.OID, b); err != nil {
		d.log.Printf("llmvet: review %s: comment %s: saving its blob: %v", r.ID, c.ID, err)
		return
	}
	r.bump()
	d.persist(r)
}

func newCommentID() string {
	id, err := newID('c')
	if err != nil {
		// crypto/rand failing leaves nothing better to do.
		panic("llmvet: generating an id: " + err.Error())
	}
	return id
}

// anchorComment places a comment on lines of a shown diff and fills its
// anchor. The caller holds d.mu.
func anchorComment(vd *review.ViewDiff, v review.View, in CommentInput, st *review.Stack, now time.Time) (*Comment, error) {
	if in.Side != prompt.SideOld && in.Side != prompt.SideNew {
		return nil, badRequest("side must be old or new")
	}
	if in.StartLine < 1 || in.EndLine < in.StartLine {
		return nil, badRequest("lines must be positive and in order")
	}
	var file *diff.File
	for i := range vd.Files {
		if vd.Files[i].Path == in.Path {
			file = &vd.Files[i]
		}
	}
	if file == nil {
		return nil, badRequest("path is not in the shown view")
	}
	side := in.Side
	// A comment on unchanged lines is anchored on the new side, so it has
	// one location in every layout.
	if allContext(vd, file, in) {
		side = prompt.SideNew
	}
	lines, kinds, err := commentLines(vd, file, side, in.StartLine, in.EndLine)
	if err != nil {
		return nil, err
	}
	c := &Comment{
		View: &v, ViewLabel: viewLabel(&v, vd, st), Commits: vd.Commits, Root: vd.Old.Kind == review.VersionEmpty,
		ETag: vd.ETag, Path: file.Path, OldPath: file.OldPath,
		Side: side, StartLine: in.StartLine, EndLine: in.EndLine, Version: vd.New, OID: file.NewID,
		Anchor: lines, LineKinds: kinds, Body: in.Body, Created: now, Updated: now,
	}
	if side == prompt.SideOld {
		c.Version, c.OID = vd.Old, file.OldID
	}
	return c, nil
}

// commentLines returns the text of the commented lines on side, and what
// they were in the diff: added, removed, unchanged or mixed.
func commentLines(vd *review.ViewDiff, file *diff.File, side string, start, end int) ([]string, string, error) {
	var lines []string
	kinds := map[string]bool{}
	for _, h := range file.Hunks {
		for _, l := range h.Lines {
			n := l.New
			if side == prompt.SideOld {
				n = l.Old
			}
			if n == nil || *n < start || *n > end {
				continue
			}
			lines = append(lines, l.Content)
			kinds[l.Type] = true
		}
	}
	want := end - start + 1
	if len(lines) != want {
		return nil, "", badRequest("lines %d to %d are not all in the shown hunks", start, end)
	}
	kind := "mixed"
	switch {
	case len(kinds) == 1 && kinds["insert"]:
		kind = "added"
	case len(kinds) == 1 && kinds["delete"]:
		kind = "removed"
	case len(kinds) == 1 && kinds["context"]:
		kind = "unchanged"
	}
	return lines, kind, nil
}

// allContext reports whether the commented lines are unchanged on both
// sides, so the comment belongs on the new side.
func allContext(vd *review.ViewDiff, file *diff.File, in CommentInput) bool {
	n := 0
	for _, h := range file.Hunks {
		for _, l := range h.Lines {
			if l.Old != nil && *l.Old >= in.StartLine && *l.Old <= in.EndLine && l.Type == "context" && l.New != nil {
				n++
			}
		}
	}
	return in.Side == prompt.SideOld && n == in.EndLine-in.StartLine+1
}

func cloneComment(c *Comment) *Comment {
	out := *c
	if c.View != nil {
		v := *c.View
		out.View = &v
	}
	out.Anchor = append([]string(nil), c.Anchor...)
	return &out
}

// refreshLabels names each comment's view from what the daemon now knows
// (the stack), for comments made before the stack was fetched. The caller
// holds d.mu.
func (r *Review) refreshLabels(comments []*Comment, st *review.Stack) {
	if st == nil {
		return
	}
	for _, c := range comments {
		if c.View == nil {
			continue
		}
		old := review.Version{Kind: review.VersionCommit}
		if c.Root {
			old = review.Version{Kind: review.VersionEmpty}
		}
		c.ViewLabel = viewLabel(c.View, &review.ViewDiff{Commits: c.Commits, Old: old}, st)
	}
}

func (r *Review) overall() *Comment {
	for _, c := range r.Comments {
		if c.View == nil {
			return c
		}
	}
	return nil
}

// Comments returns the review's comments, the overall comment first.
func (d *Daemon) Comments(r *Review) []*Comment {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.commentsLocked(r)
}

func (d *Daemon) commentsLocked(r *Review) []*Comment {
	out := make([]*Comment, 0, len(r.Comments))
	for _, c := range r.Comments {
		if c.View == nil {
			out = append(out, cloneComment(c))
		}
	}
	for _, c := range r.Comments {
		if c.View != nil {
			out = append(out, cloneComment(c))
		}
	}
	return out
}

// EditComment changes only a comment's body.
func (d *Daemon) EditComment(r *Review, id, body string) (*Comment, error) {
	if len(body) > maxCommentBody || strings.TrimSpace(body) == "" {
		return nil, badRequest("the comment's body is empty or longer than %d bytes", maxCommentBody)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.State == StateFinished || r.State == StateAborted || r.finishing {
		return nil, &APIError{Status: 409, Message: "the review is finished"}
	}
	for _, c := range r.Comments {
		if c.ID == id {
			c.Body, c.Updated = body, time.Now()
			r.CommentsVersion++
			r.bump()
			d.persist(r)
			return cloneComment(c), nil
		}
	}
	return nil, &APIError{Status: 404, Message: "unknown comment"}
}

// DeleteComment removes a comment.
func (d *Daemon) DeleteComment(r *Review, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r.State == StateFinished || r.State == StateAborted || r.finishing {
		return &APIError{Status: 409, Message: "the review is finished"}
	}
	for i, c := range r.Comments {
		if c.ID == id {
			r.Comments = append(r.Comments[:i], r.Comments[i+1:]...)
			r.CommentsVersion++
			r.bump()
			d.persist(r)
			return nil
		}
	}
	return &APIError{Status: 404, Message: "unknown comment"}
}

// Finish ends a review with the reviewer's decision. Submit needs a
// comment; approve and discard never do. Comments close first, then the
// decision's text is built while the client can still be asked, so it
// always matches the final comments.
func (d *Daemon) Finish(r *Review, kind string) (*Decision, error) {
	d.mu.Lock()
	if r.State == StateFinished || r.State == StateAborted || r.finishing {
		d.mu.Unlock()
		return nil, &APIError{Status: 409, Message: "the review is already finished"}
	}
	switch kind {
	case prompt.DecisionSubmit:
		if len(r.Comments) == 0 {
			d.mu.Unlock()
			return nil, errNoComments
		}
	case prompt.DecisionApprove, prompt.DecisionDiscard:
	default:
		d.mu.Unlock()
		return nil, badRequest("unknown decision %q", kind)
	}
	r.finishing = true
	d.mu.Unlock()

	var dec *Decision
	if kind == prompt.DecisionDiscard {
		// The report reads the review's fields: under the lock, as
		// everywhere else that reads them.
		d.mu.Lock()
		dec = d.discardDecision(r)
		d.mu.Unlock()
	} else {
		text, js, err := d.prompt(r, kind)
		if err != nil {
			// Without the text the client has nothing to act on; the
			// review stays open so the reviewer can try again.
			d.mu.Lock()
			r.finishing = false
			d.mu.Unlock()
			return nil, &APIError{Status: 503, Message: "building the prompt: " + err.Error()}
		}
		dec = &Decision{Kind: kind, Text: text, JSON: js}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if kind == prompt.DecisionDiscard {
		r.State = StateAborted
	} else {
		r.State = StateFinished
	}
	r.Finished = time.Now()
	r.Decision = dec
	r.finishing = false
	r.bump()
	r.notify()
	d.persist(r)
	return dec, nil
}

// discardDecision is the decision of a discarded review: no text, and the
// report of 6.4 with decision discard.
func (d *Daemon) discardDecision(r *Review) *Decision {
	// The caller holds d.mu.
	in := d.promptInput(r, prompt.DecisionDiscard, cloneStack(r.Stack), d.commentsLocked(r))
	in.Scope.Unknown = in.Scope.Requested != "" && in.Scope.Head == ""
	js, err := prompt.JSON(in, r.ID, r.URL)
	if err != nil {
		js = []byte(`{"decision":"discard"}`)
	}
	return &Decision{Kind: prompt.DecisionDiscard, JSON: js}
}

// prompt builds the text and the JSON of a review's decision.
func (d *Daemon) prompt(r *Review, kind string) (string, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), RequestTimeout)
	defer cancel()
	src := d.Source(r)
	d.mu.Lock()
	comments := d.commentsLocked(r)
	stack := cloneStack(r.Stack)
	unknown := false
	d.mu.Unlock()
	if stack == nil {
		// The UI never asked for the stack (a script drove the API): the
		// scope line still needs what the scope resolved to.
		// A disconnected client can't answer: the scope line then names
		// only what was requested.
		if st, err := src.Stack(ctx); err == nil {
			stack = st
		} else {
			unknown = true
		}
	}
	d.mu.Lock()
	r.refreshLabels(comments, stack)
	d.mu.Unlock()
	d.refreshOutdated(ctx, src, r, comments)
	in := d.promptInput(r, kind, stack, comments)
	in.Scope.Unknown = unknown && stack == nil
	js, err := prompt.JSON(in, r.ID, r.URL)
	if err != nil {
		return "", nil, err
	}
	text := prompt.Format(in)
	return text, js, nil
}

// Prompt returns the text a decision would hand the client.
func (d *Daemon) Prompt(r *Review, kind string) (string, error) {
	text, _, err := d.prompt(r, kind)
	return text, err
}

func (d *Daemon) promptInput(r *Review, kind string, st *review.Stack, comments []*Comment) prompt.Input {
	in := prompt.Input{Decision: kind}
	in.Scope = prompt.Scope{Requested: r.Scope.Requested}
	if st != nil {
		in.Scope.Branch, in.Scope.Head = st.Branch, st.Head
		if st.Base != nil {
			in.Scope.Base = st.Base.SHA
		}
		for _, c := range st.Commits {
			in.Commits = append(in.Commits, c.SHA)
		}
	}
	for _, c := range comments {
		pc := prompt.Comment{Body: c.Body, Overall: c.View == nil}
		if c.View != nil {
			pc.View, pc.ViewLabel, pc.Path, pc.OldPath = c.View.String(), c.ViewLabel, c.Path, c.OldPath
			pc.Side, pc.StartLine, pc.EndLine, pc.LineKinds = c.Side, c.StartLine, c.EndLine, c.LineKinds
			pc.Anchor, pc.Outdated = c.Anchor, c.Outdated
		}
		in.Comments = append(in.Comments, pc)
	}
	return in
}

// refreshOutdated computes which comments their view no longer shows, and
// stores a change on the comment for the panel, bumping comments_version.
// comments are clones of the review's comments; each is updated in place.
func (d *Daemon) refreshOutdated(ctx context.Context, src review.Source, r *Review, comments []*Comment) {
	if comments == nil {
		d.mu.Lock()
		if r.State == StateFinished || r.State == StateAborted {
			d.mu.Unlock()
			return
		}
		comments = d.commentsLocked(r)
		d.mu.Unlock()
	}
	for _, c := range comments {
		if c.View != nil {
			c.Outdated = d.outdated(ctx, src, r, c)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	byID := make(map[string]bool, len(comments))
	for _, c := range comments {
		byID[c.ID] = c.Outdated
	}
	changed := false
	for _, live := range r.Comments {
		if out, ok := byID[live.ID]; ok && out != live.Outdated {
			live.Outdated = out
			changed = true
		}
	}
	if changed {
		r.CommentsVersion++
		r.bump()
		d.persist(r)
	}
}

// outdated reports whether a comment's own view no longer shows the lines
// it was made on: the commented file's blob id on the comment's side
// differs in the view's current diff, or the view is gone. Commit views
// are immutable; only views on the index or the working tree change.
func (d *Daemon) outdated(ctx context.Context, src review.Source, r *Review, c *Comment) bool {
	if c.View.Kind == review.ViewCommits {
		return false
	}
	vd, err := src.Diff(ctx, *c.View, review.DiffOptions{Context: review.DefaultContext})
	if err != nil {
		var we *WireError
		if errors.As(err, &we) && we.Code == "not_found" {
			return true
		}
		// Unknown: the client is away or failed. The comment keeps its
		// last state rather than being reported outdated on no evidence.
		return c.Outdated
	}
	for i := range vd.Files {
		f := &vd.Files[i]
		if f.Path != c.Path && f.OldPath != c.Path {
			continue
		}
		id := f.NewID
		if c.Side == prompt.SideOld {
			id = f.OldID
		}
		return id != c.OID
	}
	return true
}

// viewLabel names a view as the prompt does: what the diff knows of the
// view (its commit count, whether it starts at a root) and what the stack
// knows of its commits.
func viewLabel(v *review.View, vd *review.ViewDiff, st *review.Stack) string {
	switch v.Kind {
	case review.ViewStaged:
		return "Staged"
	case review.ViewUnstaged:
		return "Unstaged"
	case review.ViewUncommitted:
		return "Uncommitted"
	}
	short := func(sha string) string {
		if st != nil {
			for _, c := range st.Commits {
				if c.SHA == sha {
					return c.Short
				}
			}
		}
		return prompt.Short(sha)
	}
	from, to := short(v.From), short(v.To)
	if vd.Commits <= 1 {
		subject := v.To
		if st != nil {
			for _, c := range st.Commits {
				if c.SHA == v.To {
					subject = c.Subject
				}
			}
		}
		return fmt.Sprintf("Commit %s (%s)", to, prompt.Subject(subject))
	}
	if vd.Old.Kind == review.VersionEmpty {
		return fmt.Sprintf("Commits from root commit %s through %s (%d commits)", from, to, vd.Commits)
	}
	return fmt.Sprintf("Commits %s^..%s (%d commits)", from, to, vd.Commits)
}
