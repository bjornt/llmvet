package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"llmvet/internal/diff"
	"llmvet/internal/review"
)

// fakeAssets is a minimal embedded-FS stand-in: an index.html so "/" works in
// the SPA route, plus a second file we can request by name.
func fakeAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><title>spa</title>")},
		"static/app.js": {Data: []byte("console.log('hi');")},
	}
}

// fakeSource is a Source whose Diff calls diffFn, for tests that need no
// repository.
type fakeSource struct {
	diffFn func(v review.View, opts review.DiffOptions) (*review.ViewDiff, error)
}

func (f *fakeSource) Stack(context.Context) (*review.Stack, error) {
	return nil, errors.New("not used")
}

func (f *fakeSource) History(context.Context, string, int) ([]review.Commit, bool, error) {
	return nil, false, errors.New("not used")
}

func (f *fakeSource) Diff(_ context.Context, v review.View, opts review.DiffOptions) (*review.ViewDiff, error) {
	return f.diffFn(v, opts)
}

func (f *fakeSource) Blobs(context.Context, []string) (map[string][]byte, error) {
	return nil, errors.New("not used")
}

func okSource() review.Source {
	return &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		return &review.ViewDiff{View: v, Files: []diff.File{}}, nil
	}}
}

// newTestServer builds a server with fn and binds it, as production does:
// the Host and Origin checks need the bound address.
func newTestServer(t *testing.T, src review.Source) *Server {
	t.Helper()
	srv := New(src, fakeAssets())
	if err := srv.Listen("127.0.0.1:0"); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	return srv
}

// do sends a request as the server's own page would: addressed to the bound
// address. Headers override that to forge other origins and hosts.
func do(srv *Server, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader).WithContext(context.Background())
	req.Host = srv.Addr()
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestHandleDiff_DefaultsToUnstaged(t *testing.T) {
	var got review.View
	src := &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		got = v
		return &review.ViewDiff{View: v, Files: []diff.File{}}, nil
	}}
	srv := newTestServer(t, src)

	rec := do(srv, http.MethodGet, "/api/diff", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got.Kind != review.ViewUnstaged {
		t.Errorf("view = %q, want unstaged (no query param means unstaged)", got.Kind)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content-type = %q, want application/json", ct)
	}
	if !strings.Contains(rec.Body.String(), `"staged":false`) || !strings.Contains(rec.Body.String(), `"files":[]`) {
		t.Errorf("body = %s, want the JSON shape the frontend reads", rec.Body)
	}
}

func TestHandleDiff_StagedTrue(t *testing.T) {
	var got review.View
	src := &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		got = v
		return &review.ViewDiff{View: v, Files: []diff.File{}}, nil
	}}
	srv := newTestServer(t, src)

	rec := do(srv, http.MethodGet, "/api/diff?staged=true", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got.Kind != review.ViewStaged {
		t.Errorf("view = %q, want staged", got.Kind)
	}
	if !strings.Contains(rec.Body.String(), `"staged":true`) {
		t.Errorf("body = %s, want staged true", rec.Body)
	}
}

// TestHandleDiff_MapsKindsToFrontendShape covers the interim mapping: the
// untracked list names the untracked files, and files the frontend can't
// render get its binary placeholder.
func TestHandleDiff_MapsKindsToFrontendShape(t *testing.T) {
	src := &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		return &review.ViewDiff{View: v, Files: []diff.File{
			{Path: "a.txt", OldPath: "a.txt", Status: diff.StatusModified, Kind: diff.KindText},
			{Path: "pipe", OldPath: "pipe", Status: diff.StatusAdded, Kind: diff.KindSpecial, Untracked: true},
			{Path: "new.txt", OldPath: "new.txt", Status: diff.StatusAdded, Kind: diff.KindText, Untracked: true},
		}}, nil
	}}
	srv := newTestServer(t, src)

	var body interimDiff
	rec := do(srv, http.MethodGet, "/api/diff", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	if len(body.Files) != 3 || body.Files[0].Binary || !body.Files[1].Binary || body.Files[2].Binary {
		t.Errorf("files = %+v; want only the special file behind the binary placeholder", body.Files)
	}
	if strings.Join(body.Untracked, ",") != "pipe,new.txt" {
		t.Errorf("untracked = %v", body.Untracked)
	}
}

// TestHandleDiff_MapsUnmergedToModified: the current frontend knows no
// "unmerged" status, so /api/diff reports the file as modified.
func TestHandleDiff_MapsUnmergedToModified(t *testing.T) {
	src := &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		return &review.ViewDiff{View: v, Files: []diff.File{{Path: "f", OldPath: "f", Status: diff.StatusUnmerged, Kind: diff.KindText}}}, nil
	}}
	srv := newTestServer(t, src)
	var body interimDiff
	rec := do(srv, http.MethodGet, "/api/diff?staged=true", "", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body, err)
	}
	if len(body.Files) != 1 || body.Files[0].Status != diff.StatusModified {
		t.Errorf("files = %+v, want one modified file", body.Files)
	}
}

// TestInterimJSONShape locks the field names the current frontend reads from
// /api/diff, and that the fields it doesn't read are omitted when empty.
func TestInterimJSONShape(t *testing.T) {
	src := &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		return &review.ViewDiff{View: v, Files: []diff.File{{
			Path: "src/foo.ts", OldPath: "src/foo.ts", Status: "modified", Kind: diff.KindText,
			Hunks: []diff.Hunk{{
				OldStart: 12, OldLines: 6,
				NewStart: 12, NewLines: 8,
				Lines: []diff.Line{
					{Type: "context", Old: new(12), New: new(12), Content: "..."},
					{Type: "delete", Old: new(13), Content: "..."},
					{Type: "insert", New: new(13), Content: "..."},
				},
			}},
		}}}, nil
	}}
	srv := newTestServer(t, src)
	rec := do(srv, http.MethodGet, "/api/diff", "", nil)
	want := `{"staged":false,"files":[{"path":"src/foo.ts","old_path":"src/foo.ts","status":"modified","kind":"text","hunks":[{"old_start":12,"old_lines":6,"new_start":12,"new_lines":8,"lines":[{"type":"context","old":12,"new":12,"content":"..."},{"type":"delete","old":13,"new":null,"content":"..."},{"type":"insert","old":null,"new":13,"content":"..."}]}]}]}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("JSON shape mismatch\ngot:  %s\nwant: %s", got, want)
	}
}

func TestHandleDiff_Errors(t *testing.T) {
	srv := newTestServer(t, &fakeSource{diffFn: func(review.View, review.DiffOptions) (*review.ViewDiff, error) {
		return nil, errors.New("git failed")
	}})
	if rec := do(srv, http.MethodGet, "/api/diff", "", nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("a failing source: status = %d, want 500", rec.Code)
	}
	if rec := do(srv, http.MethodGet, "/api/diff?staged=maybe", "", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("invalid staged parameter: status = %d, want 400", rec.Code)
	}
	if rec := do(srv, http.MethodPost, "/api/diff", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: status = %d, want 405", rec.Code)
	}
	srv = newTestServer(t, &fakeSource{diffFn: func(v review.View, _ review.DiffOptions) (*review.ViewDiff, error) {
		return &review.ViewDiff{View: v, TooLarge: true}, nil
	}})
	if rec := do(srv, http.MethodGet, "/api/diff", "", nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversized view: status = %d, want 413", rec.Code)
	}
}

func TestHandleSubmit_RecordsCommentsAndSignals(t *testing.T) {
	srv := newTestServer(t, okSource())

	body := `{"comments":[{"file":"a.go","line":3,"side":"new","body":"why?"}]}`
	rec := do(srv, http.MethodPost, "/api/submit", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	select {
	case got := <-srv.resultCh:
		if got.Action != ActionSubmit {
			t.Errorf("action = %v, want submit", got.Action)
		}
		if len(got.Comments) != 1 || got.Comments[0].File != "a.go" || got.Comments[0].Line != 3 {
			t.Errorf("comments = %+v, want one entry for a.go:3", got.Comments)
		}
	case <-time.After(time.Second):
		t.Fatal("submit did not signal a result")
	}
}

func TestHandleSubmit_BadJSON(t *testing.T) {
	srv := newTestServer(t, okSource())

	rec := do(srv, http.MethodPost, "/api/submit", "not json", nil)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
	select {
	case got := <-srv.resultCh:
		t.Fatalf("invalid submit signalled %+v; should be ignored", got)
	default:
	}
}

func TestHandleSubmit_WrongMethod(t *testing.T) {
	srv := newTestServer(t, okSource())

	if rec := do(srv, http.MethodGet, "/api/submit", "", nil); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

func TestHandleApprove_POST(t *testing.T) {
	srv := newTestServer(t, okSource())

	if rec := do(srv, http.MethodPost, "/api/approve", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got := <-srv.resultCh
	if got.Action != ActionApprove {
		t.Errorf("action = %v, want approve", got.Action)
	}
	if len(got.Comments) != 0 {
		t.Errorf("comments = %v, want none", got.Comments)
	}
}

// TestHandleApprove_GetNeverApproves: a GET can't change state, so no web
// page can approve a review through a plain link or image.
func TestHandleApprove_GetNeverApproves(t *testing.T) {
	srv := newTestServer(t, okSource())

	rec := do(srv, http.MethodGet, "/api/approve", "", nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET approve: status = %d, want 405", rec.Code)
	}
	select {
	case got := <-srv.resultCh:
		t.Fatalf("GET approve signalled %+v", got)
	default:
	}
}

// TestHostAndOrigin: a request must name the server by an IP literal or
// localhost, on any port (a wildcard bind answers on the machine's own
// addresses, and a port forward names another port), and a browser's Origin,
// when sent, must be the page's own. Every other hostname is refused: DNS
// rebinding needs one.
func TestHostAndOrigin(t *testing.T) {
	srv := newTestServer(t, okSource())
	addr := srv.Addr() // 127.0.0.1:<port>
	_, port, _ := net.SplitHostPort(addr)

	cases := []struct {
		name   string
		method string
		target string
		host   string
		origin string
		want   int
	}{
		{"own address, no Origin (a same-origin GET)", http.MethodGet, "/api/diff", addr, "", http.StatusOK},
		{"own address, same Origin (a same-origin POST)", http.MethodPost, "/api/approve", addr, "http://" + addr, http.StatusOK},
		{"localhost alias", http.MethodGet, "/", "localhost:" + port, "", http.StatusOK},
		{"LOCALHOST, case-insensitive", http.MethodGet, "/api/diff", "LOCALHOST:" + port, "", http.StatusOK},
		{"IPv6 loopback literal", http.MethodGet, "/api/diff", "[::1]:" + port, "", http.StatusOK},
		{"IPv6 literal with a zone", http.MethodGet, "/api/diff", "[fe80::1%eth0]:" + port, "", http.StatusOK},
		{"another port (a port forward)", http.MethodGet, "/api/diff", "127.0.0.1:8080", "", http.StatusOK},
		{"Origin on the forwarded port", http.MethodPost, "/api/approve", "127.0.0.1:8080", "http://127.0.0.1:8080", http.StatusOK},
		{"rebound name (DNS rebinding)", http.MethodGet, "/api/diff", "evil.example:" + port, "", http.StatusForbidden},
		{"a name that resolves to loopback", http.MethodGet, "/api/diff", "127.0.0.1.nip.io:" + port, "", http.StatusForbidden},
		{"localhost with a trailing dot", http.MethodGet, "/api/diff", "localhost.:" + port, "", http.StatusForbidden},
		{"cross-origin approval", http.MethodPost, "/api/approve", addr, "http://evil.example", http.StatusForbidden},
		{"cross-origin read", http.MethodGet, "/api/diff", addr, "http://evil.example", http.StatusForbidden},
		{"Origin on another port", http.MethodPost, "/api/approve", "127.0.0.1:8080", "http://" + addr, http.StatusForbidden},
		{"opaque origin", http.MethodPost, "/api/approve", addr, "null", http.StatusForbidden},
		{"https origin on an http server", http.MethodGet, "/api/diff", addr, "https://" + addr, http.StatusForbidden},
		{"no port", http.MethodGet, "/api/diff", "127.0.0.1", "", http.StatusForbidden},
		{"IPv6 without brackets", http.MethodGet, "/api/diff", "::1:" + port, "", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
	select {
	case got := <-srv.resultCh:
		if got.Action != ActionApprove {
			t.Errorf("action = %v, want approve from the one allowed POST", got.Action)
		}
	default:
		t.Error("the allowed same-origin approval didn't signal")
	}
}

// TestHost_AnyIPIsAccepted: every IP literal names this machine as far as a
// browser can tell, so a wildcard bind and the machine's LAN address work;
// hostnames other than localhost don't.
func TestHost_AnyIPIsAccepted(t *testing.T) {
	srv := New(okSource(), fakeAssets())
	if err := srv.Listen("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]int{
		srv.Addr():                  http.StatusOK,
		"localhost:" + srv.port:     http.StatusOK,
		"[::1]:" + srv.port:         http.StatusOK,
		"127.0.0.2:" + srv.port:     http.StatusOK,
		"10.1.2.3:9999":             http.StatusOK,
		"[2001:db8::1]:" + srv.port: http.StatusOK,
		"example.com:" + srv.port:   http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/diff", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %q: status = %d, want %d", host, rec.Code, want)
		}
	}
}

// TestURL_WildcardBind: bound to every interface, the printed URL names a
// loopback address the browser can open, and the other addresses the socket
// answers on are listed separately.
func TestURL_WildcardBind(t *testing.T) {
	for addr, want := range map[string]string{
		"0.0.0.0:0": "http://127.0.0.1:",
		":0":        "http://127.0.0.1:",
		"[::]:0":    "http://127.0.0.1:",
	} {
		srv := New(okSource(), fakeAssets())
		if err := srv.Listen(addr); err != nil {
			t.Skipf("cannot bind %s: %v", addr, err)
		}
		if got := srv.URL(); got != want+srv.port+"/" {
			t.Errorf("Listen(%q): URL = %q, want %s", addr, got, want+srv.port+"/")
		}
		for _, alt := range srv.AltURLs() {
			if strings.Contains(alt, "127.0.0.1") || strings.Contains(alt, "::1") {
				t.Errorf("AltURLs lists a loopback address: %v", srv.AltURLs())
			}
		}
	}
	srv := newTestServer(t, okSource())
	if len(srv.AltURLs()) != 0 {
		t.Errorf("a loopback bind lists other addresses: %v", srv.AltURLs())
	}
}

func TestServeSPA(t *testing.T) {
	srv := newTestServer(t, okSource())

	for target, want := range map[string]string{"/": "spa", "/static/app.js": "console.log"} {
		rec := do(srv, http.MethodGet, target, "", nil)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET %s: status %d, body %q", target, rec.Code, rec.Body)
		}
	}
}

func TestSignal_OnlyFirstWins(t *testing.T) {
	srv := newTestServer(t, okSource())

	srv.signal(Result{Action: ActionApprove})
	srv.signal(Result{Action: ActionSubmit, Comments: []Comment{{File: "x"}}})

	got := <-srv.resultCh
	if got.Action != ActionApprove {
		t.Errorf("action = %v, want approve (second signal must be dropped)", got.Action)
	}
	select {
	case extra := <-srv.resultCh:
		t.Fatalf("second signal leaked through: %+v", extra)
	default:
	}
}

// TestServe_ApproveTriggersShutdown covers the full Listen/Serve lifecycle
// end-to-end: a real browser-like POST, and Serve returns the Result.
func TestServe_ApproveTriggersShutdown(t *testing.T) {
	srv := newTestServer(t, okSource())

	resultCh := make(chan Result, 1)
	go func() { resultCh <- srv.Serve(context.Background()) }()

	// Give the server goroutine a moment to start accepting before we hit it.
	url := srv.URL() + "api/approve"
	var resp *http.Response
	var err error
	for range 20 {
		req, _ := http.NewRequest(http.MethodPost, url, nil)
		req.Header.Set("Origin", srv.URL()[:len(srv.URL())-1])
		resp, err = http.DefaultClient.Do(req)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("POST approve: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200: a same-origin approval must pass", resp.StatusCode)
	}

	select {
	case got := <-resultCh:
		if got.Action != ActionApprove {
			t.Errorf("action = %v, want approve", got.Action)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after approve")
	}
}

func TestServe_ContextCancelAborts(t *testing.T) {
	srv := newTestServer(t, okSource())

	ctx, cancel := context.WithCancel(context.Background())
	resultCh := make(chan Result, 1)
	go func() { resultCh <- srv.Serve(ctx) }()

	cancel()
	select {
	case got := <-resultCh:
		if got.Action != ActionAborted {
			t.Errorf("action = %v, want aborted", got.Action)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return after context cancel")
	}
}
