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

const appDiffPatch = `diff --git a/a.go b/a.go
index 111..222 100644
--- a/a.go
+++ b/a.go
@@ -1,2 +1,2 @@
 one
-two
+added
`

const appUntrackedPatch = `diff --git a/notes.txt b/notes.txt
new file mode 100644
index 0000000..07f33c4
--- /dev/null
+++ b/notes.txt
@@ -0,0 +1,2 @@
+hello
+world
`

func gitAppWithEntries(entries ...git.Entry) *App {
	a := New("")
	a.git.open = true
	a.git.req = gitRequest{seq: 1, runID: "run", on: "box", cwd: "/work"}
	a.git.data = gitData{Status: git.Status{Branch: "main", Entries: entries}}
	return a
}

func TestSelectGitEntrySwitchesFileAndDropsStalePatch(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: " ", Y: "M", Path: "a.go"},
		git.Entry{X: " ", Y: "M", Path: "b.go"},
	)

	a.selectGitEntry("a.go")
	first := a.git.diffSeq
	if a.git.selectedPath != "a.go" {
		t.Fatalf("selected = %q", a.git.selectedPath)
	}
	a.applyGitDiffResult(first, git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diff.Path != "a.go" || len(a.git.sections) != 1 {
		t.Fatalf("first patch = %+v sections = %d", a.git.diff, len(a.git.sections))
	}

	a.selectGitEntry("b.go")
	if a.git.selectedPath != "b.go" || a.git.diffSeq == first {
		t.Fatalf("selection did not switch: %q seq %d", a.git.selectedPath, a.git.diffSeq)
	}
	if a.git.diff.Path != "" || len(a.git.sections) != 0 {
		t.Error("switching files kept the old patch")
	}

	// The first file's reply arrives after the switch: drop it.
	a.applyGitDiffResult(first, git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diff.Path != "" || len(a.git.sections) != 0 {
		t.Error("stale patch installed")
	}

	a.applyGitDiffResult(a.git.diffSeq, git.FileDiff{
		Path: "b.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diff.Path != "b.go" || len(a.git.sections) != 1 {
		t.Errorf("current patch = %+v sections = %d", a.git.diff, len(a.git.sections))
	}
}

func TestGitDiffErrorThenRetry(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.selectGitEntry("a.go")
	failed := a.git.diffSeq
	a.applyGitDiffResult(failed, git.FileDiff{}, "fatal: diff failed\n")
	if a.git.diffErr != "fatal: diff failed\n" {
		t.Fatalf("err = %q", a.git.diffErr)
	}

	a.loadGitDiff() // retry
	retried := a.git.diffSeq
	if retried == failed || a.git.diffErr != "" {
		t.Fatalf("retry seq = %d err = %q", retried, a.git.diffErr)
	}
	a.applyGitDiffResult(failed, git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diffErr != "" || len(a.git.sections) != 0 {
		t.Error("the failed reply was installed after the retry")
	}

	a.applyGitDiffResult(retried, git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diffErr != "" || len(a.git.sections) != 1 {
		t.Errorf("retried patch = %+v sections = %d", a.git.diff, len(a.git.sections))
	}
}

func TestGitDiffSectionsUntracked(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Path: "notes.txt", Untracked: true,
		Staged: git.Diff{Text: appUntrackedPatch},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].label != "new file" || sections[0].state == nil {
		t.Fatalf("sections = %+v", sections)
	}
	if hunks := sections[0].state.Hunks(); len(hunks) != 1 || hunks[0].NewStart != 0 || hunks[0].NewEnd != 2 {
		t.Errorf("hunks = %+v", hunks)
	}
}

func TestGitDiffSectionsBinaryAndBothSides(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Path:   "img.png",
		Staged: git.Diff{Text: "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n"},
		Work:   git.Diff{Text: appDiffPatch},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 {
		t.Fatalf("sections = %d, want staged and work", len(sections))
	}
	if sections[0].state != nil || sections[0].note != "binary" {
		t.Errorf("binary section = %+v", sections[0])
	}
	if sections[1].state == nil || sections[1].label != "working tree" {
		t.Errorf("work section = %+v", sections[1])
	}
}

func TestGitPanelRendersSelectedDiff(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.git.selectedPath = "a.go"
	sections, err := buildGitDiffSections(git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.git.sections = sections

	tt := ui.NewTester(a.View, 1400, 800)
	// The viewer paints its lines; the hunk header and section label are
	// the model text the tester can read.
	for _, want := range []string{"a.go", "working tree", "@@ -1,2 +1,2 @@"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestCloseGitPanelForgetsSelection(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.git.selectedPath = "a.go"
	a.selectGitEntry("a.go")
	seq := a.git.diffSeq

	a.toggleGitPanel()
	if a.git.open {
		t.Fatal("panel stayed open")
	}
	if a.git.selectedPath != "" || a.git.diffSeq == seq || a.git.sections != nil {
		t.Errorf("selection survived close: %q seq %d", a.git.selectedPath, a.git.diffSeq)
	}
}

func TestStatusRowClickSelectsFile(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: " ", Y: "M", Path: "a.go"},
		git.Entry{X: " ", Y: "M", Path: "b.go"},
	)
	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("b.go"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.selectedPath != "b.go" {
		t.Errorf("selected = %q, want b.go after a row click", a.git.selectedPath)
	}
	if a.git.selectedRow != 1 {
		t.Errorf("selectedRow = %d, want 1", a.git.selectedRow)
	}
}

const appCommitHash = "abcdef1234567890"

func gitAppWithLog(commits ...git.Commit) *App {
	a := gitAppWithEntries()
	a.git.data.Log = git.Log{Commits: commits}
	return a
}

func TestSelectGitCommitLoadsPatchAndDropsStaleFileResult(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.selectGitEntry("a.go")
	fileSeq := a.git.diffSeq

	a.selectGitCommit(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"})
	if a.git.selectedPath != "" {
		t.Errorf("selectedPath = %q, want it cleared by the commit", a.git.selectedPath)
	}
	if a.git.selectedRow != -1 {
		t.Errorf("selectedRow = %d, want -1", a.git.selectedRow)
	}
	if a.git.selectedCommit.Hash != appCommitHash || a.git.diffSeq == fileSeq {
		t.Fatalf("commit = %+v seq %d", a.git.selectedCommit, a.git.diffSeq)
	}
	if a.git.diffReq.commit != appCommitHash || a.git.diffReq.entry.Path != "" {
		t.Errorf("diffReq = %+v", a.git.diffReq)
	}

	// The file's reply arrives after the commit was chosen: drop it.
	a.applyGitDiffResult(fileSeq, git.FileDiff{
		Path: "a.go", Work: git.Diff{Text: appDiffPatch},
	}, "")
	if a.git.diff.Path != "" || len(a.git.sections) != 0 {
		t.Error("stale file patch installed over the commit")
	}

	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")
	if a.git.commitDiff.Text != appDiffPatch || len(a.git.sections) != 1 ||
		a.git.sections[0].state == nil {
		t.Errorf("commit patch = %+v sections = %+v", a.git.commitDiff, a.git.sections)
	}
}

func TestSwitchCommitDropsOldResult(t *testing.T) {
	first := git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"}
	second := git.Commit{Hash: "1234567890abcdef", Short: "1234567", Subject: "next"}
	a := gitAppWithLog(first, second)

	a.selectGitCommit(first)
	firstSeq := a.git.diffSeq
	a.selectGitCommit(second)
	if a.git.selectedCommit.Hash != second.Hash || a.git.diffSeq == firstSeq {
		t.Fatalf("selection = %+v seq %d", a.git.selectedCommit, a.git.diffSeq)
	}

	a.applyGitCommitResult(firstSeq, git.Diff{Text: appDiffPatch}, "")
	if a.git.commitDiff.Text != "" || len(a.git.sections) != 0 {
		t.Error("the first commit's reply was installed after the switch")
	}

	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")
	if a.git.commitDiff.Text != appDiffPatch || len(a.git.sections) != 1 {
		t.Errorf("current patch = %+v sections = %d", a.git.commitDiff, len(a.git.sections))
	}
}

func TestSelectGitEntryClearsCommit(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.selectGitCommit(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"})
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")

	a.selectGitEntry("a.go")
	if a.git.selectedCommit.Hash != "" || a.git.commitDiff.Text != "" ||
		a.git.selectedPath != "a.go" {
		t.Errorf("selection = %q / commit %+v diff %+v",
			a.git.selectedPath, a.git.selectedCommit, a.git.commitDiff)
	}
	if a.git.diffReq.commit != "" || a.git.diffReq.entry.Path != "a.go" {
		t.Errorf("diffReq = %+v", a.git.diffReq)
	}
}

func TestGitCommitErrorThenRetry(t *testing.T) {
	a := gitAppWithLog(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	failed := a.git.diffSeq
	a.applyGitCommitResult(failed, git.Diff{}, "fatal: bad object\n")
	if a.git.diffErr != "fatal: bad object\n" {
		t.Fatalf("err = %q", a.git.diffErr)
	}

	a.loadGitDiff() // retry, which follows the commit selection
	retried := a.git.diffSeq
	if retried == failed || a.git.diffErr != "" {
		t.Fatalf("retry seq = %d err = %q", retried, a.git.diffErr)
	}
	a.applyGitCommitResult(failed, git.Diff{Text: appDiffPatch}, "")
	if a.git.diffErr != "" || len(a.git.sections) != 0 {
		t.Error("the failed reply was installed after the retry")
	}

	a.applyGitCommitResult(retried, git.Diff{Text: appDiffPatch}, "")
	if a.git.diffErr != "" || len(a.git.sections) != 1 {
		t.Errorf("retried patch = %+v sections = %d", a.git.commitDiff, len(a.git.sections))
	}
}

func TestGitCommitSectionsKeepEveryFile(t *testing.T) {
	other := `diff --git a/b.txt b/b.txt
--- a/b.txt
+++ b/b.txt
@@ -1 +1 @@
-old
+new
`
	sections, err := buildGitCommitSections(git.Diff{Text: appDiffPatch + other})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].state == nil {
		t.Fatalf("sections = %+v", sections)
	}
	if hunks := sections[0].state.Hunks(); len(hunks) != 2 {
		t.Errorf("hunks = %d, want both files' in one section", len(hunks))
	}

	binary, err := buildGitCommitSections(git.Diff{
		Text: "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(binary) != 1 || binary[0].state != nil || binary[0].note != "binary" {
		t.Errorf("binary sections = %+v", binary)
	}
}

func TestGitPanelRendersSelectedCommit(t *testing.T) {
	a := gitAppWithLog(git.Commit{
		Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth",
	})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")

	tt := ui.NewTester(a.View, 1400, 800)
	for _, want := range []string{"abcdef1", "fix auth", "@@ -1,2 +1,2 @@"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
}

func TestLogRowClickSelectsCommit(t *testing.T) {
	a := gitAppWithLog(git.Commit{
		Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth",
	})
	a.git.selectedPath = "a.go"
	a.git.selectedRow = 0

	tt := ui.NewTester(a.View, 1400, 800)
	if err := tt.Click("fix auth"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.git.selectedCommit.Hash != appCommitHash {
		t.Errorf("selectedCommit = %+v, want the clicked commit", a.git.selectedCommit)
	}
	if a.git.selectedPath != "" {
		t.Errorf("selectedPath = %q, want it cleared by the commit click", a.git.selectedPath)
	}
}

func TestRefreshKeepsCommitSelection(t *testing.T) {
	a := gitAppWithLog(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	seq := a.git.seq

	a.applyGitResult(seq, gitData{Log: a.git.data.Log})
	if a.git.selectedCommit.Hash != appCommitHash {
		t.Errorf("selectedCommit = %+v after refresh", a.git.selectedCommit)
	}
	if a.git.diffReq.commit != appCommitHash {
		t.Errorf("diffReq = %+v, want the commit patch reloaded", a.git.diffReq)
	}
}

func TestCloseGitPanelForgetsCommit(t *testing.T) {
	a := gitAppWithLog(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth"})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	seq := a.git.diffSeq

	a.toggleGitPanel()
	if a.git.selectedCommit.Hash != "" || a.git.diffSeq == seq || a.git.sections != nil {
		t.Errorf("commit survived close: %+v seq %d", a.git.selectedCommit, a.git.diffSeq)
	}
}
