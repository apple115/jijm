package app

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"jijm/internal/claude"
	"jijm/internal/git"
	"jijm/internal/review"
)

type gitReviewJob interface {
	Task() review.Task
	Events() <-chan claude.ReviewEvent
	Done() <-chan struct{}
	Cancel()
}

var startGitReviewJob = func(ctx context.Context, req claude.ReviewRequest, opts claude.ReviewOptions) (gitReviewJob, error) {
	return claude.StartReview(ctx, req, opts)
}

var captureGitReviewSnapshot = func(ctx context.Context, caller execCaller, target gitRequest, req review.Request) (*review.ReviewSnapshot, error) {
	return git.New(hcGitRunner{exec: caller, timeout: 45 * time.Second}, target.on, target.cwd).CaptureReview(ctx, req)
}

var saveGitReviewSnapshot = func(snapshot *review.ReviewSnapshot) error {
	dir, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	_, err = git.SaveReviewSnapshot(filepath.Join(dir, "jijm", "git-review"), snapshot)
	return err
}

var checkGitReviewSnapshot = func(ctx context.Context, caller execCaller, snapshot *review.ReviewSnapshot) (git.ReviewFreshness, error) {
	return git.New(hcGitRunner{exec: caller, timeout: 45 * time.Second}, snapshot.Request.Owner.Machine, snapshot.Request.Owner.Worktree).CheckReview(ctx, snapshot)
}
