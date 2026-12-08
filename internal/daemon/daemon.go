package daemon

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Time limits of the client protocol.
const (
	// DisconnectedAfter is how long a client may go without a poll before
	// its review counts as disconnected.
	DisconnectedAfter = 60 * time.Second
	// PollWait is how long a poll with nothing to deliver waits.
	PollWait = 25 * time.Second
	// RequestTimeout is how long the daemon waits for a client's answer.
	RequestTimeout = 60 * time.Second
	// LoginCodeTTL is how long a one-time login code stays valid.
	LoginCodeTTL = 2 * time.Minute
)

// Body limits on the client listeners.
const (
	MaxRegisterBody = 64 << 10
	MaxPollBody     = 32 << 20
)

// Options configure a Daemon.
type Options struct {
	Config Config
	// ConfigDir holds config.json, tokens.json and ui-secret; StateDir
	// holds the reviews. Empty: the XDG directories.
	ConfigDir string
	StateDir  string
	// UIListener and ClientListeners are listeners already bound, as
	// systemd socket activation hands them over: the UI first, then one
	// per configured client socket in order. The daemon binds what the
	// configuration names and these lack.
	UIListener      net.Listener
	ClientListeners []net.Listener
	// UIHandler serves the UI listener; the client listeners serve the
	// client protocol.
	UIHandler http.Handler
	// DevOrigins are extra Origins the UI accepts, for development.
	DevOrigins []string
	// Log receives the daemon's log lines; the standard logger otherwise.
	Log *log.Logger
	// NoPersist keeps every review in memory only.
	NoPersist bool
	// PollWait and DisconnectAfter let tests shorten the long waits.
	PollWait, DisconnectAfter time.Duration
	// ReadTimeout bounds reading one client request; 0 means PollWait
	// plus the request timeout and a margin.
	ReadTimeout time.Duration
	// MaxConnections bounds the connections one client listener holds
	// at once; 0 means 64.
	MaxConnections int
	// Retention overrides the configured retention of finished reviews.
	Retention time.Duration
}

// retention is how long finished reviews are kept; 0 keeps them forever.
func (d *Daemon) retention() time.Duration {
	if d.opts.Retention != 0 {
		return d.opts.Retention
	}
	return d.opts.Config.retention()
}

// expired reports whether a finished review passed the retention. The
// caller holds d.mu.
func (d *Daemon) expired(r *Review, now time.Time) bool {
	keep := d.retention()
	return keep != 0 && !r.Finished.IsZero() && now.Sub(r.Finished) >= keep
}

// Defaults of Options.MaxConnections.
const DefaultMaxConnections = 64

// Limits of the client listeners.
var ErrTooManyConnections = errors.New("too many connections")

// limitedListener caps the connections a listener holds at once. Over the
// cap a connection is closed at once rather than kept waiting: a sandbox
// that holds connections open can't keep others out for longer than the
// read timeout, after which idle ones are dropped.
type limitedListener struct {
	net.Listener
	sem chan struct{}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	select {
	case l.sem <- struct{}{}:
		return &limitedConn{Conn: c, sem: l.sem}, nil
	default:
		_ = c.Close()
		// Temporary: the server keeps accepting.
		return nil, temporaryError{ErrTooManyConnections}
	}
}

type limitedConn struct {
	net.Conn
	sem chan struct{}
}

func (c *limitedConn) Close() error {
	select {
	case <-c.sem:
	default:
	}
	return c.Conn.Close()
}

type temporaryError struct{ error }

func (e temporaryError) Temporary() bool { return true }
func (e temporaryError) Timeout() bool   { return false }

var _ net.Error = temporaryError{}

// readTimeout is the client listeners' read timeout.
func (d *Daemon) readTimeout() time.Duration {
	if d.opts.ReadTimeout > 0 {
		return d.opts.ReadTimeout
	}
	return PollWait + RequestTimeout + 10*time.Second
}

// Daemon serves the UI and the clients.
type Daemon struct {
	opts       Options
	log        *log.Logger
	uiAddr     string // host:port the UI answers on
	tcpAddr    string // host:port of the TCP client listener, "" when there is none
	devOrigins []string
	uiSecret   []byte // signs session cookies
	store      *store // nil when nothing is persisted

	mu          sync.Mutex
	reviews     map[string]*Review
	socketCreds map[string]credential // by socket path
	tokens      map[string]TokenRecord
	tokensAt    time.Time
	loginCodes  map[string]time.Time
	created     []string // Unix sockets this daemon bound
	writer      *recordWriter
	// netMu guards servers, which Run fills and Close reads.
	netMu     sync.Mutex
	servers   []*http.Server
	listeners []net.Listener
	janitor   chan struct{}
}

// New builds a daemon: it loads the token file, the UI secret and every
// persisted review.
func New(opts Options) (*Daemon, error) {
	if opts.Log == nil {
		opts.Log = log.Default()
	}
	if opts.ConfigDir == "" {
		opts.ConfigDir = ConfigDir()
	}
	if opts.StateDir == "" {
		opts.StateDir = StateDir()
	}
	d := &Daemon{
		opts: opts, log: opts.Log,
		reviews: map[string]*Review{}, socketCreds: map[string]credential{},
		loginCodes: map[string]time.Time{},
	}
	for _, s := range opts.Config.ClientSockets {
		d.socketCreds[s.Path] = socketCredential(s)
	}
	if err := d.loadTokens(); err != nil {
		return nil, err
	}
	secret, err := d.loadUISecret()
	if err != nil {
		return nil, err
	}
	d.uiSecret = secret
	if !opts.NoPersist {
		d.store = newStore(opts.StateDir)
		reviews, err := d.store.loadAll()
		if err != nil {
			return nil, err
		}
		for _, r := range reviews {
			r.src.storage = d.store
			d.reviews[r.ID] = r
		}
		d.writer = newRecordWriter(d.store, d.log)
	}
	if l, ok := opts.UIListener.(*net.TCPListener); ok {
		d.uiAddr = l.Addr().String()
	} else if opts.UIListener != nil {
		d.uiAddr = opts.UIListener.Addr().String()
	} else {
		d.uiAddr = opts.Config.UI
	}
	for _, o := range opts.DevOrigins {
		d.devOrigins = append(d.devOrigins, o)
	}
	return d, nil
}

// UIAddr is the host:port the UI answers on.
func (d *Daemon) UIAddr() string { return d.uiAddr }

// URL is the UI's base URL.
func (d *Daemon) URL() string {
	host, port, _ := net.SplitHostPort(d.uiAddr)
	return "http://" + net.JoinHostPort(loopbackHost(host), port)
}

// loopbackHost names the address a browser on this machine reaches.
func loopbackHost(host string) string {
	switch host {
	case "", "0.0.0.0", "::":
		return "127.0.0.1"
	}
	return host
}

// loadUISecret reads the cookie-signing key, creating it on first use.
func (d *Daemon) loadUISecret() ([]byte, error) {
	path := filepath.Join(d.opts.ConfigDir, "ui-secret")
	b, err := os.ReadFile(path)
	if err == nil && len(b) == 32 {
		return b, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, secret, 0o600); err != nil {
		return nil, err
	}
	return secret, nil
}

// loadTokens re-reads tokens.json when it changed since the last look. A
// token the file no longer holds stops working at once: its reviews become
// disconnected and their client keys stop working; comments are kept.
func (d *Daemon) loadTokens() error {
	path := TokenPath(d.opts.ConfigDir)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		tokens := map[string]TokenRecord{}
		return d.swapTokens(tokens, time.Time{})
	}
	if err != nil {
		return err
	}
	d.mu.Lock()
	unchanged := d.tokens != nil && !info.ModTime().After(d.tokensAt)
	d.mu.Unlock()
	if unchanged {
		return nil
	}
	tokens, err := LoadTokens(path)
	if err != nil {
		return err
	}
	return d.swapTokens(tokens, info.ModTime())
}

// swapTokens replaces the token table under the daemon's lock and gives up
// the reviews of tokens that are gone.
func (d *Daemon) swapTokens(tokens map[string]TokenRecord, at time.Time) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name := range d.tokens {
		if _, kept := tokens[name]; kept {
			continue
		}
		id := "token:" + name
		for _, r := range d.reviews {
			if r.CredentialID == id && (r.State == StateOpen || r.State == StateDisconnected) {
				r.State = StateDisconnected
				r.keyHash = ""
				r.bump()
				d.persist(r)
			}
		}
	}
	d.tokens, d.tokensAt = tokens, at
	return nil
}

// ClientTCPAddr is the address the TCP client listener answers on, "" when
// there is none.
func (d *Daemon) ClientTCPAddr() string { return d.tcpAddr }

// credential authenticates the client of a request. The socket a client
// connects to is its credential; on TCP, a token names it.
func (d *Daemon) credential(r *http.Request, ln net.Listener) (credential, error) {
	path := socketPath(ln)
	if path != "" {
		if c, ok := d.socketCreds[path]; ok {
			return c, nil
		}
		return credential{}, errors.New("socket has no credential")
	}
	return d.tokenCredential(r)
}

// socketPath is the path of a Unix socket listener, "" for others.
func socketPath(ln net.Listener) string {
	if l, ok := ln.(*limitedListener); ok {
		ln = l.Listener
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		return ul.Addr().(*net.UnixAddr).Name
	}
	return ""
}

func (d *Daemon) tokenCredential(r *http.Request) (credential, error) {
	const prefix = "Bearer llmvet_"
	auth := r.Header.Get("Authorization")
	if len(auth) <= len(prefix) || auth[:len(prefix)] != prefix {
		return credential{}, errors.New("missing bearer token")
	}
	token := auth[len("Bearer "):]
	if err := d.loadTokens(); err != nil {
		return credential{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// Names are compared by the hash of the token presented, so a name
	// with an unknown hash never matches.
	hash := HashToken(token)
	for name, rec := range d.tokens {
		if hash == rec.Hash {
			return credential{ID: "token:" + name, Name: name, Trusted: !rec.Untrusted}, nil
		}
	}
	return credential{}, errors.New("unknown token")
}

// Listen binds every listener the configuration names that Options didn't
// hand over: the UI address and each client socket or the TCP address.
func (d *Daemon) Listen() error {
	if d.opts.UIListener == nil {
		l, err := net.Listen("tcp", d.opts.Config.UI)
		if err != nil {
			return fmt.Errorf("bind UI %s: %w", d.opts.Config.UI, err)
		}
		if !d.loopbackBound(l) {
			d.log.Printf("llmvet: the UI is bound to %s, which isn't loopback: the session cookie travels over plain HTTP", d.opts.Config.UI)
		}
		d.opts.UIListener = l
		d.uiAddr = l.Addr().String()
	}
	d.listeners = append(d.listeners, d.opts.UIListener)
	for i, s := range d.opts.Config.ClientSockets {
		if i < len(d.opts.ClientListeners) && d.opts.ClientListeners[i] != nil {
			d.listeners = append(d.listeners, d.limited(d.opts.ClientListeners[i]))
			continue
		}
		l, err := listenUnix(s.Path)
		if err != nil {
			d.cleanupSockets()
			return fmt.Errorf("bind client socket %s: %w", s.Path, err)
		}
		d.created = append(d.created, s.Path)
		d.listeners = append(d.listeners, d.limited(l))
	}
	if d.opts.Config.ClientTCP != "" && len(d.opts.ClientListeners) > len(d.opts.Config.ClientSockets) {
		d.listeners = append(d.listeners, d.limited(d.opts.ClientListeners[len(d.opts.Config.ClientSockets)]))
	} else if d.opts.Config.ClientTCP != "" {
		l, err := net.Listen("tcp", d.opts.Config.ClientTCP)
		if err != nil {
			return fmt.Errorf("bind client TCP %s: %w", d.opts.Config.ClientTCP, err)
		}
		d.tcpAddr = l.Addr().String()
		d.listeners = append(d.listeners, d.limited(l))
	}
	return nil
}

// limited wraps a client listener with the connection cap.
func (d *Daemon) limited(l net.Listener) net.Listener {
	return &limitedListener{Listener: l, sem: make(chan struct{}, d.maxConnections())}
}

func (d *Daemon) maxConnections() int {
	if d.opts.MaxConnections > 0 {
		return d.opts.MaxConnections
	}
	return DefaultMaxConnections
}

// cleanupSockets removes the sockets this daemon bound, after a failed
// start leaves no stale client socket behind.
func (d *Daemon) cleanupSockets() {
	for _, p := range d.created {
		_ = os.Remove(p)
	}
	d.created = nil
}

func (d *Daemon) loopbackBound(l net.Listener) bool {
	host, _, _ := net.SplitHostPort(l.Addr().String())
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// listenUnix binds a Unix socket at path. A socket file left by a crashed
// daemon is replaced; one another daemon answers on is left alone.
func listenUnix(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if info, err := os.Stat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and isn't a socket", path)
		}
		// A daemon that is shutting down still answers for a moment:
		// wait briefly before deciding nobody owns the socket.
		for range 30 {
			c, err := net.Dial("unix", path)
			if err != nil {
				break
			}
			_ = c.Close()
			time.Sleep(100 * time.Millisecond)
		}
		if c, err := net.Dial("unix", path); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("%s is in use", path)
		}
		// The listener that owned it removed the file as it closed.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// The directory is private to the user; the socket is too.
	_ = os.Chmod(path, 0o600)
	return l, nil
}

// Run serves until ctx ends, then closes every listener.
func (d *Daemon) Run(ctx context.Context) error {
	if d.opts.UIHandler == nil {
		return errors.New("daemon: no UI handler")
	}
	errs := make(chan error, len(d.listeners))
	d.netMu.Lock()
	for i, l := range d.listeners {
		handler := d.clientHandler(l)
		if i == 0 {
			handler = d.opts.UIHandler
		}
		d.servers = append(d.servers, &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, ReadTimeout: d.readTimeout()})
	}
	servers := append([]*http.Server(nil), d.servers...)
	d.netMu.Unlock()
	for i := range d.listeners {
		if i == 0 {
			servers[i].ReadTimeout = 0
		}
	}
	for i, l := range d.listeners {
		go func(l net.Listener) { errs <- servers[i].Serve(l) }(l)
	}
	d.janitor = make(chan struct{})
	go d.watchDisconnected()
	d.log.Printf("llmvet: serving the UI at %s", d.URL())
	select {
	case err := <-errs:
		close(d.janitor)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	close(d.janitor)
	shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, s := range d.servers {
		_ = s.Shutdown(shutdown)
	}
	return nil
}

// Close stops the servers and writes out what is pending; for tests that
// don't Run.
func (d *Daemon) Close() {
	d.netMu.Lock()
	for _, s := range d.servers {
		_ = s.Close()
	}
	for _, l := range d.listeners {
		_ = l.Close()
	}
	d.netMu.Unlock()
	if d.writer != nil {
		d.writer.stop()
	}
}

// watchDisconnected marks reviews whose client stopped polling.
func (d *Daemon) watchDisconnected() {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-d.janitor:
			return
		case now := <-tick.C:
			d.mu.Lock()
			var expired []string
			for id, r := range d.reviews {
				if r.local == nil && r.State == StateOpen && now.Sub(r.lastPoll) > d.disconnectAfter() {
					r.State = StateDisconnected
					r.bump()
					d.persist(r)
				}
				if (r.State == StateFinished || r.State == StateAborted) && !r.Demo && d.expired(r, now) {
					expired = append(expired, id)
				}
			}
			for _, id := range expired {
				delete(d.reviews, id)
				if d.writer != nil {
					d.writer.forget(id)
				}
				if d.store != nil {
					if err := d.store.remove(id); err != nil {
						d.log.Printf("llmvet: review %s: removing: %v", id, err)
					}
				}
				d.log.Printf("llmvet: review %s: removed after %s", id, d.retention())
			}
			d.mu.Unlock()
		}
	}
}

func (d *Daemon) disconnectAfter() time.Duration {
	if d.opts.DisconnectAfter > 0 {
		return d.opts.DisconnectAfter
	}
	return DisconnectedAfter
}

func (d *Daemon) pollWait() time.Duration {
	if d.opts.PollWait > 0 {
		return d.opts.PollWait
	}
	return PollWait
}

// persist queues a review's record to be written; a failure is logged,
// never hidden. The caller holds d.mu while the record is read from the
// review's fields; the file is written outside the lock, by the writer.
func (d *Daemon) persist(r *Review) {
	if d.store == nil || r.Demo || d.writer == nil {
		return
	}
	b, err := json.Marshal(r.record())
	if err != nil {
		d.log.Printf("llmvet: review %s: saving: %v", r.ID, err)
		return
	}
	d.writer.enqueue(r.ID, append(b, '\n'))
}

// recordWriter writes review records outside the daemon's lock, one at a
// time and in order. A record queued again before it is written is
// written once, in its latest form.
type recordWriter struct {
	store   *store
	log     *log.Logger
	mu      sync.Mutex
	pending map[string][]byte
	dropped map[string]bool
	wake    chan struct{}
	stopped chan struct{}
	done    chan struct{}
}

func newRecordWriter(store *store, log *log.Logger) *recordWriter {
	w := &recordWriter{store: store, log: log, pending: map[string][]byte{}, wake: make(chan struct{}, 1), stopped: make(chan struct{}), done: make(chan struct{})}
	go w.run()
	return w
}

// forget drops a review's pending record and ignores later ones, so a
// removed review stays removed.
func (w *recordWriter) forget(id string) {
	w.mu.Lock()
	delete(w.pending, id)
	if w.dropped == nil {
		w.dropped = map[string]bool{}
	}
	w.dropped[id] = true
	w.mu.Unlock()
}

func (w *recordWriter) enqueue(id string, b []byte) {
	w.mu.Lock()
	dropped := w.dropped[id]
	w.mu.Unlock()
	if dropped {
		return
	}
	if len(b) > maxRecordBytes {
		w.log.Printf("llmvet: review %s: record of %d bytes is over the %d byte limit; not saved", id, len(b), maxRecordBytes)
		return
	}
	w.mu.Lock()
	w.pending[id] = b
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *recordWriter) run() {
	defer close(w.done)
	for {
		select {
		case <-w.wake:
			w.flush()
		case <-w.stopped:
			w.flush()
			return
		}
	}
}

func (w *recordWriter) flush() {
	w.mu.Lock()
	pending := w.pending
	w.pending = map[string][]byte{}
	w.mu.Unlock()
	for id, b := range pending {
		if err := writeFileAtomic(w.store.reviewPath(id), b, 0o600); err != nil {
			w.log.Printf("llmvet: review %s: saving: %v", id, err)
		}
	}
}

// stop writes what is pending and ends the writer.
func (w *recordWriter) stop() {
	close(w.stopped)
	<-w.done
}

// randomHex returns n random bytes in hex.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// session issues a session cookie value: a random id and the HMAC that
// makes it authentic.
func (d *Daemon) session() (string, error) {
	id, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return id + "." + d.cookieMAC(id), nil
}

func (d *Daemon) cookieMAC(id string) string {
	mac := hmac.New(sha256.New, d.uiSecret)
	mac.Write([]byte(id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// sessionOK reports whether a cookie value was issued by this daemon.
func (d *Daemon) sessionOK(value string) bool {
	id, mac, ok := strings.Cut(value, ".")
	if !ok || len(id) != 32 || !isHex(id) {
		return false
	}
	want := d.cookieMAC(id)
	got, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil {
		return false
	}
	w, _ := base64.RawURLEncoding.DecodeString(want)
	return hmac.Equal(w, got)
}

// TakeActivation takes the listeners systemd passed in LISTEN_FDS: the
// first is the UI's, the others are matched to the configured client
// sockets by path. A configured socket systemd didn't pass stays nil and
// the daemon binds it itself.
func TakeActivation(cfg Config) (ui net.Listener, clients []net.Listener, err error) {
	fds, _ := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID"))
	if fds == 0 || pid != os.Getpid() {
		return nil, nil, nil
	}
	names := strings.Split(os.Getenv("LISTEN_FDNAMES"), ":")
	clients = make([]net.Listener, len(cfg.ClientSockets))
	for i := range fds {
		fd := 3 + i
		name := ""
		if i < len(names) {
			name = names[i]
		}
		f := os.NewFile(uintptr(fd), "systemd socket "+strconv.Itoa(fd))
		l, err := net.FileListener(f)
		_ = f.Close()
		if err != nil {
			return nil, nil, fmt.Errorf("socket %d: %w", fd, err)
		}
		if i == 0 && ui == nil {
			ui = l
			continue
		}
		// A Unix socket is matched by its path, whichever systemd names it.
		matched := false
		if ul, ok := l.(*net.UnixListener); ok {
			path := ul.Addr().(*net.UnixAddr).Name
			for j, s := range cfg.ClientSockets {
				if s.Path == path && clients[j] == nil {
					clients[j] = l
					matched = true
					break
				}
			}
		} else if name != "" {
			for j, s := range cfg.ClientSockets {
				if s.Path == filepath.Join(RuntimeDir(), name) && clients[j] == nil {
					clients[j] = l
					matched = true
					break
				}
			}
		}
		if !matched {
			_ = l.Close()
		}
	}
	return ui, clients, nil
}

// SetUIHandler sets the handler the UI listener serves.
func (d *Daemon) SetUIHandler(h http.Handler) { d.opts.UIHandler = h }
