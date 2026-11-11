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
	tmp, err := os.CreateTemp(s.dir, ".put-*")
	if err != nil {
		if isNoSpace(err) {
			return "", fmt.Errorf("%w: %v", ErrStorageFull, err)
		}
		return "", fmt.Errorf("blobstore: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		if isNoSpace(err) {
			return "", fmt.Errorf("%w: %v", ErrStorageFull, err)
		}
		return "", fmt.Errorf("blobstore: write %s: %w", id, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("blobstore: sync %s: %w", id, err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("blobstore: close %s: %w", id, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		if isNoSpace(err) {
			return "", fmt.Errorf("%w: %v", ErrStorageFull, err)
		}
		return "", fmt.Errorf("blobstore: rename %s: %w", id, err)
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
