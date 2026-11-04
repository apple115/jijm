package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
)

// fakeExecClient records the machine.exec call and returns one result.
type fakeExecClient struct {
	spec  hc.ExecSpec
	calls int
	res   hc.ExecResult
	err   error
}

func (f *fakeExecClient) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.calls++
	f.spec = spec
	return f.res, f.err
}

func TestHCGitRunnerMapsExecResult(t *testing.T) {
	code := int32(2)
	fake := &fakeExecClient{res: hc.ExecResult{
		Stdout:    "out",
		Stderr:    "err",
		Code:      &code,
		TimedOut:  true,
		Truncated: true,
	}}
	runner := hcGitRunner{exec: fake, timeout: 7 * time.Second}

	res, err := runner.Exec(context.Background(), "box", "/work",
		[]string{"git", "status"})
	if err != nil {
		t.Fatal(err)
	}
	if fake.calls != 1 {
		t.Fatalf("calls = %d", fake.calls)
	}
	if fake.spec.On != "box" || fake.spec.Cwd != "/work" ||
		fake.spec.Timeout != 7*time.Second ||
		!slices.Equal(fake.spec.Argv, []string{"git", "status"}) {
		t.Errorf("spec = %+v", fake.spec)
	}
	if res.Stdout != "out" || res.Stderr != "err" || res.Code != 2 ||
		!res.TimedOut || !res.Truncated {
		t.Errorf("result = %+v", res)
	}
}

func TestHCGitRunnerNilCodeIsFailure(t *testing.T) {
	fake := &fakeExecClient{res: hc.ExecResult{Signal: new(int32)}}
	runner := hcGitRunner{exec: fake}
	res, err := runner.Exec(context.Background(), "", "", []string{"git"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Code == 0 {
		t.Errorf("nil hc code must map to a failed exit, got %d", res.Code)
	}
}

func TestHCGitRunnerKeepsError(t *testing.T) {
	boom := errors.New("machine unavailable")
	runner := hcGitRunner{exec: &fakeExecClient{err: boom}}
	_, err := runner.Exec(context.Background(), "", "", []string{"git"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
}

// fakeGitRunner answers git layers by subcommand.
type fakeGitRunner struct {
	fn func(argv []string) git.Result
}

func (f fakeGitRunner) Exec(_ context.Context, _, _ string, argv []string) (git.Result, error) {
	return f.fn(argv), nil
}

func TestFetchGitMergesSectionsAndKeepsStderr(t *testing.T) {
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return git.Result{Stdout: "## main\x00 M a.go\x00"}
		case strings.Contains(line, " diff --stat "):
			return git.Result{Stderr: "fatal: diff failed\n", Code: 128}
		case strings.Contains(line, " log "):
			return git.Result{Stdout: "abc\x1fabc\x1fAda\x1f1700000000\x1ffix auth\n"}
		default:
			return git.Result{Stderr: "unexpected " + line, Code: 1}
		}
	}}

	data := fetchGit(context.Background(), git.New(runner, "", "/work"))
	if data.Status.Branch != "main" || len(data.Status.Entries) != 1 ||
		data.Status.Entries[0].Path != "a.go" {
		t.Errorf("status = %+v", data.Status)
	}
	if data.Stat.Text != "" {
		t.Errorf("failed diff must not be installed: %+v", data.Stat)
	}
	if len(data.Log.Commits) != 1 || data.Log.Commits[0].Subject != "fix auth" {
		t.Errorf("log = %+v", data.Log)
	}
	if data.Err != "fatal: diff failed" {
		t.Errorf("err = %q, want stderr text", data.Err)
	}
}

func TestFetchGitKeepsFirstError(t *testing.T) {
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return git.Result{Stderr: "fatal: not a git repository\n", Code: 128}
		case strings.Contains(line, " diff --stat "):
			return git.Result{Stderr: "fatal: second failure\n", Code: 128}
		default:
			return git.Result{Stderr: "fatal: third failure\n", Code: 128}
		}
	}}

	data := fetchGit(context.Background(), git.New(runner, "", "/work"))
	if data.Err != "fatal: not a git repository" {
		t.Errorf("err = %q, want the first stderr", data.Err)
	}
}

func TestApplyGitResultIgnoresStaleRequest(t *testing.T) {
	a := New("")
	a.git.seq = 2
	a.git.loading = true
	a.git.data = gitData{Err: "old"}

	a.applyGitResult(1, gitData{Err: "stale"})
	if a.git.data.Err != "old" || !a.git.loading {
		t.Fatalf("stale result applied: %+v loading=%v", a.git.data, a.git.loading)
	}

	fresh := gitData{Status: git.Status{Branch: "main"}, Err: "fatal: kept"}
	a.applyGitResult(2, fresh)
	if a.git.loading {
		t.Error("loading = true after the current result")
	}
	if a.git.data.Status.Branch != "main" || a.git.data.Err != "fatal: kept" {
		t.Errorf("data = %+v", a.git.data)
	}
}

func TestGitTrackText(t *testing.T) {
	st := git.Status{Branch: "main", Upstream: "origin/main", Ahead: 2, Behind: 1}
	if got, want := gitTrackText(st), "main → origin/main ↑2 ↓1"; got != want {
		t.Errorf("track = %q, want %q", got, want)
	}
	if got, want := gitTrackText(git.Status{Detached: true, NoCommits: true}),
		"HEAD (no commits)"; got != want {
		t.Errorf("detached = %q, want %q", got, want)
	}
}

func TestGitPanelRendersReadOnlyData(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.git.open = true
	a.git.req = gitRequest{seq: 1, runID: a.selectedRun, cwd: "/srv/app"}
	a.git.data = gitData{
		Status: git.Status{
			Branch: "main", Upstream: "origin/main", Ahead: 1, Behind: 2,
			Entries: []git.Entry{{X: " ", Y: "M", Path: "a.go"}},
		},
		Stat: git.Diff{Text: " a.go | 1 +\n 1 file changed\n"},
		Log: git.Log{Commits: []git.Commit{{
			Hash: "abcdef123", Short: "abcdef1", Subject: "fix auth",
		}}},
	}

	tt := ui.NewTester(a.View, 1400, 800)
	for _, want := range []string{"main", "a.go", "abcdef1", "fix auth", "a.go | 1 +"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestGitPanelStartsClosed(t *testing.T) {
	a := New("")
	if a.git.open {
		t.Fatal("git panel must start closed")
	}
}
