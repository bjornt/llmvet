package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"llmvet/internal/diff"
	"llmvet/internal/git"
)

// attrNames are the attributes that make Git convert a working-tree file
// before it is compared or stored.
var attrNames = []string{"text", "eol", "filter", "working-tree-encoding"}

// Diff returns one view's diff.
func (s *GitSource) Diff(ctx context.Context, v View, opts DiffOptions) (*ViewDiff, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	vd := &ViewDiff{View: v, Warnings: []string{}, Files: []diff.File{}}
	var options, revisions []string
	worktree := false // whether the new side of changed files is the working tree
	switch v.Kind {
	case ViewCommits:
		parent, label, description, count, err := s.commitsView(ctx, v)
		if err != nil {
			return nil, err
		}
		vd.Commits = count
		vd.Label, vd.Description = label, description
		vd.Old = s.commitVersion(parent)
		vd.New = Version{Kind: VersionCommit, SHA: v.To}
		if parent == "" {
			// The oldest commit is a root: its side is the empty tree.
			parent = s.emptyTreeID()
		}
		revisions = []string{parent, v.To}
	case ViewStaged:
		options = []string{"--cached"}
		head, err := s.headCommit(ctx)
		if err != nil {
			return nil, err
		}
		vd.Old, vd.New = s.commitVersion(head), Version{Kind: VersionIndex}
		vd.Label, vd.Description = "Staged", "Staged changes"
	case ViewUnstaged:
		worktree = true
		vd.Old, vd.New = Version{Kind: VersionIndex}, Version{Kind: VersionWorktree}
		vd.Label = "Unstaged"
	case ViewUncommitted:
		worktree = true
		head, err := s.headCommit(ctx)
		if err != nil {
			return nil, err
		}
		vd.Old, vd.New = s.commitVersion(head), Version{Kind: VersionWorktree}
		vd.Label = "Uncommitted"
		if head != "" {
			revisions = []string{head}
		} else {
			// Before the first commit, HEAD's side is the empty tree.
			revisions = []string{s.emptyTreeID()}
		}
	default:
		return nil, fmt.Errorf("unknown view kind %q", v.Kind)
	}
	// One invocation carries the raw entries and the patches of one state.
	options = append([]string{"--patch-with-raw", "-z"}, options...)
	if opts.Whitespace == WhitespaceIgnore {
		options = append(options, "-w")
	}

	out, err := s.g.Diff(ctx, s.cap(), opts.Context, options, revisions)
	if errors.Is(err, git.ErrTooLarge) {
		// The view exists but can't be shown whole.
		vd.TooLarge = true
		vd.ETag = fmt.Sprintf(`"large:%s"`, v.String())
		if worktree {
			vd.Description = vd.Label + " changes, too large to show"
		}
		return vd, nil
	}
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}
	files, err := diff.Parse(out)
	if err != nil {
		return nil, err
	}

	// Commit and index sides are objects: their first bytes decide whether
	// the file is binary, whatever .gitattributes says.
	ids := map[string]bool{}
	// Only a text file's sides can turn out to be binary; a symlink,
	// submodule, binary or special file names no id to look up.
	for i := range files {
		f := &files[i]
		if f.Kind != diff.KindText {
			continue
		}
		if f.OldID != "" {
			ids[f.OldID] = true
		}
		if f.NewID != "" && !(worktree && f.Status != diff.StatusDeleted) {
			ids[f.NewID] = true
		}
	}
	prefixes, sizes, err := s.objectPrefixes(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range files {
		f := &files[i]
		if f.Kind != diff.KindText {
			continue
		}
		for _, id := range []string{f.OldID, f.NewID} {
			if p, ok := prefixes[id]; ok && diff.IsBinary(p) {
				f.Kind, f.Binary, f.Hunks, f.Size = diff.KindBinary, true, nil, sizes[id]
				break
			}
		}
	}

	untrackedCount := 0
	var untrackedPaths []string
	if worktree {
		var err error
		var warnings []string
		if untrackedPaths, warnings, err = s.addWorktree(ctx, &files, opts); err != nil {
			return nil, err
		}
		vd.Warnings = append(vd.Warnings, warnings...)
		untrackedCount = len(untrackedPaths)
	}
	for i := range files {
		if path.Base(files[i].Path) == ".gitattributes" || path.Base(files[i].OldPath) == ".gitattributes" {
			vd.Warnings = append(vd.Warnings, WarningGitAttributes)
			break
		}
	}
	vd.Files = files
	// A directory holding a repository is an untracked path, not a file.
	paths := false
	for _, p := range untrackedPaths {
		paths = paths || strings.HasSuffix(p, "/")
	}
	switch {
	case !worktree:
	case paths && untrackedCount == 1:
		vd.Description = fmt.Sprintf("%s changes, including 1 untracked path", vd.Label)
	case paths:
		vd.Description = fmt.Sprintf("%s changes, including %d untracked paths", vd.Label, untrackedCount)
	case untrackedCount == 1:
		vd.Description = fmt.Sprintf("%s changes, including %d untracked file", vd.Label, untrackedCount)
	case untrackedCount > 1:
		vd.Description = fmt.Sprintf("%s changes, including %d untracked files", vd.Label, untrackedCount)
	default:
		vd.Description = vd.Label + " changes"
	}

	if v.Kind == ViewCommits {
		// A commits view is immutable: its identity is the view and options.
		vd.ETag = fmt.Sprintf(`"v1:%s:U%d:%s"`, v.String(), opts.Context, opts.Whitespace)
		return vd, nil
	}
	h := sha256.New()
	fmt.Fprintf(h, "U%d:%s\n", opts.Context, opts.Whitespace)
	h.Write(out)
	for i := range files {
		fmt.Fprintf(h, "%s %s %s\n", files[i].Path, files[i].OldID, files[i].NewID)
	}
	vd.ETag = `"` + hex.EncodeToString(h.Sum(nil))[:20] + `"`
	return vd, nil
}

func (s *GitSource) commitVersion(sha string) Version {
	if sha == "" {
		return Version{Kind: VersionEmpty}
	}
	return Version{Kind: VersionCommit, SHA: sha}
}

// commitsView validates a commits view and returns the commit its diff starts
// from (the first parent of From, or "" for a root), its label and its
// description. From must lie on To's first-parent chain.
func (s *GitSource) commitsView(ctx context.Context, v View) (parent, label, description string, count int, err error) {
	if !s.g.ValidID(v.From) || !s.g.ValidID(v.To) {
		return "", "", "", 0, fmt.Errorf("unknown view %q", v.String())
	}
	chain, err := s.firstParentChain(ctx, v.To)
	if err != nil {
		return "", "", "", 0, err
	}
	count = 0
	for i, sha := range chain {
		if sha == v.From {
			count = i + 1
			break
		}
	}
	if count == 0 {
		return "", "", "", 0, fmt.Errorf("commit %s is not a first-parent ancestor of %s", v.From, v.To)
	}
	parent = s.parentOf(ctx, v.From)
	to, err := s.commit(ctx, v.To)
	if err != nil {
		return "", "", "", 0, err
	}
	span := to.Short
	if count == 1 {
		return parent, to.Short + " " + to.Subject, fmt.Sprintf("1 commit %s; uncommitted changes not included", span), count, nil
	}
	from, err := s.commit(ctx, v.From)
	if err != nil {
		return "", "", "", 0, err
	}
	span = from.Short + "–" + to.Short
	return parent, fmt.Sprintf("%s (%d commits)", span, count), fmt.Sprintf("%d commits %s; uncommitted changes not included", count, span), count, nil
}

// addWorktree completes a diff whose new side is the working tree: it reads
// every changed regular file and every untracked file through the root,
// decides binary-ness from the content, and gives each file the id of its
// content. It returns the untracked paths and a warning for each unmerged
// path whose diff Git couldn't produce.
func (s *GitSource) addWorktree(ctx context.Context, files *[]diff.File, opts DiffOptions) (untracked []string, warnings []string, err error) {
	untracked, err = s.untracked(ctx)
	if err != nil {
		return nil, nil, err
	}
	var regular []string
	for i := range *files {
		f := &(*files)[i]
		if f.Status == diff.StatusDeleted || f.Kind != diff.KindText {
			continue
		}
		regular = append(regular, f.Path)
	}
	for _, p := range untracked {
		if !strings.HasSuffix(p, "/") {
			regular = append(regular, p)
		}
	}
	converted, err := s.convertedPaths(ctx, regular)
	if err != nil {
		return nil, nil, err
	}

	ids := map[string]string{}
	for i := range *files {
		f := &(*files)[i]
		switch f.Kind {
		case diff.KindSymlink:
			if f.Status == diff.StatusDeleted {
				continue
			}
			// A symlink's content is its target, which is read and never opened.
			if wf, err := s.work.read(f.Path); err == nil && wf.kind == fileSymlink {
				f.NewID, f.Lossy = wf.id, !utf8.Valid(wf.data)
			}
		case diff.KindSubmodule:
			continue
		default:
			if f.Status == diff.StatusDeleted {
				continue
			}
			if f.Status == diff.StatusUnmerged {
				if err := s.diffUnmerged(ctx, f, converted[f.Path], opts); err != nil {
					warnings = append(warnings, WarningUnmergedDiff)
				}
			} else {
				s.applyWorktree(f, converted[f.Path])
			}
		}
		if f.NewID != "" {
			ids[f.Path] = f.NewID
		}
	}
	for _, p := range untracked {
		f, ok := s.untrackedFile(p, converted[p])
		if !ok {
			continue
		}
		*files = append(*files, f)
		if f.NewID != "" {
			ids[f.Path] = f.NewID
		}
	}
	s.mu.Lock()
	s.worktreeIDs = ids
	s.mu.Unlock()
	return untracked, warnings, nil
}

// diffUnmerged gives an unmerged path the diff Git doesn't print for it: the
// working-tree file, conflict markers included, against the "ours" stage
// (stage 2), asked from Git for this one path. The path keeps its unmerged
// status. A working-tree file that can't be read, or isn't a regular file,
// leaves the path as parsed, like any other unreadable file: unmerged,
// without hunks. When Git can't diff the file, or the patch doesn't describe
// the path, the path is left the same way and the error is returned, so that
// the view can say so.
func (s *GitSource) diffUnmerged(ctx context.Context, f *diff.File, converted bool, opts DiffOptions) error {
	wf, err := s.work.read(f.Path)
	if err != nil || wf.kind != fileRegular {
		return nil
	}
	f.NewMode = wf.mode
	if diff.IsBinary(wf.data) {
		f.Kind, f.Binary, f.Size = diff.KindBinary, true, wf.size
		if !converted && wf.size <= MaxBlobBytes {
			f.NewID = wf.id
		}
		return nil
	}
	options := []string{"--no-renames"}
	if opts.Whitespace == WhitespaceIgnore {
		options = append(options, "-w")
	}
	// The pathspec is literal, so no character of a hostile name is a glob.
	out, err := s.g.Diff(ctx, s.cap(), opts.Context, options, []string{f.OldID, "--", ":(literal)" + f.Path})
	if err != nil {
		return fmt.Errorf("diff of the working-tree file: %w", err)
	}
	e := diff.RawEntry{OldMode: f.OldMode, NewMode: wf.mode, OldID: f.OldID, Status: "U", Path: f.Path, OldPath: f.Path}
	patched, err := diff.ParsePatch(out, e)
	if err != nil {
		return fmt.Errorf("patch for the working-tree file: %w", err)
	}
	f.Hunks, f.Lossy = patched.Hunks, patched.Lossy
	if converted {
		f.Converted = true
	} else if wf.size <= MaxBlobBytes {
		f.NewID = wf.id
	}
	return nil
}

// applyWorktree completes a tracked file whose new side is the working tree.
// A file that can't be read keeps the diff Git produced and gets no id.
func (s *GitSource) applyWorktree(f *diff.File, converted bool) {
	wf, err := s.work.read(f.Path)
	if err != nil {
		return
	}
	switch wf.kind {
	case fileRegular:
		if diff.IsBinary(wf.data) {
			f.Kind, f.Binary, f.Hunks, f.Size = diff.KindBinary, true, nil, wf.size
		} else if wf.size > MaxBlobBytes {
			f.Size = wf.size
		}
		if converted {
			// The diff shows converted content, which isn't what the file holds.
			f.Converted, f.NewID = true, ""
		} else {
			f.NewID = wf.id
		}
	case fileDir:
		f.Kind, f.Hunks = diff.KindNested, nil
	case fileSpecial:
		f.Kind, f.Hunks = diff.KindSpecial, nil
	}
}

// untrackedFile describes one untracked path; ok is false for a path that
// no longer exists.
func (s *GitSource) untrackedFile(path string, converted bool) (f diff.File, ok bool) {
	f = diff.File{Path: strings.TrimSuffix(path, "/"), OldPath: strings.TrimSuffix(path, "/"), Status: diff.StatusAdded, OldMode: "000000", Kind: diff.KindText, Untracked: true, Hunks: []diff.Hunk{}}
	wf, err := s.work.read(path)
	if err != nil {
		return f, false
	}
	switch wf.kind {
	case fileSymlink:
		f.Kind, f.NewMode, f.NewID = diff.KindSymlink, wf.mode, wf.id
		f.Hunks = contentHunks(&f, wf.data)
	case fileDir:
		f.Kind = diff.KindNested
	case fileSpecial:
		f.Kind = diff.KindSpecial
	default:
		f.NewMode = wf.mode
		switch {
		case diff.IsBinary(wf.data):
			f.Kind, f.Binary, f.Size = diff.KindBinary, true, wf.size
			if !converted {
				f.NewID = wf.id
			}
		case wf.size > MaxBlobBytes:
			f.Kind, f.Size = diff.KindTooLarge, wf.size
		default:
			f.Hunks = contentHunks(&f, wf.data)
			if converted {
				f.Converted = true
			} else {
				f.NewID = wf.id
			}
		}
	}
	return f, true
}

// contentHunks renders whole content as one hunk adding every line, and
// marks the file lossy when the content isn't valid UTF-8.
func contentHunks(f *diff.File, content []byte) []diff.Hunk {
	lines := bytes.Split(bytes.TrimSuffix(content, []byte("\n")), []byte("\n"))
	if len(content) == 0 {
		lines = nil
	}
	f.Lossy = !utf8.Valid(content)
	h := diff.Hunk{OldStart: 0, NewStart: 1, NewLines: len(lines), Lines: []diff.Line{}}
	for _, l := range lines {
		n := len(h.Lines) + 1
		h.Lines = append(h.Lines, diff.Line{Type: "insert", New: &n, Content: strings.ToValidUTF8(string(l), "\uFFFD")})
	}
	return []diff.Hunk{h}
}

// convertedPaths returns the paths Git converts for a diff (line endings or a
// filter), so their working-tree content differs from what the diff shows.
// Symlinks are never converted.
func (s *GitSource) convertedPaths(ctx context.Context, paths []string) (map[string]bool, error) {
	converted := map[string]bool{}
	if len(paths) == 0 {
		return converted, nil
	}
	out, err := s.run(ctx, "config", "--get", "core.autocrlf")
	autocrlf := ""
	if err == nil {
		autocrlf = strings.TrimSpace(strings.ToLower(string(out)))
	} else if exitCode(err) != 1 {
		return nil, err
	}
	if autocrlf == "true" || autocrlf == "input" {
		for _, p := range paths {
			converted[p] = true
		}
		return converted, nil
	}
	input := []byte(strings.Join(paths, "\x00") + "\x00")
	out, err = s.g.Run(ctx, git.DefaultOutputCap, input, append([]string{"check-attr", "-z", "--stdin"}, attrNames...)...)
	if err != nil {
		return nil, fmt.Errorf("git check-attr: %w", err)
	}
	fields, err := git.SplitNUL(out)
	// Each path reports every attribute in turn: path, attribute, value.
	if err != nil || len(fields) != len(paths)*len(attrNames)*3 {
		return nil, errors.New("git check-attr: malformed output")
	}
	for i := 0; i+2 < len(fields); i += 3 {
		if value := fields[i+2]; value != "unspecified" && value != "" {
			converted[fields[i]] = true
		}
	}
	return converted, nil
}
