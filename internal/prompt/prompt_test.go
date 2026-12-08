package prompt

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"llmvet/internal/gittest"
)

func TestFormat_MatchesPlanExample(t *testing.T) {
	b, single := strings.Repeat("b", 40), strings.Repeat("c", 40)
	in := Input{
		Decision: DecisionSubmit,
		Scope:    Scope{Requested: "main..", Branch: "agent/oauth-refresh", Head: "e4f5a6b0000", Base: "9f8e7d60000"},
		Comments: []Comment{
			{View: "staged", ViewLabel: "Staged", Path: "docs/notes.md", Side: SideNew, StartLine: 3, EndLine: 3, LineKinds: "added", Anchor: []string{"TODO: remove before merge"}, Body: "Drop this before committing."},
			{View: single, ViewLabel: "Commit a1b2c3d (Add OAuth callback handler)", Path: "internal/auth/callback.go", Side: SideNew, StartLine: 42, EndLine: 42, LineKinds: "added", Anchor: []string{"if tok.Expiry.Before(now) {"}, Outdated: true, Body: "Why not reuse validateToken()?"},
			{View: "unstaged", ViewLabel: "Unstaged", Path: "web/src/App.tsx", Side: SideOld, StartLine: 7, EndLine: 7, LineKinds: "removed", Anchor: []string{"import { reportWebVitals } from './vitals';"}, Body: "Keep this import, it's used in production builds."},
			{View: "a0000000-" + b, ViewLabel: "Commits a1b2c3d^..e4f5a6b (4 commits)", Path: "internal/auth/token.go", Side: SideNew, StartLine: 10, EndLine: 14, LineKinds: "added", Anchor: []string{"func refresh(tok *Token) error {", "\tif tok == nil {", "\t\treturn errNilToken", "\t}", "\t// last line"}, Body: "This block duplicates the helper in util.go."},
			{Overall: true, Body: "Good direction. Please squash the two test commits."},
		},
	}
	want := `The reviewer left the following comments on your changes. Address each one, then re-run the review.

Review of main.. on branch agent/oauth-refresh (HEAD e4f5a6b, base 9f8e7d6).

Overall:
> Good direction. Please squash the two test commits.

Unstaged: web/src/App.tsx:7 (removed line)
    import { reportWebVitals } from './vitals';
> Keep this import, it's used in production builds.

Staged: docs/notes.md:3 (added line)
    TODO: remove before merge
> Drop this before committing.

Commits a1b2c3d^..e4f5a6b (4 commits): internal/auth/token.go:10-14 (added lines)
    func refresh(tok *Token) error {
    	if tok == nil {
    		return errNilToken
    	}
    … (1 more line)
> This block duplicates the helper in util.go.

Commit a1b2c3d (Add OAuth callback handler): internal/auth/callback.go:42 (added line, outdated: these lines changed since the comment)
    if tok.Expiry.Before(now) {
> Why not reuse validateToken()?
`
	if got := Format(in); got != want {
		dir := t.TempDir()
		os.WriteFile(dir+"/want", []byte(want), 0o600)
		os.WriteFile(dir+"/got", []byte(got), 0o600)
		d, _ := exec.Command("diff", "-u", "--label", "want", "--label", "got", dir+"/want", dir+"/got").Output()
		t.Errorf("prompt mismatch.\n%s", d)
	}
}

func TestFormat_ApproveFramingAndScopeForms(t *testing.T) {
	in := Input{Decision: DecisionApprove, Scope: Scope{Head: "e4f5a6b"}, Comments: []Comment{{Overall: true, Body: "Ship it."}}}
	want := ApproveFirstLine + "\n\nReview of uncommitted changes (HEAD e4f5a6b).\n\nOverall:\n> Ship it.\n"
	if got := Format(in); got != want {
		t.Errorf("approve prompt = %q, want %q", got, want)
	}
	in.Scope = Scope{Requested: "main..feature", Head: "e4f5a6b"}
	want = ApproveFirstLine + "\n\nReview of main..feature (HEAD e4f5a6b).\n\nOverall:\n> Ship it.\n"
	if got := Format(in); got != want {
		t.Errorf("detached prompt = %q, want %q", got, want)
	}
	in.Scope, in.Comments = Scope{}, nil
	// Approving with nothing to say prints nothing.
	if got := Format(in); got != "" {
		t.Errorf("approve without comments = %q, want empty", got)
	}
}

// TestFormat_Order checks the order of views: the overall comment, the
// uncommitted layers in stack order, commit views newest first, a wider run
// before a narrower one with the same newest commit, a commit outside the
// stack after them, and path and line within a view.
func TestFormat_Order(t *testing.T) {
	ids := []string{"c0000000000000000000000000000000000000003", "c0000000000000000000000000000000000000002", "c0000000000000000000000000000000000000001", "c0000000000000000000000000000000000000000"}
	c := func(view, path string, line int) Comment {
		return Comment{View: view, ViewLabel: view, Path: path, Side: SideNew, StartLine: line, EndLine: line, Anchor: []string{"x"}, Body: "b"}
	}
	in := Input{Decision: DecisionSubmit, Commits: ids, Comments: []Comment{
		c(ids[2]+"-"+ids[0], "wide", 1),
		c(ids[0], "one", 1),
		c("uncommitted", "u", 1),
		c("staged", "s", 9),
		c("staged", "s", 2),
		c(ids[1]+"-"+ids[0], "narrow", 1),
		c(ids[0], "a", 1),
		c("unstaged", "x", 1),
		c("d0000000000000000000000000000000000000000", "history", 1),
		{Overall: true, Body: "overall"},
	}}
	var got []string
	for _, cm := range sorted(in) {
		if cm.Overall {
			got = append(got, "overall")
			continue
		}
		got = append(got, cm.Path)
	}
	want := "overall,x,s,s,u,wide,narrow,a,one,history"
	if strings.Join(got, ",") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
	in.Comments = []Comment{c("staged", "s", 9), c("staged", "s", 2)}
	if first := sorted(in)[0].StartLine; first != 2 {
		t.Errorf("first comment in the view is on line %d, want 2", first)
	}
}

func TestFormat_RenamedFileRemovedLines(t *testing.T) {
	in := Input{Decision: DecisionSubmit, Comments: []Comment{{View: "staged", ViewLabel: "Staged", Path: "new/name.go", OldPath: "old/name.go", Side: SideOld, StartLine: 3, EndLine: 3, LineKinds: "removed", Anchor: []string{"x"}, Body: "b"}}}
	if got := Format(in); !strings.Contains(got, "Staged: old/name.go:3 (removed line)\n") {
		t.Errorf("a removed line of a renamed file names its old path: %q", got)
	}
	in.Comments[0].Side = SideNew
	if got := Format(in); !strings.Contains(got, "Staged: new/name.go:3 (removed line)\n") {
		t.Errorf("a new-side line of a renamed file names its new path: %q", got)
	}
}

func TestFormat_LineKinds(t *testing.T) {
	for kinds, want := range map[string]string{
		"added": "added lines", "removed": "removed lines", "unchanged": "unchanged lines", "mixed": "changed lines",
	} {
		in := Input{Decision: DecisionSubmit, Comments: []Comment{{View: "staged", ViewLabel: "Staged", Path: "p", Side: SideNew, StartLine: 1, EndLine: 2, LineKinds: kinds, Anchor: []string{"a", "b"}, Body: "b"}}}
		if got := Format(in); !strings.Contains(got, "("+want+")") {
			t.Errorf("kinds %s: %q lacks %q", kinds, got, want)
		}
	}
}

func TestFormat_BodyAndAnchorEdges(t *testing.T) {
	var anchor []string
	for i := range 7 {
		anchor = append(anchor, "line"+string(rune('0'+i)))
	}
	in := Input{Decision: DecisionSubmit, Comments: []Comment{{View: "staged", ViewLabel: "Staged", Path: "p", Side: SideNew, StartLine: 1, EndLine: 7, LineKinds: "added", Anchor: anchor, Body: "first\r\nsecond\n\nlast"}}}
	got := Format(in)
	for _, want := range []string{"    line0\n", "    line3\n", "    … (3 more lines)\n", "> first\n> second\n> \n> last\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "line4") {
		t.Errorf("a comment shows at most four lines and counts the rest: %q", got)
	}
}

func TestText_SanitisesInvisibleCharacters(t *testing.T) {
	cases := map[string]string{
		"plain text, café \t tab": "plain text, café \t tab",
		"a\u001bb":                "a<U+001B>b",
		"\x07":                    "<U+0007>",
		"a\u202Eb":                "a<U+202E>b",
		"e\u202Dg":                "e<U+202D>g",
		"\u200Bx":                 "<U+200B>x",
		"\ufeff":                  "<U+FEFF>",
		"\x7f":                    "<U+007F>",
		"\u0085":                  "<U+0085>",
		"\u200E":                  "<U+200E>",
		"\u2068":                  "<U+2068>",
		"\U000E0001":              "\U000E0001",
		"\n":                      "<U+000A>",
	}
	for in, want := range cases {
		if got := Text(in); got != want {
			t.Errorf("Text(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Text("a\xffb"); got != "a\ufffdb" {
		t.Errorf("invalid UTF-8 = %q", got)
	}
}

func TestPath_CQuotesHostileNames(t *testing.T) {
	cases := map[string]string{
		"src/main.go":     "src/main.go",
		"web/\ttab.ts":    `"web/\ttab.ts"`,
		`dir"quote/x`:     `"dir\"quote/x"`,
		`back\slash`:      `"back\\slash"`,
		"a\x7fb":          `"a\177b"`,
		"café/é.txt":      "café/é.txt",
		"a\xffb":          `"a\377b"`,
		"日本/\U0001F600go": "日本/\U0001F600go",
	}
	for in, want := range cases {
		if got := Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSubject_Truncates(t *testing.T) {
	got := Subject(strings.Repeat("é", 90))
	if n := len([]rune(got)); n != 81 || !strings.HasSuffix(got, "…") {
		t.Errorf("Subject length = %d runes, want 81 with an ellipsis: %q", n, got)
	}
	if got := Subject("a\u001bb"); got != "a<U+001B>b" {
		t.Errorf("subject keeps control: %q", got)
	}
}

func TestJSON_Report(t *testing.T) {
	in := Input{Decision: DecisionSubmit, Scope: Scope{Requested: "main..", Branch: "b"}, Comments: []Comment{
		{Overall: true, Body: "overall"},
		{View: "staged", ViewLabel: "Staged", Path: "a\tb", Side: SideNew, StartLine: 1, EndLine: 1, LineKinds: "added", Anchor: []string{"x"}, Body: "note\u001b"},
		{View: "staged", ViewLabel: "Staged", Path: "bad\xffpath", Side: SideNew, StartLine: 1, EndLine: 1, LineKinds: "added", Anchor: []string{"x"}, Body: "b"},
	}}
	raw, err := JSON(in, "r_1", "http://127.0.0.1:7417/r/r_1")
	if err != nil {
		t.Fatal(err)
	}
	var report Report
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	// A path with a tab is given raw: JSON escapes the tab. Only a path
	// that isn't valid UTF-8 is quoted.
	if report.Overall != "overall" || len(report.Comments) != 2 || report.Comments[0].PathQuoted || report.Comments[0].Path != "a\tb" || report.Comments[0].Body != "note\u001b" {
		t.Errorf("report = %+v", report)
	}
	// Only text is sanitised; the rest is JSON-escaped.
	if !report.Comments[1].PathQuoted || report.Comments[1].Path != `"bad\377path"` {
		t.Errorf("a path that isn't UTF-8 is quoted and flagged: %+v", report.Comments[1])
	}
	if strings.Contains(report.Text, "\x1b") {
		t.Errorf("control byte leaked into text: %q", report.Text)
	}
	if !report.Comments[1].PathQuoted || report.Comments[1].Path != `"bad\377path"` {
		t.Errorf("a path that isn't UTF-8 is quoted and flagged: %+v", report.Comments[1])
	}
	if strings.Contains(report.Comments[0].AnchorText[0], "<U+") {
		t.Errorf("anchor text was sanitised in JSON: %q", report.Comments[0].AnchorText)
	}
}

// TestPath_MatchesGit: Path prints a name as Git does with
// core.quotePath=true, for a C1 control (U+009B), an invalid byte and a
// plain name.
func TestPath_MatchesGit(t *testing.T) {
	dir := gittest.New(t).Dir
	names := []string{"plain.txt", "c\u009b" + ".txt", "bad\xff.txt"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("git", "-c", "core.quotePath=true", "ls-files")
	cmd.Dir = dir
	add := exec.Command("git", "add", "-A")
	add.Dir = dir
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v: %s", err, out)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		lines = append(lines, line)
	}
	for _, name := range names {
		if !slices.Contains(lines, Path(name)) {
			t.Errorf("Path(%q) = %q; Git prints %q", name, Path(name), lines)
		}
	}
}
