// Package gitwatch resolves a checkout's Git directories and turns filesystem
// events into coalesced "the working tree or refs changed" notifications. It
// runs on the machine that owns the files: the desktop's local watcher and the
// host's watcher for remote panels both use it.
package gitwatch

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"jijm/internal/platform"
)

// Change is one coalesced filesystem batch. Refs is true when Git metadata
// changed (a commit, checkout, rebase, index write...); Path is the single
// worktree-relative path when the batch touched exactly one ordinary file.
type Change struct {
	// Tree is the absolute checkout tree the batch changed in, when every
	// changed path belonged to one watched tree. Empty for Git-metadata
	// (refs) batches and batches spanning trees; consumers reload the
	// checkout they currently show in those cases.
	Tree   string
	Refs   bool
	Rescan bool
	Path   string
	Err    error
	At     time.Time
}

type Roots struct {
	Tree   string
	Dir    string
	Common string
}

// Resolve returns the absolute worktree, git dir and common git dir for cwd.
func Resolve(ctx context.Context, cwd string) (Roots, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := platform.ReadGit(ctx, cwd, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	if err != nil {
		return Roots{}, err
	}
	paths := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(paths) != 3 {
		return Roots{}, errors.New("gitwatch: invalid Git paths")
	}
	for i, path := range paths {
		paths[i], err = filepath.EvalSymlinks(path)
		if err != nil {
			return Roots{}, err
		}
	}
	return Roots{Tree: paths[0], Dir: paths[1], Common: paths[2]}, nil
}

func (r Roots) watchPaths() []string {
	paths := []string{r.Tree}
	for _, dir := range []string{r.Common, r.Dir} {
		covered := false
		for _, root := range paths {
			if within(root, dir) {
				covered = true
				break
			}
		}
		if !covered {
			paths = append(paths, dir)
		}
	}
	return paths
}

func within(root, child string) bool {
	if root == "" || child == "" {
		return false
	}
	root, child = filepath.Clean(root), filepath.Clean(child)
	return root == child || strings.HasPrefix(child, root+string(filepath.Separator))
}

// classify ignores Git's transient locks, object database and reflogs; only
// final metadata and worktree changes invalidate a Git summary.
func (r Roots) classify(path string) (changed, refs bool) {
	for _, dir := range []string{r.Dir, r.Common} {
		if !strings.HasPrefix(path, dir+"/") {
			continue
		}
		rel := path[len(dir)+1:]
		if strings.HasSuffix(rel, ".lock") {
			return false, false
		}
		switch rel {
		case "index", "info/exclude", "info/attributes":
			return true, false
		case "HEAD", "packed-refs", "config", "config.worktree", "refs", "worktrees":
			return true, true
		}
		if strings.HasPrefix(rel, "refs/") || strings.HasPrefix(rel, "reftable/") ||
			(strings.HasPrefix(rel, "worktrees/") && strings.HasSuffix(rel, "/HEAD")) {
			return true, true
		}
		return false, false
	}
	return true, false
}

// Watch starts a watcher for cwd and calls publish for each coalesced batch.
// The returned stop function is idempotent and safe from any goroutine. Errors
// reported after startup are delivered as a Change with Err set; a startup
// error is returned directly.
func Watch(ctx context.Context, cwd string, publish func(Change)) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	roots, err := Resolve(ctx, cwd)
	if err != nil {
		return nil, err
	}
	return WatchRoots(ctx, roots, publish)
}

// WatchRoots starts the platform watcher for roots already resolved by
// Resolve. Hosts use it after validating the repository before claiming the
// platform watcher is available.
func WatchRoots(ctx context.Context, roots Roots, publish func(Change)) (func(), error) {
	return WatchMany(ctx, []Roots{roots}, publish)
}

// WatchMany is WatchRoots over several checkouts of one repository (its
// main tree and every linked worktree). All entries share the common Git
// directory; each batch reports the single tree it touched, if any.
func WatchMany(ctx context.Context, rootsList []Roots, publish func(Change)) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(rootsList) == 0 {
		return nil, errors.New("gitwatch: no roots")
	}
	roots := rootsList[0]
	classify := func(path string) (bool, bool, string) {
		for _, entry := range rootsList {
			changed, meta := entry.classify(path)
			if !changed {
				continue
			}
			tree := ""
			if within(entry.Tree, path) && !within(entry.Dir, path) && !within(entry.Common, path) {
				tree = entry.Tree
			}
			return changed, meta, tree
		}
		return false, false, ""
	}
	type batch struct {
		first, last  time.Time
		refs, rescan bool
		changedPath  string
		changedTree  string
		treeMixed    bool
		err          error
	}
	var mu sync.Mutex
	var pending batch
	wake := make(chan struct{}, 1)
	runCtx, cancel := context.WithCancel(ctx)
	var stopWatch func()
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			if stopWatch != nil {
				stopWatch()
			}
		})
	}
	var watchPaths []string
	seenPath := map[string]bool{}
	for _, entry := range rootsList {
		for _, path := range entry.watchPaths() {
			if !seenPath[path] {
				seenPath[path] = true
				watchPaths = append(watchPaths, path)
			}
		}
	}
	stopWatch, err := platform.WatchPaths(watchPaths, func(names []string, rescan bool, err error) {
		dirty, refs := rescan || err != nil, rescan
		var single, cbTree string
		cbMixed := false
		for _, path := range names {
			changed, meta, tree := classify(path)
			if !changed {
				continue
			}
			if !dirty && !meta && tree != "" {
				single = path
			}
			if path != single {
				single = ""
			}
			if !cbMixed {
				if cbTree == "" && !dirty {
					cbTree = tree
				} else if cbTree != tree {
					cbMixed = true
				}
			}
			dirty = true
			refs = refs || meta
		}
		if cbMixed {
			cbTree = ""
		}
		if !dirty {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		pending.last = time.Now()
		if pending.first.IsZero() {
			pending.first = pending.last
			pending.changedPath = single
			pending.changedTree = cbTree
			pending.treeMixed = cbMixed
		} else {
			if pending.changedPath != single {
				pending.changedPath = ""
			}
			if pending.treeMixed || cbMixed || pending.changedTree != cbTree {
				pending.changedTree, pending.treeMixed = "", true
			}
		}
		pending.refs = pending.refs || refs
		pending.rescan = pending.rescan || rescan
		if err != nil {
			pending.err = err
		}
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	if err != nil {
		cancel()
		return nil, err
	}
	if ctx.Err() != nil {
		stop()
		return nil, ctx.Err()
	}
	go func() {
		defer stop()
		timer := time.NewTimer(time.Hour)
		timer.Stop()
		defer timer.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-wake:
				mu.Lock()
				b := pending
				mu.Unlock()
				if b.err != nil {
					publish(Change{Err: b.err, Rescan: true, At: time.Now()})
					return
				}
				if !b.first.IsZero() {
					timer.Reset(min(time.Until(b.last.Add(150*time.Millisecond)), time.Until(b.first.Add(500*time.Millisecond))))
				}
			case <-timer.C:
				mu.Lock()
				b := pending
				pending = batch{}
				mu.Unlock()
				if b.err != nil {
					publish(Change{Err: b.err, Rescan: true, At: time.Now()})
					return
				}
				path := b.changedPath
				if b.changedTree != "" {
					path = strings.TrimPrefix(path, b.changedTree+"/")
				} else {
					path = strings.TrimPrefix(path, roots.Tree+"/")
				}
				publish(Change{
					Tree: b.changedTree, Refs: b.refs, Rescan: b.rescan, Path: path, At: b.last,
				})
			}
		}
	}()
	return stop, nil
}
