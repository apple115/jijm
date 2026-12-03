package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/maingroup"
)

const whiteboardShotGo = `package host

// HandshakeVersion checks the socket version before the GUI trusts a host.
func (c *Client) HandshakeVersion(ctx context.Context) (int, error) {
	if c == nil || c.conn == nil {
		return 0, ErrNoConnection
	}
	var hello Hello
	if err := c.conn.ReadJSON(ctx, &hello); err != nil {
		return 0, err
	}
	if hello.Version != ExpectedHostVersion {
		_ = c.Close()
		return hello.Version, ErrVersionMismatch
	}
	return hello.Version, nil
}
`

const whiteboardShotPatch = `diff --git a/internal/host/socket.go b/internal/host/socket.go
--- a/internal/host/socket.go
+++ b/internal/host/socket.go
@@ -140,9 +140,14 @@ func connect(sock string) (*Client, error) {
 	if client, err := dialSocket(sock); err == nil {
-		return client, nil
+		ver, err := client.HandshakeVersion(ctx)
+		if err == nil && ver == ExpectedHostVersion {
+			return client, nil
+		}
+		_ = client.Close()
 	}
 	return nil, ErrNoSocket
 }
`

type whiteboardShotScreen struct{}

func (whiteboardShotScreen) Resize(int, int)       {}
func (whiteboardShotScreen) Size() (int, int)      { return 100, 30 }
func (whiteboardShotScreen) Text() string          { return "shot terminal" }
func (whiteboardShotScreen) Done() <-chan struct{} { return nil }
func (whiteboardShotScreen) Close() error          { return nil }
func (whiteboardShotScreen) View(c *ui.Context) ui.Element {
	lines := []string{
		"$ go test ./internal/host/...",
		"ok  \tgithub.com/jijm/host/internal/host\t0.412s",
		"$ git status --short",
		" M internal/host/socket.go",
		"$",
	}
	col := ui.Column(c).Fill().Background(ui.Hex("#1b1b1f")).Padding(10, 12).Gap(3)
	col.Children(func() {
		for _, line := range lines {
			ui.Text(c, line).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(ui.Hex("#d4d4d8")).SingleLine()
		}
	})
	return col
}

func whiteboardShotFixture(t *testing.T) *App {
	t.Helper()
	a := whiteboardTestApp(t)
	a.post = func(fn func()) { fn() }
	aChat := newChatState("发布说明", "p1")
	aChat.meta.Role = ChatRoleWork
	a.chats = append(a.chats, aChat)
	installWhiteboardFeed(t, a, "p1", []maingroup.Item{
		{ID: "m1", Kind: maingroup.ItemKindUser,
			Text:   "@jijm-host 把启动时 socket 版本校验补上，跑完把结果发群里。",
			Target: maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"},
			Time:   time.Unix(1_700_000_400, 0), State: maingroup.StateDone},
		{ID: "reply-m1", Kind: maingroup.ItemKindReply,
			Text:    "启动时会校验 socket 握手版本，版本不匹配时由 launchd 拉起当前版本。12 项测试全部通过。",
			ReplyTo: "m1", ChatID: aChat.meta.ID, ChatTitle: "发布说明",
			RowID: "row-a", State: maingroup.StateDone, Time: time.Unix(1_700_000_500, 0)},
		{ID: "m2", Kind: maingroup.ItemKindUser, Text: "移动端详情页适配也一起看一下。",
			Target: maingroup.Target{ProjectID: "p1", BotID: "p1", BotName: "jijm-host", ProjectName: "jijm"},
			Time:   time.Unix(1_700_000_600, 0), State: maingroup.StateRunning},
	})
	return a
}

func whiteboardWaitTool(t *testing.T, a *App, kind whiteboardToolKind) {
	t.Helper()
	tool, ok := whiteboardHasTool(a, kind)
	if !ok {
		t.Fatalf("%v tool missing", kind)
	}
	state := wbState(a)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		switch kind {
		case whiteboardToolGit:
			entry := state.tools.git[tool.Target]
			if entry != nil && !entry.loading && !entry.diffLoading && len(entry.sections) > 0 {
				return
			}
		case whiteboardToolFiles:
			entry := state.tools.files[tool.Target]
			if entry != nil && !entry.loading && entry.data.text != "" {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("%v tool did not finish loading", kind)
}

func whiteboardShot(t *testing.T, a *App, width, height int, name string) {
	t.Helper()
	tt := ui.NewTester(a.View, width, height)
	tt.Frame()
	if name == "wide-git" {
		tt.Frame()
	}
	dir := filepath.Join("..", "..", ".cache", "whiteboard-desktop-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".png")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, tt.Image()); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", path)
}

func TestWhiteboardVisualEvidence(t *testing.T) {
	a := whiteboardShotFixture(t)
	state := wbState(a)
	whiteboardShot(t, a, 1512, 960, "idle-group")
	gitHost := &whiteboardTestGit{
		status: host.StatusResult{
			Branch: "feat/socket-v2", Ahead: 1,
			Entries: []host.Entry{{X: "M", Y: " ", Path: "internal/host/socket.go"}},
			Log: []host.CommitSummary{
				{Hash: "f8a12c3f00", Short: "f8a12c3", Subject: "校验 host 握手版本", Author: "jx", TimeMS: 1_700_000_000_000},
				{Hash: "c90e11b000", Short: "c90e11b", Subject: "合并 socket 迁移分支", Author: "jx", TimeMS: 1_699_999_000_000},
				{Hash: "2f88c90000", Short: "2f88c90", Subject: "启动时恢复 host", Author: "jx", TimeMS: 1_699_998_000_000},
			},
		},
		commitDiffs: map[string]host.DiffResult{"f8a12c3f00": {Text: whiteboardShotPatch}},
		fileDiffs:   map[string]host.FileDiffResult{"internal/host/socket.go": {Path: "internal/host/socket.go", Work: host.Text{Text: whiteboardShotPatch}}},
	}
	gitTarget, _ := newWhiteboardGitTarget(gitHost, host.ProjectRef{ProjectID: "p1", Cwd: "/repo-a"}, "local", "/repo-a", "")
	gitTool, ok := state.tools.openGit(gitTarget)
	if !ok {
		t.Fatal("open git failed")
	}
	state.layout.openTool(gitTool)
	whiteboardWaitTool(t, a, whiteboardToolGit)
	whiteboardShot(t, a, 1512, 960, "wide-git")

	// The same project, narrow: Files is the single visible surface.
	filesHost := &whiteboardTestFiles{reads: map[string]host.FilesReadResult{
		"internal/host/socket.go": {
			Text: whiteboardShotGo, Size: int64(len(whiteboardShotGo)), Revision: "abc123",
		},
	}}
	filesTarget, ok := whiteboardFilesTargetFromInput(filesHost,
		host.ProjectRef{ProjectID: "p1", Cwd: "/repo-a"}, "local", "/repo-a",
		"internal/host/socket.go:13")
	if !ok {
		t.Fatal("files target failed")
	}
	filesTool, ok := state.tools.openFiles(filesTarget)
	if !ok {
		t.Fatal("open files failed")
	}
	state.layout.openTool(filesTool)
	whiteboardWaitTool(t, a, whiteboardToolFiles)
	whiteboardShot(t, a, 900, 760, "narrow-files")

	// A wide light-tool stack, for the terminal and Files labels.
	state.layout.closeTool(gitTool)
	state.tools.close(gitTool)
	term := &terminalItem{
		name: "jijm", hcName: "shell-shot", host: "box", projectID: "p1",
		cwd: "/repo-a", phase: shellLive, screen: whiteboardShotScreen{},
	}
	a.terminals.items = []*terminalItem{term}
	a.terminals.selected = term
	termTarget, ok := newWhiteboardTerminalTarget(term)
	if !ok {
		t.Fatal("terminal target failed")
	}
	termTool, ok := state.tools.openTerminal(termTarget)
	if !ok {
		t.Fatal("open terminal failed")
	}
	state.layout.openTool(termTool)
	whiteboardShot(t, a, 1512, 960, "wide-tools")
}
