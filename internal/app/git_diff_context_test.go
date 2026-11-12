package app

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// gitDiffContextExec answers the panel's reads and records every diff
// invocation, so a test can see which context height the panel asked for.
type gitDiffContextExec struct {
	mu    sync.Mutex
	argvs [][]string
}

func (f *gitDiffContextExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	if slices.Contains(spec.Argv, "diff") {
		f.mu.Lock()
		f.argvs = append(f.argvs, slices.Clone(spec.Argv))
		f.mu.Unlock()
		return execOK(appDiffPatch), nil
	}
	return execOK(""), nil
}

func (f *gitDiffContextExec) diffCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.argvs)
}

// drainGitDiff runs the queued submits until the patch load settles.
func drainGitDiff(t *testing.T, a *App, posted <-chan func()) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for a.git.diffBusy || a.git.diffLoading {
		select {
		case fn := <-posted:
			fn()
		case <-deadline:
			t.Fatal("the diff load did not finish")
		}
	}
}

func unifiedArg(argv []string) string {
	for _, arg := range argv {
		if strings.HasPrefix(arg, "--unified") {
			return arg
		}
	}
	return ""
}

// The inline patch band carries the context selector. Picking a wider
// height reloads the same file with --unified, and picking three again
// stores zero so the default argv never changes.
func TestGitDiffContextSelectorReloadsWithMoreLines(t *testing.T) {
	a := gitWideFixture()
	a.inspector.width = 700
	exec := &gitDiffContextExec{}
	a.execOverride = exec
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()

	if err := tt.Click("git change row src/routes.go"); err != nil {
		t.Fatalf("open the file patch: %v", err)
	}
	tt.Frame()
	drainGitDiff(t, a, posted)
	tt.Frame()

	if a.git.contextLines != 0 {
		t.Errorf("contextLines = %d, want the default zero", a.git.contextLines)
	}
	if !tt.HasText("上下文 3") {
		t.Fatalf("context trigger missing: %v", tt.Texts())
	}
	calls := exec.diffCalls()
	if len(calls) != 1 {
		t.Fatalf("diff calls = %d, want one", len(calls))
	}
	if got := unifiedArg(calls[0]); got != "" {
		t.Errorf("default diff argv carries %q, want none: %q", got, calls[0])
	}
	if len(a.git.sections) == 0 || !tt.HasText("@@ -1,2 +1,2 @@") {
		t.Fatalf("the first patch did not load: %v", tt.Texts())
	}

	if err := tt.Click("git diff context"); err != nil {
		t.Fatalf("open the context popup: %v", err)
	}
	tt.Frame()
	for _, want := range []string{
		"git diff context option 3", "git diff context option 10",
		"git diff context option 30", "git diff context option 100",
	} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("context option %q missing: %v", want, tt.Texts())
		}
	}
	if !tt.HasText("3 行") || !tt.HasText("100 行") {
		t.Errorf("context option labels missing: %v", tt.Texts())
	}

	if err := tt.Click("git diff context option 10"); err != nil {
		t.Fatalf("choose 10 lines: %v", err)
	}
	tt.Frame()
	drainGitDiff(t, a, posted)
	tt.Frame()

	if a.git.contextLines != 10 {
		t.Errorf("contextLines = %d, want 10", a.git.contextLines)
	}
	if !tt.HasText("上下文 10") {
		t.Errorf("trigger did not follow the choice: %v", tt.Texts())
	}
	calls = exec.diffCalls()
	if len(calls) != 2 {
		t.Fatalf("diff calls = %d, want the reload after the choice", len(calls))
	}
	if got := unifiedArg(calls[1]); got != "--unified=10" {
		t.Errorf("reloaded argv = %q, want --unified=10", calls[1])
	}
	if len(a.git.sections) == 0 || !tt.HasText("@@ -1,2 +1,2 @@") {
		t.Errorf("the patch did not load again: %v", tt.Texts())
	}

	// Three is git's default: it stores zero, so the argv stays the one
	// every other Git panel read uses.
	if err := tt.Click("git diff context"); err != nil {
		t.Fatalf("open the context popup again: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git diff context option 3"); err != nil {
		t.Fatalf("choose 3 lines: %v", err)
	}
	tt.Frame()
	drainGitDiff(t, a, posted)
	tt.Frame()
	if a.git.contextLines != 0 {
		t.Errorf("contextLines = %d after choosing three, want zero", a.git.contextLines)
	}
	calls = exec.diffCalls()
	if len(calls) != 3 || unifiedArg(calls[2]) != "" {
		t.Errorf("third diff argv = %q, want no unified flag", calls[len(calls)-1])
	}
	if !tt.HasText("上下文 3") {
		t.Errorf("trigger did not return to three: %v", tt.Texts())
	}
}
