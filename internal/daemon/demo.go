package daemon

import (
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"llmvet/internal/diff"
	"llmvet/internal/review"
)

//go:embed demo.json
var demoJSON []byte

// demoData is scripts/demo-data.mjs's output.
type demoData struct {
	Repo struct {
		Name, Toplevel, Branch string
	}
	Commits []struct {
		Sha, Short, Subject string
		Signature           struct{ Status string }
	}
	Views    map[string][]demoFile
	Overall  string
	Comments []struct {
		View, Path, Side, Body string
		Line, End              int
		Anchor                 []string
		Outdated               bool
	}
}

// demoSource is the review.Source of the sample data: four commits, staged
// and unstaged changes, untracked files, and the prototype's comments.
type demoSource struct {
	data *demoData
	// diffs are the views' diffs, with blob ids computed once.
	diffs map[string]*review.ViewDiff
	stack *review.Stack
	blobs map[string][]byte
}

// AddDemoReview adds the sample-data review to the daemon, in memory.
func (d *Daemon) AddDemoReview(baseURL string) error {
	src, comments, err := newDemoSource()
	if err != nil {
		return err
	}
	cred := credential{ID: "demo", Name: "host", Trusted: true}
	r := NewReview("r_demo", baseURL+"/r/r_demo", "payments-api · main..", cred, 40, src)
	d.mu.Lock()
	r.Comments, r.CommentsVersion = comments, 1
	r.Demo = true
	r.HostLabel, r.Repo = "demo", RepoInfo{Name: src.data.Repo.Name, Toplevel: src.data.Repo.Toplevel, Branch: src.data.Repo.Branch}
	r.Scope = review.Scope{Requested: "main..", BaseExpr: "main", TipExpr: "HEAD"}
	r.State = StateOpen
	r.Created, r.Updated = time.Now(), time.Now()
	d.reviews[r.ID] = r
	d.mu.Unlock()
	return nil
}

// Stack returns the sample stack.
func (s *demoSource) Stack(context.Context) (*review.Stack, error) { return cloneStack(s.stack), nil }

// History returns the sample's older commits: none below the base.
func (s *demoSource) History(context.Context, string, int) ([]review.Commit, bool, error) {
	return []review.Commit{}, false, nil
}

// Diff returns one sample view's diff, with a stable ETag.
func (s *demoSource) Diff(_ context.Context, v review.View, opts review.DiffOptions) (*review.ViewDiff, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	vd, ok := s.diffs[v.String()]
	if !ok {
		return nil, &WireError{Code: "not_found", Message: "unknown view"}
	}
	out := cloneViewDiff(vd)
	if opts.Context != review.DefaultContext {
		out.ETag = fmt.Sprintf(`"v1:%s:U%d:%s"`, v.String(), opts.Context, opts.Whitespace)
	}
	return out, nil
}

// Blobs returns sample content by its id.
func (s *demoSource) Blobs(_ context.Context, ids []string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, id := range ids {
		if b, ok := s.blobs[id]; ok {
			out[id] = b
		}
	}
	return out, nil
}

// newDemoSource reads the sample data into a source and the review's
// comments.
func newDemoSource() (*demoSource, []*Comment, error) {
	var data demoData
	if err := json.Unmarshal(demoJSON, &data); err != nil {
		return nil, nil, err
	}
	s := &demoSource{data: &data, diffs: map[string]*review.ViewDiff{}, blobs: map[string][]byte{}}
	if err := s.build(); err != nil {
		return nil, nil, err
	}
	comments, err := s.buildComments()
	if err != nil {
		return nil, nil, err
	}
	for _, c := range comments {
		if c.OID != "" {
			s.blobs[c.OID] = nil
		}
	}
	return s, comments, nil
}

// build turns the sample data into a stack and the views' diffs.
func (s *demoSource) build() error {
	var commits []review.Commit
	now := time.Date(2026, 12, 6, 10, 41, 7, 0, time.UTC)
	person := review.Person{Name: "Claude", Email: "agent@sandbox.invalid", Date: now}
	for i, c := range s.data.Commits {
		sig := review.Signature{Status: c.Signature.Status}
		if sig.Status == "good" {
			sig.Key = "agent-signing-key"
		}
		commits = append(commits, review.Commit{SHA: c.Sha, Short: c.Short, Subject: c.Subject,
			Parents: []string{"9f8e7d6000000000000000000000000000000000"}, Author: person, Committer: person,
			Signature: sig, Stats: review.LayerStats{Files: 1, Added: 1}})
		_ = i
	}
	s.stack = &review.Stack{
		Fingerprint: "demo", Head: commits[0].SHA, Branch: s.data.Repo.Branch,
		Uncommitted: &review.Uncommitted{Staged: review.LayerStats{Files: 1, Added: 15, Deleted: 1}, Unstaged: review.LayerStats{Files: 4, Added: 12, Deleted: 2, Untracked: 3}},
		Commits:     commits,
		Base:        &review.Commit{SHA: commits[0].Parents[0], Short: "9f8e7d6", Subject: "Wire up the auth service"},
	}
	for view, files := range s.data.Views {
		v, err := s.viewOf(view)
		if err != nil {
			return err
		}
		vd := &review.ViewDiff{View: v, Old: review.Version{Kind: review.VersionCommit}, New: review.Version{Kind: review.VersionCommit, SHA: v.To}, Warnings: []string{}}
		switch v.Kind {
		case review.ViewStaged:
			vd.Old = review.Version{Kind: review.VersionCommit, SHA: s.stack.Head}
			vd.New = review.Version{Kind: review.VersionIndex}
			vd.Label, vd.Description = "Staged", "Staged changes"
		case review.ViewUnstaged:
			vd.Old, vd.New = review.Version{Kind: review.VersionIndex}, review.Version{Kind: review.VersionWorktree}
			vd.Label, vd.Description = "Unstaged", "Unstaged changes, including 3 untracked files"
		default:
			vd.Label = fmt.Sprintf("%s–%s (%d commits)", commits[len(commits)-1].Short, commits[0].Short, vd.Commits)
			if vd.Commits == 1 {
				vd.Label = v.To[:7] + " " + s.commit(v.To).Subject
			}
			vd.Description = fmt.Sprintf("%d commits; uncommitted changes not included", max(vd.Commits, 1))
			if v.From == commits[len(commits)-1].SHA {
				vd.Old = review.Version{Kind: review.VersionEmpty}
			} else {
				vd.Old = review.Version{Kind: review.VersionCommit, SHA: s.commit(v.From).Parents[0]}
			}
		}
		for _, f := range files {
			file, err := s.file(f)
			if err != nil {
				return err
			}
			vd.Files = append(vd.Files, file)
		}
		vd.ETag = fmt.Sprintf(`"v1:%s:U%d:%s"`, v.String(), review.DefaultContext, "")
		s.diffs[v.String()] = vd
	}
	return nil
}

// viewOf turns the sample's view name into a view: a commit's short id,
// the run of all commits, or an uncommitted layer.
func (s *demoSource) viewOf(name string) (review.View, error) {
	last := s.data.Commits[len(s.data.Commits)-1]
	switch name {
	case "range":
		return review.View{Kind: review.ViewCommits, From: last.Sha, To: s.data.Commits[0].Sha}, nil
	case "Staged":
		return review.View{Kind: review.ViewStaged}, nil
	case "Unstaged":
		return review.View{Kind: review.ViewUnstaged}, nil
	}
	for _, c := range s.data.Commits {
		if c.Short == name {
			return review.View{Kind: review.ViewCommits, From: c.Sha, To: c.Sha}, nil
		}
	}
	return review.View{}, fmt.Errorf("unknown sample view %q", name)
}

func (s *demoSource) commit(sha string) *review.Commit {
	for i := range s.stack.Commits {
		if s.stack.Commits[i].SHA == sha {
			return &s.stack.Commits[i]
		}
	}
	return &review.Commit{SHA: sha}
}

// blobID is the Git object id of content.
func demoBlobID(content []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

type demoFile = struct {
	Path, Status, Kind, Target string
	Untracked                  bool
	Hunks                      []struct {
		OldStart           int `json:"o"`
		NewStart           int `json:"n"`
		OldLines, NewLines int
		Lines              []struct {
			Type, Content string
			Old, New      *int
		}
	}
}

// file turns one sample file into a diff.File whose sides have blob ids:
// the lines the sample shows for that side are its content.
func (s *demoSource) file(d demoFile) (diff.File, error) {
	f := diff.File{Path: d.Path, OldPath: d.Path, Status: d.Status, Kind: d.Kind, Untracked: d.Untracked,
		OldMode: "100644", NewMode: "100644", Hunks: []diff.Hunk{}}
	if d.Kind == "" || d.Kind == "text" {
		f.Kind = diff.KindText
	}
	var old, new []byte
	for _, h := range d.Hunks {
		hunk := diff.Hunk{OldStart: h.OldStart, NewStart: h.NewStart, Lines: []diff.Line{}}
		for _, l := range h.Lines {
			line := diff.Line{Type: l.Type, Old: l.Old, New: l.New, Content: l.Content}
			hunk.Lines = append(hunk.Lines, line)
			switch l.Type {
			case "insert":
				hunk.NewLines++
			case "delete":
				hunk.OldLines++
			default:
				hunk.OldLines, hunk.NewLines = hunk.OldLines+1, hunk.NewLines+1
			}
			switch l.Type {
			case "context":
				old = append(old, l.Content...)
				old = append(old, '\n')
				new = append(new, l.Content...)
				new = append(new, '\n')
			case "delete":
				old = append(old, l.Content...)
				old = append(old, '\n')
			case "insert":
				new = append(new, l.Content...)
				new = append(new, '\n')
			}
		}
		f.Hunks = append(f.Hunks, hunk)
	}
	if d.Kind == "symlink" {
		f.Kind, f.NewMode = diff.KindSymlink, "120000"
		new = []byte(d.Target)
	}
	if d.Kind == "binary" {
		f.Kind, f.Binary, f.Size = diff.KindBinary, true, 48<<10
		return f, nil
	}
	if old != nil && f.Status != "added" {
		f.OldID = demoBlobID(old)
		s.blobs[f.OldID] = old
	}
	if new != nil && f.Status != "deleted" {
		f.NewID = demoBlobID(new)
		s.blobs[f.NewID] = new
	}
	return f, nil
}

// buildComments anchors the sample's comments in their views.
func (s *demoSource) buildComments() ([]*Comment, error) {
	var comments []*Comment
	overall := &Comment{ID: "c_00000000000000000000000000000000o1", Body: s.data.Overall, Created: time.Now()}
	comments = append(comments, overall)
	for i, c := range s.data.Comments {
		v, err := s.viewOf(c.View)
		if err != nil {
			return nil, err
		}
		vd := s.diffs[v.String()]
		if vd == nil {
			return nil, fmt.Errorf("comment %d: no view %q", i, c.View)
		}
		oid, oldPath := "", ""
		for _, f := range vd.Files {
			if f.Path == c.Path {
				oid = f.NewID
				oldPath = f.OldPath
			}
		}
		kind := "added"
		if c.Side == "old" {
			kind = "removed"
		}
		now := time.Now()
		comments = append(comments, &Comment{
			ID: fmt.Sprintf("c_%032x", i+1), View: &v, ViewLabel: viewLabel(&v, vd, s.stack), Commits: vd.Commits, Root: vd.Old.Kind == review.VersionEmpty, ETag: vd.ETag,
			Path: c.Path, OldPath: oldPath, Side: c.Side, StartLine: c.Line, EndLine: c.End,
			Version: vd.New, OID: oid, Anchor: c.Anchor, LineKinds: kind, Outdated: c.Outdated,
			Body: c.Body, Created: now, Updated: now,
		})
	}
	return comments, nil
}
