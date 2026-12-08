package client_test

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"llmvet/internal/client"
	"llmvet/internal/gittest"
	"llmvet/internal/llmvettest"
)

// scratch builds a repository with a commit in main.., a staged change, an
// unstaged change and an untracked file.
func scratch(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.New(t)
	r.Write("base.txt", "base\n")
	r.Commit("base", "base.txt")
	r.Git("branch", "-q", "main")
	r.Write("feat.txt", "one\ntwo\nthree\n")
	r.Commit("Add feature", "feat.txt")
	r.Write("staged.txt", "staged\n")
	r.Add("staged.txt")
	r.Write("work.txt", "work\n")
	r.Write("untracked.txt", "untracked\n")
	return r
}

func head(t *testing.T, r *gittest.Repo) string {
	t.Helper()
	return strings.TrimSpace(r.Git("rev-parse", "HEAD"))
}

// review runs a client against the harness's daemon and returns its exit
// code, stdout and stderr. act runs once the review is registered.
func review(t *testing.T, h *llmvettest.Harness, args []string, o client.Options, act func(id string)) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	o.Server, o.Stdout, o.Stderr = "unix:"+h.Client, &out, &errOut
	o.FingerprintEvery = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- client.Run(ctx, o, args) }()
	var id string
	for range 200 {
		var list []map[string]any
		h.API("GET", "/api/reviews", "", &list)
		if len(list) > 0 {
			id = list[0]["id"].(string)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id == "" {
		time.Sleep(500 * time.Millisecond)
		time.Sleep(300 * time.Millisecond)
		t.Fatalf("the review never registered; client stderr: %q", errOut.String())
	}
	// The client must still be running when the review is acted on.
	select {
	case code := <-done:
		t.Fatalf("the client exited with %d before the review was acted on; stderr: %q", code, errOut.String())
	default:
	}
	act(id)
	select {
	case code := <-done:
		return code, out.String(), errOut.String()
	case <-time.After(30 * time.Second):
		t.Fatal("the client didn't finish")
		return 0, "", ""
	}
}

// comment leaves a comment on line of path in view v through the UI API.
func comment(t *testing.T, h *llmvettest.Harness, id, v, path string, line int, body string) {
	t.Helper()
	var vd map[string]any
	if rec := h.API("GET", "/api/reviews/"+id+"/view?v="+v, "", &vd); rec.Code != 200 {
		t.Fatalf("view %s: status %d", v, rec.Code)
	}
	req, _ := json.Marshal(map[string]any{"view": v, "etag": vd["etag"], "path": path, "side": "new", "start_line": line, "end_line": line, "body": body})
	if code := h.API("POST", "/api/reviews/"+id+"/comments", string(req), nil).Code; code != 201 {
		t.Fatalf("comment on %s: status %d", v, code)
	}
}

func finish(t *testing.T, h *llmvettest.Harness, id, decision string) {
	t.Helper()
	rec := h.API("POST", "/api/reviews/"+id+"/finish", `{"decision":"`+decision+`"}`, nil)
	if rec.Code != 200 {
		t.Fatalf("finish %s: status %d: %s", decision, rec.Code, rec.Body.String())
	}
}

// twoComments leaves one comment on the commit view and one on the staged
// view, then finishes with decision.
func twoComments(t *testing.T, h *llmvettest.Harness, id, feat, decision string) {
	t.Helper()
	comment(t, h, id, feat, "feat.txt", 2, "Why `two`?")
	comment(t, h, id, "staged", "staged.txt", 1, "Drop this.")
	finish(t, h, id, decision)
}

// wantText is the prompt of twoComments' review.
func wantText(feat, first string) *regexp.Regexp {
	return regexp.MustCompile(`(?s)^` + regexp.QuoteMeta(first) + `\n\nReview of main\.\. on branch master \(HEAD ` + feat[:7] + `, base [0-9a-f]{7}\)\.\n\n` +
		`Staged: staged\.txt:1 \(added line\)\n    staged\n> Drop this\.\n\n` +
		`Commit ` + feat[:7] + ` \(Add feature\): feat\.txt:2 \(added line\)\n    two\n> Why ` + "`two`" + `\?\n$`)
}

const submitFirst = "The reviewer left the following comments on your changes. Address each one, then re-run the review."
const approveFirst = "The reviewer approved your changes and left the following notes. No changes are required."

// TestEndToEnd runs the daemon in process and the real client against a
// temporary repository with main..: comments on a commit view and on the
// staged view, then the decision, checking stdout and the exit code.
func TestEndToEnd(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	feat := head(t, r)
	cases := []struct {
		name      string
		decision  string
		exitCode  bool
		json      bool
		wantCode  int
		firstLine string
	}{
		{"submit", "submit", false, false, 0, submitFirst},
		{"submit-exit-code", "submit", true, false, 1, submitFirst},
		{"submit-json", "submit", false, true, 0, submitFirst},
		{"approve-with-notes", "approve", false, false, 0, approveFirst},
		{"approve-with-notes-exit-code", "approve", true, false, 0, approveFirst},
		{"approve-with-notes-json", "approve", true, true, 0, approveFirst},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := llmvettest.Start(t, llmvettest.Options{})
			defer h.Stop()
			code, out, errOut := review(t, h, []string{"main.."}, client.Options{ExitCode: tc.exitCode, JSON: tc.json}, func(id string) {
				twoComments(t, h, id, feat, tc.decision)
			})
			if !strings.Contains(errOut, "llmvet: review ") || !strings.Contains(errOut, " open at "+h.UI+"/r/") {
				t.Errorf("stderr = %q, want the review's URL line", errOut)
			}
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d", code, tc.wantCode)
			}
			if tc.json {
				var report struct {
					Decision, Text, Overall string
					Comments                []struct{ Path, Body string }
				}
				if err := json.Unmarshal([]byte(out), &report); err != nil {
					t.Fatalf("stdout isn't JSON: %v\n%s", err, out)
				}
				if report.Decision != tc.decision || len(report.Comments) != 2 || report.Comments[0].Path != "staged.txt" {
					t.Errorf("report = %+v", report)
				}
				if !wantText(feat, tc.firstLine).MatchString(report.Text) {
					t.Errorf("text = %q", report.Text)
				}
			} else if !wantText(feat, tc.firstLine).MatchString(out) {
				t.Errorf("stdout = %q", out)
			}
		})
	}
}

// TestHostileText: control characters and bidi overrides from the
// repository reach the prompt as `<U+XXXX>`, hostile paths C-quoted, and
// no raw control byte reaches stdout.
func TestHostileText(t *testing.T) {
	r := gittest.New(t)
	r.Write("base.txt", "base\n")
	r.Commit("base", "base.txt")
	r.Git("branch", "-q", "main")
	name := "weird\t\"name\".txt"
	r.Write(name, "before\n")
	r.Commit("Add \x1b\x07evil\u202e subject", name)
	r.Write(name, "before\nafter \u202e sneaky\n")
	r.Add(name)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := client.Options{Server: "unix:" + h.Client, Stdout: &out, Stderr: &bytes.Buffer{}, FingerprintEvery: 200 * time.Millisecond}
	done := make(chan int, 1)
	go func() { done <- client.Run(ctx, o, []string{"main.."}) }()
	var id string
	for range 200 {
		var list []map[string]any
		h.API("GET", "/api/reviews", "", &list)
		if len(list) > 0 {
			id = list[0]["id"].(string)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	comment(t, h, id, "staged", name, 2, "Which way does this read?")
	// A C1 control in a comment body: sanitised like a C0 one.
	comment(t, h, id, strings.TrimSpace(r.Git("rev-parse", "HEAD")), name, 1, "Name check \u0085 \u009b.")
	comment(t, h, id, strings.TrimSpace(r.Git("rev-parse", "HEAD")), name, 1, "Name check.")
	finish(t, h, id, "submit")
	if code := <-done; code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	for _, want := range []string{"<U+202E>", `"weird\t\"name\".txt"`, "Review of main..", "<U+001B>", "<U+0007>"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout lacks %q: %q", want, out.String())
		}
	}
	// The prompt holds no raw control byte.
	for _, r := range out.String() {
		// C0 controls other than tab and newline, DEL and C1 controls.
		if r < 0x20 && r != '\n' && r != '\t' || r == 0x7f || r >= 0x80 && r <= 0x9f {
			t.Fatalf("raw control character %#x in stdout: %q", r, out.String())
		}
	}
}

// TestWorkingTreeViews: the client keeps its source open for the whole
// review, so the unstaged and uncommitted views show the modified tracked
// file with its new blob id and the untracked file. A comment on the
// untracked file pins its blob, which survives a daemon restart.
func TestWorkingTreeViews(t *testing.T) {
	r := scratch(t)
	t.Chdir(r.Dir)
	h := llmvettest.Start(t, llmvettest.Options{})
	defer h.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	o := client.Options{Server: "unix:" + h.Client, Stdout: &out, Stderr: &bytes.Buffer{}, FingerprintEvery: 200 * time.Millisecond}
	done := make(chan int, 1)
	go func() { done <- client.Run(ctx, o, []string{"main.."}) }()
	var id string
	for range 200 {
		var list []map[string]any
		h.API("GET", "/api/reviews", "", &list)
		if len(list) > 0 {
			id = list[0]["id"].(string)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if id == "" {
		t.Fatal("the review never registered")
	}
	file := func(v, path string) (map[string]any, bool) {
		var vd map[string]any
		if rec := h.API("GET", "/api/reviews/"+id+"/view?v="+v, "", &vd); rec.Code != 200 {
			t.Fatalf("view %s: status %d: %s", v, rec.Code, rec.Body.String())
		}
		files, _ := vd["files"].([]any)
		for _, f := range files {
			m := f.(map[string]any)
			if m["path"] == path {
				return m, true
			}
		}
		return nil, false
	}
	var oid string
	for _, v := range []string{"unstaged", "uncommitted"} {
		work, ok := file(v, "work.txt")
		if !ok || work["new_oid"] == nil || work["new_oid"] == "" {
			t.Errorf("%s view: work.txt = %v, want it with a new_oid", v, work)
		}
		untracked, ok := file(v, "untracked.txt")
		if !ok || untracked["untracked"] != true {
			t.Errorf("%s view: untracked.txt = %v, want it marked untracked", v, untracked)
		} else if v == "unstaged" {
			oid = untracked["new_oid"].(string)
		}
	}
	comment(t, h, id, "unstaged", "untracked.txt", 1, "Is this meant to be committed?")
	if oid == "" {
		t.Fatal("no blob id to pin")
	}
	blob := func() int {
		rec := h.RequestWith("GET", "/api/reviews/"+id+"/blobs/"+oid, "", map[string]string{"Cookie": h.Cookie()}, nil)
		if rec.Code != 200 {
			return rec.Code
		}
		if rec.Body.String() != "untracked\n" {
			t.Errorf("blob = %q", rec.Body.String())
		}
		return 200
	}
	// The blob is pinned in the background: allow it a moment.
	var code int
	for range 50 {
		if code = blob(); code == 200 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if code != 200 {
		t.Fatalf("blob before the restart: status %d", code)
	}
	h.Restart(llmvettest.Options{})
	h.Login()
	if code := blob(); code != 200 {
		t.Fatalf("pinned blob after the restart: status %d", code)
	}
	finish(t, h, id, "discard")
	if code := <-done; code != 130 {
		t.Errorf("exit code = %d, want 130", code)
	}
}
