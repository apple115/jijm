package host

import (
	"context"
	"errors"
	"fmt"

	"jijm/internal/gitwatch"
)

// WatchGit starts a recursive filesystem watcher for one validated repository
// or worktree on this host machine. The host process owns the files, so the
// same platform watcher (FSEvents on macOS, inotify on Linux) runs here and
// pushes git.changed events to remote clients instead of forcing them to poll.
func (h *LocalHost) WatchGit(ctx context.Context, project ProjectRef, repo string, onChange func(GitChange)) (func(), error) {
	if h == nil {
		return nil, ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, _, err := h.repoCwd(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	// The platform watcher runs on this host's filesystem; a project whose
	// Git commands execute over hc on another machine cannot be watched here.
	if target.On != "" && target.On != "local" {
		return nil, fmt.Errorf("%w: project is on %s", ErrGitWatchUnavailable, target.On)
	}
	// An invalid target is not a missing capability: a project root containing
	// several repositories may not itself be a Git worktree, and the client
	// should retry once repository discovery selects a checkout.
	roots, err := gitwatch.Resolve(ctx, target.Cwd)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrGitRepoInvalid, err)
	}
	// Watch every checkout of this repository, not only the resolved
	// one: an agent moving into a linked worktree must be covered from
	// the first edit there. Worktree listing is best effort -- on any
	// failure the single resolved tree is watched exactly as before.
	rootsList := []gitwatch.Roots{roots}
	if res, werr := h.Git().Worktrees(ctx, project, repo); werr == nil && res.Error == "" {
		seenTree := map[string]bool{roots.Tree: true}
		for _, wt := range res.Worktrees {
			if wt.Path == "" || wt.Bare || seenTree[wt.Path] {
				continue
			}
			seenTree[wt.Path] = true
			if other, rerr := gitwatch.Resolve(ctx, wt.Path); rerr == nil {
				rootsList = append(rootsList, other)
			}
		}
	}
	stop, err := gitwatch.WatchMany(ctx, rootsList, func(change gitwatch.Change) {
		if onChange == nil {
			return
		}
		out := GitChange{Tree: change.Tree, Refs: change.Refs, Rescan: change.Rescan}
		if change.Err != nil {
			out.Error = change.Err.Error()
		}
		onChange(out)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrGitWatchUnavailable, err)
	}
	return stop, nil
}
