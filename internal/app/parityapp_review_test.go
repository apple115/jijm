package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/remote"
	"jijm/internal/review"
)

func remoteReviewTestHost(t *testing.T) (host.Git, host.Files, *remoteGitFilesTestBackend) {
	t.Helper()
	backend := newRemoteGitFilesTestBackend(nil)
	return remoteGitFilesGit{b: backend}, remoteGitFilesFiles{b: backend}, backend
}

func remoteReviewTestRequest(mode review.Mode) review.Request {
	return review.Request{
		Owner: review.Owner{ProjectID: "proj", ChatID: "chat", Machine: "host", Worktree: "/host/work"},
		Mode:  mode,
	}
}

func TestParityAppRemoteReviewWorkspaceSnapshot(t *testing.T) {
	gitHost, files, backend := remoteReviewTestHost(t)
	backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "src/main.go", X: " ", Y: "M"}},
	})
	backend.setGitDiff("src/main.go", remote.GitFileDiffResult{
		Path: "src/main.go",
		Work: remote.GitText{Text: "@@ -1,2 +1,2 @@\n-a\n+A\n b\n"},
	})
	backend.setFilesRead("src/main.go", remote.FilesReadResult{Path: "src/main.go", Text: "A\nb\n"})

	snapshot, err := captureRemoteGitReview(context.Background(), gitHost, files,
		host.ProjectRef{ProjectID: "proj", Machine: "host"}, "/host/work", "/host/work",
		remoteReviewTestRequest(review.Workspace))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	if snapshot.ID == "" || snapshot.Fingerprint == "" || snapshot.CapturedAt.IsZero() {
		t.Fatalf("snapshot identity = %+v", snapshot)
	}
	if !snapshot.Coverage.Complete || len(snapshot.Files) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	f := snapshot.Files[0]
	if f.Old.Content != "a\nb\n" || f.New.Content != "A\nb\n" {
		t.Fatalf("versions: old=%q new=%q", f.Old.Content, f.New.Content)
	}
	if f.Old.Hash != review.Hash("a\nb\n") || f.New.Hash != review.Hash("A\nb\n") || !f.Covered() {
		t.Fatalf("version hashes: %+v %+v", f.Old, f.New)
	}
	if !strings.Contains(f.Patch, "-a") || !strings.Contains(f.Patch, "+A") {
		t.Fatalf("patch = %q", f.Patch)
	}
	patches, err := editor.ParsePatch(f.Patch)
	if err != nil || len(patches) != 1 || len(patches[0].Hunks) != 1 {
		t.Fatalf("generated patch = %q (%v, %d)", f.Patch, err, len(patches))
	}
	if len(f.Hunks) != 1 || f.Hunks[0].NewStart != 1 {
		t.Fatalf("hunks = %+v", f.Hunks)
	}
	if snapshot.Request.Owner.Repo != "/host/work" || snapshot.Request.Owner.Worktree != "/host/work" {
		t.Fatalf("owner = %+v", snapshot.Request.Owner)
	}
	if _, err := git.SaveReviewSnapshot(t.TempDir(), snapshot); err != nil {
		t.Fatalf("remote snapshot identity rejected by the cache: %v", err)
	}
}

func TestParityAppRemoteReviewStagedSnapshot(t *testing.T) {
	gitHost, files, backend := remoteReviewTestHost(t)
	backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "src/main.go", X: "M", Y: "M"}},
	})
	backend.setGitDiff("src/main.go", remote.GitFileDiffResult{
		Path:   "src/main.go",
		Staged: remote.GitText{Text: "@@ -1 +1,2 @@\n one\n+index\n"},
		Work:   remote.GitText{Text: "@@ -1,2 +1,3 @@\n one\n index\n+work\n"},
	})
	backend.setFilesRead("src/main.go", remote.FilesReadResult{Path: "src/main.go", Text: "one\nindex\nwork\n"})

	snapshot, err := captureRemoteGitReview(context.Background(), gitHost, files,
		host.ProjectRef{ProjectID: "proj", Machine: "host"}, "/host/work", "/host/work",
		remoteReviewTestRequest(review.Staged))
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	f := snapshot.Files[0]
	if f.Old.Content != "one\n" || f.New.Content != "one\nindex\n" {
		t.Fatalf("versions: old=%q new=%q", f.Old.Content, f.New.Content)
	}
	if snapshot.TargetSHA != "index" {
		t.Fatalf("target = %q", snapshot.TargetSHA)
	}
}

func TestParityAppRemoteReviewFreshness(t *testing.T) {
	gitHost, files, backend := remoteReviewTestHost(t)
	request := remoteReviewTestRequest(review.Workspace)
	backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "src/main.go", X: " ", Y: "M"}},
	})
	backend.setGitDiff("src/main.go", remote.GitFileDiffResult{
		Path: "src/main.go",
		Work: remote.GitText{Text: "@@ -1 +1 @@\n-a\n+b\n"},
	})
	backend.setFilesRead("src/main.go", remote.FilesReadResult{Path: "src/main.go", Text: "b\n"})
	ref := host.ProjectRef{ProjectID: "proj", Machine: "host"}
	first, err := captureRemoteGitReview(context.Background(), gitHost, files, ref, "/host/work", "/host/work", request)
	if err != nil {
		t.Fatalf("first capture: %v", err)
	}
	second, err := captureRemoteGitReview(context.Background(), gitHost, files, ref, "/host/work", "/host/work", request)
	if err != nil {
		t.Fatalf("second capture: %v", err)
	}
	if first.ID != second.ID {
		t.Fatalf("identity is not stable: %q != %q", first.ID, second.ID)
	}
	if got := remoteReviewFreshness(first, second); got != git.ReviewCurrent {
		t.Fatalf("freshness = %q", got)
	}
	backend.setFilesRead("src/main.go", remote.FilesReadResult{Path: "src/main.go", Text: "c\n"})
	changed, err := captureRemoteGitReview(context.Background(), gitHost, files, ref, "/host/work", "/host/work", request)
	if err != nil {
		t.Fatalf("changed capture: %v", err)
	}
	if got := remoteReviewFreshness(first, changed); got != git.ReviewStale {
		t.Fatalf("freshness after change = %q", got)
	}
}

func TestParityAppRemoteReviewRejectsCommitModes(t *testing.T) {
	gitHost, files, _ := remoteReviewTestHost(t)
	request := remoteReviewTestRequest(review.Commit)
	request.Commit = "abc123"
	_, err := captureRemoteGitReview(context.Background(), gitHost, files,
		host.ProjectRef{ProjectID: "proj", Machine: "host"}, "/host/work", "/host/work", request)
	if err == nil || !strings.Contains(err.Error(), "git.review") {
		t.Fatalf("commit capture error = %v", err)
	}
}

func TestParityAppRemoteReviewGateFollowsTheLiveHost(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.online()
	waitRemoteHostContract(t, f)
	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
	})
	var canReview, available bool
	var tip string
	var owner review.Owner
	f.ui.do(t, func() {
		canReview = f.app.gitCanReview()
		available, tip = f.app.railReviewAvailability()
		owner, _, _ = f.app.gitReviewOwner()
	})
	if !canReview || !available || !strings.Contains(tip, "host") {
		t.Fatalf("live remote review gate: can=%v available=%v tip=%q", canReview, available, tip)
	}
	if owner.ProjectID != remoteGitFilesProjectID || owner.Machine == "" || owner.Worktree != "/host/work" {
		t.Fatalf("remote review owner = %+v", owner)
	}
	f.ui.do(t, func() { f.app.stopRemoteChatLinks() })
	f.waitOffline()
	f.ui.do(t, func() {
		canReview = f.app.gitCanReview()
		available, tip = f.app.railReviewAvailability()
	})
	if canReview || available || !strings.Contains(tip, "host 离线") {
		t.Fatalf("offline remote review gate: can=%v available=%v tip=%q", canReview, available, tip)
	}

	a := New("")
	a.projects = []Project{{ID: "p1", Path: "/srv/local"}}
	c := &chatState{meta: Chat{ID: "c1", ProjectID: "p1"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"
	a.chat = c.items
	if !a.gitCanReview() {
		t.Fatal("local review became disabled")
	}
}

func TestParityAppRemoteReviewCaptureWiring(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.online()
	waitRemoteHostContract(t, f)
	f.backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "src/main.go", X: " ", Y: "M"}},
	})
	f.backend.setGitDiff("src/main.go", remote.GitFileDiffResult{
		Path: "src/main.go",
		Work: remote.GitText{Text: "@@ -1 +1 @@\n-a\n+b\n"},
	})
	f.backend.setFilesRead("src/main.go", remote.FilesReadResult{Path: "src/main.go", Text: "b\n"})

	originalSave := saveGitReviewSnapshot
	saved := false
	saveGitReviewSnapshot = func(snapshot *review.ReviewSnapshot) error {
		saved = snapshot != nil && len(snapshot.Files) == 1
		return nil
	}
	t.Cleanup(func() { saveGitReviewSnapshot = originalSave })

	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
		f.app.openGitReview()
		f.app.captureGitReview()
	})
	waitFor(t, "the remote review snapshot", 10*time.Second, func() bool {
		var ready bool
		f.ui.do(t, func() {
			s := &f.app.git.review
			ready = s.snapshot != nil && !s.loading && s.err == ""
		})
		return ready
	})
	var got review.ReviewSnapshot
	var reviewErr string
	f.ui.do(t, func() {
		got, reviewErr = *f.app.git.review.snapshot, f.app.git.review.err
	})
	if reviewErr != "" || !saved {
		t.Fatalf("review capture err=%q saved=%v", reviewErr, saved)
	}
	if len(got.Files) != 1 || got.Files[0].Old.Content != "a\n" || got.Files[0].New.Content != "b\n" {
		t.Fatalf("snapshot files = %+v", got.Files)
	}
	if got.Request.Owner.Machine == "" || got.Request.Owner.Repo != "/host/work" {
		t.Fatalf("snapshot owner = %+v", got.Request.Owner)
	}
}

func TestParityAppRemoteReviewPatchRoundTrip(t *testing.T) {
	old := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	next := "one\nTWO\nthree\nfour\nfive\nsix\nseven\neight\nnine\nTEN\n"
	patch := remoteReviewUnifiedDiff("a.txt", "a.txt", old, next)
	patches, err := editor.ParsePatch(patch)
	if err != nil || len(patches) != 1 {
		t.Fatalf("parse = %v, patches=%d\n%s", err, len(patches), patch)
	}
	if len(patches[0].Hunks) != 2 {
		t.Fatalf("hunks = %d\n%s", len(patches[0].Hunks), patch)
	}
	forward, err := patches[0].Apply(old)
	if err != nil || forward != next {
		t.Fatalf("forward apply = %q, %v\n%s", forward, err, patch)
	}
	back, err := applyReviewPatchReverse(patch, next)
	if err != nil || back != old {
		t.Fatalf("reverse apply = %q, %v\n%s", back, err, patch)
	}
}
