package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestWorkbenchChatMenuShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the workbench chat menu screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "agent-workbench-ui", "pages", "verify")

	a := New("")
	a.deleteDwell = 0
	chats := loadedChats(a, "登录接口失败重试", "工作台右键菜单", "看板空态")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	base := time.UnixMilli(1_763_400_000_000)
	for i, c := range chats {
		c.meta.ProjectID = "p1"
		c.meta.Updated = base.Add(time.Duration(i) * time.Minute).UnixMilli()
	}
	a.selectedProjectID = "p1"
	a.workbenchShell = true
	a.workbenchPage = pageChat
	a.sidebarWidth = workbenchRailWidth
	a.selectChat(chats[1].meta.ID)
	tt := ui.NewTester(a.View, 1512, 960)
	tt.SetScale(shotScale)
	tt.Frame()

	if err := tt.RightClick("chat row " + chats[1].meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(tt.Menu()) == 0 {
		saveShot(t, filepath.Join(dir, "chat-menu-before.png"), tt)
		return
	}
	saveShot(t, filepath.Join(dir, "chat-menu-open.png"), tt)
	if err := tt.ChooseMenuItem("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	saveShot(t, filepath.Join(dir, "chat-menu-confirm.png"), tt)
	if err := tt.Click("confirm delete action"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	saveShot(t, filepath.Join(dir, "chat-menu-deleted.png"), tt)
}
