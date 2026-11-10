package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

// gitSyncFixture is the write fixture with a branch that tracks main's
// upstream, so the push confirmation has a name to show.
func gitSyncFixture(t *testing.T) (*App, *gitWriteExec, chan func()) {
	t.Helper()
	a, exec, posted := gitWriteFixture(t)
	a.git.data.Status.Branch = "main"
	a.git.data.Status.Upstream = "origin/main"
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true, Upstream: "origin/main"},
		{Name: "topic"},
	}
	return a, exec, posted
}

// The header keeps one compact sync entry point at the panel's default
// width: the branch and worktree selectors still render with room, and the
// popup names all three actions with what each does.
func TestGitSyncControlAtPanelWidth(t *testing.T) {
	a, _, _ := gitSyncFixture(t)
	a.inspector.width = 380
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()

	header, ok := tt.Find("git panel header")
	if !ok {
		t.Fatalf("header missing: %v", tt.Texts())
	}
	sync, ok := tt.Find("git sync")
	if !ok {
		t.Fatalf("sync control missing: %v", tt.Texts())
	}
	branch, ok := tt.Find("git branch")
	if !ok {
		t.Fatalf("branch selector missing: %v", tt.Texts())
	}
	worktree, ok := tt.Find("worktree")
	if !ok {
		t.Fatalf("worktree selector missing: %v", tt.Texts())
	}
	for name, r := range map[string]ui.Rect{
		"sync": sync, "branch": branch, "worktree": worktree,
	} {
		if r.W <= 0 || r.X < header.X-0.5 || r.X+r.W > header.X+header.W+0.5 {
			t.Errorf("%s does not fit the 380 DIP header: %+v (header %+v)", name, r, header)
		}
	}
	if sync.W > 48 {
		t.Errorf("sync trigger = %v wide, want a compact glyph trigger", sync.W)
	}
	// The compact trigger must not squeeze either selector away.
	if branch.W < 40 || worktree.W < 60 {
		t.Errorf("selectors squeezed at 380: branch=%+v worktree=%+v", branch, worktree)
	}

	if err := tt.Click("git sync"); err != nil {
		t.Fatalf("open sync popup: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"git sync fetch", "git sync pull", "git sync push"} {
		if _, ok := tt.Find(want); !ok {
			t.Errorf("sync action %q missing: %v", want, tt.Texts())
		}
	}
	for _, text := range []string{"获取", "拉取", "推送", "仅快进；分叉时需手动处理"} {
		if !tt.HasText(text) {
			t.Errorf("popup does not say %q: %v", text, tt.Texts())
		}
	}
	if !tt.HasText("推送到 origin/main") {
		t.Errorf("push row does not name the upstream: %v", tt.Texts())
	}
}

// Fetch is the direct action: no dialog, one git fetch in the panel's
// current worktree, the busy row while it runs, and a reload after.
func TestGitFetchRunsDirectlyAndReloads(t *testing.T) {
	a, exec, posted := gitSyncFixture(t)
	base, _ := a.gitBaseTarget()
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)
	seq := a.git.seq

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git sync"); err != nil {
		t.Fatalf("open sync popup: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git sync fetch"); err != nil {
		t.Fatalf("fetch action: %v", err)
	}
	if a.git.pullConfirm || a.git.pushConfirm {
		t.Fatal("fetch asked for a confirmation")
	}
	if !a.git.write.busy || a.git.syncBusy != gitSyncFetch {
		t.Fatalf("busy = %v action = %q, want the fetch in flight", a.git.write.busy, a.git.syncBusy)
	}

	spec := exec.wait(t, "fetch")
	if spec.On != "box" || spec.Cwd != base.cwd+"/wt/topic" {
		t.Errorf("fetch ran on %q in %q, want the panel's current worktree", spec.On, spec.Cwd)
	}
	gitAssertWriteArgv(t, spec, gitWriteArgv("fetch")...)

	// A second sync action while the fetch runs is ignored.
	a.startGitFetch()
	a.openGitPullConfirm()
	if got := exec.writeCount(); got != 1 {
		t.Fatalf("writes while fetching = %d, want 1", got)
	}
	if a.git.pullConfirm {
		t.Error("a pull question opened while the fetch ran")
	}

	tt.Frame()
	if _, ok := tt.Find("git pull confirm"); ok {
		t.Error("a dialog opened for the fetch")
	}

	gitNextPosted(t, posted)()
	if a.git.write.busy || a.git.syncBusy != "" {
		t.Errorf("busy = %v action = %q after the fetch", a.git.write.busy, a.git.syncBusy)
	}
	if a.git.seq == seq {
		t.Error("the fetch did not reload the panel")
	}
}

// Pull asks first, names the current branch, and runs the fast-forward-only
// form so a diverged branch is refused rather than merged.
func TestGitPullConfirmsAndRunsFastForwardOnly(t *testing.T) {
	a, exec, posted := gitSyncFixture(t)
	base, _ := a.gitBaseTarget()
	a.git.worktreePath = base.cwd + "/wt/topic"
	a.git.worktreeID = gitTargetID(base)

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git sync"); err != nil {
		t.Fatalf("open sync popup: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git sync pull"); err != nil {
		t.Fatalf("pull action: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("git pull confirm"); !ok {
		t.Fatalf("pull confirmation missing: %v", tt.Texts())
	}
	for _, want := range []string{"拉取会更新当前分支的工作区", "仅快进，分叉时需手动处理", "main"} {
		if !tt.HasText(want) {
			t.Errorf("the pull question does not say %q: %v", want, tt.Texts())
		}
	}

	if err := tt.Click("confirm git pull"); err != nil {
		t.Fatalf("confirm pull: %v", err)
	}
	spec := exec.wait(t, "pull")
	gitAssertWriteArgv(t, spec, gitWriteArgv("pull", "--ff-only")...)
	if spec.On != "box" || spec.Cwd != base.cwd+"/wt/topic" {
		t.Errorf("pull ran on %q in %q, want the panel's current worktree", spec.On, spec.Cwd)
	}
	gitNextPosted(t, posted)()
	if a.git.pullConfirm {
		t.Error("the pull question survived its confirmation")
	}
	if a.git.write.busy || a.git.write.err != "" {
		t.Errorf("busy = %v err = %q after the pull", a.git.write.busy, a.git.write.err)
	}
}

// A refused pull keeps git's stderr in the dismissible notice, verbatim.
func TestGitPullKeepsStderrInTheNotice(t *testing.T) {
	const stderr = "fatal: Not possible to fast-forward, aborting.\n"
	a, exec, posted := gitSyncFixture(t)
	exec.fail["pull"] = stderr
	a.openGitPullConfirm()
	a.confirmGitPull()
	exec.wait(t, "pull")
	gitNextPosted(t, posted)()

	if want := strings.TrimRight(stderr, "\n"); a.git.write.err != want {
		t.Fatalf("notice error = %q, want git's stderr %q", a.git.write.err, want)
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git action error"); !ok {
		t.Fatalf("notice missing after the refused pull: %v", tt.Texts())
	}
	if !tt.HasText("fatal: Not possible to fast-forward, aborting.") {
		t.Errorf("git's stderr is not in the notice: %v", tt.Texts())
	}
	if err := tt.Click("dismiss git action error"); err != nil {
		t.Fatalf("dismiss notice: %v", err)
	}
	tt.Frame()
	if a.git.write.err != "" {
		t.Errorf("notice error = %q after dismissal", a.git.write.err)
	}
}

// Push asks first and names the branch and its upstream, then runs git
// push in the panel's target.
func TestGitPushConfirmsBranchAndUpstream(t *testing.T) {
	a, exec, posted := gitSyncFixture(t)
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git sync"); err != nil {
		t.Fatalf("open sync popup: %v", err)
	}
	tt.Frame()
	if err := tt.Click("git sync push"); err != nil {
		t.Fatalf("push action: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("git push confirm"); !ok {
		t.Fatalf("push confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("推送到 origin/main") || !tt.HasText("main") {
		t.Errorf("the push question does not name the branch and upstream: %v", tt.Texts())
	}

	if err := tt.Click("confirm git push"); err != nil {
		t.Fatalf("confirm push: %v", err)
	}
	spec := exec.wait(t, "push")
	gitAssertWriteArgv(t, spec, gitWriteArgv("push")...)
	if spec.On != "box" || spec.Cwd != "/workspace" {
		t.Errorf("push ran on %q in %q", spec.On, spec.Cwd)
	}
	gitNextPosted(t, posted)()
	if a.git.pushConfirm || a.git.write.busy {
		t.Errorf("confirm = %v busy = %v after the push", a.git.pushConfirm, a.git.write.busy)
	}
}

// A branch without an upstream keeps the action enabled: git's own refusal
// is the answer, and the notice keeps it verbatim.
func TestGitPushWithoutUpstreamKeepsGitStderr(t *testing.T) {
	const stderr = "fatal: The current branch main has no upstream branch\n"
	a, exec, posted := gitSyncFixture(t)
	a.git.data.Status.Upstream = ""
	a.git.data.Branches = []git.Branch{{Name: "main", Current: true}}
	exec.fail["push"] = stderr

	a.openGitPushConfirm()
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git push confirm"); !ok {
		t.Fatalf("push confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("当前分支没有 upstream") {
		t.Errorf("the question does not say the upstream is missing: %v", tt.Texts())
	}
	if err := tt.Click("confirm git push"); err != nil {
		t.Fatalf("confirm push: %v", err)
	}
	exec.wait(t, "push")
	gitNextPosted(t, posted)()

	if want := strings.TrimRight(stderr, "\n"); a.git.write.err != want {
		t.Errorf("notice error = %q, want git's stderr %q", a.git.write.err, want)
	}
	tt.Frame()
	if !tt.HasText("fatal: The current branch main has no upstream branch") {
		t.Errorf("git's refusal is not in the notice: %v", tt.Texts())
	}
}
