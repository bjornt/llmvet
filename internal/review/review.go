// Package review is the backend model: what a review covers (the scope), what
// it resolved to (the stack), what can be shown (a view and its diff) and
// where the data comes from (a Source). GitSource reads a local repository;
// later phases add a source that asks a client over the network.
package review

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"llmvet/internal/diff"
)

// View kinds, used in View.Kind.
const (
	ViewCommits     = "commits"
	ViewStaged      = "staged"
	ViewUnstaged    = "unstaged"
	ViewUncommitted = "uncommitted"
)

// Version kinds, used in Version.Kind.
const (
	VersionCommit   = "commit"
	VersionIndex    = "index"
	VersionWorktree = "worktree"
	VersionEmpty    = "empty"
)

// WarningGitAttributes marks a stack or view whose changes touch a
// .gitattributes file, so attributes in effect may differ from what the
// reviewer expects.
const WarningGitAttributes = "gitattributes_changed"

// WarningUnmergedDiff marks an unstaged or uncommitted view in which the
// diff of at least one unmerged path's working-tree file couldn't be
// produced; the path is listed unmerged, without hunks.
const WarningUnmergedDiff = "unmerged_diff_unavailable"

// DefaultContext and MaxContext bound the diff options.
const (
	DefaultContext = 3
	MaxContext     = 50
)

// WhitespaceIgnore is the one value DiffOptions.Whitespace takes besides
// empty: ignore all whitespace when comparing lines.
const WhitespaceIgnore = "ignore"

// MaxHistoryPage bounds History's limit.
const MaxHistoryPage = 200

// Scope is what the command line asked for, kept as expressions because HEAD
// and branch names move while a review is open.
type Scope struct {
	Requested string // as typed, for display: "main..", "" for none
	BaseExpr  string // "" when there is no range
	TipExpr   string // "HEAD" or the B of A..B
}

// ParseScope reads the command line's positional arguments: none (the
// uncommitted changes and no commits), `A..` (A to HEAD plus the uncommitted
// changes) or `A..B` (A to B). Anything else is a usage error.
func ParseScope(args []string) (Scope, error) {
	if len(args) == 0 {
		return Scope{}, nil
	}
	if len(args) != 1 || strings.Contains(args[0], "...") || strings.Count(args[0], "..") != 1 {
		return Scope{}, fmt.Errorf("expected no argument or a range like A.. or A..B, got %s", strings.Join(args, " "))
	}
	base, tip, _ := strings.Cut(args[0], "..")
	if base == "" {
		return Scope{}, fmt.Errorf("range %q has no base revision", args[0])
	}
	if tip == "" {
		tip = "HEAD"
	}
	return Scope{Requested: args[0], BaseExpr: base, TipExpr: tip}, nil
}

// Stack is the scope resolved at one moment: the layers newest first.
type Stack struct {
	Fingerprint string       `json:"fingerprint"`
	Head        string       `json:"head"`         // HEAD's commit id, "" before the first commit
	Branch      string       `json:"branch"`       // short branch name, "" when detached
	Uncommitted *Uncommitted `json:"uncommitted"`  // nil when the scope excludes the working tree
	Commits     []Commit     `json:"commits"`      // newest first; the first-parent chain from tip down to base, base excluded
	Base        *Commit      `json:"base"`         // nil when there is no range
	MoreHistory bool         `json:"more_history"` // first-parent history continues below Base, or below HEAD with no range
	Warnings    []string     `json:"warnings"`
	// Stale: the daemon answers from its cache while the client is away;
	// the stack may have changed since. A client never sets it.
	Stale bool `json:"stale,omitempty"`
}

// Uncommitted holds the stats of the two uncommitted layers.
type Uncommitted struct {
	Staged   LayerStats `json:"staged"`   // HEAD to index
	Unstaged LayerStats `json:"unstaged"` // index to working tree, untracked files included
}

// LayerStats counts the changes of one layer.
type LayerStats struct {
	Files     int `json:"files"`
	Added     int `json:"added"`
	Deleted   int `json:"deleted"`
	Untracked int `json:"untracked,omitempty"` // unstaged only; counts paths, a directory holding a repository included
}

// Commit describes one commit of the stack.
type Commit struct {
	SHA       string     `json:"sha"`
	Short     string     `json:"short"`
	Parents   []string   `json:"parents"` // more than one: a merge; its view diffs against Parents[0]
	Subject   string     `json:"subject"`
	Body      string     `json:"body"`
	Author    Person     `json:"author"`
	Committer Person     `json:"committer"`
	Signature Signature  `json:"signature"`
	Stats     LayerStats `json:"stats"`
}

// Person is an author or a committer.
type Person struct {
	Name  string    `json:"name"`
	Email string    `json:"email"`
	Date  time.Time `json:"date"`
}

// Signature statuses, used in Signature.Status.
const (
	SigPending      = "pending"
	SigGood         = "good"
	SigBad          = "bad"
	SigUntrusted    = "untrusted"
	SigExpired      = "expired"
	SigExpiredKey   = "expired-key"
	SigRevokedKey   = "revoked-key"
	SigUnverifiable = "unverifiable"
	SigNone         = "none"
)

// Signature is the result of checking a commit's signature.
type Signature struct {
	Status string `json:"status"`
	Signer string `json:"signer,omitempty"` // who signed
	Key    string `json:"key,omitempty"`    // the key that signed
}

// View is a contiguous selection within one group of the stack: commits, or
// uncommitted layers.
type View struct {
	Kind string `json:"kind"`           // "commits", "staged", "unstaged" or "uncommitted"
	From string `json:"from,omitempty"` // commits only: id of the oldest commit
	To   string `json:"to,omitempty"`   // commits only: id of the newest commit; equals From for one commit
}

// String returns the view's short form, used in URLs and comment anchors:
// "staged", "unstaged", "uncommitted", "<from>" or "<from>-<to>".
func (v View) String() string {
	if v.Kind != ViewCommits {
		return v.Kind
	}
	if v.From == v.To {
		return v.From
	}
	return v.From + "-" + v.To
}

// ParseView reads the short form of a view. ids must be lowercase hex of
// hashLen characters.
func ParseView(s string, hashLen int) (View, error) {
	switch s {
	case ViewStaged, ViewUnstaged, ViewUncommitted:
		return View{Kind: s}, nil
	}
	from, to, hasTo := strings.Cut(s, "-")
	if !hasTo {
		to = from
	}
	if !isID(from, hashLen) || !isID(to, hashLen) || from == to && hasTo {
		return View{}, fmt.Errorf("unknown view %q", s)
	}
	return View{Kind: ViewCommits, From: from, To: to}, nil
}

func isID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := range len(s) {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// Version is one side of a view: a concrete version that comments and line
// translation refer to.
type Version struct {
	Kind string `json:"kind"`          // "commit", "index", "worktree" or "empty"
	SHA  string `json:"sha,omitempty"` // the commit for "commit"; HEAD's id when the side is HEAD
}

// DiffOptions select how a view's diff is computed.
type DiffOptions struct {
	Context    int    // context lines around each change, 0 to MaxContext
	Whitespace string // "" or WhitespaceIgnore
}

// Validate rejects options Git would be asked to run with.
func (o DiffOptions) Validate() error {
	if o.Context < 0 || o.Context > MaxContext {
		return fmt.Errorf("context %d is outside 0 to %d", o.Context, MaxContext)
	}
	switch o.Whitespace {
	case "", WhitespaceIgnore:
		return nil
	}
	return fmt.Errorf("unknown whitespace option %q", o.Whitespace)
}

// ViewDiff is one view with its diff.
type ViewDiff struct {
	View        View    `json:"view"`
	Label       string  `json:"label"`       // "a1b2c3d Add OAuth callback handler", "Staged"
	Description string  `json:"description"` // one line on what the view includes
	Old         Version `json:"old"`
	New         Version `json:"new"`
	ETag        string  `json:"etag"`
	// TooLarge means the diff exceeded the output cap: Files is empty and
	// the view can't be shown.
	TooLarge bool `json:"too_large,omitempty"`
	// Truncated means the daemon cut the file list at its cap; a client
	// never sets it.
	Truncated bool `json:"truncated,omitempty"`
	// Stale: the daemon answers from its cache while the client is away,
	// so this may not be what the repository holds now. A client never
	// sets it.
	Stale bool `json:"stale,omitempty"`
	// Commits is how many commits a commits view spans; 0 for other views.
	Commits  int         `json:"commits,omitempty"`
	Warnings []string    `json:"warnings,omitempty"`
	Files    []diff.File `json:"files"`
}

// MaxBlobBytes is the largest blob content a source returns.
const MaxBlobBytes = 1 << 20

// ErrTooLarge reports content larger than MaxBlobBytes.
var ErrTooLarge = errors.New("content larger than 1 MiB")

// Source answers everything the UI needs about a review.
type Source interface {
	// Stack resolves the scope now.
	Stack(ctx context.Context) (*Stack, error)
	// History returns up to limit commits of the first-parent chain older
	// than before (a commit id). With before empty, the first page starts
	// below the scope's base, so it holds no commit of the stack. more
	// reports whether older commits remain.
	History(ctx context.Context, before string, limit int) (commits []Commit, more bool, err error)
	// Diff returns one view's diff.
	Diff(ctx context.Context, v View, opts DiffOptions) (*ViewDiff, error)
	// Blobs returns the content of each id it can produce, at most
	// MaxBlobBytes each; larger content is an error.
	Blobs(ctx context.Context, ids []string) (map[string][]byte, error)
}
