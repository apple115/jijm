// Package blobstore keeps immutable picture bytes on the machine that owns a
// chat's host role. Files are content-addressed by SHA-256, so a repeated
// upload costs nothing and a reference can never point at different bytes.
// The store is for the host's durable copies: clients keep their own LRU
// cache and are free to forget.
package blobstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// ErrStorageFull means the store's byte budget is exhausted. The caller must
// stop accepting new blobs and report the failure to the person; existing
// blobs stay readable.
var ErrStorageFull = errors.New("blobstore: storage full")

// ErrNotFound means no blob is stored under that id.
var ErrNotFound = errors.New("blobstore: blob not found")

// tempFile is the subset of *os.File that Put uses. A package-level factory
// lets tests inject a file whose Sync or Close fails with ENOSPC, which a real
// disk only does when it is full.
type tempFile interface {
	Name() string
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

var createTemp = func(dir, pattern string) (tempFile, error) {
	return os.CreateTemp(dir, pattern)
}

// Store is safe for concurrent use. A zero limit means no byte budget.
type Store struct {
	dir   string
	limit int64

	mu   sync.Mutex
	used int64
}

// Open prepares dir and accounts for blobs already on disk. A negative limit
// is treated as no limit.
func Open(dir string, limit int64) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("blobstore: empty directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("blobstore: create %s: %w", dir, err)
	}
	s := &Store{dir: dir, limit: limit}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("blobstore: read %s: %w", dir, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !validID(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("blobstore: stat %s: %w", entry.Name(), err)
		}
		s.used += info.Size()
	}
	return s, nil
}

// ID is the content address of data.
func ID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Put writes data unless its bytes are already stored, and returns the id.
// The write is atomic: a partially written file can never be observed.
func (s *Store) Put(data []byte) (string, error) {
	id := ID(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.dir, id)
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
		return id, nil
	}
	size := int64(len(data))
	if s.limit > 0 && s.used+size > s.limit {
		return "", fmt.Errorf("%w: need %d bytes, %d of %d used", ErrStorageFull, size, s.used, s.limit)
	}
	tmp, err := createTemp(s.dir, ".put-*")
	if err != nil {
		return "", putError("create temp", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", putError("write "+id, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", putError("sync "+id, err)
	}
	if err := tmp.Close(); err != nil {
		return "", putError("close "+id, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", putError("rename "+id, err)
	}
	s.used += size
	return id, nil
}

// Get returns one blob's bytes.
func (s *Store) Get(id string) ([]byte, error) {
	if !validID(id) {
		return nil, fmt.Errorf("blobstore: invalid id %q", id)
	}
	data, err := os.ReadFile(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil, fmt.Errorf("blobstore: read %s: %w", id, err)
	}
	return data, nil
}

// GetRange returns up to length bytes of one blob starting at offset, plus
// the offset after the returned bytes and whether the blob ended at or before
// it. Only the requested window is read, so a client can page a large blob
// without loading it whole. An offset past the end is not an error: it yields
// no bytes and eof.
func (s *Store) GetRange(id string, offset, length int64) (data []byte, next int64, eof bool, err error) {
	if !validID(id) {
		return nil, 0, false, fmt.Errorf("blobstore: invalid id %q", id)
	}
	if offset < 0 || length < 0 {
		return nil, 0, false, errors.New("blobstore: negative range")
	}
	f, err := os.Open(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, false, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil, 0, false, fmt.Errorf("blobstore: open %s: %w", id, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, false, fmt.Errorf("blobstore: stat %s: %w", id, err)
	}
	size := info.Size()
	if offset >= size {
		return []byte{}, size, true, nil
	}
	if length > size-offset {
		length = size - offset
	}
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, 0, false, fmt.Errorf("blobstore: read %s: %w", id, err)
	}
	next = offset + int64(n)
	return buf[:n], next, next >= size, nil
}

// Has reports whether id is stored.
func (s *Store) Has(id string) (bool, error) {
	if !validID(id) {
		return false, fmt.Errorf("blobstore: invalid id %q", id)
	}
	info, err := os.Stat(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("blobstore: stat %s: %w", id, err)
	}
	return info.Mode().IsRegular(), nil
}

// validID accepts one SHA-256 in lowercase hex. Anything else could escape the
// store directory, and nothing else ever names a blob.
func validID(id string) bool {
	if len(id) != sha256.Size*2 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func isNoSpace(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}

// putError maps a filesystem error from one Put step. A full disk becomes
// ErrStorageFull so the caller can report storage_full; any other error stays
// an internal blobstore error naming the step. Every step that can touch disk
// goes through it, including Sync and Close where a delayed write error
// surfaces.
func putError(action string, err error) error {
	if isNoSpace(err) {
		return fmt.Errorf("%w: %s: %v", ErrStorageFull, action, err)
	}
	return fmt.Errorf("blobstore: %s: %w", action, err)
}
