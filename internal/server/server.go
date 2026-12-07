// Package server hosts the local HTTP API and serves the embedded SPA.
//
// Lifecycle: a single review cycle creates one Server, calls Listen to bind a
// socket, then Serve to run until either an API endpoint signals a result
// (submit/approve) or the supplied context is cancelled (SIGINT/SIGTERM). The
// returned Result tells the caller what to do on its way out — write the
// review prompt to stdout, exit silently, or report an aborted review.
package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"llmvet/internal/diff"
	"llmvet/internal/review"
)

// Action is what triggered the server to shut down.
type Action int

const (
	// ActionAborted means the server stopped without a user decision
	// (Ctrl-C, SIGTERM, browser closed without acting).
	ActionAborted Action = iota
	// ActionSubmit means the user submitted a review with comments.
	ActionSubmit
	// ActionApprove means the user approved the diff without changes.
	ActionApprove
)

// Comment is one inline review comment, as posted to /api/submit.
type Comment struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Side string `json:"side"`
	Body string `json:"body"`
}

// Result is what Serve returns once the server has shut down.
type Result struct {
	Action   Action
	Comments []Comment
}

// Server owns the HTTP listener and the shutdown plumbing.
type Server struct {
	source review.Source
	assets fs.FS

	httpServer *http.Server
	listener   net.Listener
	listenIP   string // the address Listen bound, "" before then
	port       string // the port Listen bound
	resultCh   chan Result
	once       sync.Once
}

// New constructs a Server but does not bind a socket yet — call Listen. The
// source provides the diffs; production wiring passes a review.GitSource.
func New(source review.Source, assets fs.FS) *Server {
	s := &Server{
		source:   source,
		assets:   assets,
		resultCh: make(chan Result, 1),
	}
	s.httpServer = &http.Server{Handler: s.routes()}
	return s
}

// Listen binds a TCP socket on addr. Use ":0" or "127.0.0.1:0" for a random
// free port; query the assigned port via Addr afterwards. Until Listen has
// succeeded, every request is refused: there is no host to check against.
func (s *Server) Listen(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.listener = ln
	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		return err
	}
	s.listenIP, s.port = host, port
	return nil
}

// Addr returns the bound socket address, e.g. "127.0.0.1:54321". Only valid
// after Listen has succeeded.
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// URL returns the URL a browser opens: the bound address, except that a
// socket bound to every interface is named by a loopback address.
func (s *Server) URL() string {
	host := s.listenIP
	if unspecifiedIP(host) {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, s.port) + "/"
}

// AltURLs returns the other URLs a socket bound to every interface answers
// on: the machine's addresses other than loopback and unspecified ones. A
// socket bound to one address has none.
func (s *Server) AltURLs() []string {
	if !unspecifiedIP(s.listenIP) {
		return nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var urls []string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipNet.IP
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			continue
		}
		urls = append(urls, "http://"+net.JoinHostPort(ip.String(), s.port)+"/")
	}
	return urls
}

// Serve runs the HTTP server until either ctx is cancelled or an API endpoint
// records a Result. After either, it shuts the server down gracefully and
// returns the Result. Serve must be called exactly once per Server.
func (s *Server) Serve(ctx context.Context) Result {
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.httpServer.Serve(s.listener) }()

	var result Result
	select {
	case result = <-s.resultCh:
	case <-ctx.Done():
		result = Result{Action: ActionAborted}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.httpServer.Shutdown(shutdownCtx)
	<-serveErr
	return result
}

// Handler exposes the routing for tests; production code uses Serve.
func (s *Server) Handler() http.Handler {
	return s.routes()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/diff", s.handleDiff)
	mux.HandleFunc("/api/submit", s.handleSubmit)
	mux.HandleFunc("/api/approve", s.handleApprove)
	mux.Handle("/", http.FileServer(http.FS(s.assets)))
	// Every request, assets included, must target this server from its own
	// page: a request forged by another web page in the reviewer's browser
	// (DNS rebinding, a cross-site approval) is refused before it is routed.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.fromOwnPage(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// fromOwnPage reports whether a request names this server the way a browser
// can only reach the local machine: by an IP literal or localhost, on any
// port (a wildcard bind answers on the machine's own addresses and a port
// forward names another port), and, when a browser sent an Origin, whether it
// comes from the page it serves. Every other hostname is refused: an attacker
// needs one for DNS rebinding.
func (s *Server) fromOwnPage(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || !localHost(host) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
		return false
	}
	return true
}

// localHost reports whether host is localhost or an IP literal, an IPv6
// zone included.
func localHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if noZone, _, ok := strings.Cut(host, "%"); ok {
		host = noZone
	}
	return net.ParseIP(host) != nil
}

// unspecifiedIP reports whether an address binds every interface.
func unspecifiedIP(host string) bool {
	return host == "" || host == "0.0.0.0" || host == "::"
}

// signal records the first result produced by any handler. Subsequent calls
// are dropped — once the user has acted, the server is on its way out and any
// further requests (e.g. a stale tab) should be ignored.
func (s *Server) signal(r Result) {
	s.once.Do(func() { s.resultCh <- r })
}

// interimDiff is the JSON the current frontend reads from /api/diff.
// Interim, deleted in phase 2 with /api/diff itself: the UI API returns a
// ViewDiff then.
type interimDiff struct {
	Staged    bool        `json:"staged"`
	Files     []diff.File `json:"files"`
	Untracked []string    `json:"untracked,omitempty"`
}

// handleDiff answers GET /api/diff?staged= with the staged or unstaged view.
// Interim mapping, deleted in phase 2: views are addressed by name then.
func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	staged, err := parseBool(r.URL.Query().Get("staged"))
	if err != nil {
		http.Error(w, "invalid staged parameter", http.StatusBadRequest)
		return
	}
	view := review.View{Kind: review.ViewUnstaged}
	if staged {
		view.Kind = review.ViewStaged
	}
	vd, err := s.source.Diff(r.Context(), view, review.DiffOptions{Context: review.DefaultContext})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if vd.TooLarge {
		http.Error(w, "diff too large", http.StatusRequestEntityTooLarge)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(toInterim(vd, staged)); err != nil {
		// Response is already partially flushed; nothing useful to do.
		return
	}
}

// toInterim maps a view's files to the shape the current frontend reads.
// Files the frontend can't render (binary, special, nested or too large) get
// its binary placeholder.
func toInterim(vd *review.ViewDiff, staged bool) interimDiff {
	out := interimDiff{Staged: staged, Files: make([]diff.File, 0, len(vd.Files))}
	for _, f := range vd.Files {
		switch f.Kind {
		case diff.KindBinary, diff.KindSpecial, diff.KindNested, diff.KindTooLarge:
			f.Binary = true
		}
		if f.Status == diff.StatusUnmerged {
			// The current frontend knows no unmerged status.
			f.Status = diff.StatusModified
		}
		if f.Untracked {
			out.Untracked = append(out.Untracked, f.Path)
		}
		out.Files = append(out.Files, f)
	}
	return out
}

// handleSubmit records the review's comments and ends the review. Only a
// POST changes state; nothing here can be triggered by a cross-site GET.
func (s *Server) handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Comments []Comment `json:"comments"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
	s.signal(Result{Action: ActionSubmit, Comments: body.Comments})
}

// handleApprove ends the review without comments. Only a POST approves; a
// GET never changes state.
func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.WriteHeader(http.StatusOK)
	s.signal(Result{Action: ActionApprove})
}

// parseBool accepts "" (false), "true", "false", "1", "0".
func parseBool(s string) (bool, error) {
	if s == "" {
		return false, nil
	}
	return strconv.ParseBool(s)
}
