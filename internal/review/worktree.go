package review

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"strconv"
	"syscall"
)

// Kinds of working-tree entry, as seen through the root.
const (
	fileRegular = "regular"
	fileSymlink = "symlink"
	fileDir     = "dir"
	fileSpecial = "special"
)

// errNotRegular reports a path that isn't a regular file when it is opened.
var errNotRegular = errors.New("not a regular file")

// worktreeFile is one working-tree entry read through the root.
type worktreeFile struct {
	kind string
	mode string // Git's mode for a regular file or a symlink
	data []byte // regular: at most MaxBlobBytes+1 bytes; symlink: the target
	size int64
	id   string // the blob id of the whole content; empty when it wasn't read
}

// worktreeReader reads working-tree entries below one root. Every path goes
// through the root, which refuses `..`, absolute paths and symlinked parent
// directories; a symlink's target is never opened, and anything but a regular
// file is never opened at all.
type worktreeReader struct {
	root    *os.Root
	hashLen int
}

func (w *worktreeReader) read(path string) (worktreeFile, error) {
	info, err := w.root.Lstat(path)
	if err != nil {
		return worktreeFile{}, err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		target, err := w.root.Readlink(path)
		if err != nil {
			return worktreeFile{}, err
		}
		data := []byte(target)
		return worktreeFile{kind: fileSymlink, mode: "120000", data: data, size: int64(len(data)), id: blobID(data, w.hashLen)}, nil
	case info.IsDir():
		return worktreeFile{kind: fileDir}, nil
	case !info.Mode().IsRegular():
		return worktreeFile{kind: fileSpecial}, nil
	}
	return w.openRegular(path, info)
}

// openRegular opens a path that Lstat just reported as a regular file. The
// agent can replace the file between the two calls, so the open file must
// still be a regular file and the same one; O_NONBLOCK keeps a FIFO or
// socket that was swapped in from blocking the open.
func (w *worktreeReader) openRegular(path string, info os.FileInfo) (worktreeFile, error) {
	f, err := w.root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return worktreeFile{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return worktreeFile{}, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return worktreeFile{}, errNotRegular
	}

	wf := worktreeFile{kind: fileRegular, mode: fileMode(info), size: opened.Size()}
	// The id is over the whole content, while only the first MaxBlobBytes+1
	// bytes are kept: the extra byte says the file is too large.
	h := blobHash(opened.Size(), w.hashLen)
	buf := make([]byte, 32<<10)
	kept := make([]byte, 0, min(opened.Size(), int64(MaxBlobBytes))+1)
	var read int64
	for {
		n, err := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			room := int64(MaxBlobBytes+1) - int64(len(kept))
			if room > 0 {
				kept = append(kept, buf[:min(int64(n), room)]...)
			}
			read += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return worktreeFile{}, err
		}
	}
	wf.data = kept
	// The file changed while it was read: its id would be wrong, so it gets
	// none.
	if read == opened.Size() {
		wf.id = hex.EncodeToString(h.Sum(nil))
	}
	return wf, nil
}

// blobID is the id Git gives content: the hash of `blob <size>\0<content>`.
func blobID(content []byte, hashLen int) string {
	h := blobHash(int64(len(content)), hashLen)
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func blobHash(size int64, hashLen int) hash.Hash {
	var h hash.Hash
	if hashLen == 64 {
		h = sha256.New()
	} else {
		h = sha1.New()
	}
	h.Write([]byte("blob " + strconv.FormatInt(size, 10) + "\x00"))
	return h
}

// fileMode is Git's mode for a regular file.
func fileMode(info os.FileInfo) string {
	if info.Mode().Perm()&0o111 != 0 {
		return "100755"
	}
	return "100644"
}
