// Package llmvettest runs the daemon in process for tests, with the UI
// API and the client protocol served on real listeners.
package llmvettest

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/server"
)

// Harness is a daemon started by a test.
type Harness struct {
	T         *testing.T
	Dir       string // config and state directory
	Client    string // the trusted client socket
	Sandbox   string // the untrusted client socket
	HTTP      *http.Client
	UI        string // http://127.0.0.1:<port>
	cfg       daemon.Config
	daemon    *daemon.Daemon
	listener  net.Listener
	uiHandler http.Handler
	cookie    *http.Cookie
	mu        sync.Mutex
	loginMu   sync.Mutex
	clients   map[string]*http.Client
}

// Options tune the harness.
type Options struct {
	// DisconnectAfter and PollWait shorten the daemon's waits.
	DisconnectAfter time.Duration
	PollWait        time.Duration
	// ClientTCP makes the daemon also listen for token clients; the
	// harness returns the address in TCP.
	ClientTCP bool
	// NoPersist keeps reviews in memory.
	NoPersist bool
	// ReadTimeout and MaxConnections bound the client listeners.
	ReadTimeout    time.Duration
	MaxConnections int
	// Retention overrides the configured retention of finished reviews.
	Retention time.Duration
}

// Start starts a daemon on a loopback port and two sockets under a
// temporary directory. XDG directories point into it for the test.
func Start(t *testing.T, opts Options) *Harness {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("LLMVET_HOST_LABEL", "test-host")
	h := &Harness{T: t, Dir: dir}
	h.Client = filepath.Join(dir, "client.sock")
	h.Sandbox = filepath.Join(dir, "sandbox.sock")
	cfg := daemon.Config{UI: "127.0.0.1:0", ClientSockets: []daemon.SocketConfig{
		{Path: h.Client, Name: "host", Trusted: true},
		{Path: h.Sandbox, Name: "sandboxes", Trusted: false},
	}}
	if opts.ClientTCP {
		cfg.ClientTCP = "127.0.0.1:0"
	}
	h.cfg = cfg
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.listener = ln
	h.HTTP = h.clientFor(h.Client)
	h.start(cfg, opts, ln)
	return h
}

func (h *Harness) start(cfg daemon.Config, opts Options, ln net.Listener) {
	h.T.Helper()
	d, err := daemon.New(daemon.Options{
		Config: cfg, ConfigDir: h.Dir, StateDir: h.Dir, UIListener: ln,
		DisconnectAfter: opts.DisconnectAfter, PollWait: opts.PollWait, NoPersist: opts.NoPersist,
		ReadTimeout: opts.ReadTimeout, MaxConnections: opts.MaxConnections, Retention: opts.Retention,
		Log: log.New(io.Discard, "", 0),
	})
	if err != nil {
		h.T.Fatal(err)
	}
	s, err := server.New(d, fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>llmvet</title>")}}, nil)
	if err != nil {
		h.T.Fatal(err)
	}
	h.uiHandler = s.Handler()
	d.SetUIHandler(h.uiHandler)
	if err := d.Listen(); err != nil {
		h.T.Fatal(err)
	}
	h.daemon = d
	h.UI = "http://" + d.UIAddr()
	go func() { _ = d.Run(context.Background()) }()
	// Wait for the listeners to answer.
	for range 100 {
		c, err := net.Dial("unix", h.Client)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.T.Fatal("daemon didn't start")
}

// Stop ends the daemon.
func (h *Harness) Stop() {
	h.daemon.Close()
}

// Restart stops the daemon and starts another on the same directories and
// the same UI port, as after a crash or an upgrade.
func (h *Harness) Restart(opts Options) {
	h.T.Helper()
	addr := h.daemon.UIAddr()
	h.daemon.Close()
	h.mu.Lock()
	for _, c := range h.clients {
		c.CloseIdleConnections()
	}
	h.clients = nil
	h.mu.Unlock()
	h.HTTP = h.clientFor(h.Client)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		h.T.Fatal(err)
	}
	h.start(h.cfg, opts, ln)
	h.cookie = nil
}

// Daemon returns the running daemon.
func (h *Harness) Daemon() *daemon.Daemon { return h.daemon }

// Login obtains a session cookie as `llmvet open` and the browser do.
// Concurrent callers log in once.
func (h *Harness) Login() {
	h.T.Helper()
	h.loginMu.Lock()
	defer h.loginMu.Unlock()
	if h.cookie != nil {
		return
	}
	var out struct {
		Code string `json:"code"`
	}
	resp0 := h.ClientRequest("POST", "/v1/login-code", "", &out)
	if resp0.StatusCode != 200 {
		h.T.Fatalf("login-code: status %d", resp0.StatusCode)
	}
	h.cookie = nil
	req, _ := http.NewRequest("POST", h.UI+"/api/login", strings.NewReader(`{"code":"`+out.Code+`"}`))
	req.Header.Set("Origin", h.UI)
	// Its own connection each time, closed afterwards: a kept-alive one
	// from before a restart was closed by the old daemon, and a request
	// sent on it before that is noticed fails with EOF.
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		h.T.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Name == server.CookieName {
			h.cookie = c
		}
	}
	if h.cookie == nil {
		h.T.Fatalf("login gave no cookie (status %d): %s", resp.StatusCode, body)
	}
}

// ClientRequest sends a request on the client protocol over the trusted
// socket and decodes the JSON answer into out.
func (h *Harness) ClientRequest(method, path, body string, out any) *http.Response {
	h.T.Helper()
	return h.SocketRequest(h.Client, method, path, "", body, out)
}

// clientFor returns the HTTP client for a socket; one transport per
// socket, so connections are reused rather than leaked.
func (h *Harness) clientFor(socket string) *http.Client {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients == nil {
		h.clients = map[string]*http.Client{}
	}
	if c, ok := h.clients[socket]; ok {
		return c
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	h.clients[socket] = c
	return c
}

// SocketRequest sends a request over one socket with an optional bearer
// token.
func (h *Harness) SocketRequest(socket, method, path, bearer, body string, out any) *http.Response {
	h.T.Helper()
	return doJSON(h.T, h.clientFor(socket), method, "http://llmvet"+path, bearer, body, out)
}

func doJSON(t *testing.T, c *http.Client, method, url, bearer, body string, out any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		b, _ := io.ReadAll(resp.Body)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("%s %s: decoding %q: %v", method, url, b, err)
		}
	}
	return resp
}

// API sends a request to the UI API as a logged-in browser page would.
func (h *Harness) API(method, path, body string, out any) *httptest.ResponseRecorder {
	h.T.Helper()
	h.loginMu.Lock()
	logged := h.cookie != nil
	h.loginMu.Unlock()
	if !logged {
		h.Login()
	}
	return h.RequestWith(method, path, body, map[string]string{"Cookie": h.cookie.String(), "Origin": h.UI}, out)
}

// RequestWith sends a UI request with custom headers, addressed to the
// daemon's own host.
func (h *Harness) RequestWith(method, path, body string, headers map[string]string, out any) *httptest.ResponseRecorder {
	h.T.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = strings.TrimPrefix(h.UI, "http://")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.uiHandler.ServeHTTP(rec, req)
	if out != nil && rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			h.T.Fatalf("%s %s: decoding %q: %v", method, path, rec.Body.String(), err)
		}
	}
	return rec
}

// Cookie returns the session cookie's value; Login must have run.
func (h *Harness) Cookie() string { return h.cookie.String() }

// ServeHTTP serves a prepared request, with any Host the test sets.
func (h *Harness) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.uiHandler.ServeHTTP(w, r) }
