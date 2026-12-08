// Package server hosts the review UI's HTTP API on the daemon's UI
// listener and serves the embedded frontend. Every API request needs the
// session cookie `llmvet open` logs in with, names the server by a
// loopback address, and, when it changes state, comes from the UI's own
// origin.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/review"
)

// CookieName is the session cookie's name.
const CookieName = "llmvet_session"

// Server serves the UI API and the frontend.
type Server struct {
	d      *daemon.Daemon
	assets fs.FS
	index  []byte
	// uiHost is the address the UI is bound to, "" when not an IP literal
	// or localhost; such a bind accepts its own name in Host.
	uiHost     string
	devOrigins map[string]bool
}

// New builds a server over the daemon. assets is the embedded frontend.
func New(d *daemon.Daemon, assets fs.FS, devOrigins []string) (*Server, error) {
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		return nil, fmt.Errorf("frontend bundle: %w", err)
	}
	s := &Server{d: d, assets: assets, index: index, devOrigins: map[string]bool{}}
	for _, o := range devOrigins {
		s.devOrigins[strings.TrimSuffix(o, "/")] = true
	}
	if host, _, err := net.SplitHostPort(d.UIAddr()); err == nil {
		if net.ParseIP(host) != nil {
			s.uiHost = host
		}
	}
	return s, nil
}

// Handler returns the server's handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/reviews", s.listReviews)
	mux.HandleFunc("GET /api/reviews/{id}", s.review)
	mux.HandleFunc("GET /api/reviews/{id}/stack", s.stack)
	mux.HandleFunc("GET /api/reviews/{id}/history", s.history)
	mux.HandleFunc("GET /api/reviews/{id}/view", s.view)
	mux.HandleFunc("GET /api/reviews/{id}/comments", s.comments)
	mux.HandleFunc("POST /api/reviews/{id}/comments", s.createComment)
	mux.HandleFunc("PATCH /api/reviews/{id}/comments/{cid}", s.editComment)
	mux.HandleFunc("DELETE /api/reviews/{id}/comments/{cid}", s.deleteComment)
	mux.HandleFunc("GET /api/reviews/{id}/prompt", s.prompt)
	mux.HandleFunc("GET /api/reviews/{id}/blobs/{oid}", s.blob)
	mux.HandleFunc("POST /api/reviews/{id}/finish", s.finish)
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("GET /api/session", s.session)
	mux.HandleFunc("/", s.spa)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.headers(w)
		if !s.hostOK(r) {
			s.fail(w, http.StatusForbidden, "forbidden: name the server by 127.0.0.1, localhost or [::1]")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.originOK(r) {
			s.fail(w, http.StatusForbidden, "forbidden: the request's origin isn't the UI's")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/login" && !s.sessionOK(r) {
			s.fail(w, http.StatusUnauthorized, "not logged in: run `llmvet open`")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// headers sets what every answer carries.
func (s *Server) headers(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
}

// hostOK reports whether the request names the server as only this machine
// can: a loopback name or the address the UI is bound to, on its port.
// Any other name could be a rebound DNS entry.
func (s *Server) hostOK(r *http.Request) bool {
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil || port != s.port() {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if noZone, _, ok := strings.Cut(host, "%"); ok {
		host = noZone
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || (s.uiHost != "" && s.uiHost != "0.0.0.0" && s.uiHost != "::" && ip.String() == s.uiHost)
}

func (s *Server) port() string {
	_, port, _ := net.SplitHostPort(s.d.UIAddr())
	return port
}

// originOK reports whether a state-changing request comes from the UI's
// own origin, or one named by --dev-origin.
func (s *Server) originOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if origin == scheme+"://"+r.Host {
		return true
	}
	return s.devOrigins[origin]
}

func (s *Server) sessionOK(r *http.Request) bool {
	c, err := r.Cookie(CookieName)
	return err == nil && s.d.SessionOK(c.Value)
}

// fail answers an API error as JSON.
func (s *Server) fail(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Error string `json:"error"`
	}{Error: message})
}

// write answers with JSON.
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// readBody decodes a small JSON body strictly.
func (s *Server) readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		s.fail(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	return true
}

// reviewOf returns the review a path names.
func (s *Server) reviewOf(w http.ResponseWriter, r *http.Request) *daemon.Review {
	rv, err := s.d.Review(r.PathValue("id"))
	if err != nil {
		s.fail(w, http.StatusNotFound, "unknown review")
		return nil
	}
	return rv
}

// isID reports whether s is a lowercase hex object id of the given length.
func isID(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// sourceError maps a Source's error to an API answer.
func (s *Server) sourceError(w http.ResponseWriter, err error) {
	var we *daemon.WireError
	switch {
	case errors.Is(err, daemon.ErrClientDisconnected):
		s.fail(w, http.StatusServiceUnavailable, "client disconnected")
	case errors.Is(err, daemon.ErrRequestTimeout):
		s.fail(w, http.StatusGatewayTimeout, "the client did not answer")
	case errors.As(err, &we):
		switch we.Code {
		case "bad_view", "invalid_response":
			s.fail(w, http.StatusBadRequest, we.Message)
		case "not_found":
			s.fail(w, http.StatusNotFound, we.Message)
		default:
			s.fail(w, http.StatusBadGateway, we.Message)
		}
	default:
		s.fail(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) listReviews(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, s.d.Summaries())
}

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	if rv := s.reviewOf(w, r); rv != nil {
		write(w, http.StatusOK, s.d.Summary(rv))
	}
}

func (s *Server) stack(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	st, err := s.d.Source(rv).Stack(r.Context())
	if err != nil {
		s.sourceError(w, err)
		return
	}
	write(w, http.StatusOK, st)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	q := r.URL.Query()
	limit := 50
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 1 || n > review.MaxHistoryPage {
			s.fail(w, http.StatusBadRequest, "limit must be a number from 1 to "+strconv.Itoa(review.MaxHistoryPage))
			return
		}
		limit = n
	}
	if before := q.Get("before"); before != "" && !isID(before, rv.HashLen) {
		s.fail(w, http.StatusBadRequest, "before must be a commit id")
		return
	}
	commits, more, err := s.d.Source(rv).History(r.Context(), q.Get("before"), limit)
	if err != nil {
		s.sourceError(w, err)
		return
	}
	write(w, http.StatusOK, struct {
		Commits []review.Commit `json:"commits"`
		More    bool            `json:"more"`
	}{Commits: commits, More: more})
}

// view answers a view's diff, with If-None-Match.
func (s *Server) view(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	q := r.URL.Query()
	opts := review.DiffOptions{Context: review.DefaultContext}
	if c := q.Get("context"); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 || n > review.MaxContext {
			s.fail(w, http.StatusBadRequest, "context must be a number from 0 to "+strconv.Itoa(review.MaxContext))
			return
		}
		opts.Context = n
	}
	if ws := q.Get("whitespace"); ws != "" {
		if ws != review.WhitespaceIgnore {
			s.fail(w, http.StatusBadRequest, "unknown whitespace option")
			return
		}
		opts.Whitespace = ws
	}
	v, err := review.ParseView(q.Get("v"), rv.HashLen)
	if err != nil {
		s.fail(w, http.StatusBadRequest, "malformed view")
		return
	}
	vd, err := s.d.Source(rv).Diff(r.Context(), v, opts)
	if err != nil {
		s.sourceError(w, err)
		return
	}
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Trim(match, `"`) == strings.Trim(vd.ETag, `"`) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("ETag", vd.ETag)
	write(w, http.StatusOK, vd)
}

func (s *Server) comments(w http.ResponseWriter, r *http.Request) {
	if rv := s.reviewOf(w, r); rv != nil {
		write(w, http.StatusOK, s.d.Comments(rv))
	}
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	var in daemon.CommentInput
	if !s.readBody(w, r, &in) {
		return
	}
	c, err := s.d.CreateComment(rv, in)
	if err != nil {
		s.apiError(w, err)
		return
	}
	write(w, http.StatusCreated, c)
}

func (s *Server) editComment(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if !s.readBody(w, r, &in) {
		return
	}
	c, err := s.d.EditComment(rv, r.PathValue("cid"), in.Body)
	if err != nil {
		s.apiError(w, err)
		return
	}
	write(w, http.StatusOK, c)
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	if err := s.d.DeleteComment(rv, r.PathValue("cid")); err != nil {
		s.apiError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) prompt(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	kind := r.URL.Query().Get("decision")
	if kind != "submit" && kind != "approve" {
		s.fail(w, http.StatusBadRequest, "decision must be submit or approve")
		return
	}
	text, err := s.d.Prompt(rv, kind)
	if err != nil {
		s.apiError(w, err)
		return
	}
	write(w, http.StatusOK, struct {
		Text string `json:"text"`
	}{Text: text})
}

// blob answers one file version the review already holds, for expanding
// context. Only an id that appears in a view of this review is served.
func (s *Server) blob(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	b, ok := s.d.Blob(rv, r.PathValue("oid"))
	if !ok {
		s.fail(w, http.StatusNotFound, "unknown blob")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(b)
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request) {
	rv := s.reviewOf(w, r)
	if rv == nil {
		return
	}
	var in struct {
		Decision string `json:"decision"`
	}
	if !s.readBody(w, r, &in) {
		return
	}
	dec, err := s.d.Finish(rv, in.Decision)
	if err != nil {
		s.apiError(w, err)
		return
	}
	write(w, http.StatusOK, dec)
}

// apiError answers an error from the daemon with its status.
func (s *Server) apiError(w http.ResponseWriter, err error) {
	var ae *daemon.APIError
	if errors.As(err, &ae) {
		s.fail(w, ae.Status, ae.Message)
		return
	}
	s.sourceError(w, err)
}

// login redeems a one-time login code for a session cookie.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !s.readBody(w, r, &in) {
		return
	}
	session, ok := s.d.LoginCode(in.Code)
	if !ok {
		s.fail(w, http.StatusForbidden, "unknown or expired login code: run `llmvet open`")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: session, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	write(w, http.StatusOK, struct{}{})
}

// session reports whether the request is logged in.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	write(w, http.StatusOK, struct {
		OK bool `json:"ok"`
	}{OK: s.sessionOK(r)})
}

// spa serves the frontend: a file of the bundle, or index.html for every
// other path (the app routes itself).
func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name == "" || name == "." || name == "index.html" {
		s.spaIndex(w)
		return
	}
	b, err := fs.ReadFile(s.assets, name)
	if err != nil {
		s.spaIndex(w)
		return
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if strings.HasSuffix(name, ".js") || strings.HasSuffix(name, ".mjs") {
		ct = "text/javascript; charset=utf-8"
	}
	if ct == "" {
		ct = http.DetectContentType(b)
	}
	w.Header().Set("Content-Type", ct)
	// Assets are named by their content hash and may be cached.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
}

func (s *Server) spaIndex(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(s.index)
}
