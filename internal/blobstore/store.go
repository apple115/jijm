// Package blobstore keeps immutable picture bytes on the machine that owns a
// chat's host role. Files are content-addressed by SHA-256, so a repeated
// upload costs nothing and a reference can never point at different bytes.
// The store is for the host's durable copies: clients keep their own LRU
// cache and are free to forget. The store never evicts on its own; Prune
// removes only the ids a caller proves unreferenced, which is how a host
// reclaims deleted-chat bytes without ever touching an in-use blob.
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
	"time"

	"jijm/internal/doc"
)

// ErrStorageFull means the store's byte budget is exhausted. The caller must
// stop accepting new blobs and report the failure to the person; existing
// blobs stay readable.
var ErrStorageFull = errors.New("blobstore: storage full")

// ErrNotFound means no blob is stored under that id.
var ErrNotFound = errors.New("blobstore: blob not found")

// ErrPrune reports that at least one unreferenced blob could not be removed.
// The ids that did go are still gone, so the caller may retry the scan.
var ErrPrune = errors.New("blobstore: prune")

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

	mu   sync.RWMutex
	used int64
	// now is the clock per-file minimum ages are measured against. Tests
	// replace it to prove the grace window without sleeping.
	now func() time.Time
}

// PruneResult reports one unreferenced-blob sweep.
type PruneResult struct {
	// Scanned is the number of content-addressed files the sweep looked at.
	Scanned int
	// Removed is the number of files deleted (and FreedBytes their size).
	Removed    int
	FreedBytes int64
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
	s := &Store{dir: dir, limit: limit, now: time.Now}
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	data, err := os.ReadFile(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return nil, fmt.Errorf("blobstore: read %s: %w", id, err)
	}
	return data, nil
}

// Size returns the stored byte length of one blob.
func (s *Store) Size(id string) (int64, error) {
	if !validID(id) {
		return 0, fmt.Errorf("blobstore: invalid id %q", id)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	info, err := os.Stat(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return 0, fmt.Errorf("blobstore: stat %s: %w", id, err)
	}
	return info.Size(), nil
}

// CopyTo writes one blob to dest atomically under the store read lock, so a
// concurrent prune cannot remove the source mid-copy.
func (s *Store) CopyTo(id, dest string) error {
	if !validID(id) {
		return fmt.Errorf("blobstore: invalid id %q", id)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return fmt.Errorf("blobstore: create destination dir: %w", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	src, err := os.Open(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		return fmt.Errorf("blobstore: open %s: %w", id, err)
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".attachment-*")
	if err != nil {
		return fmt.Errorf("blobstore: create destination temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("blobstore: copy %s: %w", id, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("blobstore: sync destination: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("blobstore: close destination: %w", err)
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return fmt.Errorf("blobstore: chmod destination: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return fmt.Errorf("blobstore: rename destination: %w", err)
	}
	return nil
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
	s.mu.RLock()
	defer s.mu.RUnlock()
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasLocked(id)
}

// hasLocked is Has under the store lock.
func (s *Store) hasLocked(id string) (bool, error) {
	info, err := os.Stat(filepath.Join(s.dir, id))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("blobstore: stat %s: %w", id, err)
	}
	return info.Mode().IsRegular(), nil
}

// Prune removes every stored blob that is not in keep and whose modification
// time is at least minAge old. A zero minAge removes immediately.
//
// The call holds the same lock as Put and Get, so a blob is never removed
// while it is being written or read. The age window is the second guard: a
// caller that stores bytes before the document naming them can take longer
// than one lock hold, and a fresh file must survive that gap. Files an
// unknown id names are ignored, and a file that disappears between the scan
// and the removal is not an error. An unreadable directory fails the whole
// sweep before anything is removed; individual removal errors are returned
// joined under ErrPrune.
func (s *Store) Prune(keep map[string]bool, minAge time.Duration) (PruneResult, error) {
	if minAge < 0 {
		minAge = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return PruneResult{}, fmt.Errorf("%w: read %s: %v", ErrPrune, s.dir, err)
	}
	now := s.now()
	var (
		result PruneResult
		errs   []error
	)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !validID(name) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("stat %s: %w", name, err))
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		result.Scanned++
		if keep[name] {
			continue
		}
		if minAge > 0 && now.Sub(info.ModTime()) < minAge {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
			continue
		}
		s.used -= info.Size()
		if s.used < 0 {
			s.used = 0
		}
		result.Removed++
		result.FreedBytes += info.Size()
	}
	if len(errs) > 0 {
		return result, fmt.Errorf("%w: %w", ErrPrune, errors.Join(errs...))
	}
	return result, nil
}

// validID accepts one SHA-256 in lowercase hex. Anything else could escape the
// store directory, and nothing else ever names a blob.
func validID(id string) bool { return doc.IsHexID(id, sha256.Size*2) }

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
