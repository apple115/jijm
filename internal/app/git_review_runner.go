package app

import (
	"context"
	"fmt"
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

func (a *App) startGitReviewAnalysis() {
	s := &a.git.review
	if !a.matchesGitReview(s.generation) || s.snapshot == nil || s.loading || s.job != nil || len(s.snapshot.Files) == 0 {
		return
	}
	if s.checkStop != nil {
		s.checkStop()
		s.checkStop = nil
	}
	s.checking = false
	s.checkSeq++
	s.generation++
	s.task = review.Task{ID: fmt.Sprintf("review-%d-%d", time.Now().UnixNano(), s.generation), SnapshotID: s.snapshot.ID, Owner: s.snapshot.Request.Owner, Generation: s.generation}
	opts := claude.ReviewOptions{Model: a.chatModel(a.chatByID(s.task.Owner.ChatID)), ClaudePath: a.cfg.ClaudePath}
	if chat := a.chatByID(s.task.Owner.ChatID); chat != nil {
		opts.Effort = chat.meta.Effort
	}
	s.status, s.err, s.notice = "running", "", ""
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	job, err := startGitReviewJob(ctx, claude.ReviewRequest{Task: s.task, Snapshot: *s.snapshot}, opts)
	if err != nil {
		s.status, s.err = "failed", err.Error()
		return
	}
	if job.Task() != s.task {
		job.Cancel()
		s.status, s.err = "failed", "分析任务归属不匹配"
		return
	}
	s.job = job
	go func() {
		for event := range job.Events() {
			a.submit(func() { a.applyGitReviewEvent(event) })
		}
	}()
}

func (a *App) cancelGitReviewAnalysis() {
	s := &a.git.review
	if s.job != nil && s.status != "canceling" {
		s.status = "canceling"
		s.job.Cancel()
	}
}

func (a *App) applyGitReviewEvent(event claude.ReviewEvent) {
	s := &a.git.review
	if !a.matchesGitReview(event.Task.Generation) || event.Task != s.task || s.snapshot == nil || event.Task.SnapshotID != s.snapshot.ID || event.Task.Owner != s.snapshot.Request.Owner || s.job == nil {
		return
	}
	if event.Status == "running" {
		return
	}
	if s.status == "canceling" {
		s.status, s.job = "canceled", nil
		return
	}
	s.job = nil
	s.status, s.err = event.Status, event.Error
	if event.Status != "completed" {
		return
	}
	if event.Result == nil || event.Result.Task != s.task {
		s.status, s.err = "failed", "分析结果归属不匹配"
		return
	}
	if err := review.ValidateResult(*s.snapshot, *event.Result); err != nil {
		s.status, s.err = "failed", err.Error()
		return
	}
	s.result = event.Result
	s.selected = make(map[string]bool)
	s.notice = "讲解与问题已就绪"
}
