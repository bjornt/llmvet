package daemon

import (
	"strings"
	"testing"

	"llmvet/internal/diff"
	"llmvet/internal/review"
)

func intPtr(n int) *int { return &n }

func blobID(c byte) string { return strings.Repeat(string(c), 40) }

// TestValidateDiffRefusesWhatItCan'tCut checks the answers a client can't
// be trusted to keep sane: a view marked truncated stays untruncated
// unless the daemon cut it, a negative commit count and too many hunks
// are errors, and a long section is cut.
func TestValidateDiffRefusesWhatItCanNotCut(t *testing.T) {
	v := review.View{Kind: review.ViewStaged}
	vd := &review.ViewDiff{View: v, ETag: `"e"`, Old: review.Version{Kind: review.VersionIndex}, New: review.Version{Kind: review.VersionWorktree},
		Truncated: true, Stale: true, Files: []diff.File{{Path: "a", OldPath: "a", Status: diff.StatusModified, Kind: diff.KindText, Hunks: []diff.Hunk{{OldStart: 1, NewStart: 1}}}}}
	if err := validateDiff(vd, 40, v); err != nil {
		t.Fatalf("valid diff: %v", err)
	}
	if vd.Truncated || vd.Stale {
		t.Error("a client-set truncated or stale flag survived")
	}
	vd.Truncated, vd.Commits = false, -1
	if err := validateDiff(vd, 40, v); err == nil || !strings.Contains(err.Error(), "commit count") {
		t.Errorf("negative commit count: %v", err)
	}
	vd.Commits = 0
	hunks := make([]diff.Hunk, MaxHunksPerFile+1)
	vd.Files[0].Hunks = hunks
	if err := validateDiff(vd, 40, v); err == nil || !strings.Contains(err.Error(), "hunks") {
		t.Errorf("too many hunks: %v", err)
	}
	vd.Files[0].Hunks = []diff.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1, Section: strings.Repeat("s", MaxLabel+10), Lines: []diff.Line{{Type: "context", Old: new(1), New: intPtr(1)}}}}
	if err := validateDiff(vd, 40, v); err != nil {
		t.Fatalf("diff with a long section: %v", err)
	}
	if n := len(vd.Files[0].Hunks[0].Section); n > MaxLabel {
		t.Errorf("section of %d characters wasn't cut", n)
	}
	// A file list over the cap is cut and marked.
	vd.Files = make([]diff.File, MaxFilesPerView+5)
	for i := range vd.Files {
		vd.Files[i] = diff.File{Path: "a", OldPath: "a", Status: diff.StatusModified, Kind: diff.KindText}
	}
	if err := validateDiff(vd, 40, v); err != nil || !vd.Truncated || len(vd.Files) != MaxFilesPerView {
		t.Errorf("files over the cap: %v, truncated %v, %d files", err, vd.Truncated, len(vd.Files))
	}
}

func TestValidateStackRefusesNegativeStats(t *testing.T) {
	st := &review.Stack{Head: blobID('a'), Uncommitted: &review.Uncommitted{Staged: review.LayerStats{Files: -1}}}
	if err := validateStack(st, 40); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Errorf("negative layer stats: %v", err)
	}
	st.Uncommitted = &review.Uncommitted{Staged: review.LayerStats{Files: 1}}
	st.Stale = true
	if err := validateStack(st, 40); err != nil {
		t.Errorf("valid stack: %v", err)
	}
	if st.Stale {
		t.Error("a client-set stale flag survived")
	}
	st.Commits = []review.Commit{{SHA: "not-an-id"}}
	if err := validateStack(st, 40); err == nil {
		t.Error("a commit without an id was accepted")
	}
}
