package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"llmvet/internal/git"
)

// maxChain bounds the first-parent walk that validates a commits view.
const maxChain = 10000

// logFormat lists a commit's fields, NUL-separated, body last, so that a
// commit message can't forge a field boundary: Git stops its output at a NUL
// in a message.
const logFormat = "%H%x00%P%x00%an%x00%ae%x00%aI%x00%cn%x00%ce%x00%cI%x00%s%x00%b"

const logFields = 10

// GitSource is a Source over a local repository: history, signatures, blobs
// and the working tree. Working-tree reads go through one os.Root (7.5).
type GitSource struct {
	g     *git.Runner
	scope Scope
	root  *os.Root
	work  worktreeReader

	mu sync.Mutex
	// commits caches metadata and stats by id; sigs caches signature checks;
	// checking holds ids whose check is running.
	commits  map[string]*Commit
	sigs     map[string]Signature
	checking map[string]bool
	// worktreeIDs maps each working-tree path of the most recent diff to the
	// blob id of its content then. It is the only way an id leads back to a
	// file: no request carries a path.
	worktreeIDs map[string]string
	emptyTree   string
}

// OpenGitSource opens the repository around the working directory.
func OpenGitSource(ctx context.Context, scope Scope) (*GitSource, error) {
	return OpenGitSourceAt(ctx, "", scope)
}

// OpenGitSourceAt opens the repository around dir.
func OpenGitSourceAt(ctx context.Context, dir string, scope Scope) (*GitSource, error) {
	g, err := git.Open(ctx, dir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(g.Dir)
	if err != nil {
		return nil, fmt.Errorf("open repository %s: %w", g.Dir, err)
	}
	s := &GitSource{
		g:           g,
		scope:       scope,
		root:        root,
		commits:     map[string]*Commit{},
		sigs:        map[string]Signature{},
		checking:    map[string]bool{},
		worktreeIDs: map[string]string{},
	}
	s.work = worktreeReader{root: root, hashLen: g.HashLen}
	return s, nil
}

// Close releases the working-tree root.
func (s *GitSource) Close() error { return s.root.Close() }

func (s *GitSource) run(ctx context.Context, args ...string) ([]byte, error) {
	return s.g.Run(ctx, git.DefaultOutputCap, nil, args...)
}

// exitCode returns the exit status of a failed Git command, or 0 for other
// errors.
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 0
}

func (s *GitSource) headCommit(ctx context.Context) (string, error) {
	out, err := s.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", "HEAD^{commit}")
	if err != nil {
		if exitCode(err) != 0 {
			// Before the first commit, HEAD names no commit.
			return "", nil
		}
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if !s.g.ValidID(sha) {
		return "", fmt.Errorf("HEAD resolved to %q", sha)
	}
	return sha, nil
}

// resolveCommit turns a revision expression into a full commit id.
func (s *GitSource) resolveCommit(ctx context.Context, expr string) (string, error) {
	out, err := s.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", expr+"^{commit}")
	if err != nil {
		if exitCode(err) == 1 {
			return "", fmt.Errorf("unknown revision %q", expr)
		}
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if !s.g.ValidID(sha) {
		return "", fmt.Errorf("revision %q resolved to %q", expr, sha)
	}
	return sha, nil
}

// parentOf returns the first parent of a commit, or "" for a root commit.
func (s *GitSource) parentOf(ctx context.Context, sha string) string {
	out, err := s.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", sha+"^1")
	if err != nil || !s.g.ValidID(strings.TrimSpace(string(out))) {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (s *GitSource) mergeBase(ctx context.Context, a, b string) (string, error) {
	out, err := s.run(ctx, "merge-base", "--end-of-options", a, b)
	if err != nil {
		return "", fmt.Errorf("%s and %s share no history", a, b)
	}
	return strings.TrimSpace(string(out)), nil
}

// firstParentChain lists the first-parent chain from sha down, newest first.
func (s *GitSource) firstParentChain(ctx context.Context, sha string) ([]string, error) {
	out, err := s.run(ctx, "rev-list", "--first-parent", "--max-count="+strconv.Itoa(maxChain), "--end-of-options", sha)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (s *GitSource) logCommits(ctx context.Context, options []string, revisions ...string) ([]Commit, error) {
	args := []string{"log", "--first-parent", "-z", "--no-show-signature", "--no-color", "--format=" + logFormat}
	args = append(args, options...)
	args = append(args, "--end-of-options")
	out, err := s.run(ctx, append(args, revisions...)...)
	if err != nil {
		return nil, err
	}
	fields, err := git.SplitNUL(out)
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	if len(fields)%logFields != 0 {
		return nil, fmt.Errorf("git log: %d fields, not a multiple of %d", len(fields), logFields)
	}
	commits := make([]Commit, 0, len(fields)/logFields)
	for i := 0; i < len(fields); i += logFields {
		c, err := parseCommit(fields[i : i+logFields])
		if err != nil {
			return nil, err
		}
		commits = append(commits, c)
	}
	return commits, nil
}

func parseCommit(f []string) (Commit, error) {
	c := Commit{SHA: f[0], Parents: strings.Fields(f[1]), Body: strings.TrimRight(f[9], "\n")}
	if len(f) != logFields || c.SHA == "" {
		return c, errors.New("commit without id")
	}
	c.Short = c.SHA[:min(7, len(c.SHA))]
	c.Subject = f[8]
	c.Author = Person{Name: f[2], Email: f[3]}
	c.Committer = Person{Name: f[5], Email: f[6]}
	var err error
	if c.Author.Date, err = time.Parse(time.RFC3339, f[4]); err != nil {
		return c, fmt.Errorf("commit %s: author date: %w", c.Short, err)
	}
	if c.Committer.Date, err = time.Parse(time.RFC3339, f[7]); err != nil {
		return c, fmt.Errorf("commit %s: committer date: %w", c.Short, err)
	}
	return c, nil
}

// commit returns a commit's metadata and stats from the cache, or Git.
func (s *GitSource) commit(ctx context.Context, sha string) (*Commit, error) {
	s.mu.Lock()
	cached, ok := s.commits[sha]
	s.mu.Unlock()
	if ok {
		c := *cached
		c.Signature = s.signature(ctx, sha)
		return &c, nil
	}
	commits, err := s.logCommits(ctx, []string{"--max-count=1"}, sha)
	if err != nil {
		return nil, err
	}
	if len(commits) != 1 || commits[0].SHA != sha {
		return nil, fmt.Errorf("commit %s not found", sha)
	}
	c := commits[0]
	if _, err := s.setStats(ctx, &c); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.commits[sha] = &c
	s.mu.Unlock()
	c.Signature = s.signature(ctx, sha)
	return &c, nil
}

// setStats fills a commit's stats from its diff against its first parent, or
// against the empty tree for a root commit, and returns the paths it changes.
func (s *GitSource) setStats(ctx context.Context, c *Commit) ([]string, error) {
	old := ""
	var err error
	if len(c.Parents) > 0 {
		old = c.Parents[0]
	} else if old, err = s.emptyTreeID(ctx); err != nil {
		return nil, err
	}
	out, err := s.numstat(ctx, "--end-of-options", old, c.SHA)
	if err != nil {
		return nil, err
	}
	var paths []string
	c.Stats, paths = parseNumstat(out)
	return paths, nil
}

// numstat runs `git diff --numstat -z` over revisions, with --no-renames so
// that every record is one path.
func (s *GitSource) numstat(ctx context.Context, revisions ...string) ([]byte, error) {
	args := []string{"diff", "--no-color", "--no-textconv", "--no-renames", "--numstat", "-z"}
	return s.run(ctx, append(args, revisions...)...)
}

// parseNumstat sums a numstat listing and returns the paths it names.
func parseNumstat(out []byte) (LayerStats, []string) {
	var st LayerStats
	var paths []string
	fields, err := git.SplitNUL(out)
	if err != nil {
		return st, nil
	}
	for _, record := range fields {
		// A record is "added<TAB>deleted<TAB>path"; a binary file counts as
		// "-" on both sides.
		parts := strings.SplitN(record, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		if a, err := strconv.Atoi(parts[0]); err == nil {
			st.Added += a
		}
		if d, err := strconv.Atoi(parts[1]); err == nil {
			st.Deleted += d
		}
		st.Files++
		paths = append(paths, parts[2])
	}
	return st, paths
}

// touchesGitAttributes reports whether a path is a .gitattributes file.
func touchesGitAttributes(paths []string) bool {
	for _, p := range paths {
		if path.Base(p) == ".gitattributes" {
			return true
		}
	}
	return false
}

func (s *GitSource) emptyTreeID(ctx context.Context) (string, error) {
	if s.emptyTree != "" {
		return s.emptyTree, nil
	}
	out, err := s.run(ctx, "hash-object", "-t", "tree", "--stdin")
	if err != nil {
		return "", err
	}
	s.emptyTree = strings.TrimSpace(string(out))
	if !s.g.ValidID(s.emptyTree) {
		return "", fmt.Errorf("empty tree id %q", s.emptyTree)
	}
	return s.emptyTree, nil
}

// Stack resolves the scope now.
func (s *GitSource) Stack(ctx context.Context) (*Stack, error) {
	head, err := s.headCommit(ctx)
	if err != nil {
		return nil, err
	}
	branch, _ := s.run(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	st := &Stack{Head: head, Branch: strings.TrimSpace(string(branch)), Commits: []Commit{}, Warnings: []string{}}
	fp := sha256.New()
	fmt.Fprintf(fp, "head %s\n", head)

	// below is where the stack's first-parent history ends.
	below := head
	attributesChanged := false
	if s.scope.BaseExpr != "" {
		base, err := s.resolveCommit(ctx, s.scope.BaseExpr)
		if err != nil {
			return nil, err
		}
		tip, err := s.resolveCommit(ctx, s.scope.TipExpr)
		if err != nil {
			return nil, err
		}
		if base, err = s.mergeBase(ctx, base, tip); err != nil {
			return nil, err
		}
		below = base
		fmt.Fprintf(fp, "base %s\n", base)
		if st.Base, err = s.commit(ctx, base); err != nil {
			return nil, err
		}
		commits, err := s.logCommits(ctx, nil, base+".."+tip)
		if err != nil {
			return nil, err
		}
		for i := range commits {
			paths, err := s.setStats(ctx, &commits[i])
			if err != nil {
				return nil, err
			}
			attributesChanged = attributesChanged || touchesGitAttributes(paths)
			commits[i].Signature = s.signature(ctx, commits[i].SHA)
			fmt.Fprintf(fp, "commit %s\n", commits[i].SHA)
		}
		st.Commits = commits
		if tip != head {
			// The scope ends before HEAD: the uncommitted layers aren't in it.
			st.MoreHistory = s.parentOf(ctx, below) != ""
			st.Fingerprint = hex.EncodeToString(fp.Sum(nil))
			if attributesChanged {
				st.Warnings = append(st.Warnings, WarningGitAttributes)
			}
			return st, nil
		}
	}

	stagedOut, err := s.numstat(ctx, "--cached")
	if err != nil {
		return nil, err
	}
	unstagedOut, err := s.numstat(ctx)
	if err != nil {
		return nil, err
	}
	untracked, err := s.untracked(ctx)
	if err != nil {
		return nil, err
	}
	staged, stagedPaths := parseNumstat(stagedOut)
	unstaged, unstagedPaths := parseNumstat(unstagedOut)
	unstaged.Untracked = len(untracked)
	st.Uncommitted = &Uncommitted{Staged: staged, Unstaged: unstaged}
	fp.Write(stagedOut)
	fp.Write(unstagedOut)
	for _, p := range untracked {
		fmt.Fprintf(fp, "untracked %s\n", p)
	}
	st.MoreHistory = s.parentOf(ctx, below) != ""
	st.Fingerprint = hex.EncodeToString(fp.Sum(nil))
	if attributesChanged || touchesGitAttributes(stagedPaths) || touchesGitAttributes(unstagedPaths) {
		st.Warnings = append(st.Warnings, WarningGitAttributes)
	}
	return st, nil
}

// untracked lists the untracked files Git would offer to add.
func (s *GitSource) untracked(ctx context.Context) ([]string, error) {
	out, err := s.run(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	paths, err := git.SplitNUL(out)
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return paths, nil
}

// History returns commits of the first-parent chain older than before, or
// than the scope's tip when before is empty.
func (s *GitSource) History(ctx context.Context, before string, limit int) ([]Commit, bool, error) {
	if limit < 1 || limit > MaxHistoryPage {
		return nil, false, fmt.Errorf("limit %d is outside 1 to %d", limit, MaxHistoryPage)
	}
	start := ""
	var err error
	if before != "" {
		if !s.g.ValidID(before) {
			return nil, false, fmt.Errorf("unknown commit %q", before)
		}
		start = s.parentOf(ctx, before)
	} else if start, err = s.tipCommit(ctx); err != nil {
		return nil, false, err
	}
	if start == "" {
		return []Commit{}, false, nil
	}
	got, err := s.logCommits(ctx, []string{"--max-count=" + strconv.Itoa(limit+1)}, start)
	if err != nil {
		return nil, false, err
	}
	more := len(got) > limit
	if more {
		got = got[:limit]
	}
	for i := range got {
		if _, err := s.setStats(ctx, &got[i]); err != nil {
			return nil, false, err
		}
		got[i].Signature = s.signature(ctx, got[i].SHA)
	}
	return got, more, nil
}

// tipCommit is the scope's tip: its B, or HEAD with no range.
func (s *GitSource) tipCommit(ctx context.Context) (string, error) {
	if s.scope.BaseExpr != "" {
		return s.resolveCommit(ctx, s.scope.TipExpr)
	}
	return s.headCommit(ctx)
}

// signature returns a commit's signature status: a cached result, or
// pending. Checking is slow, so it only runs in CheckSignatures.
func (s *GitSource) signature(ctx context.Context, sha string) Signature {
	s.mu.Lock()
	sig, ok := s.sigs[sha]
	s.mu.Unlock()
	if !ok {
		return Signature{Status: SigPending}
	}
	return sig
}

// CheckSignatures checks the signatures of a stack's commits, newest first,
// and of its base, updating the stack in place. A commit whose check fails
// keeps its status; results are cached, so a later stack reports them.
func (s *GitSource) CheckSignatures(ctx context.Context, st *Stack) error {
	if st == nil {
		return nil
	}
	var shas []string
	for i := range st.Commits {
		shas = append(shas, st.Commits[i].SHA)
	}
	if st.Base != nil {
		shas = append(shas, st.Base.SHA)
	}
	var firstErr error
	for _, sha := range shas {
		sig, err := s.checkSignature(ctx, sha)
		if err != nil && firstErr == nil {
			firstErr = err
			continue
		}
		for i := range st.Commits {
			if st.Commits[i].SHA == sha {
				st.Commits[i].Signature = sig
			}
		}
		if st.Base != nil && st.Base.SHA == sha {
			st.Base.Signature = sig
		}
	}
	return firstErr
}

// checkSignature checks one commit's signature unless a check is already
// running for it, and caches the result.
func (s *GitSource) checkSignature(ctx context.Context, sha string) (Signature, error) {
	s.mu.Lock()
	if sig, ok := s.sigs[sha]; ok {
		s.mu.Unlock()
		return sig, nil
	}
	if s.checking[sha] {
		s.mu.Unlock()
		return Signature{Status: SigPending}, nil
	}
	s.checking[sha] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.checking, sha)
		s.mu.Unlock()
	}()

	out, err := s.run(ctx, "log", "-1", "-z", "--no-show-signature", "--format=%G?%x00%GS%x00%GK", "--end-of-options", sha)
	if err != nil {
		return Signature{Status: SigPending}, err
	}
	fields, err := git.SplitNUL(out)
	if err != nil || len(fields) != 3 {
		return Signature{Status: SigPending}, fmt.Errorf("signature of %s: malformed output", sha[:7])
	}
	sig := Signature{Status: signatureStatus(fields[0]), Signer: fields[1], Key: fields[2]}
	s.mu.Lock()
	s.sigs[sha] = sig
	s.mu.Unlock()
	return sig, nil
}

func signatureStatus(code string) string {
	switch code {
	case "G":
		return SigGood
	case "B":
		return SigBad
	case "U":
		return SigUntrusted
	case "X":
		return SigExpired
	case "Y":
		return SigExpiredKey
	case "R":
		return SigRevokedKey
	case "E":
		return SigUnverifiable
	case "N", "":
		return SigNone
	}
	return SigUnverifiable
}
