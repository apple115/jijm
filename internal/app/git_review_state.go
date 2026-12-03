package app

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/git"
	"jijm/internal/review"
)

const gitReviewTimeout = 50 * time.Second

type gitReviewFile struct {
	gitReviewFileViewState
	lines gitReviewLines
	note  string
}

type gitReviewState struct {
	open, scope     bool
	generation      int
	target          gitRequest
	owner           review.Owner
	request         review.Request
	entryScope      review.Request
	capturedRequest review.Request
	snapshot        *review.ReviewSnapshot
	files           map[string]*gitReviewFile
	fileID          string
	view            string
	backView        string
	evidence        *review.EvidenceRef
	gitReviewViewState
	graph       review.Graph
	result      *review.Result
	selected    map[string]bool
	job         gitReviewJob
	task        review.Task
	status      string
	err         string
	notice      string
	loading     bool
	checking    bool
	freshness   git.ReviewFreshness
	freshErr    string
	checkSeq    int
	captureStop context.CancelFunc
	checkStop   context.CancelFunc
	wrap, split bool
	noInline    bool
}

func (a *App) gitReviewOwner() (review.Owner, gitRequest, bool) {
	chat := a.active()
	if a.chatIsRemote(chat) {
		panel, ok := a.remoteGitPanelTarget()
		if !ok {
			return review.Owner{}, gitRequest{}, false
		}
		p, ok := a.projectByID(panel.projectID)
		if !ok || strings.TrimSpace(p.Path) == "" {
			return review.Owner{}, gitRequest{}, false
		}
		cwd := filepath.Clean(p.Path)
		repo := ""
		if a.git.req.runID == remoteGitRunID(panel) && strings.TrimSpace(a.git.req.cwd) != "" {
			cwd, repo = a.git.req.cwd, a.git.req.repo
		}
		target := gitRequest{runID: remoteGitRunID(panel), on: panel.host, cwd: cwd, repo: repo}
		owner := review.Owner{ProjectID: p.ID, ChatID: chat.meta.ID, Machine: panel.host, Worktree: cwd}
		return owner, target, true
	}
	target, ok := a.gitTarget()
	p, hasProject := a.selectedProject()
	if !ok || !hasProject {
		return review.Owner{}, target, false
	}
	owner := review.Owner{ProjectID: p.ID, Machine: target.on, Worktree: target.cwd}
	if chat := a.active(); chat != nil && chat.meta.ProjectID == p.ID {
		owner.ChatID = chat.meta.ID
	}
	return owner, target, true
}

func (a *App) closeGitReview() {
	s := &a.git.review
	s.generation++
	if s.job != nil {
		s.job.Cancel()
		s.job = nil
		s.status = "canceled"
	}
	if s.captureStop != nil {
		s.captureStop()
		s.captureStop = nil
	}
	if s.checkStop != nil {
		s.checkStop()
		s.checkStop = nil
	}
	s.open, s.loading, s.checking = false, false, false
	s.task = review.Task{}
}

func (a *App) syncGitReview() {
	s := &a.git.review
	if !s.open {
		return
	}
	owner, target, ok := a.gitReviewOwner()
	if !a.git.open || !ok || s.owner != owner || gitTargetID(s.target) != gitTargetID(target) {
		a.closeGitReview()
	}
}

func (a *App) matchesGitReview(generation int) bool {
	s := &a.git.review
	owner, target, ok := a.gitReviewOwner()
	return a.git.open && s.open && ok && s.generation == generation && s.owner == owner && gitTargetID(s.target) == gitTargetID(target)
}

func (a *App) checkGitReview() {
	s := &a.git.review
	if !a.matchesGitReview(s.generation) || s.snapshot == nil || s.loading || s.checking {
		return
	}
	remote := a.chatIsRemote(a.active())
	if !remote && a.hc == nil {
		s.freshness, s.freshErr = git.ReviewUnknown, "hc 未连接"
		return
	}
	generation, snapshot := s.generation, s.snapshot
	var check func(context.Context) (git.ReviewFreshness, error)
	if remote {
		fetch, errText := a.remoteReviewCapture(snapshot.Request)
		if errText != "" {
			s.freshness, s.freshErr = git.ReviewUnknown, errText
			return
		}
		check = func(ctx context.Context) (git.ReviewFreshness, error) {
			now, err := fetch(ctx)
			if err != nil {
				return git.ReviewUnknown, err
			}
			return remoteReviewFreshness(snapshot, now), nil
		}
	} else {
		client := a.hc
		check = func(ctx context.Context) (git.ReviewFreshness, error) {
			return checkGitReviewSnapshot(ctx, client, snapshot)
		}
	}
	s.checkSeq++
	seq := s.checkSeq
	s.checking = true
	ctx, cancel := context.WithTimeout(context.Background(), gitReviewTimeout)
	s.checkStop = cancel
	go func() {
		defer cancel()
		freshness, err := check(ctx)
		a.submit(func() {
			if !a.matchesGitReview(generation) || a.git.review.checkSeq != seq || a.git.review.snapshot != snapshot {
				return
			}
			s := &a.git.review
			s.checking, s.checkStop = false, nil
			s.freshness, s.freshErr = freshness, ""
			if err != nil {
				s.freshness, s.freshErr = git.ReviewUnknown, err.Error()
			}
		})
	}()
}
