package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

func TestWorkbenchVerifyShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the workbench verify screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "agent-workbench-ui", "pages", "verify")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("rail and chat", func(t *testing.T) {
		a, _, _, running, _, _ := botSurfaceFixture(t)
		now := ageShotChats(running, running, running, running)
		running.items = []ChatItem{
			{ID: "verify-u1", Kind: ChatUser, Time: now.Add(-12 * time.Minute),
				Text: "登录接口的失败重试改完了吗？"},
			{ID: "verify-a1", Kind: ChatAssistant, Time: now.Add(-11 * time.Minute),
				Text: "改完了：429 和 5xx 现在都走指数退避，最多重试三次。测试覆盖了这两条路径。"},
			{ID: "verify-t1", Kind: ChatTool, ToolName: "Bash",
				ToolDetail: "go test ./internal/auth", ToolDone: true, ToolOK: true,
				Time: now.Add(-10 * time.Minute)},
			{ID: "verify-u2", Kind: ChatUser, Time: now.Add(-9 * time.Minute),
				Text: "好，发布前再跑一遍全量。"},
		}
		running.touchItems()
		a.workbenchPage = pageChat
		a.sidebarWidth = workbenchRailWidth
		a.selectedProjectID = "p1"
		a.selectChat(running.meta.ID)
		a.loadActiveMirror(running)
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("workbench rail"); !ok {
			t.Fatalf("the rail is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "chat.png"), tt)
		saveShotCrop(t, filepath.Join(dir, "rail.png"), tt,
			image.Rect(0, 0, int(workbenchRailWidth)*shotScale, tt.Image().Bounds().Dy()))
	})

	t.Run("bot", func(t *testing.T) {
		a, _, bot, running, waiting, done := botSurfaceFixture(t)
		now := ageShotChats(bot, running, waiting, done)
		bot.items = []ChatItem{
			{ID: "verify-bu1", Kind: ChatUser, Time: now.Add(-6 * time.Minute),
				Text: "看板上的「跑测试」为什么停住了？"},
			{ID: "verify-ba1", Kind: ChatAssistant, Time: now.Add(-5 * time.Minute),
				Text: "它停在权限确认：要执行 `go test ./...`，没有你的批准不会继续。看板把它放在「等你」。"},
		}
		bot.touchItems()
		a.workbenchPage = pageBot
		a.sidebarWidth = workbenchRailWidth
		a.selectedProjectID = "p1"
		a.loadActiveMirror(bot)
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("bot board column"); !ok {
			t.Fatalf("the board is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "bot.png"), tt)
	})

	t.Run("bot memory", func(t *testing.T) {
		f := newBotMemoryFixture(t)
		a := f.app
		a.workbenchPage = pageBot
		a.sidebarWidth = workbenchRailWidth
		a.selectedProjectID = "p1"
		a.openBotMemory("p1", "p1")
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("memory filters"); !ok {
			t.Fatalf("the memory filters are missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "bot-memory.png"), tt)
		if err := tt.Click("memory edit"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if _, ok := tt.Find("memory edit form"); !ok {
			t.Fatalf("the edit form is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "bot-memory-edit.png"), tt)
	})

	t.Run("git", func(t *testing.T) {
		a := gitWideFixture()
		a.git.historyTab = true
		if len(a.git.data.Log.Commits) > 0 {
			a.git.selectedCommit = a.git.data.Log.Commits[0]
			a.git.selectedCommitRow = 0
		}
		a.workbenchPage = pageGit
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("workbench git page"); !ok {
			t.Fatalf("the git page is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "git.png"), tt)
	})

	t.Run("git repositories in the rail", func(t *testing.T) {
		a := gitWideFixture()
		a.workbenchPage = pageGit
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("rail repo /workspace/services/api"); !ok {
			t.Fatalf("the rail does not list the project's repositories: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "git-repos-expanded.png"), tt)
		saveShotCrop(t, filepath.Join(dir, "git-repos-rail.png"), tt,
			image.Rect(0, 0, int(workbenchRailWidth)*shotScale, 430*shotScale))
		if err := tt.Click("rail git fold"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if _, ok := tt.Find("rail repo /workspace/services/api"); ok {
			t.Fatalf("the folded rail still lists repositories: %q", tt.Texts())
		}
		saveShotCrop(t, filepath.Join(dir, "git-repos-rail-folded.png"), tt,
			image.Rect(0, 0, int(workbenchRailWidth)*shotScale, 430*shotScale))
	})

	t.Run("git refresh in the rail", func(t *testing.T) {
		a := gitWideFixture()
		a.workbenchPage = pageGit
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("rail git refresh"); !ok {
			t.Fatalf("the rail has no Git refresh: %q", tt.Texts())
		}
		saveShotCrop(t, filepath.Join(dir, "git-repos-refresh.png"), tt,
			image.Rect(0, 0, int(workbenchRailWidth)*shotScale, 430*shotScale))
	})

	t.Run("git repositories stay when the bot chat opens", func(t *testing.T) {
		a, _ := workbenchFixture(t)
		chat := a.active()
		chat.meta.HostID, chat.meta.Host = "host-1", "box"
		a.remoteChats = map[string]*remoteChatLink{"host-1": {
			app: a, chatID: chat.meta.ID, state: remoteChatOnline,
		}}
		target, ok := a.remoteGitPanelTarget()
		if !ok {
			t.Fatal("no remote target")
		}
		a.git.remote = remoteGitPanel{target: target, known: true, online: true, reposLoaded: true, started: true}
		a.git.repositories = gitRepositories{
			base: gitRequest{runID: remoteGitRunID(target), on: target.host, cwd: "/home/apple115/Work"},
			paths: []string{
				"/home/apple115/Work/Tool/oneKey", "/home/apple115/Work/common",
				"/home/apple115/Work/game-server",
			},
			selected: "/home/apple115/Work/game-server",
		}
		bot := &chatState{meta: Chat{
			ID: "botchat", Title: "努力工作", ProjectID: "p1",
			HostID: "host-1", Host: "box", Role: ChatRoleBot,
		}}
		a.chats = append(a.chats, bot)
		a.activeChatID = bot.meta.ID
		a.remoteChats["host-1"].chatID = bot.meta.ID
		a.workbenchPage = pageBot
		a.sidebarWidth = workbenchRailWidth
		a.ensureRailGitRepositories()

		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("rail repo /home/apple115/Work/game-server"); !ok {
			t.Fatalf("the rail dropped the project's repositories: %q", tt.Texts())
		}
		saveShotCrop(t, filepath.Join(dir, "git-repos-bot-chat.png"), tt,
			image.Rect(0, 0, int(workbenchRailWidth)*shotScale, 430*shotScale))
	})

	t.Run("files", func(t *testing.T) {
		a := filesWorkspaceFixture()
		a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/srv/workspace"}}
		a.selectedProjectID = "p1"
		target := filesTarget{Key: "project:p1", Root: "/srv/workspace"}
		a.files.req = filesRequest{target: target, file: "/srv/workspace/main.go"}
		a.files.navigation = filesData{dir: target.Root, entries: []pathEntry{
			{Name: "internal", Dir: true}, {Name: "main.go"}, {Name: "README.md"}, {Name: "go.mod"},
		}}
		a.files.data = filesData{file: "/srv/workspace/main.go", text: "package main\n\nfunc main() {\n\tprintln(\"hello workspace\")\n}\n", revision: "rev-1"}
		a.files.workspace.document = filesDocument{target: target, path: "/srv/workspace/main.go", original: a.files.data.text, text: a.files.data.text, revision: "rev-1"}
		a.workbenchPage = pageFiles
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("workbench files page"); !ok {
			t.Fatalf("the files page is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "files.png"), tt)
	})

	t.Run("stop control", func(t *testing.T) {
		a, tt := workbenchFixture(t)
		chat := a.active()
		// The stop control belongs to a turn running on the chat's host.
		chat.meta.HostID = "host-1"
		a.remoteChats = map[string]*remoteChatLink{"host-1": {
			app: a, state: remoteChatOnline, chatID: chat.meta.ID,
			hasVersion: true, projectedChatID: chat.meta.ID,
			snapshot: remote.ChatSnapshot{Items: []remote.ChatItem{{ID: "shot-u1", Kind: "user", ExecState: "running"}}},
		}}
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("stop"); !ok {
			t.Fatalf("the running chat has no stop control: %q", tt.Texts())
		}
		box, ok := tt.Find("composer")
		if !ok {
			t.Fatalf("the composer is missing: %q", tt.Texts())
		}
		r := image.Rect(
			int((box.X-24)*shotScale), int((box.Y-24)*shotScale),
			int((box.X+box.W+24)*shotScale), int((box.Y+box.H+24)*shotScale))
		saveShotCrop(t, filepath.Join(dir, "stop-after.png"), tt, r)
	})

	t.Run("terminal", func(t *testing.T) {
		h, _ := terminalShotFixture(t)
		a := h.app
		a.shell.newTerm = nil
		a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
			terminalWithLabels("t5", "终端 1", "/Users/egoist/Develop/jijm", "live"),
			terminalWithLabels("studio/t6", "构建", "/srv/build", "live"),
		}})
		item := a.terminalByAddress("t5")
		// The workbench page scopes terminal selection to its project.
		item.projectID = a.selectedProjectID
		a.selectTerminal(item)
		h.waitFor("the terminal is live", func() bool { return item.phase == shellLive })
		conn := h.connFor("t5")
		if conn == nil {
			t.Fatal("the shot's terminal never attached")
		}
		conn.feed("\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m go test ./internal/app\r\n" +
			"ok  \tjijm/internal/app\t12.4s\r\n" +
			"\x1b[32m➜\x1b[0m  jijm \x1b[36mgit:(master)\x1b[0m ")
		waitShellText(t, a, "go test ./internal/app")
		a.workbenchPage = pageTerminal
		a.sidebarWidth = workbenchRailWidth
		tt := ui.NewTester(a.View, float32(1512), float32(960))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("terminal page header"); !ok {
			t.Fatalf("the terminal page is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "terminal.png"), tt)
	})
}

func saveShotCrop(t *testing.T, path string, tt *ui.Tester, r image.Rectangle) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	img := tt.Image()
	b := img.Bounds()
	r = r.Intersect(b)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img.SubImage(r)); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
