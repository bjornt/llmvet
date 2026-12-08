// Package client is the llmvet command that runs where the repository is:
// it registers a review with the daemon, answers the daemon's requests from
// the repository through a review.GitSource, waits for the reviewer's
// decision, prints it and exits with its exit code.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"llmvet/internal/daemon"
	"llmvet/internal/review"
)

// Time limits of the client loop.
const (
	// FingerprintEvery is how often the client checks whether the stack
	// changed.
	FingerprintEvery = 2 * time.Second
	// RetryEvery and RetryFor bound reconnecting to a daemon that went
	// away.
	RetryEvery = 2 * time.Second
	RetryFor   = 10 * time.Minute
)

// Options configure a review run.
type Options struct {
	// Server is the daemon's client address: "unix:/path" or
	// "http://host:port". Empty: LLMVET_SERVER, else the default socket.
	Server string
	// Token is LLMVET_TOKEN, for the TCP listener.
	Token   string
	Version string
	// ExitCode enables --exit-code.
	ExitCode bool
	// JSON enables --json.
	JSON bool
	// ReviewID reattaches to a review (--review).
	ReviewID       string
	Stdout, Stderr io.Writer
	// FingerprintEvery shortens the stack check in tests.
	FingerprintEvery time.Duration
	// RetryFor bounds reconnecting in tests.
	RetryFor time.Duration
	// NewSource opens the repository's source; tests replace it to run
	// without Git.
	NewSource func(ctx context.Context, scope review.Scope) (src review.Source, hashLen int, err error)
}

// Outcome is how a run ended, for tests.
type Outcome struct {
	Code   int
	Stdout string
}

// DefaultServer is the daemon's client socket on this host.
func DefaultServer() string {
	return "unix:" + filepath.Join(daemon.RuntimeDir(), "client.sock")
}

// ServerAddress names the daemon's address and where it came from.
func ServerAddress(env string) (addr, origin string) {
	if env != "" {
		return env, "LLMVET_SERVER"
	}
	return DefaultServer(), "default"
}

// ErrUsage marks an error in the command line.
var ErrUsage = errors.New("usage")

// Result is how a review ended.
type Result struct {
	Decision *daemon.Decision
	Err      error
}

// Session is a running review.
type Session struct {
	ID  string
	URL string
	key string
	c   *conn
	api *api
	// done receives the outcome once the session ends.
	done chan Result
}

// Start registers a review (or reattaches to one) and starts serving the
// daemon's requests in the background. It fails before anything is
// registered when the command line, the repository or the daemon is at
// fault.
func Start(ctx context.Context, opts Options, args []string) (*Session, error) {
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	// Callers that name no address get the environment's.
	if opts.Server == "" {
		opts.Server = os.Getenv("LLMVET_SERVER")
	}
	if opts.Token == "" {
		opts.Token = os.Getenv("LLMVET_TOKEN")
	}
	scope, err := review.ParseScope(args)
	if err != nil {
		return nil, err
	}
	if opts.ReviewID != "" && len(args) != 0 {
		return nil, errors.New("--review takes no range")
	}
	addr, _ := ServerAddress(opts.Server)
	httpc, err := httpClient(addr)
	if err != nil {
		return nil, err
	}
	api := &api{c: httpc, base: baseOf(addr), token: opts.Token}
	var src review.Source
	var hashLen int
	var reg *registerResult
	// Until the loop takes it over, every way out closes the source.
	closeSource := func() {
		if closer, ok := src.(io.Closer); ok {
			_ = closer.Close()
		}
	}
	fail := func(err error) (*Session, error) {
		closeSource()
		return nil, err
	}
	if opts.ReviewID != "" {
		// Reattaching: the daemon says which scope the review was
		// registered with, and the repository is opened for it.
		reg, err = api.attach(ctx, opts.ReviewID)
		if err != nil {
			return nil, err
		}
	} else {
		// The scope is resolved before the daemon is contacted: an
		// unknown revision is the client's error to report.
		src, hashLen, err = openSource(ctx, opts, scope)
		if err != nil {
			return fail(err)
		}
		if _, err := src.Stack(ctx); err != nil {
			return fail(err)
		}
		toplevel, name := repoName(src)
		reg, err = api.register(ctx, registerRequest{
			Protocol: 1, ClientVersion: opts.Version, HostLabel: hostLabel(),
			Repo:    repoInfo{Name: name, Toplevel: toplevel},
			Scope:   scopeWire{Requested: scope.Requested, BaseExpr: scope.BaseExpr, TipExpr: scope.TipExpr},
			HashLen: hashLen,
		})
		if err != nil {
			return fail(err)
		}
	}
	if opts.ReviewID != "" {
		wire := reg.Review.Scope
		src, hashLen, err = openSource(ctx, opts, review.Scope{Requested: wire.Requested, BaseExpr: wire.BaseExpr, TipExpr: wire.TipExpr})
		if err != nil {
			return fail(err)
		}
		if g, ok := src.(*review.GitSource); ok && reg.Review.HashLen != g.HashLen() {
			return fail(errors.New("the repository's object format differs from the review's"))
		}
	}
	// The source stays open for as long as the loop reads the repository:
	// the goroutine that runs it closes it.
	fmt.Fprintf(stderr, "llmvet: review %s open at %s\n", reg.ReviewID, reg.URL)
	s := &Session{ID: reg.ReviewID, URL: reg.URL, api: api, done: make(chan Result, 1)}
	if reg.Decision != nil {
		closeSource()
		s.done <- Result{Decision: reg.Decision}
		return s, nil
	}
	every := opts.FingerprintEvery
	if every <= 0 {
		every = FingerprintEvery
	}
	c := &conn{api: api, id: reg.ReviewID, key: reg.ClientKey, src: src, stderr: stderr, hashLen: hashLen, done: make(chan struct{}), every: every}
	s.c, s.key = c, reg.ClientKey
	go func() {
		defer closeSource()
		retryFor := opts.RetryFor
		if retryFor == 0 {
			retryFor = RetryFor
		}
		dec, err := c.loop(ctx, retryFor)
		if dec == nil && err == nil {
			// Interrupted: the review is aborted and nothing is printed.
			_ = c.abort(context.Background())
		}
		if dec != nil && reg.Decision == nil {
			ack(context.Background(), api, reg.ReviewID, reg.ClientKey)
		}
		s.done <- Result{Decision: dec, Err: err}
	}()
	return s, nil
}

// Wait returns when the review ends: with the decision, an error, or
// neither when the client was interrupted.
func (s *Session) Wait() Result {
	return <-s.done
}

// Abort ends the review as interrupted: the client was cancelled.
func (s *Session) Abort() {
	if s.c != nil {
		s.c.wakeUp()
		_ = s.c.abort(context.Background())
	}
}

// Run reviews the range args and returns the process's exit code. On an
// error nothing is written to stdout and the message goes to stderr.
func Run(ctx context.Context, opts Options, args []string) int {
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	fail := func(err error) int {
		if msg, ok := Unreachable(opts.Server, err); ok {
			fmt.Fprint(stderr, msg)
		} else {
			fmt.Fprintf(stderr, "llmvet: %v\n", err)
		}
		if opts.ExitCode {
			return 2
		}
		return 1
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := Start(ctx, opts, args)
	if err != nil {
		return fail(err)
	}
	res := s.Wait()
	if res.Err != nil {
		return fail(res.Err)
	}
	if res.Decision == nil {
		return 130
	}
	dec := res.Decision
	if opts.JSON {
		stdout.Write(append(dec.JSON, '\n'))
	} else if dec.Text != "" {
		io.WriteString(stdout, dec.Text)
	}
	switch dec.Kind {
	case "submit":
		if opts.ExitCode {
			return 1
		}
		return 0
	case "approve":
		return 0
	default:
		return 130
	}
}

// repoName is the repository's top level and its name.
func repoName(src review.Source) (string, string) {
	if g, ok := src.(*review.GitSource); ok {
		return g.Dir(), filepath.Base(g.Dir())
	}
	return "", "repository"
}

// openSource opens the repository and returns its source.
func openSource(ctx context.Context, opts Options, scope review.Scope) (review.Source, int, error) {
	if opts.NewSource != nil {
		src, hashLen, err := opts.NewSource(ctx, scope)
		return src, hashLen, err
	}
	src, err := review.OpenGitSource(ctx, scope)
	if err != nil {
		return nil, 0, err
	}
	return src, src.HashLen(), nil
}

// hostLabel is what the client reports about itself, a claim the UI shows
// as one.
func hostLabel() string {
	if label := os.Getenv("LLMVET_HOST_LABEL"); label != "" {
		return label
	}
	h, _ := os.Hostname()
	return h
}

// httpClient reaches the daemon over a Unix socket or TCP.
func httpClient(addr string) (*http.Client, error) {
	socket, ok := strings.CutPrefix(addr, "unix:")
	if ok {
		return &http.Client{
			Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socket)
			}},
		}, nil
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("server address %q is neither unix:/path nor http://host:port", addr)
	}
	return &http.Client{Transport: &http.Transport{}}, nil
}

// baseOf is the URL a server address reaches.
func baseOf(addr string) string {
	if strings.HasPrefix(addr, "unix:") {
		return "http://llmvet"
	}
	return strings.TrimSuffix(addr, "/")
}

type api struct {
	c     *http.Client
	base  string
	token string
}

// request sends a JSON request with the credential (a token), if any.
func (a *api) request(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.token != "" {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	return a.do(req, out)
}

// do sends a request and maps the answer to an error or into out.
func (a *api) do(req *http.Request, out any) error {
	resp, err := a.c.Do(req)
	if err != nil {
		return &UnreachableError{err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		if resp.StatusCode == http.StatusNotFound {
			return ErrUnknownReview
		}
		return &APIError{Status: resp.StatusCode, Message: readError(resp.Body)}
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(resp.Body, 64<<20))
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("protocol: decoding the daemon's answer: %w", err)
	}
	return nil
}

func readError(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	return strings.TrimSpace(string(b))
}

// UnreachableError reports a daemon that can't be reached.
type UnreachableError struct{ err error }

func (e *UnreachableError) Error() string { return e.err.Error() }

// Unwrap returns the transport's error, for errors.Is.
func (e *UnreachableError) Unwrap() error { return e.err }

// APIError is an answer the daemon refused with a status.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return e.Message }

// ErrUnknownReview names a review the daemon doesn't hold.
var ErrUnknownReview = errors.New("unknown review")

// Unreachable reports err as a daemon that couldn't be reached at server,
// with the message that names the address, where it came from and how to
// start the service; ok is false for any other error. server is the
// address the client was told to use, "" for the environment's or the
// default.
func Unreachable(server string, err error) (string, bool) {
	var ue *UnreachableError
	if !errors.As(err, &ue) {
		return "", false
	}
	addr, origin := ServerAddress(server)
	return unreachableMessage(addr, origin, ue.err), true
}

// unreachableMessage names the address that didn't answer, where it came
// from, and how to start the service.
func unreachableMessage(addr, origin string, err error) string {
	why := err.Error()
	if strings.Contains(why, "connection refused") {
		why = "connection refused"
	}
	if strings.Contains(why, "no such file or directory") {
		why = "no such file or directory"
	}
	source := "default"
	if origin == "LLMVET_SERVER" {
		source = "set by LLMVET_SERVER"
	}
	return fmt.Sprintf(`llmvet: no llmvet service at %s (%s): %s
Start it with:   systemctl --user enable --now llmvet.socket
Or in a shell:   llmvet serve
From a container, mount the service's sandbox socket and set LLMVET_SERVER.
`, addr, source, why)
}
