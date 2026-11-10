package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/hc"
)

// gitManageExec answers the panel's reads with empty output and records
// every branch and worktree write, so a test sees its machine, directory
// and argv. A read of branch or worktree output is left empty: the fixtures
// install the data directly.
type gitManageExec struct {
	mu     sync.Mutex
	writes []hc.ExecSpec
	called chan hc.ExecSpec
	fail   map[string]string // write key -> stderr
}

func newGitManageExec() *gitManageExec {
	return &gitManageExec{called: make(chan hc.ExecSpec, 8), fail: map[string]string{}}
}

func (f *gitManageExec) setFail(key, stderr string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[key] = stderr
}

// gitManageWriteKey names a branch or worktree write: "switch -c",
// "branch -d", "branch -D", "worktree add", "worktree remove" or
// "worktree remove --force".
func gitManageWriteKey(argv []string) string {
	if len(argv) <= 7 {
		return ""
	}
	switch argv[6] {
	case "switch":
		if argv[7] == "-c" {
			return "switch -c"
		}
	case "branch":
		if argv[7] == "-d" || argv[7] == "-D" {
			return "branch " + argv[7]
		}
	case "worktree":
		if argv[7] == "add" || argv[7] == "remove" {
			key := "worktree " + argv[7]
			if argv[7] == "remove" && len(argv) > 8 && argv[8] == "--force" {
				key += " --force"
			}
			return key
		}
	}
	return ""
}

func (f *gitManageExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	if key := gitManageWriteKey(spec.Argv); key != "" {
		f.mu.Lock()
		f.writes = append(f.writes, spec)
		errText := f.fail[key]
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
	sub := ""
	if len(spec.Argv) > 6 {
		sub = spec.Argv[6]
	}
	switch sub {
	case "status":
		return execOK("## main\x00"), nil
	case "branch", "worktree", "log":
		return execOK(""), nil
	default:
		return execOK(""), nil
	}
}

func (f *gitManageExec) wait(t *testing.T, key string) hc.ExecSpec {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case spec := <-f.called:
			if gitManageWriteKey(spec.Argv) == key {
				return spec
			}
		case <-deadline:
			t.Fatalf("git %s did not run", key)
			return hc.ExecSpec{}
		}
	}
}

func (f *gitManageExec) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

// gitManageFixture is the wide panel fixture with a capture for branch and
// worktree writes and a posted-callback queue, so a test drives the UI
// thread by hand.
func gitManageFixture(t *testing.T) (*App, *gitManageExec, chan func()) {
	t.Helper()
	a := gitWideFixture()
	a.inspector.width = 700
	exec := newGitManageExec()
	a.execOverride = exec
	posted := make(chan func(), 64)
	a.post = func(fn func()) { posted <- fn }
	return a, exec, posted
}

// gitManageBranches is a branch list with main current and topic beside it.
func gitManageBranches() []git.Branch {
	return []git.Branch{{Name: "main", Current: true}, {Name: "topic"}}
}

// gitManageWorktrees is the main checkout on main plus one linked worktree
// on topic, matching the fixture's project at /workspace.
func gitManageWorktrees() []git.Worktree {
	return []git.Worktree{
		{Path: "/workspace", Branch: "main", Main: true},
		{Path: "/workspace/wt/topic", Branch: "topic"},
	}
}

func TestGitCreateBranchDialogRunsSwitchC(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git branch"); err != nil {
		t.Fatalf("branch trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("new branch"); !ok {
		t.Fatalf("new branch action missing from the popup: %v", tt.Texts())
	}
	if err := tt.Click("new branch"); err != nil {
		t.Fatalf("new branch action: %v", err)
	}
	tt.Frame()
	if !a.git.branchCreateOpen {
		t.Fatal("the new branch dialog did not open")
	}
	if _, ok := tt.Find("git branch create dialog"); !ok {
		t.Fatalf("dialog missing: %v", tt.Texts())
	}

	// A blank name never starts a write.
	a.git.branchCreateName = "   "
	tt.Frame()
	_ = tt.Click("confirm git branch create")
	if exec.writeCount() != 0 || a.git.write.busy {
		t.Fatal("a blank name started a branch create")
	}

	a.git.branchCreateName = "  feat/relay-go  "
	tt.Frame()
	seq := a.git.seq
	if err := tt.Click("confirm git branch create"); err != nil {
		t.Fatalf("confirm create: %v", err)
	}
	if !a.git.write.busy {
		t.Fatal("the create did not mark the write busy")
	}
	spec := exec.wait(t, "switch -c")
	gitAssertWriteArgv(t, spec, gitWriteArgv("switch", "-c", "feat/relay-go")...)
	if spec.On != "box" || spec.Cwd != "/workspace" {
		t.Errorf("create ran on %q in %q, want the panel's current target", spec.On, spec.Cwd)
	}

	gitNextPosted(t, posted)()
	if a.git.branchCreateOpen || a.git.branchCreateErr != "" {
		t.Errorf("dialog open = %v err = %q after success", a.git.branchCreateOpen, a.git.branchCreateErr)
	}
	if a.git.seq == seq {
		t.Error("the create did not reload the panel")
	}
	if a.git.write.busy {
		t.Error("busy stayed true after the create")
	}
}

func TestGitCreateBranchFailureStaysInDialog(t *testing.T) {
	const stderr = "fatal: a branch named 'feat/x' already exists\n"
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	exec.setFail("switch -c", stderr)
	a.openGitBranchCreate()
	a.git.branchCreateName = "feat/x"
	a.submitGitBranchCreate()
	exec.wait(t, "switch -c")
	gitNextPosted(t, posted)()

	if !a.git.branchCreateOpen {
		t.Fatal("the dialog closed on a failed create")
	}
	if want := strings.TrimRight(stderr, "\n"); a.git.branchCreateErr != want {
		t.Errorf("dialog error = %q, want git's stderr %q", a.git.branchCreateErr, want)
	}
	if a.git.write.err != "" {
		t.Errorf("notice error = %q, want the dialog to own the failure", a.git.write.err)
	}

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git branch create dialog"); !ok {
		t.Fatalf("dialog missing after the failure: %v", tt.Texts())
	}
	if !tt.HasText("fatal: a branch named 'feat/x' already exists") {
		t.Errorf("git's stderr is not inside the dialog: %v", tt.Texts())
	}
}

func TestGitDeleteBranchConfirmsAndRunsD(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = []git.Worktree{{Path: "/workspace", Branch: "main", Main: true}}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git branch"); err != nil {
		t.Fatalf("branch trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("delete branch main"); ok {
		t.Error("the current branch offered a delete glyph")
	}
	if _, ok := tt.Find("delete branch topic"); !ok {
		t.Fatalf("delete glyph missing for a non-current branch: %v", tt.Texts())
	}
	if err := tt.Click("delete branch topic"); err != nil {
		t.Fatalf("delete glyph: %v", err)
	}
	tt.Frame()
	if !a.git.branchDeleteOpen || a.git.branchDeleteName != "topic" {
		t.Fatalf("confirm = %v name = %q", a.git.branchDeleteOpen, a.git.branchDeleteName)
	}
	if _, ok := tt.Find("git branch delete confirm"); !ok {
		t.Fatalf("delete confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("topic") {
		t.Errorf("the confirmation does not name the branch: %v", tt.Texts())
	}

	if err := tt.Click("confirm delete branch"); err != nil {
		t.Fatalf("confirm delete: %v", err)
	}
	spec := exec.wait(t, "branch -d")
	gitAssertWriteArgv(t, spec, gitWriteArgv("branch", "-d", "topic")...)
	gitNextPosted(t, posted)()
	if a.git.branchDeleteOpen || a.git.branchDeleteName != "" {
		t.Errorf("dialog open = %v name = %q after success",
			a.git.branchDeleteOpen, a.git.branchDeleteName)
	}
}

func TestGitDeleteBranchRefusalThenForce(t *testing.T) {
	const stderr = "error: the branch 'topic' is not fully merged\n"
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = []git.Worktree{{Path: "/workspace", Branch: "main", Main: true}}
	exec.setFail("branch -d", stderr)
	a.requestGitBranchDelete("topic")
	a.confirmGitBranchDelete(false)
	exec.wait(t, "branch -d")
	gitNextPosted(t, posted)()

	if !a.git.branchDeleteOpen || a.git.branchDeleteErr != strings.TrimRight(stderr, "\n") {
		t.Fatalf("after refusal open = %v err = %q", a.git.branchDeleteOpen, a.git.branchDeleteErr)
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if !tt.HasText("not fully merged") {
		t.Errorf("git's refusal is not inside the dialog: %v", tt.Texts())
	}
	if _, ok := tt.Find("force delete branch"); !ok {
		t.Fatalf("the refused branch offers no forced delete: %v", tt.Texts())
	}

	if err := tt.Click("force delete branch"); err != nil {
		t.Fatalf("force delete action: %v", err)
	}
	tt.Frame()
	if !a.git.branchDeleteForce {
		t.Fatal("the forced question did not open")
	}
	if !tt.HasText("未合并的提交会丢失") {
		t.Errorf("the forced question does not warn: %v", tt.Texts())
	}
	if err := tt.Click("confirm force delete branch"); err != nil {
		t.Fatalf("confirm force delete: %v", err)
	}
	spec := exec.wait(t, "branch -D")
	gitAssertWriteArgv(t, spec, gitWriteArgv("branch", "-D", "topic")...)
	gitNextPosted(t, posted)()
	if a.git.branchDeleteOpen || a.git.branchDeleteForce {
		t.Errorf("dialog open = %v force = %v after the forced delete",
			a.git.branchDeleteOpen, a.git.branchDeleteForce)
	}
}

func TestGitBranchCheckedOutElsewhereCannotBeDeleted(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = gitManageWorktrees()
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("git branch"); err != nil {
		t.Fatalf("branch trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("delete branch topic"); !ok {
		t.Fatalf("checked-out branch glyph missing: %v", tt.Texts())
	}
	// The glyph is disabled, and the request behind it refuses too.
	a.requestGitBranchDelete("topic")
	if a.git.branchDeleteOpen {
		t.Fatal("a branch checked out in a worktree was offered for deletion")
	}
	if err := tt.Click("delete branch topic"); err == nil {
		tt.Frame()
	}
	if a.git.branchDeleteOpen || exec.writeCount() != 0 {
		t.Fatalf("a checked-out branch started a delete: open=%v writes=%d",
			a.git.branchDeleteOpen, exec.writeCount())
	}

	// A refusal about the checkout never offers the forced delete, which
	// could not remove the branch either.
	const stderr = "error: cannot delete branch 'topic' checked out at '/workspace/wt/topic'\n"
	exec.setFail("branch -d", stderr)
	a.git.branchDeleteOpen = true
	a.git.branchDeleteName = "topic"
	a.confirmGitBranchDelete(false)
	exec.wait(t, "branch -d")
	gitNextPosted(t, posted)()
	if !a.git.branchDeleteNoForce {
		t.Fatal("a checked-out-elsewhere refusal did not suppress force")
	}
	tt.Frame()
	if _, ok := tt.Find("force delete branch"); ok {
		t.Errorf("a checked-out-elsewhere refusal offered force: %v", tt.Texts())
	}
	if _, ok := tt.Find("confirm force delete branch"); ok {
		t.Errorf("a checked-out-elsewhere refusal offered the forced question: %v", tt.Texts())
	}
}

func TestGitWorktreePathDerivation(t *testing.T) {
	cases := []struct{ base, branch, want string }{
		{"/Users/me/jijm", "feat/x", "/Users/me/jijm-feat-x"},
		{"/src/repo", "topic", "/src/repo-topic"},
		{"/src/repo/", "feat/a/b", "/src/repo-feat-a-b"},
		{"/src/repo", "", ""},
		{"", "topic", ""},
	}
	for _, tc := range cases {
		if got := gitWorktreePathFor(tc.base, tc.branch); got != tc.want {
			t.Errorf("gitWorktreePathFor(%q, %q) = %q, want %q",
				tc.base, tc.branch, got, tc.want)
		}
	}
}

func TestGitWorktreeCreateWithExistingBranch(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = []git.Worktree{{Path: "/workspace", Branch: "main", Main: true}}
	a.git.selectedPath = "src/routes.go"
	a.openGitWorktreeCreate()
	a.git.worktreeCreateChoice = "topic"

	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if !tt.HasText("/workspace-topic") {
		t.Fatalf("the derived path is not shown: %v", tt.Texts())
	}
	if err := tt.Click("confirm git worktree create"); err != nil {
		t.Fatalf("confirm worktree create: %v", err)
	}
	spec := exec.wait(t, "worktree add")
	gitAssertWriteArgv(t, spec, gitWriteArgv("worktree", "add", "/workspace-topic", "topic")...)
	if strings.Contains(strings.Join(spec.Argv, " "), " -b ") {
		t.Errorf("an existing branch used -b: %q", spec.Argv)
	}
	gitNextPosted(t, posted)()

	if a.git.worktreeCreateOpen {
		t.Error("the dialog stayed open after the worktree was added")
	}
	if a.git.selectedPath != "" || a.git.selectedCommit.Hash != "" || a.git.sections != nil {
		t.Errorf("selection survived the switch: %q", a.git.selectedPath)
	}
	target, ok := a.gitTarget()
	if !ok || target.cwd != "/workspace-topic" {
		t.Errorf("target = %+v ok = %v, want the new worktree", target, ok)
	}
}

func TestGitWorktreeCreateWithNewBranch(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = []git.Worktree{{Path: "/workspace", Branch: "main", Main: true}}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("worktree"); err != nil {
		t.Fatalf("worktree trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("new worktree"); !ok {
		t.Fatalf("new worktree action missing from the popup: %v", tt.Texts())
	}
	if err := tt.Click("new worktree"); err != nil {
		t.Fatalf("new worktree action: %v", err)
	}
	tt.Frame()
	if !a.git.worktreeCreateOpen {
		t.Fatal("the new worktree dialog did not open")
	}
	if _, ok := tt.Find("git worktree create dialog"); !ok {
		t.Fatalf("dialog missing: %v", tt.Texts())
	}
	if a.git.worktreeCreateChoice != gitNewBranchChoice {
		t.Fatalf("default choice = %q, want a new branch", a.git.worktreeCreateChoice)
	}
	a.git.worktreeCreateName = "feat/x"

	tt.Frame()
	if !tt.HasText("/workspace-feat-x") {
		t.Fatalf("the derived path for feat/x is not shown: %v", tt.Texts())
	}
	if err := tt.Click("confirm git worktree create"); err != nil {
		t.Fatalf("confirm worktree create: %v", err)
	}
	spec := exec.wait(t, "worktree add")
	gitAssertWriteArgv(t, spec,
		gitWriteArgv("worktree", "add", "-b", "feat/x", "/workspace-feat-x")...)
	gitNextPosted(t, posted)()

	target, ok := a.gitTarget()
	if !ok || target.cwd != "/workspace-feat-x" {
		t.Errorf("target = %+v ok = %v, want the new worktree", target, ok)
	}
}

func TestGitWorktreeCreateBranchPickerSkipsCheckedOut(t *testing.T) {
	a, _, _ := gitManageFixture(t)
	a.git.data.Branches = []git.Branch{
		{Name: "main", Current: true},
		{Name: "topic"},
		{Name: "free"},
	}
	a.git.data.Worktrees = []git.Worktree{
		{Path: "/workspace", Branch: "main", Main: true},
		{Path: "/workspace/wt/topic", Branch: "topic"},
	}
	a.openGitWorktreeCreate()
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("worktree branch"); err != nil {
		t.Fatalf("branch picker: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("worktree branch option new"); !ok {
		t.Fatalf("new-branch option missing: %v", tt.Texts())
	}
	if _, ok := tt.Find("worktree branch option free"); !ok {
		t.Fatalf("free branch option missing: %v", tt.Texts())
	}
	for _, taken := range []string{"main", "topic"} {
		if _, ok := tt.Find("worktree branch option " + taken); ok {
			t.Errorf("a branch checked out in a worktree is offered: %s", taken)
		}
	}
	if err := tt.Click("worktree branch option free"); err != nil {
		t.Fatalf("choose existing branch: %v", err)
	}
	tt.Frame()
	if a.git.worktreeCreateChoice != "free" {
		t.Errorf("choice = %q, want free", a.git.worktreeCreateChoice)
	}
	if _, ok := tt.Find("worktree branch name field"); ok {
		t.Error("an existing branch still shows the new-name field")
	}
	if !a.git.worktreeCreateOpen {
		t.Error("choosing a branch closed the dialog")
	}
}

func TestGitWorktreeCreateFailureStaysInDialog(t *testing.T) {
	const stderr = "fatal: '/workspace-topic' already exists\n"
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = []git.Worktree{{Path: "/workspace", Branch: "main", Main: true}}
	exec.setFail("worktree add", stderr)
	a.openGitWorktreeCreate()
	a.git.worktreeCreateChoice = "topic"
	a.submitGitWorktreeCreate()
	exec.wait(t, "worktree add")
	gitNextPosted(t, posted)()

	if !a.git.worktreeCreateOpen {
		t.Fatal("the dialog closed on a failed worktree create")
	}
	if want := strings.TrimRight(stderr, "\n"); a.git.worktreeCreateErr != want {
		t.Errorf("dialog error = %q, want git's stderr %q", a.git.worktreeCreateErr, want)
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if _, ok := tt.Find("git worktree create dialog"); !ok {
		t.Fatalf("dialog missing after the failure: %v", tt.Texts())
	}
	if !tt.HasText("fatal: '/workspace-topic' already exists") {
		t.Errorf("git's stderr is not inside the dialog: %v", tt.Texts())
	}
}

func TestGitWorktreeRemoveConfirmsAndRunsRemove(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Worktrees = gitManageWorktrees()
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("worktree"); err != nil {
		t.Fatalf("worktree trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("remove worktree /workspace"); ok {
		t.Error("the main worktree offered a remove glyph")
	}
	if _, ok := tt.Find("remove worktree /workspace/wt/topic"); !ok {
		t.Fatalf("remove glyph missing for a linked worktree: %v", tt.Texts())
	}
	if err := tt.Click("remove worktree /workspace/wt/topic"); err != nil {
		t.Fatalf("remove glyph: %v", err)
	}
	tt.Frame()
	if !a.git.worktreeRemoveOpen || a.git.worktreeRemovePath != "/workspace/wt/topic" {
		t.Fatalf("confirm = %v path = %q", a.git.worktreeRemoveOpen, a.git.worktreeRemovePath)
	}
	if _, ok := tt.Find("git worktree remove confirm"); !ok {
		t.Fatalf("remove confirmation missing: %v", tt.Texts())
	}
	if !tt.HasText("topic") || !tt.HasText("/workspace/wt/topic") {
		t.Errorf("the confirmation does not name the worktree and path: %v", tt.Texts())
	}

	if err := tt.Click("confirm remove worktree"); err != nil {
		t.Fatalf("confirm remove: %v", err)
	}
	spec := exec.wait(t, "worktree remove")
	gitAssertWriteArgv(t, spec,
		gitWriteArgv("worktree", "remove", "/workspace/wt/topic")...)
	gitNextPosted(t, posted)()
	if a.git.worktreeRemoveOpen {
		t.Error("the dialog stayed open after the removal")
	}
}

func TestGitWorktreeRemoveRefusalThenForce(t *testing.T) {
	const stderr = "fatal: '/workspace/wt/topic' contains modified or untracked files, use --force to delete it\n"
	a, exec, posted := gitManageFixture(t)
	a.git.data.Worktrees = gitManageWorktrees()
	exec.setFail("worktree remove", stderr)
	a.requestGitWorktreeRemove("/workspace/wt/topic")
	a.confirmGitWorktreeRemove(false)
	exec.wait(t, "worktree remove")
	gitNextPosted(t, posted)()

	if !a.git.worktreeRemoveOpen || a.git.worktreeRemoveErr != strings.TrimRight(stderr, "\n") {
		t.Fatalf("after refusal open = %v err = %q",
			a.git.worktreeRemoveOpen, a.git.worktreeRemoveErr)
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if !tt.HasText("modified or untracked files") {
		t.Errorf("git's refusal is not inside the dialog: %v", tt.Texts())
	}
	if _, ok := tt.Find("force remove worktree"); !ok {
		t.Fatalf("the refused removal offers no forced action: %v", tt.Texts())
	}
	if err := tt.Click("force remove worktree"); err != nil {
		t.Fatalf("force remove action: %v", err)
	}
	tt.Frame()
	if !a.git.worktreeRemoveForce {
		t.Fatal("the forced question did not open")
	}
	if !tt.HasText("未提交的改动会丢失") {
		t.Errorf("the forced question does not warn: %v", tt.Texts())
	}
	if err := tt.Click("confirm force remove worktree"); err != nil {
		t.Fatalf("confirm force remove: %v", err)
	}
	spec := exec.wait(t, "worktree remove --force")
	gitAssertWriteArgv(t, spec,
		gitWriteArgv("worktree", "remove", "--force", "/workspace/wt/topic")...)
	gitNextPosted(t, posted)()
	if a.git.worktreeRemoveOpen || a.git.worktreeRemoveForce {
		t.Errorf("dialog open = %v force = %v after the forced removal",
			a.git.worktreeRemoveOpen, a.git.worktreeRemoveForce)
	}
}

func TestGitWorktreeRemoveNeverOfferedForMainOrCurrent(t *testing.T) {
	a, exec, _ := gitManageFixture(t)
	a.git.data.Worktrees = []git.Worktree{
		{Path: "/workspace", Branch: "main", Main: true},
		{Path: "/workspace/wt/current", Branch: "feature"},
		{Path: "/workspace/wt/other", Branch: "other"},
	}
	// The panel lives in the linked worktree: it is current, not a removal.
	a.git.req.cwd = "/workspace/wt/current"
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	if err := tt.Click("worktree"); err != nil {
		t.Fatalf("worktree trigger: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("remove worktree /workspace"); ok {
		t.Error("the main worktree offered a remove glyph")
	}
	if _, ok := tt.Find("remove worktree /workspace/wt/current"); ok {
		t.Error("the current worktree offered a remove glyph")
	}
	if _, ok := tt.Find("remove worktree /workspace/wt/other"); !ok {
		t.Fatalf("the other worktree has no remove glyph: %v", tt.Texts())
	}
	a.requestGitWorktreeRemove("/workspace")
	a.requestGitWorktreeRemove("/workspace/wt/current")
	if a.git.worktreeRemoveOpen {
		t.Fatal("the main or current worktree was offered for removal")
	}
	a.requestGitWorktreeRemove("/workspace/wt/other")
	if !a.git.worktreeRemoveOpen {
		t.Fatal("a removable worktree was refused")
	}
	if exec.writeCount() != 0 {
		t.Errorf("requesting a removal wrote %d times", exec.writeCount())
	}
}

func TestGitManageBusyGuardDropsOverlappingActions(t *testing.T) {
	a, exec, posted := gitManageFixture(t)
	a.git.data.Branches = gitManageBranches()
	a.git.data.Worktrees = gitManageWorktrees()

	a.openGitBranchCreate()
	a.git.branchCreateName = "first"
	a.submitGitBranchCreate()
	exec.wait(t, "switch -c")
	if !a.git.write.busy {
		t.Fatal("the first write did not mark the write busy")
	}

	a.git.branchCreateOpen = false
	a.openGitBranchCreate()
	if a.git.branchCreateOpen {
		t.Error("a second branch dialog opened during a write")
	}
	a.git.branchCreateOpen = true
	a.git.branchCreateName = "second"
	a.submitGitBranchCreate()
	a.requestGitBranchDelete("topic")
	a.openGitWorktreeCreate()
	a.requestGitWorktreeRemove("/workspace/wt/topic")
	if a.git.branchDeleteOpen || a.git.worktreeCreateOpen || a.git.worktreeRemoveOpen {
		t.Errorf("a dialog opened while a write ran: delete=%v create=%v remove=%v",
			a.git.branchDeleteOpen, a.git.worktreeCreateOpen, a.git.worktreeRemoveOpen)
	}
	if got := exec.writeCount(); got != 1 {
		t.Fatalf("writes while busy = %d, want 1", got)
	}

	gitNextPosted(t, posted)()
	if a.git.write.busy {
		t.Fatal("busy stayed true after the first write")
	}

	// A branch switch blocks the manage actions in the other direction.
	a.git.branchSwitching = true
	a.openGitBranchCreate()
	a.requestGitBranchDelete("topic")
	a.openGitWorktreeCreate()
	a.requestGitWorktreeRemove("/workspace/wt/topic")
	if a.git.branchCreateOpen || a.git.branchDeleteOpen ||
		a.git.worktreeCreateOpen || a.git.worktreeRemoveOpen {
		t.Error("a manage action opened during a branch switch")
	}
}
