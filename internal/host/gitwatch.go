package host

import (
	"context"
	"errors"
	"fmt"
	"jijm/internal/model"
)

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

	if target.On != "" && target.On != "local" {
		return nil, fmt.Errorf("%w: project is on %s", ErrGitWatchUnavailable, target.On)
	}

	if h.gitWatch.Resolve == nil || h.gitWatch.WatchMany == nil {
		return nil, fmt.Errorf("%w: watcher not configured", ErrGitWatchUnavailable)
	}
	roots, err := h.gitWatch.Resolve(ctx, target.Cwd)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrGitRepoInvalid, err)
	}

	rootsList := []model.GitRoots{roots}
	if res, werr := h.Git().Worktrees(ctx, project, repo); werr == nil && res.Error == "" {
		seenTree := map[string]bool{roots.Tree: true}
		for _, wt := range res.Worktrees {
			if wt.Path == "" || wt.Bare || seenTree[wt.Path] {
				continue
			}
			seenTree[wt.Path] = true
			if other, rerr := h.gitWatch.Resolve(ctx, wt.Path); rerr == nil {
				rootsList = append(rootsList, other)
			}
		}
	}
	stop, err := h.gitWatch.WatchMany(ctx, rootsList, func(change model.GitChange) {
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

type GitWatchDeps struct {
	Resolve   func(ctx context.Context, cwd string) (model.GitRoots, error)
	WatchMany func(ctx context.Context, rootsList []model.GitRoots, publish func(model.GitChange)) (func(), error)
}

func (h *LocalHost) WithGitWatch(deps GitWatchDeps) *LocalHost {
	if h != nil {
		h.gitWatch = deps
	}
	return h
}
