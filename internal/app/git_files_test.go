package app

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
)

// gitFilesExec answers the Files panel's reads and records the spec, so a
// test sees the machine, root and path a change row opened.
type gitFilesExec struct {
	mu    sync.Mutex
	specs []hc.ExecSpec
	reads chan hc.ExecSpec
}

func newGitFilesExec() *gitFilesExec {
	return &gitFilesExec{reads: make(chan hc.ExecSpec, 8)}
}

func (f *gitFilesExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.mu.Lock()
	f.specs = append(f.specs, spec)
	f.mu.Unlock()
	select {
	case f.reads <- spec:
	default:
	}
	return okExec(`{"text":"package main\n","size":13,"revision":"v1"}`), nil
}

func (f *gitFilesExec) FileRead(context.Context, string, string) (string, error) {
	return "", nil
}

func (f *gitFilesExec) wait(t *testing.T) (hc.ExecSpec, filesOperation) {
	t.Helper()
	select {
	case spec := <-f.reads:
		var op filesOperation
		if err := json.Unmarshal(spec.Input, &op); err != nil {
			t.Fatalf("read input = %q: %v", spec.Input, err)
		}
		return spec, op
	case <-time.After(2 * time.Second):
		t.Fatal("the Files read never ran")
		return hc.ExecSpec{}, filesOperation{}
	}
}

// gitFilesFixture is the wide Git fixture whose Files reads are captured
// and whose posted callbacks the test drives by hand.
func gitFilesFixture(t *testing.T) (*App, *gitFilesExec, chan func()) {
	t.Helper()
	a := gitWideFixture()
	a.inspector.width = 700
	exec := newGitFilesExec()
	a.files.rpc = exec
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	return a, exec, posted
}

// The change row's glyph switches to the Files tab and reads the absolute
// path on the Git target's machine, while the Git selection and its patch
// stay exactly as they were.
func TestGitChangeRowOpensFileInFilesPanel(t *testing.T) {
	a, exec, posted := gitFilesFixture(t)
	a.selectGitEntry("src/routes.go")
	a.git.sections = []gitDiffSection{{label: "src/routes.go", raw: "patch"}}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("open file src/routes.go"); !ok {
		t.Fatalf("open glyph missing: %v", tt.Texts())
	}
	if err := tt.Click("open file src/routes.go"); err != nil {
		t.Fatalf("open glyph: %v", err)
	}

	if a.inspector.tab != inspectorFiles {
		t.Fatalf("tab = %d, want Files", a.inspector.tab)
	}
	if a.git.selectedPath != "src/routes.go" || len(a.git.sections) != 1 {
		t.Fatalf("Git selection = %q sections = %d, want both kept",
			a.git.selectedPath, len(a.git.sections))
	}
	if a.files.gitFile == nil {
		t.Fatal("the Files panel did not take the Git target binding")
	}

	spec, op := exec.wait(t)
	if spec.On != "box" {
		t.Errorf("read ran on %q, want the Git target's machine", spec.On)
	}
	if op.Op != "read" || op.Root != "/workspace" || op.Path != "/workspace/src/routes.go" {
		t.Errorf("read op = %+v, want the worktree root and joined path", op)
	}

	gitNextPosted(t, posted)()
	if a.files.workspace.document.path != "/workspace/src/routes.go" {
		t.Errorf("document = %q after the read", a.files.workspace.document.path)
	}
	if a.files.workspace.document.target.on != "box" {
		t.Errorf("document machine = %q", a.files.workspace.document.target.on)
	}
}

// A deletion has no file to open: only the working-tree deletion is hidden,
// as the task names Y == "D".
func TestGitChangeRowOpenGlyphHidesDeleted(t *testing.T) {
	a := gitWideFixture()
	a.git.data.Status.Entries = append(a.git.data.Status.Entries,
		git.Entry{X: " ", Y: "D", Path: "gone.go"})
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("open file gone.go"); ok {
		t.Errorf("a deleted row offered the open glyph: %v", tt.Texts())
	}
	if _, ok := tt.Find("open file src/routes.go"); !ok {
		t.Errorf("a modified row lost the open glyph: %v", tt.Texts())
	}
}

// With a worktree selected, the opened path and the browsing root are the
// worktree's cwd, never the project base.
func TestGitChangeRowOpensUnderWorktreeTarget(t *testing.T) {
	a, exec, posted := gitFilesFixture(t)
	base, _ := a.gitBaseTarget()
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("open file src/routes.go"); err != nil {
		t.Fatalf("open glyph: %v", err)
	}
	spec, op := exec.wait(t)
	if spec.On != "box" {
		t.Errorf("read ran on %q, want the worktree's machine", spec.On)
	}
	if op.Root != "/workspace/wt/topic" || op.Path != "/workspace/wt/topic/src/routes.go" {
		t.Errorf("read op = %+v, want the worktree root", op)
	}
	gitNextPosted(t, posted)()
	if a.files.req.target.root != "/workspace/wt/topic" {
		t.Errorf("Files root = %q, want the worktree", a.files.req.target.root)
	}
	if up, ok := filesUpPath(a.files.req.target.root, op.Path); !ok || up != "/workspace/wt/topic/src" {
		t.Errorf("up from the opened file = %q ok=%v, want inside the worktree", up, ok)
	}
}

// The binding outlives a Files tab reselect and a listing reload, and dies
// with the Git target it was opened from; the Files panel then follows the
// selection again.
func TestGitFileBindingFollowsGitTarget(t *testing.T) {
	a, _, posted := gitFilesFixture(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("open file src/routes.go"); err != nil {
		t.Fatalf("open glyph: %v", err)
	}
	gitNextPosted(t, posted)()

	binding := a.files.gitFile
	if binding == nil {
		t.Fatal("no Git binding after opening the file")
	}
	target, ok := a.filesTarget()
	if !ok || target != binding.filesTarget() {
		t.Fatalf("filesTarget = %+v ok=%v, want the Git worktree", target, ok)
	}

	// Leaving and re-entering the Files tab keeps the binding and its root.
	a.selectInspectorTab(inspectorGit)
	a.selectInspectorTab(inspectorFiles)
	if a.files.gitFile == nil || a.files.req.target != binding.filesTarget() {
		t.Fatalf("binding did not survive the tab reselect: binding=%v target=%+v",
			a.files.gitFile, a.files.req.target)
	}

	// Another Git target (here a linked worktree) drops the binding.
	base, _ := a.gitBaseTarget()
	a.selectGitWorktree(base.cwd + "/wt/topic")
	if a.files.gitFile != nil {
		t.Fatalf("binding survived the Git target change: %+v", a.files.gitFile)
	}
	target, ok = a.filesTarget()
	if !ok || target.root != "/workspace" {
		t.Fatalf("filesTarget = %+v ok=%v, want the selection's project root", target, ok)
	}

	// The Files panel reloads onto the selection's root, not the stale one.
	a.ensureFilesLoaded()
	if a.files.req.target.root != "/workspace" ||
		a.files.req.target.key == binding.filesTarget().key {
		t.Errorf("Files request = %+v, want the project root", a.files.req.target)
	}
	if a.files.req.git != nil {
		t.Errorf("the reloaded request kept the dropped binding")
	}
}
