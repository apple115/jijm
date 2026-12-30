//go:build windows

package gitwatch

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	winWatchInterval   = 500 * time.Millisecond
	winWatchMaxEntries = 4096
)

type winFileSig struct {
	modNS int64
	size  int64
	dir   bool
}

// WatchPaths implements a lightweight stat-diff watcher for native Windows
// projects so GitWatch works without leaking directory handles that block
// renames/deletes on Windows.
func WatchPaths(roots []string, send func([]string, bool, error)) (func(), error) {
	if len(roots) == 0 {
		return nil, errors.New("gitwatch: no paths")
	}
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		r = filepath.Clean(strings.TrimSpace(r))
		if r == "" || !filepath.IsAbs(r) {
			return nil, errors.New("gitwatch: invalid root")
		}
		cleaned = append(cleaned, r)
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	prev := snapshotWindowsRoots(cleaned)

	go func() {
		ticker := time.NewTicker(winWatchInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				next := snapshotWindowsRoots(cleaned)
				if changed := diffWindowsSnapshots(prev, next); len(changed) > 0 {
					send(changed, false, nil)
				}
				prev = next
			}
		}
	}()

	return func() {
		stopOnce.Do(func() { close(stopCh) })
	}, nil
}

func snapshotWindowsRoots(roots []string) map[string]winFileSig {
	out := make(map[string]winFileSig, 256)
	count := 0
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if count >= winWatchMaxEntries {
				return fs.SkipAll
			}
			name := d.Name()
			if d.IsDir() && (name == "node_modules" || name == ".venv" || name == "target") {
				return filepath.SkipDir
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			out[p] = winFileSig{
				modNS: info.ModTime().UnixNano(),
				size:  info.Size(),
				dir:   info.IsDir(),
			}
			count++
			return nil
		})
	}
	return out
}

func diffWindowsSnapshots(prev, next map[string]winFileSig) []string {
	var changed []string
	for p, sig := range next {
		if old, ok := prev[p]; !ok || old != sig {
			changed = append(changed, p)
		}
	}
	for p := range prev {
		if _, ok := next[p]; !ok {
			changed = append(changed, p)
		}
	}
	return changed
}
