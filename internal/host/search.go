package host

import (
	"context"
	"jijm/internal/model"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	FilesSearchDefaultLimit = model.FilesSearchDefaultLimit
	FilesSearchMaxLimit     = model.FilesSearchMaxLimit
	FilesSearchScanLimit    = model.FilesSearchScanLimit
	FilesSearchDeadline     = model.FilesSearchDeadline
	FilesSearchTimeout      = model.FilesSearchTimeout
)

var filesSearchIgnored = map[string]bool{
	".git": true, "node_modules": true, "vendor": true,
	".venv": true, "dist": true, "build": true,
}

func (h *LocalHost) SearchFiles(ctx context.Context, project ProjectRef, query string, limit int) (FilesSearchResult, error) {
	if h == nil {
		return FilesSearchResult{}, ErrNotReady
	}
	target, err := h.filesTarget(ctx, project)
	if err != nil {
		return FilesSearchResult{}, err
	}
	if strings.TrimSpace(target.On) != "" {
		return FilesSearchResult{}, ErrUnknownProject
	}
	if h.envFiles.Search != nil {
		if res, handled, err := h.envFiles.Search(ctx, target.Env, target.Cwd, query, limit); handled {
			return res, err
		}
	}
	return searchProjectFiles(ctx, target.Cwd, query, limit)
}

func (h *LocalHost) CanSearch() bool { return h != nil }

func searchProjectFiles(ctx context.Context, root, query string, limit int) (FilesSearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return FilesSearchResult{}, ErrFileInvalid
	}
	if limit <= 0 {
		limit = FilesSearchDefaultLimit
	}
	if limit > FilesSearchMaxLimit {
		limit = FilesSearchMaxLimit
	}
	if strings.TrimSpace(root) == "" {
		return FilesSearchResult{}, ErrUnknownProject
	}
	root = filepath.Clean(root)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return FilesSearchResult{}, err
	}
	root = resolved
	info, err := os.Stat(resolved)
	if err != nil {
		return FilesSearchResult{}, err
	}
	if !info.IsDir() {
		return FilesSearchResult{}, ErrUnknownProject
	}
	needle := strings.ToLower(query)
	deadline := time.Now().Add(FilesSearchDeadline)
	pending := []string{resolved}
	var hits []string
	scanned := 0
	truncated := false
	for len(pending) > 0 && !truncated {
		if ctx.Err() != nil {
			return FilesSearchResult{}, ctx.Err()
		}
		base := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		var children []string
		for _, entry := range entries {
			scanned++
			if scanned > FilesSearchScanLimit || time.Now().After(deadline) {
				truncated = true
				break
			}
			name := entry.Name()
			full := filepath.Join(base, name)
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			if entry.IsDir() {
				if !filesSearchIgnored[name] {
					children = append(children, full)
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			rel, err := filepath.Rel(root, full)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			if !strings.Contains(strings.ToLower(rel), needle) {
				continue
			}
			hits = append(hits, rel)
			if len(hits) >= limit {
				truncated = true
				break
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(children)))
		pending = append(pending, children...)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		aPrefix := strings.HasPrefix(strings.ToLower(path.Base(a)), needle)
		bPrefix := strings.HasPrefix(strings.ToLower(path.Base(b)), needle)
		if aPrefix != bPrefix {
			return aPrefix
		}
		return strings.ToLower(a) < strings.ToLower(b)
	})
	if hits == nil {
		hits = []string{}
	}
	return FilesSearchResult{Paths: hits, Truncated: truncated}, nil
}
