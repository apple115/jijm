package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/host"
)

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
	local := host.NewLocalHost("local", runner, nil, host.Caps{}).WithGitRepoFactory(appGitRepoFactory)
	data := fetchGitHost(ctx, local.Git(), host.ProjectRef{Machine: "box", Cwd: "/work"}, "", gitLogLimit)
	if !data.Log.Truncated {
		t.Fatal("the history lost the log command's truncation")
	}
	if data.Status.Truncated {
		t.Fatal("the history truncation leaked into the status warning")
	}
}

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

	if _, err := svc.RebindProjectHost(projectID, svc.DeviceID()); err != nil {
		t.Fatalf("RebindProjectHost local: %v", err)
	}
	if _, err := bound.Git().Status(ctx, ref, "", 0); errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("git status after rebinding locally = %v, want it served", err)
	}
}
