package app

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

func TestHistoryBotShortcuts(t *testing.T) {
	settingsFile(t)
	a := New("")
	project := func(id, name string, names ...string) Project {
		p := Project{ID: id, Name: name, Path: "/code/" + name}
		for i, n := range names {
			bot := DefaultBot(id, time.Unix(100, 0))
			bot.Name = n
			if i > 0 {
				bot.ID = id + "-second"
			}
			p.Bots = append(p.Bots, bot)
		}
		return p
	}
	long := "负责处理移动客户端发布和回归测试的机器人"
	a.projects = []Project{
		project("p1", "jijm", "迭代苹果", "Bot 2"),
		project("p2", "ai-task-sync-manager", "Bot"),
		project("p3", "Work", "工作牛马", "lark安排机器人"),
		project("p4", "Mobile", long, "iOS"),
	}
	a.projectsLoaded = true
	first, second := newChatState("侧边栏布局优化", "p1"), newChatState("检查项目切换", "p1")
	first.meta.Updated = second.meta.Updated + 1000
	first.items = []ChatItem{{Kind: ChatAssistant, Text: "我先看看项目和对话的排列。"}}
	second.items = []ChatItem{{Kind: ChatAssistant, Text: "已更新预览。"}}
	bot := newChatState("迭代苹果", "p1")
	bot.meta.Role, bot.meta.BotID = ChatRoleBot, "p1"
	a.chats = []*chatState{first, second, bot}
	a.activeChatID, a.selectedProjectID = first.meta.ID, "p1"
	a.loadActiveMirror(first)
	tt := ui.NewTester(a.View, float32(1280), float32(800))
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	shot := func(name string, width int) {
		if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
			saveShotCrop(t, filepath.Join(dir, name+".png"), tt, image.Rect(0, 0, width, 500))
		}
	}
	frame()
	shot("bots", 284)
	left, right := find("bot row 迭代苹果"), find("bot row Bot 2")
	if left.Y != right.Y || left.X+left.W > right.X {
		t.Errorf("short names should share one line: %+v %+v", left, right)
	}
	rail, wide, next := find("workbench chat list"), find("bot row "+long), find("bot row iOS")
	if wide.X+wide.W > rail.X+rail.W || wide.Y+wide.H > next.Y {
		t.Errorf("long name should wrap the next shortcut inside the rail: %+v %+v %+v", rail, wide, next)
	}
	if _, ok := tt.Find("bot status p1"); ok {
		t.Error("idle bot has an activity dot")
	}
	bot.sending = true
	a.publishUI()
	frame()
	shot("running", 284)
	dot := find("bot status p1")
	if px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); !sidebarSameColor(px, jui.LightAppearance.Success) {
		t.Fatalf("running bot dot = %v", px)
	}
	if find("bot row Bot 2") != right {
		t.Error("activity changed the adjacent shortcut's position")
	}
	bot.sending = false
	a.publishUI()
	frame()
	if _, ok := tt.Find("bot status p1"); ok {
		t.Error("activity dot stayed visible after the bot stopped")
	}
	a.markChatUnread(bot.meta.ID)
	a.publishUI()
	frame()
	dot = find("bot status p1")
	if px := tt.Image().RGBAAt(int(dot.X+dot.W/2), int(dot.Y+dot.H/2)); sidebarSameColor(px, jui.UnreadDotColor(jui.LightAppearance)) {
		t.Fatalf("unread bot dot = %v, want a hollow ring instead of solid unread blue", px)
	}
	if err := tt.Click("bot row 迭代苹果"); err != nil {
		t.Fatal(err)
	}
	frame()
	shot("selected", 284)
	if a.active() != bot {
		t.Fatal("shortcut did not open its bot chat")
	}
	tt.Resize(820, 620)
	frame()
	if err := tt.Click("compact bots"); err != nil {
		t.Fatal(err)
	}
	frame()
	shot("bots-narrow", 600)
	if first, second := find("bot row 迭代苹果"), find("bot row Bot 2"); first.Y+first.H > second.Y {
		t.Fatalf("compact menu should keep separate rows: %+v %+v", first, second)
	}
}
