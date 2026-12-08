package daemon

import (
	"strings"
	"testing"
)

// TestCacheQuotaKeepsPinnedBlobs: the cache evicts its least recently
// used entries over its quota, never a pinned blob.
func TestCacheQuotaKeepsPinnedBlobs(t *testing.T) {
	c := newCache(40, nil)
	c.quota = 1 << 20
	id := func(ch byte) string { return strings.Repeat(string(ch), 40) }
	blob := make([]byte, 300<<10)
	c.putBlob(id('a'), blob)
	c.putBlob(id('b'), blob)
	c.putBlob(id('c'), blob)
	if c.bytes > c.quota {
		t.Error("blobs under the quota were evicted")
	}
	// A fourth blob passes the quota: the oldest goes, the others stay.
	c.putBlob(id('d'), blob)
	if _, ok := c.getBlob(id('a')); ok {
		t.Error("the least recently used blob survived the quota")
	}
	for _, ch := range []byte{'b', 'c', 'd'} {
		if _, ok := c.getBlob(id(ch)); !ok {
			t.Errorf("blob %c was evicted before the oldest", ch)
		}
	}
	// Pinned blobs stay, whatever their age.
	if err := c.pin(id('d'), blob); err != nil {
		t.Fatal(err)
	}
	for _, ch := range []byte{'e', 'f', 'g', 'h'} {
		c.putBlob(id(ch), blob)
	}
	if _, ok := c.getBlob(id('d')); !ok {
		t.Error("a pinned blob was evicted")
	}
	if c.bytes > c.quota {
		t.Errorf("cache holds %d bytes over its quota %d", c.bytes, c.quota)
	}
	// A pin that can't be stored is no pin.
	c.storage = &store{dir: "/nonexistent-for-the-test"}
	if err := c.pin(id('i'), blob); err == nil {
		t.Error("pinning to an unwritable store succeeded")
	}
	c.mu.Lock()
	pinned := c.pinned[id('i')]
	c.mu.Unlock()
	if pinned {
		t.Error("a blob that wasn't stored counts as pinned")
	}
}
