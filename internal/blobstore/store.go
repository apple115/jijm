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

var ErrStorageFull = errors.New("blobstore: storage full")

var ErrNotFound = errors.New("blobstore: blob not found")

var ErrPrune = errors.New("blobstore: prune")

type tempFile interface {
	Name() string
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

var createTemp = func(dir, pattern string) (tempFile, error) {
	return os.CreateTemp(dir, pattern)
}

type Store struct {
	dir   string
	limit int64

	mu   sync.RWMutex
	used int64

	now func() time.Time
}

type PruneResult struct {
	Scanned int

	Removed    int
	FreedBytes int64
}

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

func ID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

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

func (s *Store) Has(id string) (bool, error) {
	if !validID(id) {
		return false, fmt.Errorf("blobstore: invalid id %q", id)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasLocked(id)
}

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

func validID(id string) bool { return doc.IsHexID(id, sha256.Size*2) }

func isNoSpace(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}

func putError(action string, err error) error {
	if isNoSpace(err) {
		return fmt.Errorf("%w: %s: %v", ErrStorageFull, action, err)
	}
	return fmt.Errorf("blobstore: %s: %w", action, err)
}
