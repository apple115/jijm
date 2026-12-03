package app

import (
	"context"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/host"
)

type whiteboardTestGit struct {
	host.Git
	status      host.StatusResult
	statusErr   error
	commitDiffs map[string]host.DiffResult
	fileDiffs   map[string]host.FileDiffResult
}

func (g *whiteboardTestGit) Status(context.Context, host.ProjectRef, string, int) (host.StatusResult, error) {
	return g.status, g.statusErr
}

func (g *whiteboardTestGit) Worktrees(context.Context, host.ProjectRef, string) (host.WorktreesResult, error) {
	return host.WorktreesResult{}, nil
}

func (g *whiteboardTestGit) Branches(context.Context, host.ProjectRef, string) (host.BranchesResult, error) {
	return host.BranchesResult{}, nil
}

func (g *whiteboardTestGit) CommitDiff(_ context.Context, _ host.ProjectRef, _, hash string, _ int) (host.DiffResult, error) {
	return g.commitDiffs[hash], nil
}

func (g *whiteboardTestGit) FileDiff(_ context.Context, _ host.ProjectRef, _ string, entry host.Entry, _ int) (host.FileDiffResult, error) {
	return g.fileDiffs[entry.Path], nil
}

type whiteboardTestFiles struct {
	host.Files
	reads map[string]host.FilesReadResult
	err   error
}

func (f *whiteboardTestFiles) Read(_ context.Context, _ host.ProjectRef, path string) (host.FilesReadResult, error) {
	if f.err != nil {
		return host.FilesReadResult{}, f.err
	}
	return f.reads[path], nil
}

type whiteboardTestFilesRPC struct{}

func (whiteboardTestFilesRPC) Exec(context.Context, hc.ExecSpec) (hc.ExecResult, error) {
	return hc.ExecResult{}, nil
}

func (whiteboardTestFilesRPC) FileRead(context.Context, string, string) (string, error) {
	return "", nil
}

func whiteboardAdapterFrame(t *testing.T, tools *whiteboardTools, tool whiteboardTool, width, height int) *ui.Tester {
	t.Helper()
	var layout whiteboardLayout
	if !layout.openTool(tool) {
		t.Fatalf("open layout tool %+v failed", tool)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		whiteboardView(c, &layout, whiteboardContent{
			Chat: func(c *ui.Context, _ string) {
				ui.Text(c, "主群消息")
			},
			Tool: func(c *ui.Context, tool whiteboardTool) {
				tools.view(c, tool)
			},
		})
	}, width, height)
	tt.Frame()
	return tt
}

func whiteboardGitFixture() (*whiteboardTestGit, whiteboardGitTarget) {
	g := &whiteboardTestGit{
		status: host.StatusResult{
			Branch: "main", Ahead: 1, Behind: 2,
			Entries: []host.Entry{{X: "M", Y: " ", Path: "a.go"}},
			Log: []host.CommitSummary{{
				Hash: "abcdef123456", Short: "abcdef1", Subject: "fix socket version",
				Author: "jx", TimeMS: 1_700_000_000_000,
			}},
		},
		commitDiffs: map[string]host.DiffResult{
			"abcdef123456": {Text: appDiffPatch},
		},
		fileDiffs: map[string]host.FileDiffResult{
			"a.go": {Path: "a.go", Work: host.Text{Text: appDiffPatch}},
		},
	}
	target, _ := newWhiteboardGitTarget(g, host.ProjectRef{Cwd: "/repo"}, "", "/repo", "")
	return g, target
}

func TestWhiteboardGitToolLoadsHistoryAndDiff(t *testing.T) {
	_, target := whiteboardGitFixture()
	var tools whiteboardTools
	tool, ok := tools.openGit(target)
	if !ok {
		t.Fatal("open git tool failed")
	}
	if tool.Kind != whiteboardToolGit || tool.Target != target.identity() || tool.Title != "/repo" {
		t.Fatalf("git tool = %+v", tool)
	}
	state := tools.git[tool.Target]
	if state == nil {
		t.Fatal("git state missing")
	}
	if state.loading || state.branch != "main" || state.ahead != 1 || state.behind != 2 {
		t.Fatalf("git status = %+v", state)
	}
	if len(state.commits) != 1 || len(state.entries) != 1 {
		t.Fatalf("git rows: commits=%d entries=%d", len(state.commits), len(state.entries))
	}
	if state.selectedCommit != "abcdef123456" || state.selectedEntry != "" {
		t.Fatalf("initial selection commit=%q entry=%q", state.selectedCommit, state.selectedEntry)
	}
	if len(state.sections) == 0 || state.sections[0].state == nil {
		t.Fatalf("commit diff sections = %+v", state.sections)
	}

	tt := whiteboardAdapterFrame(t, &tools, tool, 900, 800)
	for _, want := range []string{"/git-history", "/repo", "历史", "改动", "main", "fix socket version"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}

	state.selectEntry("a.go")
	if state.selectedEntry != "a.go" || state.selectedCommit != "" {
		t.Fatalf("file selection commit=%q entry=%q", state.selectedCommit, state.selectedEntry)
	}
	if len(state.sections) == 0 || state.sections[0].state == nil {
		t.Fatalf("file diff sections = %+v", state.sections)
	}
	tt.Frame()
	if !tt.HasText("a.go") {
		t.Fatalf("missing change row: %q", tt.Texts())
	}
}

func TestWhiteboardGitToolShowsReadFailure(t *testing.T) {
	g := &whiteboardTestGit{statusErr: context.DeadlineExceeded}
	target, _ := newWhiteboardGitTarget(g, host.ProjectRef{Cwd: "/repo"}, "", "/repo", "")
	var tools whiteboardTools
	tool, _ := tools.openGit(target)
	state := tools.git[tool.Target]
	if state.err == "" {
		t.Fatal("git error not recorded")
	}
	tt := whiteboardAdapterFrame(t, &tools, tool, 900, 800)
	if !tt.HasText(context.DeadlineExceeded.Error()) {
		t.Fatalf("missing git error: %q", tt.Texts())
	}
}

func TestWhiteboardFilesToolReadsPathLine(t *testing.T) {
	files := &whiteboardTestFiles{reads: map[string]host.FilesReadResult{
		"dir/a.go": {Text: "one\ntwo\nthree\n", Size: 14},
	}}
	target, ok := whiteboardFilesTargetFromInput(files, host.ProjectRef{Cwd: "/repo"}, "", "/repo", "dir/a.go:2")
	if !ok {
		t.Fatal("resolve files target failed")
	}
	if target.Path != "/repo/dir/a.go" || target.Rel != "dir/a.go" || target.Line != 2 {
		t.Fatalf("files target = %+v", target)
	}
	var tools whiteboardTools
	tool, ok := tools.openFiles(target)
	if !ok {
		t.Fatal("open files tool failed")
	}
	state := tools.files[tool.Target]
	if state == nil || state.data.text != "one\ntwo\nthree\n" || state.loading {
		t.Fatalf("files state = %+v", state)
	}
	tt := whiteboardAdapterFrame(t, &tools, tool, 900, 800)
	if !tt.HasText("只读") {
		t.Fatalf("missing read-only marker: %q", tt.Texts())
	}
	for _, want := range []string{"/files", "/repo/dir/a.go:2"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}
	if state.editor.state == nil || !strings.Contains(state.editor.state.Buffer.String(), "two") {
		t.Fatalf("editor buffer missing: %+v", state.editor.state)
	}
	if state.jumpLine != 0 {
		t.Fatalf("line jump not consumed: %d", state.jumpLine)
	}

	nextTarget, ok := whiteboardFilesTargetFromInput(files, host.ProjectRef{Cwd: "/repo"}, "", "/repo", "dir/a.go:3")
	if !ok {
		t.Fatal("resolve next line failed")
	}
	nextTool, ok := tools.openFiles(nextTarget)
	if !ok || nextTool.Target != tool.Target {
		t.Fatalf("same file at another line changed identity: %+v", nextTool)
	}
	if state.target.Line != 3 || state.jumpLine != 3 {
		t.Fatalf("line target not updated: %+v", state.target)
	}
}

func TestWhiteboardFilesTargetRefusesOutsideRoot(t *testing.T) {
	files := &whiteboardTestFiles{}
	if _, ok := newWhiteboardFilesTarget(files, host.ProjectRef{Cwd: "/repo"}, "", "/repo", "../secret", 1); ok {
		t.Fatal("outside-root path accepted")
	}
	path, line := splitWhiteboardPathLine("dir/a.go:42")
	if path != "dir/a.go" || line != 42 {
		t.Fatalf("path:line = %q, %d", path, line)
	}
	path, line = splitWhiteboardPathLine("dir/a.go")
	if path != "dir/a.go" || line != 0 {
		t.Fatalf("plain path = %q, %d", path, line)
	}
}

func TestWhiteboardTerminalToolEmbedsCapturedScreen(t *testing.T) {
	item := &terminalItem{
		name: "我的终端", hcName: "shell-1", host: "box",
		phase: shellLive, screen: newFakeTermScreen(),
	}
	target, ok := newWhiteboardTerminalTarget(item)
	if !ok {
		t.Fatal("terminal target failed")
	}
	var full *terminalItem
	tools := newWhiteboardTools(whiteboardToolRuntime{Terminal: whiteboardTerminalRuntime{
		FullView: func(item *terminalItem) { full = item },
	}})
	tool, ok := tools.openTerminal(target)
	if !ok {
		t.Fatal("open terminal tool failed")
	}
	if tool.Kind != whiteboardToolTerminal || tool.Target != target.Identity {
		t.Fatalf("terminal tool = %+v", tool)
	}
	tt := whiteboardAdapterFrame(t, &tools, tool, 900, 800)
	if !tt.HasText("fake terminal") {
		t.Fatalf("terminal screen missing: %q", tt.Texts())
	}
	for _, want := range []string{"/term", "我的终端 · box", "完整页"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q: %q", want, tt.Texts())
		}
	}
	if full != nil {
		t.Fatal("full view action ran without a click")
	}

	item.name = "renamed"
	state := tools.term[tool.Target]
	if state == nil || state.target.Item != item || tool.Target != target.Identity {
		t.Fatalf("terminal target changed: %+v", state)
	}
	tools.close(tool)
	if tools.term[tool.Target] != nil {
		t.Fatal("terminal state not closed")
	}
	if item.screen.(*fakeTermScreen).isClosed() {
		t.Fatal("closing the card ended the terminal screen")
	}
}

func TestWhiteboardResolversCaptureSelectionAtOpen(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{
		{ID: "p1", Name: "one", Path: "/repo-a"},
		{ID: "p2", Name: "two", Path: "/repo-b"},
	}
	a.projectsLoaded = true
	a.selectedProjectID = "p1"
	a.execOverride = &fakeExecClient{}
	a.files.rpc = whiteboardTestFilesRPC{}

	gitTarget, ok := a.resolveWhiteboardGitTarget()
	if !ok || gitTarget.Cwd != "/repo-a" {
		t.Fatalf("git target = %+v, ok=%v", gitTarget, ok)
	}
	filesTarget, ok := a.resolveWhiteboardFilesTarget("dir/a.go:2")
	if !ok || filesTarget.Root != "/repo-a" || filesTarget.Rel != "dir/a.go" {
		t.Fatalf("files target = %+v, ok=%v", filesTarget, ok)
	}

	a.selectedProjectID = "p2"
	if gitTarget.Cwd != "/repo-a" || filesTarget.Root != "/repo-a" {
		t.Fatalf("captured targets moved: git=%q files=%q", gitTarget.Cwd, filesTarget.Root)
	}
	nextGit, ok := a.resolveWhiteboardGitTarget()
	if !ok || nextGit.Cwd != "/repo-b" {
		t.Fatalf("next git target = %+v, ok=%v", nextGit, ok)
	}
	nextFiles, ok := a.resolveWhiteboardFilesTarget("dir/a.go:2")
	if !ok || nextFiles.Root != "/repo-b" {
		t.Fatalf("next files target = %+v, ok=%v", nextFiles, ok)
	}

	terminal := &terminalItem{
		name: "shell", hcName: "shell-1", phase: shellLive,
		conn: newFakeTermConn("machine-a/shell", 80, 24),
	}
	a.terminals.items = []*terminalItem{terminal}
	a.terminals.selected = terminal
	terminalTarget, ok := a.resolveWhiteboardTerminalTarget()
	if !ok || terminalTarget.Item != terminal {
		t.Fatalf("terminal target = %+v, ok=%v", terminalTarget, ok)
	}
	a.terminals.selected = nil
	again, ok := a.resolveWhiteboardTerminalTarget()
	if !ok || again.Item != terminal || a.terminals.selected != terminal {
		t.Fatalf("reused terminal target = %+v, ok=%v", again, ok)
	}
	a.terminals.selected = nil
	if terminalTarget.Item != terminal {
		t.Fatal("captured terminal target changed")
	}
}

func TestWhiteboardToolsKeepTargetsByOpenIdentity(t *testing.T) {
	_, first := whiteboardGitFixture()
	secondGit, second := whiteboardGitFixture()
	secondGit.status.Branch = "dev"
	second.Cwd = "/other"
	secondHost, ok := newWhiteboardGitTarget(secondGit, host.ProjectRef{Cwd: "/other"}, "", "/other", "")
	if !ok {
		t.Fatal("second git target failed")
	}
	var tools whiteboardTools
	firstTool, _ := tools.openGit(first)
	secondTool, _ := tools.openGit(secondHost)
	if firstTool.Target == secondTool.Target {
		t.Fatalf("distinct git targets share identity %q", firstTool.Target)
	}
	if got := tools.git[firstTool.Target].target.Cwd; got != "/repo" {
		t.Fatalf("first target retargeted to %q", got)
	}
	if got := tools.git[secondTool.Target].target.Cwd; got != "/other" {
		t.Fatalf("second target = %q", got)
	}
	tools.close(firstTool)
	if tools.git[firstTool.Target] != nil || tools.git[secondTool.Target] == nil {
		t.Fatal("closing one git tool disturbed another")
	}
}
