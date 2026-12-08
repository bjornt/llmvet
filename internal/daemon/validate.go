package daemon

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"unicode/utf8"

	"llmvet/internal/diff"
	"llmvet/internal/review"
)

// Caps on repository content, applied on arrival. Content over a cap is cut
// and the view or stack marked, or the response refused when cutting would
// change what it means.
const (
	MaxPathBytes    = 4096
	MaxSubject      = 1024
	MaxBody         = 64 << 10
	MaxHostLabel    = 64 // characters
	MaxFilesPerView = 20000
	MaxHunksPerFile = 100000
	MaxCommits      = 10000
	MaxLabel        = 2048
)

// knownWarnings are the warnings a client may report.
var knownWarnings = map[string]bool{review.WarningGitAttributes: true, review.WarningUnmergedDiff: true}

var knownStatuses = map[string]bool{
	diff.StatusModified: true, diff.StatusAdded: true, diff.StatusDeleted: true,
	diff.StatusRenamed: true, diff.StatusCopied: true, diff.StatusUnmerged: true,
}

var knownKinds = map[string]bool{
	diff.KindText: true, diff.KindBinary: true, diff.KindSymlink: true, diff.KindSubmodule: true,
	diff.KindSpecial: true, diff.KindTooLarge: true, diff.KindNested: true,
}

var knownSignature = map[string]bool{
	review.SigPending: true, review.SigGood: true, review.SigBad: true, review.SigUntrusted: true,
	review.SigExpired: true, review.SigExpiredKey: true, review.SigRevokedKey: true,
	review.SigUnverifiable: true, review.SigNone: true,
}

var knownVersions = map[string]bool{review.VersionCommit: true, review.VersionIndex: true, review.VersionWorktree: true, review.VersionEmpty: true}

// isID reports whether s is a lowercase hex object id of the repository's
// hash length.
func isID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	return isHex(s)
}

// validView reports whether a view is well formed.
func validView(v review.View, hashLen int) bool {
	switch v.Kind {
	case review.ViewStaged, review.ViewUnstaged, review.ViewUncommitted:
		return v.From == "" && v.To == ""
	case review.ViewCommits:
		return isID(v.From, hashLen) && isID(v.To, hashLen)
	}
	return false
}

// parseView reads a view's short form, as a request or a comment names it.
func parseView(s string, hashLen int) (review.View, error) {
	v, err := review.ParseView(s, hashLen)
	if err != nil {
		return v, err
	}
	if !validView(v, hashLen) {
		return review.View{}, fmt.Errorf("unknown view %q", s)
	}
	return v, nil
}

// cut returns at most max bytes of s, on a rune boundary.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// validateStack checks a stack the client sent and cuts its over-long text.
func validateStack(st *review.Stack, hashLen int) error {
	if st == nil {
		return errors.New("no stack")
	}
	if st.Head != "" && !isID(st.Head, hashLen) {
		return fmt.Errorf("head %q is not an id", st.Head)
	}
	if st.Branch != "" {
		st.Branch = cut(st.Branch, 1024)
	}
	st.Fingerprint = cut(st.Fingerprint, 128)
	for _, w := range st.Warnings {
		if !knownWarnings[w] {
			return fmt.Errorf("unknown warning %q", w)
		}
	}
	if err := validateCommits(st.Commits, hashLen, MaxCommits); err != nil {
		return err
	}
	st.Stale = false
	if st.Uncommitted != nil {
		for _, l := range []review.LayerStats{st.Uncommitted.Staged, st.Uncommitted.Unstaged} {
			if l.Files < 0 || l.Added < 0 || l.Deleted < 0 || l.Untracked < 0 {
				return errors.New("negative stats in the uncommitted layers")
			}
		}
	}
	if st.Base != nil {
		one := []review.Commit{*st.Base}
		if err := validateCommits(one, hashLen, 1); err != nil {
			return err
		}
		*st.Base = one[0]
	}
	return nil
}

// validateCommits checks commit metadata and cuts its over-long text.
func validateCommits(cs []review.Commit, hashLen, max int) error {
	if len(cs) > max {
		return fmt.Errorf("%d commits, more than %d", len(cs), max)
	}
	for i := range cs {
		c := &cs[i]
		if !isID(c.SHA, hashLen) {
			return fmt.Errorf("commit %d: id is not an id", i)
		}
		for _, p := range c.Parents {
			if !isID(p, hashLen) {
				return fmt.Errorf("commit %s: parent is not an id", c.SHA[:7])
			}
		}
		if !knownSignature[c.Signature.Status] {
			return fmt.Errorf("commit %s: unknown signature status %q", c.SHA[:7], c.Signature.Status)
		}
		c.Short = cut(c.Short, 64)
		c.Subject = cut(c.Subject, MaxSubject)
		c.Body = cut(c.Body, MaxBody)
		c.Author.Name, c.Author.Email = cut(c.Author.Name, MaxSubject), cut(c.Author.Email, MaxSubject)
		c.Committer.Name, c.Committer.Email = cut(c.Committer.Name, MaxSubject), cut(c.Committer.Email, MaxSubject)
		c.Signature.Signer, c.Signature.Key = cut(c.Signature.Signer, MaxSubject), cut(c.Signature.Key, MaxSubject)
		if c.Stats.Files < 0 || c.Stats.Added < 0 || c.Stats.Deleted < 0 || c.Stats.Untracked < 0 {
			return fmt.Errorf("commit %s: negative stats", c.SHA[:7])
		}
	}
	return nil
}

// validateDiff checks a view's diff the client sent: every id, enum and
// count, so a malformed diff becomes a view error and never a partial
// render. A view with too many files is cut and marked truncated.
func validateDiff(vd *review.ViewDiff, hashLen int, want review.View) error {
	if vd == nil {
		return errors.New("no diff")
	}
	if vd.View != want {
		return errors.New("the diff is of another view")
	}
	if vd.ETag == "" || len(vd.ETag) > 256 {
		return errors.New("missing etag")
	}
	// Only the daemon sets these.
	vd.Truncated, vd.Stale = false, false
	if vd.Commits < 0 {
		return errors.New("negative commit count")
	}
	vd.Label, vd.Description = cut(vd.Label, MaxLabel), cut(vd.Description, MaxLabel)
	for _, w := range vd.Warnings {
		if !knownWarnings[w] {
			return fmt.Errorf("unknown warning %q", w)
		}
	}
	if !knownVersions[vd.Old.Kind] || !knownVersions[vd.New.Kind] {
		return errors.New("unknown version kind")
	}
	for _, v := range []review.Version{vd.Old, vd.New} {
		if v.SHA != "" && !isID(v.SHA, hashLen) {
			return errors.New("a version names something that is not an id")
		}
		if (v.Kind == review.VersionCommit) != (v.SHA != "") {
			return errors.New("a commit version needs an id, and only a commit has one")
		}
	}
	if vd.TooLarge {
		vd.Files = nil
		return nil
	}
	if len(vd.Files) > MaxFilesPerView {
		vd.Files = vd.Files[:MaxFilesPerView]
		vd.Truncated = true
	}
	for i := range vd.Files {
		if err := validateFile(&vd.Files[i], hashLen); err != nil {
			return fmt.Errorf("file %d: %w", i, err)
		}
	}
	return nil
}

func validateFile(f *diff.File, hashLen int) error {
	if f.Path == "" || len(f.Path) > MaxPathBytes || len(f.OldPath) > MaxPathBytes {
		return fmt.Errorf("path %q is empty or longer than %d bytes", cut(f.Path, 64), MaxPathBytes)
	}
	if f.OldPath == "" {
		f.OldPath = f.Path
	}
	if !knownStatuses[f.Status] {
		return fmt.Errorf("unknown status %q", f.Status)
	}
	if !knownKinds[f.Kind] {
		return fmt.Errorf("unknown kind %q", f.Kind)
	}
	for _, m := range []string{f.OldMode, f.NewMode} {
		if m != "" && !validMode(m) {
			return fmt.Errorf("mode %q is not a mode", m)
		}
	}
	for _, id := range []string{f.OldID, f.NewID} {
		if id != "" && !isID(id, hashLen) {
			return fmt.Errorf("blob id %q is not an id", cut(id, 64))
		}
	}
	if f.Size < 0 {
		return errors.New("negative size")
	}
	if len(f.Hunks) > MaxHunksPerFile {
		return fmt.Errorf("%d hunks, more than %d", len(f.Hunks), MaxHunksPerFile)
	}
	var prevOld, prevNew int
	for i := range f.Hunks {
		h := &f.Hunks[i]
		h.Section = cut(h.Section, MaxLabel)
		if err := validateHunk(h, &prevOld, &prevNew); err != nil {
			return fmt.Errorf("hunk %d: %w", i, err)
		}
	}
	return nil
}

func validMode(m string) bool {
	if len(m) != 6 {
		return false
	}
	for i := 0; i < len(m); i++ {
		if m[i] < '0' || m[i] > '7' {
			return false
		}
	}
	return true
}

// validateHunk checks that a hunk's line counts match its lines and that
// line numbers on each side increase by one. prevOld and prevNew carry the
// number after the previous hunk on each side, or zero.
func validateHunk(h *diff.Hunk, prevOld, prevNew *int) error {
	if h.OldStart < 0 || h.NewStart < 0 || h.OldLines < 0 || h.NewLines < 0 {
		return errors.New("negative hunk header")
	}
	if h.OldLines > 0 && h.OldStart == 0 || h.NewLines > 0 && h.NewStart == 0 {
		return errors.New("a hunk with lines starts at zero")
	}
	old, new := h.OldStart, h.NewStart
	var oldCount, newCount int
	for i := range h.Lines {
		l := &h.Lines[i]
		if len(l.Content) > MaxBody {
			l.Content = cut(l.Content, MaxBody)
		}
		switch l.Type {
		case "context":
			if l.Old == nil || l.New == nil {
				return fmt.Errorf("line %d: a context line needs both numbers", i)
			}
		case "insert":
			if l.Old != nil || l.New == nil {
				return fmt.Errorf("line %d: an added line has only a new number", i)
			}
		case "delete":
			if l.New != nil || l.Old == nil {
				return fmt.Errorf("line %d: a removed line has only an old number", i)
			}
		default:
			return fmt.Errorf("line %d: unknown line type %q", i, cut(l.Type, 32))
		}
		if l.Old != nil {
			if *l.Old != old {
				return fmt.Errorf("line %d: old line %d, want %d", i, *l.Old, old)
			}
			if *prevOld != 0 && *l.Old <= *prevOld {
				return fmt.Errorf("line %d: old line %d doesn't increase", i, *l.Old)
			}
			old, *prevOld = *l.Old+1, *l.Old
			oldCount++
		}
		if l.New != nil {
			if *l.New != new {
				return fmt.Errorf("line %d: new line %d, want %d", i, *l.New, new)
			}
			if *prevNew != 0 && *l.New <= *prevNew {
				return fmt.Errorf("line %d: new line %d doesn't increase", i, *l.New)
			}
			new, *prevNew = *l.New+1, *l.New
			newCount++
		}
	}
	if oldCount != h.OldLines || newCount != h.NewLines {
		return fmt.Errorf("header says -%d +%d lines, hunk has %d and %d", h.OldLines, h.NewLines, oldCount, newCount)
	}
	return nil
}

// blobMatches reports whether content hashes to id, as Git names a blob:
// the hash of `blob <size>\0<content>` in the repository's object format.
func HashBlob(content []byte, hashLen int) string {
	var sum []byte
	size := []byte(fmt.Sprintf("blob %d\x00", len(content)))
	if hashLen == 64 {
		h := sha256.New()
		h.Write(size)
		h.Write(content)
		sum = h.Sum(nil)
	} else {
		h := sha1.New()
		h.Write(size)
		h.Write(content)
		sum = h.Sum(nil)
	}
	return hex.EncodeToString(sum)
}

// cloneStack copies a stack, so a caller never shares memory with the cache.
func cloneStack(st *review.Stack) *review.Stack {
	if st == nil {
		return nil
	}
	out := *st
	out.Commits = cloneCommits(st.Commits)
	if st.Uncommitted != nil {
		u := *st.Uncommitted
		out.Uncommitted = &u
	}
	if st.Base != nil {
		b := cloneCommits([]review.Commit{*st.Base})[0]
		out.Base = &b
	}
	out.Warnings = append([]string(nil), st.Warnings...)
	return &out
}

func cloneCommits(cs []review.Commit) []review.Commit {
	out := make([]review.Commit, len(cs))
	for i, c := range cs {
		out[i] = c
		out[i].Parents = append([]string(nil), c.Parents...)
	}
	return out
}

// cloneViewDiff copies a view's diff, hunks and line numbers included.
func cloneViewDiff(vd *review.ViewDiff) *review.ViewDiff {
	if vd == nil {
		return nil
	}
	out := *vd
	out.Warnings = append([]string(nil), vd.Warnings...)
	out.Files = make([]diff.File, len(vd.Files))
	for i, f := range vd.Files {
		out.Files[i] = f
		out.Files[i].Hunks = make([]diff.Hunk, len(f.Hunks))
		for j, h := range f.Hunks {
			out.Files[i].Hunks[j] = h
			out.Files[i].Hunks[j].Lines = make([]diff.Line, len(h.Lines))
			for k, l := range h.Lines {
				nl := l
				if l.Old != nil {
					v := *l.Old
					nl.Old = &v
				}
				if l.New != nil {
					v := *l.New
					nl.New = &v
				}
				out.Files[i].Hunks[j].Lines[k] = nl
			}
		}
	}
	return &out
}
