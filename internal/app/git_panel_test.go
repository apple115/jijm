package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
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

	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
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

	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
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
	for _, want := range []string{"main", "a.go", "1 文件"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in %q", want, tt.Texts())
		}
	}
	// History has its own page on the rail; the log data is still one
	// click away and needs no second column.
	if err := tt.Click("rail history"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, want := range []string{"abcdef1", "fix auth"} {
		if !tt.HasText(want) {
			t.Errorf("missing %q in history %q", want, tt.Texts())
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
	if len(sections) != 1 || sections[0].label != "new file: notes.txt" || sections[0].state == nil {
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
	if sections[1].state == nil || sections[1].label != "working tree: a.go" {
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
	if a.git.selectedRow != 2 {
		t.Errorf("selectedRow = %d, want 2 (the whole-tree row comes first)", a.git.selectedRow)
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

func TestGitCommitSectionsSplitEveryFile(t *testing.T) {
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
	if len(sections) != 2 {
		t.Fatalf("sections = %+v, want one per file", sections)
	}
	for i, want := range []struct {
		label string
		hunks int
	}{{"a.go", 1}, {"b.txt", 1}} {
		if sections[i].label != want.label || sections[i].state == nil {
			t.Errorf("section %d = %+v", i, sections[i])
			continue
		}
		if got := len(sections[i].state.Hunks()); got != want.hunks {
			t.Errorf("section %d hunks = %d, want %d", i, got, want.hunks)
		}
	}

	binary, err := buildGitCommitSections(git.Diff{
		Text: "diff --git a/img.png b/img.png\nBinary files a/img.png and b/img.png differ\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(binary) != 1 || binary[0].state != nil || binary[0].note != "binary" ||
		binary[0].label != "img.png" {
		t.Errorf("binary sections = %+v", binary)
	}
}

func TestGitCommitSectionsRenameAndModeNotes(t *testing.T) {
	rename := `diff --git a/old.txt b/new.txt
similarity index 100%
rename from old.txt
rename to new.txt
`
	mode := `diff --git a/run.sh b/run.sh
old mode 100644
new mode 100755
`
	sections, err := buildGitCommitSections(git.Diff{Text: rename + mode})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 {
		t.Fatalf("sections = %+v", sections)
	}
	if sections[0].state != nil || sections[0].label != "old.txt → new.txt" ||
		sections[0].note != "renamed" {
		t.Errorf("rename section = %+v", sections[0])
	}
	if sections[1].state != nil || sections[1].label != "run.sh" ||
		sections[1].note != "mode 100644 → 100755" {
		t.Errorf("mode section = %+v", sections[1])
	}
}

func TestGitTruncatedDiffKeepsCompleteHunks(t *testing.T) {
	// The first file is complete; the cut reaches the second inside its
	// first hunk, whose header counts more lines than arrived.
	truncated := appDiffPatch + `diff --git a/b.txt b/b.txt
--- a/b.txt
+++ b/b.txt
@@ -1,4 +1,4 @@
 one
-two
+changed
`
	sections, err := buildGitCommitSections(git.Diff{Text: truncated, Truncated: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 {
		t.Fatalf("sections = %+v, want the complete file and the cut one", sections)
	}
	if sections[0].label != "a.go" || sections[0].state == nil || sections[0].truncated {
		t.Errorf("complete section = %+v", sections[0])
	}
	if sections[1].label != "b.txt" || sections[1].raw == "" || !sections[1].truncated {
		t.Errorf("cut section = %+v, want the raw text with a truncation mark", sections[1])
	}
}

func TestGitTruncatedDiffWithoutParsableHunkKeepsRawText(t *testing.T) {
	// Nothing parses: the cut left the first hunk short.
	text := `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -1,5 +1,5 @@
 one
-two
+added
`
	sections, err := buildGitCommitSections(git.Diff{Text: text, Truncated: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].raw != text || !sections[0].truncated {
		t.Fatalf("sections = %+v, want the raw text", sections)
	}
	if sections[0].state != nil || sections[0].note != "" {
		t.Errorf("section = %+v, want raw only", sections[0])
	}
}

func TestGitTruncatedCommitKeepsSectionsNotAParseError(t *testing.T) {
	a := gitAppWithLog(git.Commit{Hash: appCommitHash, Short: "abcdef1", Subject: "big"})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	text := `diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -1,5 +1,5 @@
 one
-two
+added
`
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: text, Truncated: true}, "")
	if a.git.diffErr != "" {
		t.Errorf("diffErr = %q, want the truncated text shown instead", a.git.diffErr)
	}
	if len(a.git.sections) != 1 || a.git.sections[0].raw != text ||
		!a.git.sections[0].truncated {
		t.Fatalf("sections = %+v, want the raw text with a truncation mark", a.git.sections)
	}
}

func TestGitUntrackedDirectoryShowsNote(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Path: "dir/", Untracked: true,
		Staged: git.Diff{Note: "untracked directory"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].note != "untracked directory" ||
		sections[0].label != "new file: dir/" || sections[0].state != nil ||
		sections[0].raw != "" {
		t.Fatalf("sections = %+v", sections)
	}
}

func TestGitAllChangesIncludesUntracked(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Staged: git.Diff{Text: appDiffPatch},
		UntrackedEntries: []git.UntrackedEntry{
			{Path: "notes.txt", Diff: git.Diff{Text: appUntrackedPatch}},
			{Path: "dir/", Dir: true, Diff: git.Diff{Note: "untracked directory"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 3 {
		t.Fatalf("sections = %+v, want staged and both untracked paths", sections)
	}
	if sections[1].label != "untracked: notes.txt" || sections[1].state == nil {
		t.Errorf("untracked file section = %+v", sections[1])
	}
	if sections[2].label != "untracked: dir/" || sections[2].note != "untracked directory" {
		t.Errorf("untracked directory section = %+v", sections[2])
	}
}

func TestGitPanelRendersSelectedCommit(t *testing.T) {
	a := gitAppWithLog(git.Commit{
		Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth",
	})
	a.selectGitCommit(a.git.data.Log.Commits[0])
	a.applyGitCommitResult(a.git.diffSeq, git.Diff{Text: appDiffPatch}, "")
	a.git.historyTab = true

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
	a.git.historyTab = true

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

func TestGitAllChangesRowSelectsWholeTree(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: " ", Y: "M", Path: "a.go"},
		git.Entry{X: "M", Y: " ", Path: "b.go"},
	)
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if !tt.HasText("2 changed") {
		t.Fatalf("missing the whole-tree row in %q", tt.Texts())
	}
	if err := tt.Click("2 changed"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()

	if !a.git.allChanges {
		t.Fatal("allChanges = false after the row click")
	}
	if a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" {
		t.Errorf("selection = %q / %+v, want only the whole tree",
			a.git.selectedPath, a.git.selectedCommit)
	}
	if !a.git.diffReq.allChanges || a.git.diffReq.entry.Path != "" {
		t.Errorf("diffReq = %+v", a.git.diffReq)
	}

	a.applyGitDiffResult(a.git.diffSeq, git.FileDiff{
		Staged: git.Diff{Text: appDiffPatch},
		Work:   git.Diff{Text: appDiffPatch},
	}, "")
	if len(a.git.sections) != 2 ||
		a.git.sections[0].label != "staged: a.go" ||
		a.git.sections[1].label != "working tree: a.go" {
		t.Errorf("sections = %+v", a.git.sections)
	}
}

func TestGitSelectionsAreExclusive(t *testing.T) {
	a := gitAppWithEntries(
		git.Entry{X: " ", Y: "M", Path: "a.go"},
		git.Entry{X: "M", Y: " ", Path: "b.go"},
	)
	a.git.data.Log = git.Log{Commits: []git.Commit{{
		Hash: appCommitHash, Short: "abcdef1", Subject: "fix auth",
	}}}

	a.selectGitAll()
	if !a.git.allChanges || a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" {
		t.Fatalf("whole tree = %v path = %q commit = %+v",
			a.git.allChanges, a.git.selectedPath, a.git.selectedCommit)
	}

	a.selectGitEntry("a.go")
	if a.git.allChanges || a.git.selectedPath != "a.go" {
		t.Errorf("file = %q all = %v", a.git.selectedPath, a.git.allChanges)
	}

	a.selectGitAll()
	if a.git.selectedPath != "" || !a.git.allChanges {
		t.Errorf("whole tree did not clear the file: %q / %v",
			a.git.selectedPath, a.git.allChanges)
	}

	a.selectGitCommit(a.git.data.Log.Commits[0])
	if a.git.allChanges || a.git.selectedPath != "" || a.git.selectedCommit.Hash != appCommitHash {
		t.Errorf("commit = %+v all = %v path = %q",
			a.git.selectedCommit, a.git.allChanges, a.git.selectedPath)
	}

	a.selectGitAll()
	if a.git.selectedCommit.Hash != "" || !a.git.allChanges {
		t.Errorf("whole tree did not clear the commit: %+v / %v",
			a.git.selectedCommit, a.git.allChanges)
	}

	a.clearGitSelection()
	if a.git.allChanges || a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" {
		t.Errorf("cleared selection = %v / %q / %+v",
			a.git.allChanges, a.git.selectedPath, a.git.selectedCommit)
	}
}

func TestGitWorktreeSwitchReloads(t *testing.T) {
	a := New("")
	a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
		workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef"),
	}})
	a.selectRun("0123456789abcdef")
	a.git.open = true
	a.git.req = gitRequest{seq: 1, runID: "0123456789abcdef", cwd: "/srv/app"}
	a.git.data.Worktrees = []git.Worktree{
		{Path: "/srv/app", Branch: "main", Main: true},
		{Path: "/srv/wt", Branch: "feature"},
	}
	a.git.selectedPath = "a.go"
	seq := a.git.seq

	a.selectGitWorktree("/srv/wt")
	if a.git.worktreePath != "/srv/wt" || a.git.worktreeID == "" {
		t.Fatalf("worktree = %q id = %q", a.git.worktreePath, a.git.worktreeID)
	}
	if a.git.seq == seq {
		t.Error("selectGitWorktree did not start a load")
	}
	target, ok := a.gitTarget()
	if !ok || target.cwd != "/srv/wt" || target.runID != "0123456789abcdef" {
		t.Errorf("target = %+v ok = %v", target, ok)
	}
	if a.git.selectedPath != "a.go" {
		t.Errorf("selectedPath = %q, want it kept across a worktree switch",
			a.git.selectedPath)
	}

	a.selectGitWorktree("/srv/app")
	if a.git.worktreePath != "" {
		t.Errorf("worktreePath = %q, want the main worktree", a.git.worktreePath)
	}
	target, _ = a.gitTarget()
	if target.cwd != "/srv/app" {
		t.Errorf("target cwd = %q, want /srv/app", target.cwd)
	}
}

func TestCurrentWorktreeFindsSubdirectory(t *testing.T) {
	a := New("")
	a.git.data.Worktrees = []git.Worktree{
		{Path: "/src/main", Branch: "main", Main: true},
		{Path: "/src/wt", Branch: "feature"},
	}

	a.git.req.cwd = "/src/wt/sub"
	if w, ok := a.currentWorktree(); !ok || w.Path != "/src/wt" {
		t.Errorf("current = %+v ok = %v", w, ok)
	}
	a.git.req.cwd = "/src/elsewhere"
	if w, ok := a.currentWorktree(); !ok || w.Path != "/src/main" {
		t.Errorf("fallback = %+v ok = %v", w, ok)
	}
}

func TestGitWorktreeSelectorVisibility(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.git.req.cwd = "/src/main"
	a.git.data.Worktrees = []git.Worktree{{Path: "/src/main", Main: true}}

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	// The overflow is also the new-worktree entry point, so a repository
	// with one checkout still offers both there.
	openGitOverflow(t, tt)
	if _, ok := tt.Find("worktree /src/main"); !ok {
		t.Errorf("worktree row missing with a single checkout in %q", tt.Texts())
	}
	if _, ok := tt.Find("new worktree"); !ok {
		t.Errorf("new-worktree entry missing with a single checkout in %q", tt.Texts())
	}

	a.git.data.Worktrees = append(a.git.data.Worktrees,
		git.Worktree{Path: "/src/wt", Branch: "feature"})
	tt.Frame()
	if _, ok := tt.Find("worktree /src/wt"); !ok {
		t.Errorf("second worktree row missing in %q", tt.Texts())
	}
	if !tt.HasText("feature") {
		t.Errorf("missing the second worktree's branch in %q", tt.Texts())
	}
}

func TestGitLoadMoreGrowsAndKeepsSelection(t *testing.T) {
	a := gitAppWithLog(makeCommits(20)...)
	a.selectGitCommit(a.git.data.Log.Commits[3])
	oldSeq := a.git.logSeq

	a.loadMoreGitLog()
	if a.git.logLimit != 2*gitLogLimit {
		t.Fatalf("logLimit = %d, want %d", a.git.logLimit, 2*gitLogLimit)
	}
	if a.git.logReq.limit != 2*gitLogLimit {
		t.Errorf("logReq.limit = %d", a.git.logReq.limit)
	}
	if a.git.logSeq == oldSeq {
		t.Error("load more did not start a new request")
	}

	// The old page's reply is stale.
	a.applyGitLogResult(oldSeq, git.Log{Commits: makeCommits(5)}, "")
	if len(a.git.data.Log.Commits) != 20 {
		t.Errorf("stale page installed: %d commits", len(a.git.data.Log.Commits))
	}

	a.applyGitLogResult(a.git.logSeq, git.Log{Commits: makeCommits(40)}, "")
	if len(a.git.data.Log.Commits) != 40 {
		t.Errorf("commits = %d, want 40", len(a.git.data.Log.Commits))
	}
	if a.git.selectedCommit.Hash != a.git.data.Log.Commits[3].Hash {
		t.Errorf("selectedCommit = %+v after load more", a.git.selectedCommit)
	}
	if a.git.logLoading || a.git.logErr != "" {
		t.Errorf("loading = %v err = %q", a.git.logLoading, a.git.logErr)
	}
}

func TestGitLoadMoreCapsAtMax(t *testing.T) {
	a := gitAppWithLog(makeCommits(20)...)
	a.git.logLimit = gitLogMax - 10
	a.loadMoreGitLog()
	if a.git.logLimit != gitLogMax {
		t.Fatalf("logLimit = %d, want %d", a.git.logLimit, gitLogMax)
	}
	seq := a.git.logSeq
	a.loadMoreGitLog()
	if a.git.logLimit != gitLogMax || a.git.logSeq != seq {
		t.Errorf("logLimit = %d seq = %d, want the cap and no new request",
			a.git.logLimit, a.git.logSeq)
	}
}

func TestGitTargetSwitchResetsLogPage(t *testing.T) {
	a := gitAppWithLog(makeCommits(gitLogLimit)...)
	a.git.logLimit = 3 * gitLogLimit
	a.git.req = gitRequest{seq: 1, runID: "old-run", cwd: "/work"}

	a.loadGit()
	if a.git.logLimit != gitLogLimit {
		t.Errorf("logLimit = %d, want %d on a target switch",
			a.git.logLimit, gitLogLimit)
	}
}

func TestCloseGitPanelResetsLogPage(t *testing.T) {
	a := gitAppWithLog(makeCommits(gitLogLimit)...)
	a.git.logLimit = 3 * gitLogLimit
	a.git.logLoading = true

	a.toggleGitPanel()
	if a.git.logLimit != gitLogLimit || a.git.logLoading {
		t.Errorf("logLimit = %d loading = %v after close",
			a.git.logLimit, a.git.logLoading)
	}
}

func TestGitLogRendersRelativeTimeAndMore(t *testing.T) {
	commits := makeCommits(gitLogLimit)
	// The first commit of a day opens a group with the day's caption and the
	// others print an age under it. Times are anchored to now and to the
	// previous local noon, so the groups do not depend on the hour the test
	// runs at.
	now := time.Now()
	yesterday := now.AddDate(0, 0, -1)
	commits[0].Time = now.Unix()
	commits[1].Time = now.Add(-3 * time.Hour).Unix()
	commits[2].Time = time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 12, 0, 0, 0, yesterday.Location()).Unix()
	a := gitAppWithLog(commits...)
	a.git.historyTab = true

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if !tt.HasText("今天") {
		t.Errorf("missing the day the first commit starts in %q", tt.Texts())
	}
	if !tt.HasText("3h") {
		t.Errorf("missing the relative time in %q", tt.Texts())
	}
	if !tt.HasText("昨天") {
		t.Errorf("missing the previous day's label in %q", tt.Texts())
	}

	a.git.logLoading = true
	tt.Frame()
	if !tt.HasText("20") {
		t.Errorf("missing the loading row in %q", tt.Texts())
	}
}

func TestRelativeTime(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cases := []struct {
		at   int64
		want string
	}{
		{now.Add(-30 * time.Second).Unix(), "now"},
		{now.Add(-5 * time.Minute).Unix(), "5m"},
		{now.Add(-3 * time.Hour).Unix(), "3h"},
		{now.Add(-2 * 24 * time.Hour).Unix(), "2d"},
		{now.Add(-3 * 7 * 24 * time.Hour).Unix(), "3w"},
		{now.Add(-4 * 30 * 24 * time.Hour).Unix(), "4mo"},
		{now.Add(-2 * 365 * 24 * time.Hour).Unix(), "2y"},
		{0, ""},
	}
	for _, tc := range cases {
		if got := relativeTime(tc.at, now); got != tc.want {
			t.Errorf("relativeTime(%d) = %q, want %q", tc.at, got, tc.want)
		}
	}
}

func TestCommitTimeTipNamesAuthorAndAbsoluteTime(t *testing.T) {
	commit := git.Commit{Author: "Ada Lovelace", Time: 1_700_000_000}
	tip := commitTimeTip(commit)
	if !strings.Contains(tip, "Ada Lovelace") ||
		!strings.Contains(tip, time.Unix(1_700_000_000, 0).Format("2006-01-02 15:04")) {
		t.Errorf("tip = %q", tip)
	}
}

func TestFetchGitKeepsGoingWhenWorktreesFail(t *testing.T) {
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return git.Result{Stdout: "## main\x00"}
		case strings.Contains(line, " diff --stat "):
			return git.Result{Stdout: " a.go | 1 +\n"}
		case strings.Contains(line, " log "):
			return git.Result{Stdout: "abc\x1fabc\x1fAda\x1f1700000000\x1ffix\n"}
		default:
			return git.Result{Stderr: "fatal: worktree unsupported\n", Code: 129}
		}
	}}
	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
	if len(data.Worktrees) != 0 {
		t.Errorf("worktrees = %+v, want none", data.Worktrees)
	}
	if len(data.Branches) != 0 {
		t.Errorf("branches = %+v, want none", data.Branches)
	}
	if data.Err != "" {
		t.Errorf("err = %q, want the worktree failure hidden", data.Err)
	}
	if data.Status.Branch != "main" || len(data.Log.Commits) != 1 {
		t.Errorf("sections = %+v / %+v", data.Status, data.Log)
	}
}

func TestFetchGitReadsWorktrees(t *testing.T) {
	const out = "worktree /src/main\nHEAD 111\nbranch refs/heads/main\n\n" +
		"worktree /src/wt\nHEAD 222\ndetached\n"
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " worktree list "):
			return git.Result{Stdout: out}
		default:
			return git.Result{}
		}
	}}
	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
	if len(data.Worktrees) != 2 || !data.Worktrees[0].Main || !data.Worktrees[1].Detached {
		t.Errorf("worktrees = %+v", data.Worktrees)
	}
}

func TestFetchGitReadsBranches(t *testing.T) {
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " branch "):
			return git.Result{Stdout: " \x00feat/api\x00origin/feat/api\n*\x00main\x00origin/main\n"}
		default:
			return git.Result{}
		}
	}}
	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
	if len(data.Branches) != 2 || !data.Branches[1].Current ||
		data.Branches[0].Upstream != "origin/feat/api" {
		t.Errorf("branches = %+v", data.Branches)
	}
}

// A failed branch list only hides the drop-down: the other sections load
// and the first-error rule is untouched, as it is for worktrees.
func TestFetchGitKeepsGoingWhenBranchesFail(t *testing.T) {
	runner := fakeGitRunner{fn: func(argv []string) git.Result {
		line := strings.Join(argv, " ")
		switch {
		case strings.Contains(line, " status "):
			return git.Result{Stdout: "## main\x00"}
		case strings.Contains(line, " branch "):
			return git.Result{Stderr: "fatal: no branches here\n", Code: 129}
		default:
			return git.Result{}
		}
	}}
	data := fetchGit(context.Background(), git.New(runner, "", "/work"), gitLogLimit)
	if len(data.Branches) != 0 {
		t.Errorf("branches = %+v, want none", data.Branches)
	}
	if data.Err != "" {
		t.Errorf("err = %q, want the branch failure hidden", data.Err)
	}
	if data.Status.Branch != "main" {
		t.Errorf("status = %+v", data.Status)
	}
}

// gitSwitchExec answers the panel's reads and records the one git switch,
// so a test can see the machine and directory the command ran in.
type gitSwitchExec struct {
	mu      sync.Mutex
	last    hc.ExecSpec
	hasLast bool
	called  chan hc.ExecSpec
	errText string
}

func (f *gitSwitchExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	line := strings.Join(spec.Argv, " ")
	if strings.Contains(line, " switch ") {
		f.mu.Lock()
		f.last, f.hasLast = spec, true
		channel := f.called
		errText := f.errText
		f.mu.Unlock()
		if channel != nil {
			select {
			case channel <- spec:
			default:
			}
		}
		if errText != "" {
			return hc.ExecResult{Code: testCode(1), Stderr: errText}, nil
		}
		return execOK(""), nil
	}
	switch {
	case strings.Contains(line, " status "):
		return execOK("## feature\x00"), nil
	case strings.Contains(line, " worktree list "):
		return execOK("worktree /workspace\nHEAD 1\nbranch refs/heads/feature\n\n" +
			"worktree /workspace/wt/topic\nHEAD 2\nbranch refs/heads/feature\n"), nil
	case strings.Contains(line, " branch "):
		return execOK("*\x00feature\x00origin/feature\n \x00main\x00origin/main\n"), nil
	default:
		return execOK(""), nil
	}
}

func (f *gitSwitchExec) switchSpec() (hc.ExecSpec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last, f.hasLast
}

func TestGitBranchSwitchRunsInTargetAndReloads(t *testing.T) {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true, Upstream: "origin/main"},
		{Name: "feature", Upstream: "origin/feature"},
	}
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)
	a.git.selectedPath = "src/server.go"
	a.git.selectedCommit = git.Commit{Hash: "merge123456"}
	a.git.allChanges = true
	exec := &gitSwitchExec{called: make(chan hc.ExecSpec, 1)}
	a.execOverride = exec
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	seq := a.git.seq

	a.switchGitBranch("feature")
	var spec hc.ExecSpec
	select {
	case spec = <-exec.called:
	case <-time.After(2 * time.Second):
		t.Fatal("git switch did not run")
	}
	if spec.On != "box" || spec.Cwd != base.cwd+"/wt/topic" {
		t.Errorf("switch ran on %q in %q, want box in the current worktree", spec.On, spec.Cwd)
	}
	if want := []string{"git", "--no-pager", "-c", "color.ui=false",
		"-c", "core.quotePath=false", "switch", "feature"}; !slices.Equal(spec.Argv, want) {
		t.Errorf("argv = %q, want %q", spec.Argv, want)
	}
	if !a.git.branchSwitching {
		t.Error("branchSwitching = false while the command runs")
	}

	var result func()
	select {
	case result = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("the switch result never came back")
	}
	result()
	if a.git.branchSwitching || a.git.actionErr != "" {
		t.Errorf("switching = %v err = %q after success",
			a.git.branchSwitching, a.git.actionErr)
	}
	if a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" ||
		a.git.allChanges || a.git.sections != nil {
		t.Errorf("selection survived the switch: %q / %+v / %v",
			a.git.selectedPath, a.git.selectedCommit, a.git.allChanges)
	}
	if a.git.seq == seq {
		t.Fatal("the switch did not reload the panel")
	}

	deadline := time.After(2 * time.Second)
	for a.git.loading {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the reload after the switch did not finish")
		}
	}
	if a.git.data.Status.Branch != "feature" {
		t.Errorf("branch = %q, want the reloaded feature", a.git.data.Status.Branch)
	}
	if len(a.git.data.Branches) != 2 || !a.git.data.Branches[0].Current ||
		len(a.git.data.Worktrees) != 2 || a.git.data.Worktrees[0].Branch != "feature" {
		t.Errorf("reloaded branches = %+v worktrees = %+v",
			a.git.data.Branches, a.git.data.Worktrees)
	}
}

func TestGitBranchSwitchFailureKeepsBranchAndShowsNotice(t *testing.T) {
	const stderr = "error: Your local changes would be overwritten by checkout:\n\tsrc/server.go\nAborting\n"
	a := gitWideFixture()
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true, Upstream: "origin/main"},
		{Name: "feature"},
	}
	a.git.selectedPath = "src/server.go"
	exec := &gitSwitchExec{called: make(chan hc.ExecSpec, 1), errText: stderr}
	a.execOverride = exec
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	seq := a.git.seq

	a.switchGitBranch("feature")
	select {
	case <-exec.called:
	case <-time.After(2 * time.Second):
		t.Fatal("git switch did not run")
	}
	var result func()
	select {
	case result = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("the failed switch never came back")
	}
	result()

	if want := strings.TrimRight(stderr, "\n"); a.git.actionErr != want {
		t.Errorf("notice = %q, want git's stderr %q", a.git.actionErr, want)
	}
	if a.git.branchSwitching {
		t.Error("branchSwitching stayed true after the failure")
	}
	if a.git.data.Status.Branch != "main" || len(a.git.data.Branches) != 2 ||
		!a.git.data.Branches[0].Current {
		t.Errorf("branch data changed on failure: %+v / %+v",
			a.git.data.Status, a.git.data.Branches)
	}
	if a.git.selectedPath != "src/server.go" {
		t.Errorf("selectedPath = %q, want the selection kept", a.git.selectedPath)
	}
	if a.git.seq != seq {
		t.Error("a failed switch must not reload the panel")
	}
}

func TestGitActionNoticeDismisses(t *testing.T) {
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: "a.go"})
	a.git.actionErr = "fatal: cannot switch branches"
	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if _, ok := tt.Find("git action error"); !ok {
		t.Fatalf("notice row missing: %v", tt.Texts())
	}
	if !tt.HasText("fatal: cannot switch branches") {
		t.Errorf("notice does not keep the stderr text: %v", tt.Texts())
	}
	if err := tt.Click("dismiss git action error"); err != nil {
		t.Fatalf("dismiss control: %v", err)
	}
	tt.Frame()
	if a.git.actionErr != "" {
		t.Errorf("actionErr = %q after dismiss", a.git.actionErr)
	}
	if _, ok := tt.Find("git action error"); ok {
		t.Error("notice stayed after dismiss")
	}
}

func TestGitBranchPopupListsAndMarksCurrent(t *testing.T) {
	a := gitWideFixture()
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "feat/api", Upstream: "origin/feat/api"},
		{Name: "main", Current: true, Upstream: "origin/main"},
		{Name: "local-only"},
	}
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git branch"); !ok {
		t.Fatalf("branch trigger missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("git branch option main"); ok {
		t.Fatal("branch options show while the popup is closed")
	}
	if err := tt.Click("git branch"); err != nil {
		t.Fatalf("open branch popup: %v", err)
	}
	tt.Frame()
	for _, name := range []string{"feat/api", "main", "local-only"} {
		if _, ok := tt.Find("git branch option " + name); !ok {
			t.Errorf("branch option %q missing: %v", name, tt.Texts())
		}
	}
	if _, ok := tt.Find("origin/feat/api"); !ok {
		t.Errorf("upstream missing from the popup: %v", tt.Texts())
	}
	current := 0
	for _, text := range tt.Texts() {
		if text == "current branch" {
			current++
		}
	}
	if current != 1 {
		t.Errorf("current branch is marked %d times, want once: %v", current, tt.Texts())
	}
}

// Choosing a branch in the header popup runs the switch in the worktree
// the panel is showing, not in the project's base directory.
func TestGitBranchPopupChoiceRunsSwitch(t *testing.T) {
	a := gitWideFixture()
	base, _ := a.gitBaseTarget()
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true},
		{Name: "feature"},
	}
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)
	exec := &gitSwitchExec{called: make(chan hc.ExecSpec, 1)}
	a.execOverride = exec
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git branch"); err != nil {
		t.Fatalf("open branch popup: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git branch option feature"); err != nil {
		t.Fatalf("branch option: %v", err)
	}
	var spec hc.ExecSpec
	select {
	case spec = <-exec.called:
	case <-time.After(2 * time.Second):
		t.Fatal("choosing a branch did not run git switch")
	}
	if spec.On != "box" || spec.Cwd != base.cwd+"/wt/topic" {
		t.Errorf("switch ran on %q in %q, want the panel's current worktree", spec.On, spec.Cwd)
	}
	if !slices.Equal(spec.Argv[len(spec.Argv)-2:], []string{"switch", "feature"}) {
		t.Errorf("argv = %q, want a git switch of feature", spec.Argv)
	}
	if !a.git.branchSwitching {
		t.Error("the switch did not mark the trigger busy")
	}
}

func TestGitBranchTriggerDisabledWhileSwitching(t *testing.T) {
	a := gitWideFixture()
	a.git.data.Status.Branch = "main"
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true},
		{Name: "feature"},
	}
	a.git.branchSwitching = true
	a.inspector.width = 700
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	_ = tt.Click("git branch")
	tt.Frame()
	if _, ok := tt.Find("git branch option feature"); ok {
		t.Fatal("a disabled branch trigger opened its popup")
	}
}

// makeCommits builds n distinct commits, newest first.

// makeCommits builds n distinct commits, newest first.
func makeCommits(n int) []git.Commit {
	commits := make([]git.Commit, n)
	for i := range commits {
		hash := "hash" + strconv.Itoa(i)
		commits[i] = git.Commit{
			Hash:    hash,
			Short:   hash,
			Author:  "Ada",
			Time:    1_700_000_000 - int64(i),
			Subject: "commit " + strconv.Itoa(i),
		}
	}
	return commits
}
