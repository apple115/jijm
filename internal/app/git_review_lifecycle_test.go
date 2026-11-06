package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/review"
)

func TestGitReviewUIEntryScopeCaptureAndRefresh(t *testing.T) {
	a, original, _ := reviewUIFixture(t)
	a.closeGitReview()
	a.git.review.snapshot = nil
	callbacks := make(chan func(), 4)
	requests := make(chan review.Request, 4)
	oldCapture, oldCheck, oldSave := captureGitReviewSnapshot, checkGitReviewSnapshot, saveGitReviewSnapshot
	saveCount := 0
	saveGitReviewSnapshot = func(snapshot *review.ReviewSnapshot) error {
		saveCount++
		return nil
	}
	captureGitReviewSnapshot = func(ctx context.Context, caller execCaller, target gitRequest, req review.Request) (*review.ReviewSnapshot, error) {
		requests <- req
		snapshot := *original
		snapshot.ID = "new-" + string(req.Mode)
		snapshot.Request = req
		snapshot.Request.Owner.Repo, snapshot.Request.Owner.Worktree = original.Request.Owner.Repo, original.Request.Owner.Worktree
		return &snapshot, nil
	}
	checkGitReviewSnapshot = func(context.Context, execCaller, *review.ReviewSnapshot) (git.ReviewFreshness, error) {
		return git.ReviewStale, nil
	}
	t.Cleanup(func() {
		captureGitReviewSnapshot, checkGitReviewSnapshot, saveGitReviewSnapshot = oldCapture, oldCheck, oldSave
	})
	a.post = func(fn func()) { callbacks <- fn }
	a.hc = &hc.Client{}
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "open git review")
	for _, mode := range []review.Mode{review.Workspace, review.Staged, review.Commit, review.Range} {
		if !a.git.review.scope {
			reviewClick(t, tt, "review scope")
		}
		reviewClick(t, tt, "review comparison")
		reviewClick(t, tt, gitReviewModeLabel(mode))
		switch mode {
		case review.Workspace:
			reviewClick(t, tt, "review path scope")
			reviewClick(t, tt, "src/routes.go")
		case review.Commit:
			reviewClick(t, tt, "review commit")
			reviewClick(t, tt, "review commit merge123456")
		case review.Range:
			reviewClick(t, tt, "review base")
			reviewClick(t, tt, "review base root123")
			reviewClick(t, tt, "review target")
			reviewClick(t, tt, "review target merge123456")
		}
		reviewClick(t, tt, "capture review")
		select {
		case req := <-requests:
			if req.Mode != mode {
				t.Fatalf("request=%+v", req)
			}
		case <-time.After(time.Second):
			t.Fatal("capture not dispatched")
		}
		// A pending picker value is not the request this callback belongs to.
		a.git.review.request.Mode = review.Staged
		select {
		case fn := <-callbacks:
			fn()
		case <-time.After(time.Second):
			t.Fatal("capture not returned")
		}
		tt.Frame()
		if a.git.review.snapshot.Request.Mode != mode || a.git.review.scope || a.git.review.err != "" {
			t.Fatalf("capture not published: mode=%s err=%s", mode, a.git.review.err)
		}
		if _, ok := tt.Find("review snapshot diff"); !ok {
			t.Fatal("capture did not open native diff")
		}
	}
	before := a.git.review.snapshot
	reviewClick(t, tt, "check review freshness")
	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(time.Second):
		t.Fatal("freshness not returned")
	}
	tt.Frame()
	if a.git.review.freshness != git.ReviewStale || a.git.review.snapshot != before || !strings.Contains(strings.Join(tt.Texts(), "\n"), "代码已变化") {
		t.Fatal("stale check replaced old snapshot or hid warning")
	}
	if saveCount != 4 {
		t.Fatalf("published without saving snapshots: %d", saveCount)
	}
	saveGitReviewSnapshot = func(*review.ReviewSnapshot) error {
		return errors.New("cache full fixture")
	}
	reviewClick(t, tt, "refresh review snapshot")
	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(time.Second):
		t.Fatal("refresh not returned")
	}
	if a.git.review.snapshot != before || !strings.Contains(a.git.review.err, "无法保存固定快照：cache full fixture") {
		t.Fatal("failed refresh discarded frozen snapshot")
	}
}

func TestGitReviewUIReopenFollowsSelectedCommitAndFile(t *testing.T) {
	a, snapshot, _ := reviewUIFixture(t)
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "close review")
	a.selectGitCommit(git.Commit{Hash: "commit-two", Short: "commit2"})
	reviewClick(t, tt, "open git review")
	if !a.git.review.scope || a.git.review.request.Mode != review.Commit || a.git.review.request.Commit != "commit-two" || a.git.review.snapshot != snapshot {
		t.Fatal("new commit did not preselect scope with old snapshot retained")
	}
	reviewClick(t, tt, "close review")
	a.selectGitEntry("src/routes.go")
	reviewClick(t, tt, "open git review")
	if !a.git.review.scope || a.git.review.request.Mode != review.Workspace || len(a.git.review.request.Paths) != 1 || a.git.review.request.Paths[0] != "src/routes.go" {
		t.Fatal("new file reused old review scope")
	}
}

func TestGitReviewUIRejectWrongCaptureScope(t *testing.T) {
	a, snapshot, _ := reviewUIFixture(t)
	bad := *snapshot
	bad.Request.Mode = review.Commit
	a.applyGitReviewSnapshot(a.git.review.generation, &bad, nil)
	if a.git.review.snapshot != snapshot || a.git.review.err == "" {
		t.Fatal("wrong capture comparison accepted")
	}
}

func TestGitReviewUICoverageAndHistoryLimits(t *testing.T) {
	a, snapshot, result := reviewUIFixture(t)
	snapshot.Coverage = review.Coverage{Complete: false, Omitted: []review.Omission{{Reason: "file enumeration limit"}}}
	snapshot.Files[0].Omission = "patch display limit"
	snapshot.Files[0].PatchComplete = false
	a.git.review.result = result
	result.Coverage.Complete = false
	result.Coverage.Omitted = []review.Omission{{Reason: "file enumeration limit"}}
	tt := reviewUITester(a, 380)
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "采集未覆盖全部内容") || !strings.Contains(strings.Join(tt.Texts(), "\n"), "patch display limit") {
		t.Fatal("capture/display limits invisible")
	}
	reviewClick(t, tt, "review view 讲解")
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "file enumeration limit") {
		t.Fatal("coverage detail hidden")
	}
	a.git.data.Log.Truncated = true
	reviewClick(t, tt, "review scope")
	reviewClick(t, tt, "review comparison")
	reviewClick(t, tt, gitReviewModeLabel(review.Commit))
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "历史未全部加载") {
		t.Fatal("history page limit invisible")
	}
}
