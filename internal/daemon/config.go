// Package daemon is the long-running llmvet service: it holds every open
// review, its comments and caches, serves the review UI, and asks each
// review's client for repository data. It never reads a repository or runs
// Git itself; whatever a client sends is untrusted input, capped, validated
// and, for blobs, rehashed.
package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Default addresses and names.
const (
	DefaultUI          = "127.0.0.1:7417"
	DefaultTrustedName = "host"
	DefaultSandboxName = "sandboxes"
	// MaxOpenPerCredential bounds the open reviews of one credential.
	MaxOpenPerCredential = 20
)

// SocketConfig is one Unix socket clients connect to; the socket is the
// credential.
type SocketConfig struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Trusted bool   `json:"trusted"`
}

// Config is the daemon's configuration file, config.json in ConfigDir.
type Config struct {
	UI            string         `json:"ui"`
	ClientSockets []SocketConfig `json:"client_sockets"`
	ClientTCP     string         `json:"client_tcp"`
	// RetentionDays is how long finished and discarded reviews are kept,
	// in memory and on disk; 0 keeps them forever.
	RetentionDays int `json:"retention_days,omitempty"`
}

// DefaultRetentionDays is the retention when the config names none.
const DefaultRetentionDays = 14

// retention is the configured retention.
func (c Config) retention() time.Duration {
	if c.RetentionDays <= 0 {
		return 0
	}
	return time.Duration(c.RetentionDays) * 24 * time.Hour
}

// RuntimeDir is the daemon's directory under $XDG_RUNTIME_DIR, where the
// default client sockets live.
func RuntimeDir() string {
	if dir, ok := os.LookupEnv("XDG_RUNTIME_DIR"); ok && dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "llmvet")
	}
	return filepath.Join(os.TempDir(), "llmvet-"+strconv.Itoa(os.Getuid()))
}

// ConfigDir is $XDG_CONFIG_HOME/llmvet.
func ConfigDir() string {
	if dir, ok := os.LookupEnv("XDG_CONFIG_HOME"); ok && dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "llmvet")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "llmvet")
}

// StateDir is $XDG_STATE_HOME/llmvet.
func StateDir() string {
	if dir, ok := os.LookupEnv("XDG_STATE_HOME"); ok && dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "llmvet")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "llmvet")
}

// DefaultConfig is the configuration used when there is no file: the UI
// on the loopback address and two client sockets under the runtime
// directory, the first trusted, the second for sandboxes.
func DefaultConfig() Config {
	return Config{
		UI: DefaultUI, RetentionDays: DefaultRetentionDays,
		ClientSockets: []SocketConfig{
			{Path: filepath.Join(RuntimeDir(), "client.sock"), Name: DefaultTrustedName, Trusted: true},
			{Path: filepath.Join(RuntimeDir(), "sandbox.sock"), Name: DefaultSandboxName, Trusted: false},
		},
	}
}

// LoadConfig reads config.json from dir, starting from the defaults, so a
// file may name only what it changes. Paths in the file may use
// $XDG_RUNTIME_DIR.
func LoadConfig(dir string) (Config, error) {
	cfg := DefaultConfig()
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config.json: %w", err)
	}
	return cfg.validate()
}

func (c Config) validate() (Config, error) {
	if c.UI == "" {
		c.UI = DefaultUI
	}
	if _, _, err := splitHostPort(c.UI); err != nil {
		return c, fmt.Errorf("ui: %w", err)
	}
	if len(c.ClientSockets) == 0 {
		return c, errors.New("client_sockets: at least one socket is required")
	}
	names := map[string]bool{}
	for i := range c.ClientSockets {
		s := &c.ClientSockets[i]
		s.Path = expandRuntime(s.Path)
		if !filepath.IsAbs(s.Path) {
			return c, fmt.Errorf("client_sockets[%d]: path %q is not absolute", i, s.Path)
		}
		if s.Name == "" {
			return c, fmt.Errorf("client_sockets[%d]: no name", i)
		}
		if names[s.Name] {
			return c, fmt.Errorf("client_sockets: name %q is used twice", s.Name)
		}
		names[s.Name] = true
	}
	if c.ClientTCP != "" {
		if _, _, err := splitHostPort(c.ClientTCP); err != nil {
			return c, fmt.Errorf("client_tcp: %w", err)
		}
	}
	return c, nil
}

// expandRuntime replaces a leading $XDG_RUNTIME_DIR in a configured path.
func expandRuntime(p string) string {
	if rest, ok := strings.CutPrefix(p, "$XDG_RUNTIME_DIR"); ok {
		if dir, ok := os.LookupEnv("XDG_RUNTIME_DIR"); ok && dir != "" {
			return dir + rest
		}
	}
	return p
}

// credential authenticates a client connection. A client can't choose or
// claim any field: they come from the host's configuration.
type credential struct {
	ID      string // "socket:<path>" or "token:<name>"
	Name    string
	Trusted bool
}

func socketCredential(s SocketConfig) credential {
	return credential{ID: "socket:" + s.Path, Name: s.Name, Trusted: s.Trusted}
}

type TokenRecord struct {
	Hash      string `json:"hash"`
	Untrusted bool   `json:"untrusted"`
}

func TokenPath(dir string) string { return filepath.Join(dir, "tokens.json") }

// HashToken is what the daemon stores of a token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// NewToken returns a new secret, llmvet_ and 32 random bytes in hex.
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "llmvet_" + hex.EncodeToString(b[:]), nil
}

// LoadTokens reads the token file; a missing file is an empty list.
func LoadTokens(path string) (map[string]TokenRecord, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]TokenRecord{}, nil
	}
	if err != nil {
		return nil, err
	}
	tokens := map[string]TokenRecord{}
	if err := json.Unmarshal(b, &tokens); err != nil {
		return nil, fmt.Errorf("tokens.json: %w", err)
	}
	for name, rec := range tokens {
		if name == "" || len(rec.Hash) != 64 {
			return nil, fmt.Errorf("tokens.json: bad entry %q", name)
		}
	}
	return tokens, nil
}

// WriteTokens replaces the token file atomically.
func WriteTokens(path string, tokens map[string]TokenRecord) error {
	b, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(path, b, 0o600)
}
