package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The chat archive menu's evidence frames. They draw the real view offscreen
// and save the PNGs under build/chat-archive-menu-shots, so a reviewer can
// see the menu entry, its refusal text and the sidebar after an archive. The
// test writes into the repository, so it runs only when JIJM_SHOTS=1.

// chatArchiveShotDir resolves build/chat-archive-menu-shots from this test's
// own path, not from the working directory.
func chatArchiveShotDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate the test source")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
	dir := filepath.Join(root, "build", "chat-archive-menu-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// chatArchiveShotFixture is one project with three conversations and a short
// exchange in the active one.
func chatArchiveShotFixture(t *testing.T) (*App, []*chatState) {
	t.Helper()
	a := New("")
	root := t.TempDir()
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: root}}
	a.projectsLoaded = true

	now := time.Now()
	titles := []string{"发布检查", "登录回归", "接口重构"}
	chats := make([]*chatState, 0, len(titles))
	for i, title := range titles {
		c := newChatState(title, "p1")
		c.meta.ID = []string{"aaaa0001", "bbbb0001", "cccc0001"}[i]
		c.meta.Role = ChatRoleUser
		c.meta.Updated = now.Add(-time.Duration(i) * 7 * time.Minute).UnixMilli()
		chats = append(chats, c)
	}
	chats[0].items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Time: now.Add(-40 * time.Minute),
			Text: "归档入口放到右键菜单里，忙着的会话也要能归档。"},
		{ID: "a1", Kind: ChatAssistant, Time: now.Add(-39 * time.Minute),
			Text: "好：普通会话右键有「归档」，忙时显示状态，点归档会结束它的 worker。"},
	}
	a.chats = chats
	a.activeChatID = chats[0].meta.ID
	a.loadActiveMirror(chats[0])
	a.chatsLoaded = true
	return a, chats
}

// TestChatArchiveMenuShots saves the light and dark context menus, the busy
// status beside a running chat, and the sidebar before and after an archive.
// The menu is drawn by the window itself, so it appears in the frame the
// Tester captures.
func TestChatArchiveMenuShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat archive menu screenshots")
	}
	dir := chatArchiveShotDir(t)

	t.Run("light menu and archive", func(t *testing.T) {
		a, _ := chatArchiveShotFixture(t)
		tt := ui.NewTester(a.View, float32(1400), float32(900))
		tt.SetScale(shotScale)
		tt.Frame()
		// The tester's clock stands still, so an enter transition would be
		// photographed at its first frame; run past one.
		tt.Advance(time.Second)
		tt.Frame()
		saveShot(t, filepath.Join(dir, "sidebar-before-archive.png"), tt)

		if err := tt.RightClick("chat row bbbb0001"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("归档") {
			t.Fatalf("the shot's menu has no 归档 item: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "context-menu-light.png"), tt)

		if err := tt.Click("归档"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if _, ok := tt.Find("chat row bbbb0001"); ok {
			t.Fatalf("the archived row is still in the sidebar: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "sidebar-after-archive.png"), tt)
	})

	t.Run("dark menu", func(t *testing.T) {
		a, _ := chatArchiveShotFixture(t)
		tt := ui.NewTester(a.View, float32(1400), float32(900))
		tt.SetScale(shotScale)
		tt.SetDark(true)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()

		if err := tt.RightClick("chat row bbbb0001"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("归档") {
			t.Fatalf("the dark menu has no 归档 item: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "context-menu-dark.png"), tt)
	})

	t.Run("running chat status", func(t *testing.T) {
		a, chats := chatArchiveShotFixture(t)
		chats[1].sending = true
		tt := ui.NewTester(a.View, float32(1400), float32(900))
		tt.SetScale(shotScale)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()

		if err := tt.RightClick("chat row bbbb0001"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("归档") || !tt.HasText("运行中") {
			t.Fatalf("the running chat menu has no 归档 status: %q", tt.Texts())
		}
		saveShot(t, filepath.Join(dir, "context-menu-running-status.png"), tt)
	})
}

func TestChatHeaderArchiveShot(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat header archive screenshot")
	}
	a, chats := chatArchiveShotFixture(t)
	chats[0].meta.ArchivedAt = time.Now().UnixMilli()
	a.activeChatID = chats[1].meta.ID
	tt := ui.NewTester(a.View, float32(1400), float32(900))
	tt.SetScale(shotScale)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	saveShot(t, filepath.Join(chatArchiveShotDir(t), "chat-header-archive.png"), tt)
}
