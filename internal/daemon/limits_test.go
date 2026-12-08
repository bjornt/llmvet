package daemon

import (
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestSocketFreedDuringShutdown: a daemon restarting at once finds the
// old socket still held for a moment and waits for it instead of failing.
func TestSocketFreedDuringShutdown(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "client.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(400 * time.Millisecond)
		_ = l.Close()
	}()
	start := time.Now()
	got, err := listenUnix(path)
	if err != nil {
		t.Fatalf("listenUnix while the old daemon shuts down: %v", err)
	}
	defer got.Close()
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("waited %s", elapsed)
	}
}

// TestFailedStartLeavesNoSocket: when binding a later socket fails, the
// sockets the daemon already bound are removed.
func TestFailedStartLeavesNoSocket(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	good := filepath.Join(dir, "rt", "llmvet", "client.sock")
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ClientSockets = []SocketConfig{
		{Path: good, Name: "host", Trusted: true},
		{Path: filepath.Join(dir, "not-a-dir", "x", "sandbox.sock"), Name: "sandboxes"},
	}
	_ = os.WriteFile(filepath.Join(dir, "not-a-dir"), nil, 0o600)
	ui, _ := net.Listen("tcp", "127.0.0.1:0")
	d, err := New(Options{Config: cfg, ConfigDir: dir, StateDir: dir, UIListener: ui, Log: discardLog})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Listen(); err == nil {
		t.Fatal("Listen succeeded with an unbindable socket")
	}
	if _, err := os.Stat(good); !os.IsNotExist(err) {
		t.Errorf("the first socket stays behind after a failed start: %v", err)
	}
}

var discardLog = log.New(io.Discard, "", 0)
