// Package prompt builds the text a finished review hands the agent: the
// reviewer's comments as the client prints them on stdout, as the UI
// previews them and as MCP returns them. Everything a repository controls
// is sanitised on the way in, so no control byte reaches a terminal.
package prompt

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Decisions, as Input.Decision and Report.Decision.
const (
	DecisionSubmit  = "submit"
	DecisionApprove = "approve"
	DecisionDiscard = "discard"
)

// Sides of a comment's lines.
const (
	SideOld = "old"
	SideNew = "new"
)

// First lines of the prompt, per decision.
const (
	SubmitFirstLine  = "The reviewer left the following comments on your changes. Address each one, then re-run the review."
	ApproveFirstLine = "The reviewer approved your changes and left the following notes. No changes are required."
)

// maxCodeLines is how many commented lines the prompt shows; the rest of a
// longer comment is counted.
const maxCodeLines = 5

// Scope names what was reviewed.
type Scope struct {
	Requested string // as typed: "main..", "" for the uncommitted changes only
	Branch    string // "" when detached
	Head      string // the full id of HEAD, "" before the first commit
	Base      string // the full id of the range's base, "" without a range
	// Unknown: the daemon couldn't learn what the scope resolved to (the
	// client is away and no stack was ever fetched).
	Unknown bool `json:"-"`
}

// Comment is one comment with everything the prompt shows about it.
type Comment struct {
	View      string   // the view's short form, as in URLs
	ViewLabel string   // "Commit a1b2c3d (subject)", "Staged", …
	Path      string   // the file's path on the new side
	OldPath   string   // the file's path on the old side when renamed
	Side      string   // "old" or "new"
	StartLine int      // first commented line, numbered on Side
	EndLine   int      // last commented line
	LineKinds string   // "added", "removed", "unchanged" or "mixed"
	Anchor    []string // the commented lines, as shown
	Outdated  bool     // the lines changed since the comment was made
	Body      string   // the reviewer's text
	// Overall marks the review's overall comment, which has no location.
	Overall bool
}

// Input is everything the prompt needs.
type Input struct {
	Decision string
	Scope    Scope
	// Commits lists the stack's commit ids newest first; they order the
	// commit views among the comments.
	Commits []string
	// Comments holds every comment of the review in any order.
	Comments []Comment
}

// Format renders the prompt text of a finished review.
func Format(in Input) string {
	if in.Decision == DecisionDiscard || in.Decision == DecisionApprove && len(in.Comments) == 0 {
		// A discarded review and an approval with nothing to say print
		// nothing.
		return ""
	}
	var b strings.Builder
	if in.Decision == DecisionApprove {
		b.WriteString(ApproveFirstLine)
	} else {
		b.WriteString(SubmitFirstLine)
	}
	b.WriteString("\n\n")
	b.WriteString(ScopeLine(in.Scope))
	b.WriteString("\n")
	for _, c := range sorted(in) {
		b.WriteString("\n")
		writeComment(&b, c)
	}
	return b.String()
}

// ScopeLine names what was reviewed and the commits the comments refer to.
func ScopeLine(s Scope) string {
	where := ""
	if s.Branch != "" {
		where = " on branch " + Text(s.Branch)
	}
	what := "uncommitted changes"
	if s.Requested != "" {
		what = Text(s.Requested)
	}
	if s.Unknown && s.Requested != "" {
		return fmt.Sprintf("Review of %s%s (HEAD unknown).", what, where)
	}
	if s.Head == "" {
		return fmt.Sprintf("Review of %s%s (no commits yet).", what, where)
	}
	detail := fmt.Sprintf(" (HEAD %s", Short(s.Head))
	if s.Base != "" {
		detail += ", base " + Short(s.Base)
	}
	return fmt.Sprintf("Review of %s%s%s).", what, where, detail)
}

// Short returns the abbreviation of an object id, as the stack prints it.
func Short(id string) string {
	if len(id) > 7 {
		return id[:7]
	}
	return id
}

// writeComment writes one block: the location, the commented lines and the
// body.
func writeComment(b *strings.Builder, c Comment) {
	if c.Overall {
		b.WriteString("Overall:\n")
	} else {
		b.WriteString(Text(c.ViewLabel))
		b.WriteString(": ")
		b.WriteString(Path(displayPath(c)))
		if c.StartLine == c.EndLine {
			fmt.Fprintf(b, ":%d", c.StartLine)
		} else {
			fmt.Fprintf(b, ":%d-%d", c.StartLine, c.EndLine)
		}
		b.WriteString(" (" + kinds(c))
		if c.Outdated {
			b.WriteString(", outdated: these lines changed since the comment")
		}
		b.WriteString(")\n")
		// At most five lines: four, then how many more there are.
		for _, l := range c.Anchor[:min(len(c.Anchor), maxCodeLines-1)] {
			b.WriteString("    ")
			b.WriteString(Text(l))
			b.WriteString("\n")
		}
		if n := len(c.Anchor) - (maxCodeLines - 1); n > 0 {
			fmt.Fprintf(b, "    … (%d more line%s)\n", n, plural(n))
		}
	}
	writeBody(b, c.Body)
}

// displayPath is the path the agent should open: the old one for lines
// removed from a renamed file.
func displayPath(c Comment) string {
	if c.Side == SideOld && c.OldPath != "" {
		return c.OldPath
	}
	return c.Path
}

// kinds names what the commented lines were in the view's diff.
func kinds(c Comment) string {
	n := plural(c.EndLine - c.StartLine + 1)
	switch c.LineKinds {
	case "added":
		return "added line" + n
	case "removed":
		return "removed line" + n
	case "unchanged":
		return "unchanged line" + n
	default:
		return "changed lines"
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// writeBody writes the reviewer's text, each line prefixed "> ".
func writeBody(b *strings.Builder, body string) {
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		b.WriteString("> ")
		b.WriteString(Text(line))
		b.WriteString("\n")
	}
}

// Report is the JSON the client prints for --json. Strings are as the
// repository holds them; only Text is sanitised.
type Report struct {
	Decision string        `json:"decision"`
	ReviewID string        `json:"review_id"`
	URL      string        `json:"url"`
	Scope    ScopeInfo     `json:"scope"`
	Text     string        `json:"text"`
	Overall  string        `json:"overall,omitempty"`
	Comments []CommentInfo `json:"comments"`
}

// ScopeInfo is the scope in the JSON report.
type ScopeInfo struct {
	Requested string `json:"requested"`
	Base      string `json:"base,omitempty"`
	Head      string `json:"head,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

// CommentInfo is one comment in the JSON report.
type CommentInfo struct {
	View       string   `json:"view"`
	ViewLabel  string   `json:"view_label"`
	Path       string   `json:"path"`
	PathQuoted bool     `json:"path_quoted,omitempty"` // the path isn't valid UTF-8, so it's C-quoted
	Side       string   `json:"side"`
	StartLine  int      `json:"start_line"`
	EndLine    int      `json:"end_line"`
	LineKinds  string   `json:"line_kinds"`
	AnchorText []string `json:"anchor_text"`
	Outdated   bool     `json:"outdated"`
	Body       string   `json:"body"`
}

// JSON renders the report of a finished review. id and url name the review.
func JSON(in Input, reviewID, url string) ([]byte, error) {
	r := Report{
		Decision: in.Decision,
		ReviewID: reviewID,
		URL:      url,
		Scope: ScopeInfo{
			Requested: in.Scope.Requested,
			Base:      in.Scope.Base,
			Head:      in.Scope.Head,
			Branch:    in.Scope.Branch,
		},
		Text:     Format(in),
		Comments: []CommentInfo{},
	}
	for _, c := range sorted(in) {
		if c.Overall {
			r.Overall = c.Body
			continue
		}
		p := displayPath(c)
		quoted := !utf8.ValidString(p)
		if quoted {
			p = quotePath(p)
		}
		r.Comments = append(r.Comments, CommentInfo{
			View:       c.View,
			ViewLabel:  c.ViewLabel,
			Path:       p,
			PathQuoted: quoted,
			Side:       c.Side,
			StartLine:  c.StartLine,
			EndLine:    c.EndLine,
			LineKinds:  c.LineKinds,
			AnchorText: c.Anchor,
			Outdated:   c.Outdated,
			Body:       c.Body,
		})
	}
	return json.Marshal(r)
}

// viewOrder returns the view's group and, for commit views, its newest
// commit and the position of its oldest one.
func viewOrder(c Comment) (group int, to string, from string) {
	from, to, hasTo := strings.Cut(c.View, "-")
	if !hasTo {
		to = from
	}
	switch c.View {
	case "unstaged":
		return 0, "", ""
	case "staged":
		return 1, "", ""
	case "uncommitted":
		return 2, "", ""
	}
	return 3, to, from
}

// sorted orders the comments as the prompt lists them: the overall comment
// first; then views in stack order (Unstaged, Staged, Uncommitted, then
// commit views by their newest commit, newest first, a wider run before a
// narrower one with the same newest commit); then by path and line.
func sorted(in Input) []Comment {
	position := make(map[string]int, len(in.Commits))
	for i, sha := range in.Commits {
		position[sha] = i
	}
	// A commit outside the stack sorts after every one in it, by id.
	after := len(in.Commits)
	rank := func(sha string) int {
		if i, ok := position[sha]; ok {
			return i
		}
		return after
	}
	less := func(a, b Comment) bool {
		if a.Overall != b.Overall {
			return a.Overall
		}
		ga, ta, fa := viewOrder(a)
		gb, tb, fb := viewOrder(b)
		if ga != gb {
			return ga < gb
		}
		if ga != 3 {
			return locationLess(a, b)
		}
		// Newest commit first.
		if ra, rb := rank(ta), rank(tb); ra != rb {
			return ra < rb
		}
		if ta != tb {
			return ta < tb
		}
		// The same newest commit: the wider run (an older first commit)
		// comes first.
		if rf, rff := rank(fa), rank(fb); rf != rff {
			return rf > rff
		}
		if fa != fb {
			return fa > fb
		}
		return locationLess(a, b)
	}
	// A stable sort keeps comments of one location in creation order.
	ordered := append([]Comment(nil), in.Comments...)
	sort.SliceStable(ordered, func(i, j int) bool { return less(ordered[i], ordered[j]) })
	return ordered
}

func locationLess(a, b Comment) bool {
	pa, pb := displayPath(a), displayPath(b)
	if pa != pb {
		return pa < pb
	}
	if a.StartLine != b.StartLine {
		return a.StartLine < b.StartLine
	}
	return a.EndLine < b.EndLine
}
