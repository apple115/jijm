package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// The terminal sidebar's evidence frames. They draw the real view offscreen
// and save the PNGs under build/terminal-sidebar-shots, so a reviewer can see
// what the section, the page and the two old entry points look like now. It
// writes into the repository, so it runs only when JIJM_SHOTS=1.

// terminalShotDir resolves build/terminal-sidebar-shots from this test's own
// path, not from the working directory.
func terminalShotDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	dir := filepath.Join(root, "build", "terminal-sidebar-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// terminalShotFixture is one project, one chat with a short exchange and a
// working hc seam.
func terminalShotFixture(t *testing.T) (*shellHarness, *ui.Tester) {
	t.Helper()
	h := newShellHarness(t)
	a := h.app
	now := time.Now()
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/Users/egoist/Develop/jijm"}}
	a.selectedProjectID = "p1"
	a.active().meta.ProjectID = "p1"
	a.active().meta.Title = "侧边栏终端"
	a.active().meta.Updated = now.UnixMilli()
	a.chat = []ChatItem{
		{ID: "u1", Kind: ChatUser, Time: now.Add(-9 * time.Minute), Text: "终端挪到侧边栏了吗？"},
		{ID: "a1", Kind: ChatAssistant, Time: now.Add(-8 * time.Minute),
			Text: "挪好了：终端区在会话列表下面，点开就是整页终端。"},
	}
	return h, ui.NewTester(a.View, float32(1280), float32(820))
}

func TestTerminalSidebarShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the terminal sidebar screenshots")
	}
	dir := terminalShotDir(t)

	t.Run("sidebar list and terminal page", func(t *testing.T) {
		h, tt := terminalShotFixture(t)
		a := h.app
		a.shell.newTerm = nil // the production emulator, so the page shows a screen
		a.applySnapshot(hc.Snapshot{Seq: 1, Terminals: []hc.Terminal{
			terminalWithLabels("t5", "终端 1", "/Users/egoist/Develop/jijm", "live"),
			terminalWithLabels("studio/t6", "构建", "/srv/build", "live"),
			terminalWithLabels("t7", "终端 3", "/Users/egoist/Develop/jijm", "finished"),
		}})
		item := a.terminalByAddress("t5")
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
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		for _, label := range []string{"sidebar section 运行", "sidebar terminal 终端 1", "sidebar terminal 构建", "terminal page header"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("the frame is missing %q: %q", label, tt.Texts())
			}
		}
		saveShot(t, filepath.Join(dir, "after-sidebar-terminals-list.png"), tt)
	})

	t.Run("empty section", func(t *testing.T) {
		_, tt := terminalShotFixture(t)
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("sidebar section 运行"); !ok {
			t.Fatalf("the section head is missing: %q", tt.Texts())
		}
		if !tt.HasText("运行") || !tt.HasText("还没有终端") {
			t.Fatalf("the empty state is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "after-sidebar-terminals-empty.png"), tt)
	})

	t.Run("offline section", func(t *testing.T) {
		a := New("")
		activeChat(t, a)
		tt := ui.NewTester(a.View, float32(1280), float32(820))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("hc 未连接") {
			t.Fatalf("the offline state is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "after-sidebar-terminals-offline.png"), tt)
	})

	t.Run("chat header has no tabs", func(t *testing.T) {
		_, tt := terminalShotFixture(t)
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		for _, gone := range []string{"chat header tabs", "local terminal tab idle", "对话", "本地"} {
			if _, ok := tt.Find(gone); ok {
				t.Fatalf("the chat header still draws %q: %q", gone, tt.Texts())
			}
		}
		if _, ok := tt.Find("chat header"); !ok {
			t.Fatalf("the chat header is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "after-chat-header-no-tabs.png"), tt)
	})

	t.Run("remote chat has no shell row", func(t *testing.T) {
		f := newRemotePanelTestFixture(t)
		f.backend.setShell(connectedShell())
		f.online()
		var tt *ui.Tester
		f.ui.do(t, func() { tt = ui.NewTester(f.app.View, float32(1280), float32(820)) })
		tt.SetScale(shotScale)
		f.ui.do(t, tt.Frame)
		f.ui.do(t, func() { tt.Advance(time.Second) })
		f.ui.do(t, tt.Frame)
		f.shellFrame(tt)
		if f.shellFind(tt, "open shell") || f.shellFind(tt, "personal shell drawer") {
			t.Fatalf("the remote chat still draws a shell entry: %q", tt.Texts())
		}
		if _, ok := tt.Find("composer"); !ok {
			t.Fatalf("the remote composer is missing: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "after-remote-chat-no-shell-row.png"), tt)
	})
}
