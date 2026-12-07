package review

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"llmvet/internal/git"
)

// binaryCheckBytes is how many bytes of a blob decide whether it is binary.
const binaryCheckBytes = 8000

// objectPrefixes returns, for each id that names a blob in the object store,
// the first 8000 bytes of its content and its size. Missing ids are left
// out.
func (s *GitSource) objectPrefixes(ctx context.Context, ids map[string]bool) (map[string][]byte, map[string]int64, error) {
	list := make([]string, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	return s.readBlobs(ctx, list, binaryCheckBytes)
}

// readBlobs reads the listed object ids with `git cat-file --batch`. For
// every blob found it returns at most want bytes of its content and its
// size. Content is streamed, so a large blob costs time but never memory.
func (s *GitSource) readBlobs(ctx context.Context, ids []string, want int64) (map[string][]byte, map[string]int64, error) {
	prefixes, sizes := map[string][]byte{}, map[string]int64{}
	if len(ids) == 0 {
		return prefixes, sizes, nil
	}
	input := []byte(strings.Join(ids, "\n") + "\n")
	err := s.g.Stream(ctx, git.DefaultOutputCap, input, func(r io.Reader) (int, error) {
		br := bufio.NewReaderSize(r, 64<<10)
		kept := 0
		for _, id := range ids {
			short := id[:min(7, len(id))]
			line, err := br.ReadString('\n')
			if err != nil {
				return kept, fmt.Errorf("object %s: %w", short, err)
			}
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[1] == "missing" {
				// An id that names nothing here.
				continue
			}
			if len(fields) != 3 || fields[0] != id {
				return kept, fmt.Errorf("object %s: unexpected header %q", short, line)
			}
			size, err := strconv.ParseInt(fields[2], 10, 64)
			if err != nil || size < 0 {
				return kept, fmt.Errorf("object %s: bad size in %q", short, line)
			}
			n := min(size, want)
			buf := make([]byte, n)
			if _, err := io.ReadFull(br, buf); err != nil {
				return kept, fmt.Errorf("object %s: %w", short, err)
			}
			// Skip the rest of the content and the newline Git adds after it.
			if _, err := io.CopyN(io.Discard, br, size-n+1); err != nil {
				return kept, fmt.Errorf("object %s: %w", short, err)
			}
			if fields[1] != "blob" {
				// A commit, tree or tag (a submodule entry names its commit):
				// consumed so the next header is found, but not content.
				continue
			}
			prefixes[id], sizes[id] = buf, size
			kept += int(n)
		}
		return kept, nil
	}, "cat-file", "--batch")
	if err != nil {
		return nil, nil, err
	}
	return prefixes, sizes, nil
}

// Blobs returns the content of each id it can produce: a blob of at most
// MaxBlobBytes from the object store, or a working-tree file of that size
// whose content currently hashes to the id. An id found nowhere is left out.
func (s *GitSource) Blobs(ctx context.Context, ids []string) (map[string][]byte, error) {
	blobs := map[string][]byte{}
	wanted := []string{}
	for _, id := range ids {
		if !s.g.ValidID(id) {
			return nil, fmt.Errorf("unknown blob id %q", id)
		}
		if _, seen := blobs[id]; !seen {
			wanted = append(wanted, id)
			blobs[id] = nil
		}
	}
	prefixes, sizes, err := s.readBlobs(ctx, wanted, MaxBlobBytes+1)
	if err != nil {
		return nil, err
	}
	for id, size := range sizes {
		if size <= MaxBlobBytes {
			blobs[id] = prefixes[id]
		}
	}

	// A working-tree file is found only through the source's own most recent
	// diff: no request carries a path.
	s.mu.Lock()
	files := map[string]string{}
	for path, id := range s.worktreeIDs {
		if _, asked := blobs[id]; asked && blobs[id] == nil {
			if _, stored := sizes[id]; !stored {
				files[id] = path
			}
		}
	}
	s.mu.Unlock()
	for id, path := range files {
		wf, err := s.work.read(path)
		if err != nil || wf.id != id || wf.size > MaxBlobBytes {
			continue
		}
		blobs[id] = wf.data
	}
	for id, b := range blobs {
		if b == nil {
			delete(blobs, id)
		}
	}
	return blobs, nil
}
