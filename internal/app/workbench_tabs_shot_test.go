package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTabsRedesignShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the tabs redesign screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "titlebar-tabs", "pages", "verify")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, tt *ui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%v)", filepath.Join(dir, name), tt.Image().Bounds().Size())
	}

	newShot := func(t *testing.T) (*App, *ui.Tester) {
		a, tt := workbenchTabsFixture(t)
		first, second := a.chats[0], a.chats[1]
		first.meta.Title = "打包并替换新版本"
		second.meta.Title = "iOS 切后台返回后很慢"
		first.items = []ChatItem{
			{ID: "s1", Kind: ChatAssistant, Time: time.Now().Add(-12 * time.Minute),
				Text: "已从本地 master 重新打包，未包含工作区的未提交改动。打开构建产物 jijm.app · 0.1.1-preview.26 · macOS arm64。"},
			{ID: "s2", Kind: ChatUser, Time: time.Now().Add(-10 * time.Minute),
				Text: "版本号更新一下吧，26 吧"},
			{ID: "s3", Kind: ChatTool, ToolName: "Bash", ToolDetail: "date '+%H:%M:%S %Z'", ToolDone: true, ToolOK: true},
			{ID: "s4", Kind: ChatAssistant, Time: time.Now().Add(-8 * time.Minute),
				Text: "完成。GUI 和内置 jijm-host 版本一致，均通过 AppleDevelopment 签名核验。"},
			{ID: "s5", Kind: ChatUser, Time: time.Now().Add(-1 * time.Minute),
				Text: "替换到 application 吧"},
			{ID: "s6", Kind: ChatAssistant, Text: "我会用刚验签的 .26 替换 /Applications/jijm.app，保留 .25 备份。"},
		}
		first.touchItems()
		second.items = []ChatItem{{ID: "t1", Kind: ChatPermission, PermissionState: permissionPending}}
		second.touchItems()
		a.workbenchTabs = []workbenchTab{
			{kind: workbenchTabChat, chatID: first.meta.ID, page: pageChat},
			{kind: workbenchTabChat, chatID: second.meta.ID, page: pageChat},
			{kind: workbenchTabTool, page: pageGit},
			{kind: workbenchTabTool, page: pageTerminal},
			{kind: workbenchTabTool, page: pageFiles},
		}
		a.workbenchActiveTab = 0
		a.workbenchTabsEmpty = false
		a.loadActiveMirror(first)
		a.selectChat(first.meta.ID)
		return a, tt
	}

	t.Run("main", func(t *testing.T) {
		a, tt := newShot(t)
		a.git.data.Status.Entries = nil
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
		for _, label := range []string{"workbench band", "workbench tab 打包并替换新版本", "workbench rail", "workbench surface"} {
			if _, ok := tt.Find(label); !ok {
				t.Fatalf("%s missing: %q", label, tt.Texts())
			}
		}
		save("main.png", tt)
	})

	t.Run("settings", func(t *testing.T) {
		a, tt := newShot(t)
		a.openSettings()
		tt.Frame()
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find("settings rail"); !ok {
			t.Fatalf("settings rail missing: %q", tt.Texts())
		}
		save("settings.png", tt)
	})

	t.Run("peek", func(t *testing.T) {
		_, tt := newShot(t)
		tt.Frame()
		if err := tt.Click("workbench sidebar toggle"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		toggle, ok := tt.Find("workbench sidebar toggle")
		if !ok {
			t.Fatalf("toggle missing: %q", tt.Texts())
		}
		tt.MoveTo(ui.Point{X: 800, Y: 500})
		tt.Frame()
		tt.MoveTo(ui.Point{X: toggle.X + toggle.W/2, Y: toggle.Y + toggle.H/2})
		tt.Frame()
		tt.Advance(130 * time.Millisecond)
		tt.Advance(200 * time.Millisecond)
		if _, ok := tt.Find("sidebar peek"); !ok {
			t.Fatalf("peek drawer missing: %q", tt.Texts())
		}
		save("peek.png", tt)
	})
}
