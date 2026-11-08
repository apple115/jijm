package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// scriptedExecClient answers machine.exec by inspecting the argv, so one
// test can cover a whole Git read.
type scriptedExecClient struct {
	fn    func(spec hc.ExecSpec) hc.ExecResult
	specs []hc.ExecSpec
}

func (f *scriptedExecClient) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.specs = append(f.specs, spec)
	return f.fn(spec), nil
}

func testCode(n int32) *int32 { return &n }

func execOK(stdout string) hc.ExecResult {
	return hc.ExecResult{Stdout: stdout, Code: testCode(0)}
}

// remoteGitTestApp builds an App with one local project and the test seam
// for machine.exec; submit runs inline because there is no window.
func remoteGitTestApp(t *testing.T) *App {
	t.Helper()
	a := New("")
	a.post = func(fn func()) { fn() }
	a.projects = []Project{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/work"}}
	return a
}

func TestMobileGitStatusProjection(t *testing.T) {
	a := remoteGitTestApp(t)
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return execOK("## main...origin/main [ahead 2, behind 1]\x00 M a.go\x00A  b.go\x00?? c.txt\x00")
		case strings.Contains(line, " diff --stat "):
			return execOK(" a.go | 2 ++\n b.go | 1 +\n 2 files changed, 3 insertions(+)\n")
		case strings.Contains(line, " log "):
			return execOK("abc1234\x1fabc\x1fAda\x1f1700000000\x1ffix auth\n")
		default:
			return hc.ExecResult{Code: testCode(1), Stderr: "unexpected " + line}
		}
	}}
	a.execOverride = exec

	result, err := a.GitStatus("proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != "proj-1" || result.Branch != "main" || result.Upstream != "origin/main" {
		t.Fatalf("status = %+v", result)
	}
	if result.Ahead != 2 || result.Behind != 1 || result.Changed != 2 || result.Untracked != 1 {
		t.Fatalf("counts = %+v", result)
	}
	wantEntries := []remote.GitEntry{
		{X: " ", Y: "M", Path: "a.go"},
		{X: "A", Y: " ", Path: "b.go"},
		{X: "?", Y: "?", Path: "c.txt"},
	}
	if len(result.Entries) != len(wantEntries) {
		t.Fatalf("entries = %+v", result.Entries)
	}
	for i, want := range wantEntries {
		if result.Entries[i] != want {
			t.Fatalf("entry %d = %+v, want %+v", i, result.Entries[i], want)
		}
	}
	if result.Stat.Text == "" || result.Stat.Truncated {
		t.Fatalf("stat = %+v", result.Stat)
	}
	if len(result.Log) != 1 {
		t.Fatalf("log = %+v", result.Log)
	}
	commit := result.Log[0]
	if commit.Hash != "abc1234" || commit.Short != "abc" || commit.Author != "Ada" ||
		commit.Subject != "fix auth" || commit.TimeMS != 1700000000000 {
		t.Fatalf("commit = %+v", commit)
	}
	if result.Error != "" {
		t.Fatalf("error = %q", result.Error)
	}

	if len(exec.specs) == 0 {
		t.Fatal("no command ran")
	}
	// A local project reaches hc as the empty address, not "local".
	if exec.specs[0].On != "" || exec.specs[0].Cwd != "/work" {
		t.Fatalf("status spec = %+v", exec.specs[0])
	}
}

func TestMobileGitStatusRemoteMachine(t *testing.T) {
	a := remoteGitTestApp(t)
	a.projects = []Project{{ID: "proj-2", Name: "box", Machine: "box", Path: "/srv/box"}}
	exec := &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK("")
	}}
	a.execOverride = exec

	if _, err := a.GitStatus("proj-2"); err != nil {
		t.Fatal(err)
	}
	if exec.specs[0].On != "box" || exec.specs[0].Cwd != "/srv/box" {
		t.Fatalf("status spec = %+v", exec.specs[0])
	}
}

func TestMobileGitStatusKeepsFirstError(t *testing.T) {
	a := remoteGitTestApp(t)
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		line := strings.Join(spec.Argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return execOK("## main\x00")
		case strings.Contains(line, " diff --stat "):
			return hc.ExecResult{Code: testCode(128), Stderr: "fatal: diff failed\n"}
		case strings.Contains(line, " log "):
			return execOK("abc\x1fabc\x1fAda\x1f1700000000\x1ffix auth\n")
		default:
			return hc.ExecResult{Code: testCode(1)}
		}
	}}

	result, err := a.GitStatus("proj-1")
	if err != nil {
		t.Fatal(err)
	}
	if result.Error != "fatal: diff failed" {
		t.Fatalf("error = %q", result.Error)
	}
	if result.Branch != "main" || len(result.Log) != 1 {
		t.Fatalf("other sections did not fill: %+v", result)
	}
	if result.Stat.Text != "" || result.Stat.Truncated {
		t.Fatalf("failed diffstat was installed: %+v", result.Stat)
	}
}

func TestMobileGitDiffProjection(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n"
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		return execOK(patch)
	}}

	result, err := a.GitDiff("proj-1", remote.GitEntry{X: " ", Y: "M", Path: "a.go"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != "a.go" || result.Untracked || result.Error != "" {
		t.Fatalf("diff = %+v", result)
	}
	if result.Work.Text != patch || result.Staged.Text != "" {
		t.Fatalf("sections = %+v", result)
	}
}

func TestMobileGitDiffUntracked(t *testing.T) {
	a := remoteGitTestApp(t)
	patch := "diff --git a/new.go b/new.go\nnew file mode 100644\n--- /dev/null\n+++ b/new.go\n@@ -0,0 +1 @@\n+package x\n"
	a.execOverride = &scriptedExecClient{fn: func(spec hc.ExecSpec) hc.ExecResult {
		// --no-index exits 1 when the files differ; that is not an error.
		return hc.ExecResult{Stdout: patch, Code: testCode(1)}
	}}

	result, err := a.GitDiff("proj-1", remote.GitEntry{X: "?", Y: "?", Path: "new.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Untracked || result.Path != "new.go" {
		t.Fatalf("diff = %+v", result)
	}
	if result.Staged.Text != patch || result.Work.Text != "" || result.Error != "" {
		t.Fatalf("sections = %+v", result)
	}
}

func TestMobileGitUnknownProjectAndNoClient(t *testing.T) {
	a := remoteGitTestApp(t)
	if _, err := a.GitStatus("missing"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("status err = %v, want ErrUnknownProject", err)
	}
	if _, err := a.GitDiff("missing", remote.GitEntry{Path: "a.go"}); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("diff err = %v, want ErrUnknownProject", err)
	}

	a.execOverride = nil
	a.hc = nil
	if _, err := a.GitStatus("proj-1"); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("no-client err = %v, want ErrNotReady", err)
	}
}
