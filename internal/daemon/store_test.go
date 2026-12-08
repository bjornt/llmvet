package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStoreModesAtomicWritesAndCorruptRecord(t *testing.T) {
	dir := t.TempDir()
	s := newStore(dir)
	r := &Review{ID: "r_" + strings.Repeat("a", 32), State: StateOpen, Created: time.Now(), Updated: time.Now()}
	r.init(40)
	if err := s.save(r); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{
		filepath.Join(dir, "reviews"):                      0o700,
		filepath.Join(dir, "reviews", r.ID):                0o700,
		filepath.Join(dir, "reviews", r.ID, "review.json"): 0o600,
		filepath.Join(dir, "reviews", r.ID, "blobs", "b"):  0o600,
	} {
		if strings.HasSuffix(path, "blobs/b") {
			if err := s.putBlob(r.ID, strings.Repeat("b", 40), []byte("x")); err != nil {
				t.Fatal(err)
			}
			path = filepath.Join(dir, "reviews", r.ID, "blobs", strings.Repeat("b", 40))
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	// Atomic: a rewrite replaces the record and leaves no temporary file.
	r.State = StateFinished
	if err := s.save(r); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "reviews", r.ID))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
	reviews, err := s.loadAll()
	if err != nil || len(reviews) != 1 || reviews[0].State != StateFinished {
		t.Fatalf("loadAll = %d reviews, err %v", len(reviews), err)
	}
	// A damaged record is an error, not an empty list.
	if err := os.WriteFile(s.reviewPath(r.ID), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.loadAll(); err == nil {
		t.Error("a corrupt record loaded without an error")
	}
	// A stray directory isn't read as a review.
	if err := os.MkdirAll(filepath.Join(dir, "reviews", "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "reviews", "notes", "review.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.reviewPath(r.ID), mustRecord(t, r), 0o600); err != nil {
		t.Fatal(err)
	}
	if reviews, err := s.loadAll(); err != nil || len(reviews) != 1 {
		t.Errorf("loadAll with a stray directory: %v, %v", reviews, err)
	}
	// A record over the limit can't be saved, so a later start still works.
	huge := &Review{ID: "r_" + strings.Repeat("c", 32), Comments: make([]*Comment, 0)}
	huge.init(40)
	huge.Comments = append(huge.Comments, &Comment{Body: strings.Repeat("x", maxRecordBytes+10)})
	if err := s.save(huge); err == nil {
		t.Error("an oversized record was saved")
	}
	if _, err := os.Stat(s.reviewPath(huge.ID)); !os.IsNotExist(err) {
		t.Errorf("an oversized record reached the disk: %v", err)
	}
}

func mustRecord(t *testing.T, r *Review) []byte {
	t.Helper()
	b, err := json.Marshal(r.record())
	if err != nil {
		t.Fatal(err)
	}
	return b
}
