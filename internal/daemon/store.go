package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// splitHostPort is net.SplitHostPort with an error that names the value.
func splitHostPort(addr string) (string, string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("%q is not host:port", addr)
	}
	return host, port, nil
}

// writeFileAtomic writes data to path through a temporary file in the same
// directory, so a reader never sees a partial file and a crash leaves the
// old one.
func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readFileBounded reads a file of at most max bytes.
func readFileBounded(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > max {
		return nil, fmt.Errorf("%s: larger than %d bytes", path, max)
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s: larger than %d bytes", path, max)
	}
	return b, nil
}

// maxRecordBytes bounds review.json.
const maxRecordBytes = 64 << 20

// store persists reviews under the state directory: reviews/<id>/review.json
// and the blobs comments are pinned to in reviews/<id>/blobs/<oid>. Storage
// paths are built only from ids the daemon generated.
type store struct {
	dir string
}

func newStore(dir string) *store {
	if dir == "" {
		dir = StateDir()
	}
	return &store{dir: dir}
}

func (s *store) reviewsDir() string          { return filepath.Join(s.dir, "reviews") }
func (s *store) reviewPath(id string) string { return filepath.Join(s.reviewsDir(), id, "review.json") }
func (s *store) blobPath(id, oid string) string {
	return filepath.Join(s.reviewsDir(), id, "blobs", oid)
}

// isGeneratedID reports whether s is shaped like an id the daemon
// generates: a kind letter, an underscore and 32 hex characters.
func isGeneratedID(s string) bool {
	kind, rest, ok := strings.Cut(s, "_")
	return ok && len(kind) == 1 && len(rest) == 32 && isHex(rest)
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// newID returns a new review or comment id: the kind letter, an underscore
// and 128 random bits in hex.
func newID(kind byte) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return string(kind) + "_" + hex.EncodeToString(b[:]), nil
}

// loadAll reads every persisted review. A damaged record is an error: the
// daemon must not start and then silently lose reviews.
func (s *store) loadAll() ([]*Review, error) {
	entries, err := os.ReadDir(s.reviewsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var reviews []*Review
	for _, e := range entries {
		if !e.IsDir() || !isGeneratedID(e.Name()) || !strings.HasPrefix(e.Name(), "r_") {
			continue
		}
		b, err := readFileBounded(s.reviewPath(e.Name()), maxRecordBytes)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var rec record
		if err := json.Unmarshal(b, &rec); err != nil {
			return nil, fmt.Errorf("%s: %w", s.reviewPath(e.Name()), err)
		}
		if rec.ID != e.Name() {
			return nil, fmt.Errorf("%s: holds review %s", s.reviewPath(e.Name()), rec.ID)
		}
		r := &Review{}
		r.fromRecord(&rec)
		reviews = append(reviews, r)
	}
	return reviews, nil
}

// save writes a review's record.
// save writes a review's record. A record over the load limit is refused:
// it could never be read back, and would fail every later start.
func (s *store) save(r *Review) error {
	b, err := json.Marshal(r.record())
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if len(b) > maxRecordBytes {
		return fmt.Errorf("record of %d bytes is over the %d byte limit", len(b), maxRecordBytes)
	}
	return writeFileAtomic(s.reviewPath(r.ID), b, 0o600)
}

// putBlob stores a blob once the daemon has verified its id.
func (s *store) putBlob(id, oid string, content []byte) error {
	return writeFileAtomic(s.blobPath(id, oid), content, 0o600)
}

// remove deletes a review's directory.
func (s *store) remove(id string) error {
	if !isGeneratedID(id) {
		return fmt.Errorf("not a review id: %q", id)
	}
	return os.RemoveAll(filepath.Join(s.reviewsDir(), id))
}

// getBlob returns a pinned blob.
func (s *store) getBlob(id, oid string) ([]byte, error) {
	return readFileBounded(s.blobPath(id, oid), maxBlobBytes)
}
