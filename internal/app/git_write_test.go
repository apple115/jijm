package app

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
)

// gitWriteExec answers the panel's reads with empty output and records every
// write, so a test can see the machine, directory and argv a write used.
type gitWriteExec struct {
	mu     sync.Mutex
	writes []hc.ExecSpec
	called chan hc.ExecSpec
	fail   map[string]string // subcommand -> stderr
}

func newGitWriteExec() *gitWriteExec {
	return &gitWriteExec{called: make(chan hc.ExecSpec, 8), fail: map[string]string{}}
}

// gitWriteSubcommands are the argv[6] subcommands the panel writes with.
var gitWriteSubcommands = []string{"add", "restore", "reset", "commit", "stash", "fetch", "pull", "push"}

func (f *gitWriteExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	sub := ""
	if len(spec.Argv) > 6 {
		sub = spec.Argv[6]
	}
	if slices.Contains(gitWriteSubcommands, sub) {
		f.mu.Lock()
		f.writes = append(f.writes, spec)
		errText := f.fail[sub]
		f.mu.Unlock()
		select {
		case f.called <- spec:
		default:
		}
		if errText != "" {
			return hc.ExecResult{Code: testCode(1), Stderr: errText}, nil
		}
		return execOK(""), nil
	}
	switch sub {
	case "status":
		return execOK("## main\x00"), nil
	case "log":
		return execOK(""), nil
	case "worktree":
		return execOK(""), nil
	case "branch":
		return execOK("*\x00main\x00origin/main\n"), nil
	default:
		return execOK(""), nil
	}
}

func (f *gitWriteExec) wait(t *testing.T, sub string) hc.ExecSpec {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case spec := <-f.called:
			if len(spec.Argv) > 6 && spec.Argv[6] == sub {
				return spec
			}
		case <-deadline:
			t.Fatalf("git %s did not run", sub)
			return hc.ExecSpec{}
		}
	}
}

func (f *gitWriteExec) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

// gitWriteFixture is the wide panel fixture with a write capture and a
// posted-callback queue, so a test drives the UI thread by hand.
func gitWriteFixture(t *testing.T) (*App, *gitWriteExec, chan func()) {
	t.Helper()
	a := gitWideFixture()
	a.inspector.width = 700
	exec := newGitWriteExec()
	a.execOverride = exec
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	return a, exec, posted
}

func gitNextPosted(t *testing.T, posted chan func()) func() {
	t.Helper()
	select {
	case fn := <-posted:
		return fn
	case <-time.After(2 * time.Second):
		t.Fatal("the write result never came back")
		return nil
	}
}

func gitAssertWriteArgv(t *testing.T, spec hc.ExecSpec, want ...string) {
	t.Helper()
	if !slices.Equal(spec.Argv, want) {
		t.Fatalf("argv = %q, want %q", spec.Argv, want)
	}
}

var gitExecPrefix = []string{
	"git", "--no-pager",
	"-c", "color.ui=false",
	"-c", "core.quotePath=false",
}

func gitWriteArgv(rest ...string) []string {
	return append(slices.Clone(gitExecPrefix), rest...)
}

func TestGitStageRunsInCurrentWorktreeAndReloads(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	base, _ := a.gitBaseTarget()
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)
	seq := a.git.seq

	a.stageGitPath("src/routes.go")
	if !a.git.write.busy {
		t.Fatal("the stage did not mark the write busy")
	}
	spec := exec.wait(t, "add")
	if spec.On != "box" || spec.Cwd != base.cwd+"/wt/topic" {
		t.Errorf("stage ran on %q in %q, want the panel's current worktree", spec.On, spec.Cwd)
	}
	gitAssertWriteArgv(t, spec, gitWriteArgv("add", "-A", "--", "src/routes.go")...)

	gitNextPosted(t, posted)()
	if a.git.write.busy || a.git.write.err != "" {
		t.Errorf("busy = %v err = %q after success", a.git.write.busy, a.git.write.err)
	}
	if a.git.seq == seq {
		t.Error("the stage did not reload the panel")
	}
}

func TestGitUnstageRunsRestoreStaged(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	a.unstageGitPath("src/server.go")
	spec := exec.wait(t, "restore")
	if spec.On != "box" || spec.Cwd != "/workspace" {
		t.Errorf("unstage ran on %q in %q", spec.On, spec.Cwd)
	}
	gitAssertWriteArgv(t, spec, gitWriteArgv("restore", "--staged", "--", "src/server.go")...)
	gitNextPosted(t, posted)()
	if a.git.write.busy {
		t.Error("busy stayed true after the unstage")
	}
}

func TestGitStageAllAndUnstageAll(t *testing.T) {
	t.Run("stage all", func(t *testing.T) {
		a, exec, posted := gitWriteFixture(t)
		a.stageAllGit()
		spec := exec.wait(t, "add")
		gitAssertWriteArgv(t, spec, gitWriteArgv("add", "-A")...)
		gitNextPosted(t, posted)()
	})
	t.Run("unstage all", func(t *testing.T) {
		a, exec, posted := gitWriteFixture(t)
		a.unstageAllGit()
		spec := exec.wait(t, "restore")
		gitAssertWriteArgv(t, spec, gitWriteArgv("restore", "--staged", ".")...)
		gitNextPosted(t, posted)()
	})
}

func TestGitEntryActionVisibility(t *testing.T) {
	cases := []struct {
		name     string
		entry    git.Entry
		staged   bool
		worktree bool
		discard  bool
	}{
		{"worktree only", git.Entry{X: " ", Y: "M", Path: "a.go"}, false, true, true},
		{"staged only", git.Entry{X: "M", Y: " ", Path: "a.go"}, true, false, false},
		{"both sides", git.Entry{X: "M", Y: "M", Path: "a.go"}, true, true, true},
		{"added", git.Entry{X: "A", Y: " ", Path: "a.go"}, true, false, false},
		{"added then edited", git.Entry{X: "A", Y: "M", Path: "a.go"}, true, true, true},
		{"untracked", git.Entry{X: "?", Y: "?", Path: "a.go"}, false, true, false},
		{"deleted in worktree", git.Entry{X: " ", Y: "D", Path: "a.go"}, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gitEntryStaged(tc.entry); got != tc.staged {
				t.Errorf("staged = %v, want %v", got, tc.staged)
			}
			if got := gitEntryWorktree(tc.entry); got != tc.worktree {
				t.Errorf("worktree = %v, want %v", got, tc.worktree)
			}
			if got := gitEntryDiscardable(tc.entry); got != tc.discard {
				t.Errorf("discardable = %v, want %v", got, tc.discard)
			}
		})
	}
}

func TestGitChangeRowShowsBothActionGlyphs(t *testing.T) {
	a := gitWideFixture()
	a.git.data.Status.Entries = []git.Entry{
		{X: "M", Y: "M", Path: "both.go"},
		{X: "?", Y: "?", Path: "notes.txt"},
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	for _, label := range []string{"unstage both.go", "stage both.go", "discard both.go", "stage notes.txt"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("missing %q in %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("discard notes.txt"); ok {
		t.Error("an untracked row offered discard")
	}
	if _, ok := tt.Find("unstage notes.txt"); ok {
		t.Error("an untracked row offered unstage")
	}
}

func TestGitChangeRowStageClickRunsWrite(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("stage src/routes.go"); err != nil {
		t.Fatalf("stage glyph: %v", err)
	}
	spec := exec.wait(t, "add")
	gitAssertWriteArgv(t, spec, gitWriteArgv("add", "-A", "--", "src/routes.go")...)
	gitNextPosted(t, posted)()
	if a.git.selectedPath != "" {
		t.Errorf("the glyph click also toggled the row: selected %q", a.git.selectedPath)
	}
}

func TestGitCommitDialogOpensOnlyWithStagedContent(t *testing.T) {
	a := gitWideFixture() // src/server.go is staged
	a.openGitCommit()
	if !a.git.commitOpen {
		t.Fatal("the commit dialog did not open with a staged file")
	}
	a.git.commitOpen = false

	a.git.data.Status.Entries = []git.Entry{{X: " ", Y: "M", Path: "src/routes.go"}}
	a.openGitCommit()
	if a.git.commitOpen {
		t.Error("the commit dialog opened with nothing staged")
	}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	openGitOverflow(t, tt)
	if _, ok := tt.Find("commit staged changes"); !ok {
		t.Fatalf("commit control missing: %v", tt.Texts())
	}
	if err := tt.Click("commit staged changes"); err == nil {
		// A disabled control takes no click; either the tester refuses it or
		// the click lands without opening the dialog.
		tt.Frame()
	}
	if a.git.commitOpen {
		t.Error("a disabled commit control opened the dialog")
	}
}

func TestGitCommitRequiresMessageAndRunsOneMessageArgv(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	a.openGitCommit()
	a.git.commitMessage = "   \n "
	a.submitGitCommit()
	if a.git.write.busy || exec.writeCount() != 0 {
		t.Fatal("a blank message started a commit")
	}

	a.git.commitMessage = "  fix: keep the relay alive  "
	a.submitGitCommit()
	if !a.git.write.busy {
		t.Fatal("the commit did not mark the write busy")
	}
	spec := exec.wait(t, "commit")
	gitAssertWriteArgv(t, spec, gitWriteArgv("commit", "-m", "fix: keep the relay alive")...)

	gitNextPosted(t, posted)()
	if a.git.commitOpen || a.git.commitMessage != "" || a.git.commitErr != "" {
		t.Errorf("dialog open = %v message = %q err = %q after success",
			a.git.commitOpen, a.git.commitMessage, a.git.commitErr)
	}
	if a.git.write.busy {
		t.Error("busy stayed true after the commit")
	}
}

func TestGitCommitRefusesEmptyIndex(t *testing.T) {
	a, exec, _ := gitWriteFixture(t)
	a.git.data.Status.Entries = []git.Entry{{X: " ", Y: "M", Path: "src/routes.go"}}
	a.git.commitOpen = true
	a.git.commitMessage = "fix"
	a.submitGitCommit()
	if exec.writeCount() != 0 || a.git.write.busy {
		t.Error("a commit ran with nothing staged")
	}
}

func TestGitCommitFailureStaysInDialog(t *testing.T) {
	const stderr = "fatal: nothing to commit, working tree clean\n"
	a, exec, posted := gitWriteFixture(t)
	exec.fail["commit"] = stderr
	a.openGitCommit()
	a.git.commitMessage = "fix"
	a.submitGitCommit()
	exec.wait(t, "commit")
	gitNextPosted(t, posted)()

	if !a.git.commitOpen {
		t.Fatal("the dialog closed on a failed commit")
	}
	if want := strings.TrimRight(stderr, "\n"); a.git.commitErr != want {
		t.Errorf("dialog error = %q, want git's stderr %q", a.git.commitErr, want)
	}
	if a.git.write.err != "" {
		t.Errorf("notice error = %q, want the dialog to own the failure", a.git.write.err)
	}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git commit dialog"); !ok {
		t.Fatalf("commit dialog missing after the failure: %v", tt.Texts())
	}
	if !tt.HasText("fatal: nothing to commit, working tree clean") {
		t.Errorf("git's stderr is not inside the dialog: %v", tt.Texts())
	}
}

var gitStashMessage = regexp.MustCompile(`^jijm: \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)

func TestGitStashConfirmsAndRunsPush(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	openGitOverflow(t, tt)
	if _, ok := tt.Find("stash changes"); !ok {
		t.Fatalf("stash control missing: %v", tt.Texts())
	}
	if err := tt.Click("stash changes"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("git stash confirm"); !ok {
		t.Fatalf("stash confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("未跟踪文件不会包含在内") {
		t.Errorf("the confirmation does not say untracked files stay: %v", tt.Texts())
	}

	if err := tt.Click("confirm git stash"); err != nil {
		t.Fatal(err)
	}
	spec := exec.wait(t, "stash")
	rest := spec.Argv[6:]
	if len(rest) != 4 || rest[0] != "stash" || rest[1] != "push" || rest[2] != "-m" {
		t.Fatalf("argv = %q, want git stash push -m <message>", spec.Argv)
	}
	if !gitStashMessage.MatchString(rest[3]) {
		t.Errorf("stash message = %q, want a jijm local timestamp", rest[3])
	}
	if slices.Contains(spec.Argv, "--include-untracked") {
		t.Error("the stash is not the safe form")
	}
	gitNextPosted(t, posted)()
	if a.git.write.busy {
		t.Error("busy stayed true after the stash")
	}
}

func TestGitDiscardConfirmsNamesPathAndClearsSelection(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	a.git.selectedPath = "src/routes.go"
	a.git.selectedRow = 2
	a.requestGitDiscard("src/routes.go")
	if !a.git.discardConfirm || a.git.discardPath != "src/routes.go" {
		t.Fatalf("confirm = %v path = %q", a.git.discardConfirm, a.git.discardPath)
	}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git discard confirm"); !ok {
		t.Fatalf("discard confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("src/routes.go") || !tt.HasText("无法撤销") {
		t.Errorf("the confirmation does not name the path and warn: %v", tt.Texts())
	}
	if err := tt.Click("confirm git discard"); err != nil {
		t.Fatal(err)
	}
	spec := exec.wait(t, "restore")
	gitAssertWriteArgv(t, spec, gitWriteArgv("restore", "--", "src/routes.go")...)
	gitNextPosted(t, posted)()

	if a.git.selectedPath != "" || a.git.selectedRow != -1 || a.git.sections != nil {
		t.Errorf("selection survived the discard: %q row %d", a.git.selectedPath, a.git.selectedRow)
	}
	if a.git.write.busy {
		t.Error("busy stayed true after the discard")
	}
}

func TestGitDiscardNeverOffersUntracked(t *testing.T) {
	a := gitWideFixture()
	a.requestGitDiscard("README.md") // untracked in the fixture
	if a.git.discardConfirm || a.git.discardPath != "" {
		t.Errorf("untracked discard confirmed: %v %q", a.git.discardConfirm, a.git.discardPath)
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("discard README.md"); ok {
		t.Error("the untracked row rendered a discard glyph")
	}
}

func TestGitWriteBusyGuardDropsOverlappingWrites(t *testing.T) {
	a, exec, posted := gitWriteFixture(t)
	a.stageGitPath("src/routes.go")
	first := exec.wait(t, "add")
	a.stageGitPath("src/server.go")
	a.unstageGitPath("src/server.go")
	if got := exec.writeCount(); got != 1 {
		t.Fatalf("writes while busy = %d, want 1", got)
	}

	gitNextPosted(t, posted)()
	if a.git.write.busy {
		t.Fatal("busy stayed true after the first write")
	}

	a.stageGitPath("src/server.go")
	second := exec.wait(t, "add")
	if slices.Equal(first.Argv, second.Argv) {
		t.Errorf("the second stage reused the first argv %q", second.Argv)
	}
	gitNextPosted(t, posted)()
}
