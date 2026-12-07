package app

import (
	"context"
	"regexp"
	"slices"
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

var gitStashMessage = regexp.MustCompile(`^jijm: \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$`)

func TestGitDiscardNeverOffersUntracked(t *testing.T) {
	a := gitWideFixture()
	a.requestGitDiscard("README.md") // untracked in the fixture
	if a.git.discardConfirm || a.git.discardPath != "" {
		t.Errorf("untracked discard confirmed: %v %q", a.git.discardConfirm, a.git.discardPath)
	}
	tt := ui.NewTester(a.View, float32(1600), float32(900))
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
