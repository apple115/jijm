package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// heldGitExec blocks every command until the test releases it, then answers
// one local working-tree state. It is the local read whose reply must not
// land in a remote panel.
type heldGitExec struct {
	started chan struct{}
	release chan struct{}
	done    chan struct{}
	once    sync.Once
	doneOne sync.Once
	mu      sync.Mutex
	calls   int
}

func (e *heldGitExec) Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	e.once.Do(func() { close(e.started) })
	select {
	case <-e.release:
	case <-ctx.Done():
		return hc.ExecResult{}, ctx.Err()
	}
	e.mu.Lock()
	e.calls++
	calls := e.calls
	e.mu.Unlock()
	if calls >= 5 {
		e.doneOne.Do(func() { close(e.done) })
	}
	code := int32(0)
	line := strings.Join(spec.Argv, " ")
	switch {
	case strings.Contains(line, " status "):
		return hc.ExecResult{Stdout: "## local-main\x00 M local.go\x00", Code: &code}, nil
	case strings.Contains(line, " diff --stat "):
		return hc.ExecResult{Stdout: " local.go | 2 +-\n", Code: &code}, nil
	case strings.Contains(line, " log "):
		return hc.ExecResult{Stdout: "abc1234\x1fabc1234\x1fAda\x1f1700000000\x1fa@example.com\x1f\x1f\x1ffix local\n", Code: &code}, nil
	default:
		return hc.ExecResult{Stdout: "", Code: &code}, nil
	}
}

// TestRemoteGitPanelDropsLocalReplyDuringDiscovery is the regression: a
// local read is in flight when the panel switches to a remote target, and
// the remote repository discovery is still unanswered when the local reply
// arrives. The target reset must invalidate the local request, so its data
// never installs over the remote panel.
func TestRemoteGitPanelDropsLocalReplyDuringDiscovery(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setGitStatus(remote.GitStatusResult{Branch: "host-main"})
	f.online()

	gate := &heldGitExec{
		started: make(chan struct{}),
		release: make(chan struct{}),
		done:    make(chan struct{}),
	}
	releaseRepos := f.backend.holdGitRepos()
	defer releaseRepos()

	f.ui.do(t, func() {
		f.app.projects = append(f.app.projects, Project{
			ID: "localp", Name: "local", Path: t.TempDir(), Machine: "local",
		})
		f.app.selectedProjectID = "localp"
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: "localchat", Title: "local", ProjectID: "localp",
			HostID: f.clientSvc.DeviceID(),
		}})
		f.app.execOverride = gate
		f.app.selectChat("localchat")
	})
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadGit()
	})
	select {
	case <-gate.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the held local Git read never started")
	}
	var localSeq int
	var localRunID string
	f.ui.do(t, func() {
		localSeq = f.app.git.seq
		localRunID = f.app.git.req.runID
	})
	if localSeq == 0 || localRunID == "" || strings.HasPrefix(localRunID, "remote:") {
		t.Fatalf("local request = seq %d run %q, want a live local target", localSeq, localRunID)
	}

	// Switch to the remote chat. Its discovery is held unanswered, so the
	// panel is between targets when the local reply lands.
	f.ui.do(t, func() {
		f.app.selectChat(remoteGitFilesChatID)
		f.app.git.open = true
		f.app.loadGit()
	})
	waitFor(t, "the held git.repos", 10*time.Second, func() bool {
		return len(f.backend.reposRequests()) == 1
	})

	close(gate.release)
	select {
	case <-gate.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the held local Git read never finished")
	}

	// The local reply must not reach the remote panel.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		var branch string
		f.ui.do(t, func() { branch = f.app.git.data.Status.Branch })
		if branch == "local-main" {
			t.Fatal("a local Git reply installed into the remote panel")
		}
		time.Sleep(10 * time.Millisecond)
	}

	var seq int
	var runID string
	var data gitData
	f.ui.do(t, func() {
		seq = f.app.git.seq
		runID = f.app.git.req.runID
		data = copyGitFilesData(f.app.git.data)
	})
	if seq == localSeq {
		t.Fatalf("seq = %d, want the remote reset to invalidate the local request", seq)
	}
	if runID == localRunID {
		t.Fatalf("req still names the local target %q", runID)
	}
	if !gitDataEmpty(data) {
		t.Fatalf("panel data = %+v, want nothing from the local read", data)
	}
}

// TestGitLogTruncationReachesPanel pins the split truncation flags on the
// app side: the panel's history banner follows the log command, the status
// warning follows the working-tree read.
func TestGitLogTruncationReachesPanel(t *testing.T) {
	ctx := context.Background()
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return git.Result{Stdout: "## main\x00 M a.go\x00"}
		case strings.Contains(line, " diff --stat "):
			return git.Result{Stdout: " a.go | 2 +-\n"}
		case strings.Contains(line, " log "):
			return git.Result{Truncated: true, Stdout: "abc1234\x1fabc1234\x1fAda\x1f1700000000\x1fa@example.com\x1f\x1f\x1ffix\n"}
		default:
			return git.Result{Stderr: "unexpected " + line, Code: 1}
		}
	}}
	local := host.NewLocalHost("local", runner, nil, host.Caps{})
	data := fetchGitHost(ctx, local.Git(), host.ProjectRef{Machine: "box", Cwd: "/work"}, "", gitLogLimit)
	if !data.Log.Truncated {
		t.Fatal("the history lost the log command's truncation")
	}
	if data.Status.Truncated {
		t.Fatal("the history truncation leaked into the status warning")
	}
}

// TestTruncatedWorktreeDiffReachesPanel covers the panel's "not every change
// is shown" state: the transport flag maps into the diff and renders one
// quiet truncated section after the parts that did arrive.
func TestTruncatedWorktreeDiffReachesPanel(t *testing.T) {
	fd, errText := gitFileDiffFromHost(host.FileDiffResult{
		Work:      host.Text{Text: "diff --git a/a b/a\n--- a/a\n+++ b/a\n@@ -1 +1 @@\n-old\n+new\n"},
		Truncated: true,
	}, git.Entry{}, nil)
	if errText != "" {
		t.Fatalf("err = %q", errText)
	}
	if !fd.Truncated {
		t.Fatal("gitFileDiffFromHost dropped the transport truncation")
	}
	sections, err := buildGitDiffSections(fd)
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 {
		t.Fatalf("sections = %+v, want the hunk and the truncation note", sections)
	}
	last := sections[len(sections)-1]
	if !last.truncated || last.note == "" {
		t.Fatalf("last section = %+v, want a truncated note", last)
	}
}

// TestHostRefusesProjectBoundToAnotherHost covers the server-side project
// binding: a remote request naming a project bound to a different host is
// answered as an unknown project for every domain, before any read runs.
func TestHostRefusesProjectBoundToAnotherHost(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	const projectID = "bound01"
	writeLocalProjects(t, svc, []Project{{
		ID: projectID, Name: "bound", Path: t.TempDir(), Created: 1762764000,
	}})
	if _, err := svc.RebindProjectHost(projectID, "other-host"); err != nil {
		t.Fatalf("RebindProjectHost: %v", err)
	}

	a := New("")
	a.post = func(fn func()) { fn() }
	a.localDocs = svc
	a.projects = []Project{{ID: projectID, Name: "bound", Path: "/work"}}
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK("## main\x00")
	}}
	bound := a.Host()
	ctx := context.Background()
	ref := host.ProjectRef{ProjectID: projectID}

	if _, err := bound.Git().Status(ctx, ref, "", 0); !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("git status err = %v, want ErrUnknownProject", err)
	}
	if _, err := bound.Files().List(ctx, ref, ""); !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("files list err = %v, want ErrUnknownProject", err)
	}
	if _, err := bound.Files().Read(ctx, ref, "README.md"); !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("files read err = %v, want ErrUnknownProject", err)
	}
	if _, err := bound.GitHub().Snapshot(ctx, ref, ""); !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("github snapshot err = %v, want ErrUnknownProject", err)
	}

	// Returning the project to this device makes the same host serve it
	// again: the binding, not the project row, was the refusal.
	if _, err := svc.RebindProjectHost(projectID, svc.DeviceID()); err != nil {
		t.Fatalf("RebindProjectHost local: %v", err)
	}
	if _, err := bound.Git().Status(ctx, ref, "", 0); errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("git status after rebinding locally = %v, want it served", err)
	}
}
