package git

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/review"
)

const (
	reviewCachePerOwner = 3
	reviewCacheCount    = 8
	reviewCacheBytes    = 32 << 20
)

var reviewCacheMu sync.Mutex

// ReviewSnapshotID names one snapshot by its frozen contents: the identity and
// capture time are cleared first, so the same capture always hashes the same
// and a cache hit proves the bytes did not change.
func ReviewSnapshotID(s review.ReviewSnapshot) (string, error) {
	s.ID, s.CapturedAt = "", time.Time{}
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return review.Hash("review-v1\x00" + string(data)), nil
}

// encodeReviewSnapshot matches the helper's ensure_ascii=False JSON: it does
// not HTML-escape <, > or &. The cache limit then measures the same persisted
// representation that crossed reviewReplyLimit, not an inflated variant.
func encodeReviewSnapshot(s *review.ReviewSnapshot) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func reviewCachePrefix(owner review.Owner) string {
	data, _ := json.Marshal(owner)
	return review.Hash(string(data)) + "-"
}

func reviewCacheName(owner review.Owner, id string) (string, error) {
	if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return "", errors.New("invalid snapshot identity")
	}
	return reviewCachePrefix(owner) + id + ".json", nil
}

// SaveReviewSnapshot stores one immutable value in the caller's private cache.
// At most 3 snapshots per owner and 8 / 32 MiB globally survive. No repository
// files are written. Failure returns no usable cache path; the caller can keep
// its previous snapshot. The cache is disposable, not an automatic history DB.
func SaveReviewSnapshot(dir string, s *review.ReviewSnapshot) (string, error) {
	reviewCacheMu.Lock()
	defer reviewCacheMu.Unlock()
	if s == nil || dir == "" {
		return "", errors.New("snapshot or private cache directory is missing")
	}
	name, err := reviewCacheName(s.Request.Owner, s.ID)
	if err != nil {
		return "", err
	}
	if id, err := ReviewSnapshotID(*s); err != nil || id != s.ID {
		return "", errors.New("snapshot identity does not match frozen contents")
	}
	data, err := encodeReviewSnapshot(s)
	if err != nil || len(data) > reviewReplyLimit {
		return "", errors.New("snapshot exceeds cache size limit")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("review cache must be a private directory")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if _, err := root.Lstat(name); err == nil {
		if _, err := loadReviewCache(root, name, s.Request.Owner, s.ID); err != nil {
			return "", err
		}
		return filepath.Join(dir, name), nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	tmp := fmt.Sprintf(".capture-%d", time.Now().UnixNano())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	// Link publishes a complete file atomically and cannot overwrite an ID.
	if err := root.Link(tmp, name); err != nil {
		return "", err
	}
	if err := pruneReviewCache(root, name, reviewCachePrefix(s.Request.Owner)); err != nil {
		_ = root.Remove(name)
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func LoadReviewSnapshot(dir string, owner review.Owner, id string) (*review.ReviewSnapshot, error) {
	reviewCacheMu.Lock()
	defer reviewCacheMu.Unlock()
	name, err := reviewCacheName(owner, id)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadReviewCache(root, name, owner, id)
}

func loadReviewCache(root *os.Root, name string, owner review.Owner, id string) (*review.ReviewSnapshot, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > reviewReplyLimit {
		return nil, errors.New("invalid review cache file or permissions")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, reviewReplyLimit+1))
	if err != nil || len(data) > reviewReplyLimit {
		return nil, errors.New("review cache read exceeded limit")
	}
	var s review.ReviewSnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	actual, err := ReviewSnapshotID(s)
	if err != nil || s.ID != id || actual != id || s.Request.Owner != owner {
		return nil, errors.New("review cache identity or contents do not match")
	}
	return &s, nil
}

type reviewCacheEntry struct {
	name  string
	size  int64
	mtime time.Time
	owner bool
}

func pruneReviewCache(root *os.Root, keep, prefix string) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(257)
	if err != nil && err != io.EOF {
		return err
	}
	if len(entries) > 256 {
		return errors.New("review cache directory exceeds bounded entry count")
	}
	var files []reviewCacheEntry
	var size int64
	owned := 0
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != 134 || name[64] != '-' || !strings.HasSuffix(name, ".json") || strings.Trim(name[:64]+name[65:129], "0123456789abcdef") != "" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		isOwner := strings.HasPrefix(name, prefix)
		if isOwner {
			owned++
		}
		size += info.Size()
		files = append(files, reviewCacheEntry{name, info.Size(), info.ModTime(), isOwner})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mtime.Before(files[j].mtime) })
	count := len(files)
	for _, file := range files {
		if file.name == keep || (!file.owner || owned <= reviewCachePerOwner) && count <= reviewCacheCount && size <= reviewCacheBytes {
			continue
		}
		if err := root.Remove(file.name); err != nil {
			return err
		}
		count--
		size -= file.size
		if file.owner {
			owned--
		}
	}
	return nil
}
