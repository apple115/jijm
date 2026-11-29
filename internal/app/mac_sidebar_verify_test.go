package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestMacSidebarSwitcherShot renders the refreshed sidebar for the design
// verification page: the Bot card, 动态, 最近, 运行 and the settings footer,
// plus the all-projects menu.
func TestMacSidebarSwitcherShot(t *testing.T) {
	outDir := renderEvidenceDir(t)
	now := time.Now()
	a := New("")
	a.projects = []Project{
		{ID: "jijm", Name: "jijm", Path: "/Users/apple115/Develop/jijm", Bots: []Bot{DefaultBot("jijm", now)}},
		{ID: "website", Name: "website", Machine: "box", Path: "/srv/web", Bots: []Bot{DefaultBot("website", now)}},
		{ID: "design", Name: "design-system", Path: "/code/design", Bots: []Bot{DefaultBot("design", now)}},
		{ID: "relay", Name: "relay", Machine: "box", Path: "/srv/relay"},
	}
	a.projectsLoaded = true
	alpha := newChatState("Refine the workspace", "jijm")
	alpha.meta.BotID = "jijm"
	alpha.meta.Updated = now.Add(-2 * time.Hour).UnixMilli()
	alpha.items = []ChatItem{{ID: "u1", Kind: ChatUser, Text: "让聊天成为主角"}}
	alpha.touchItems()
	waiting := newChatState("远端预览域名选择", "jijm")
	waiting.meta.BotID = "jijm"
	waiting.meta.Updated = now.Add(-30 * time.Minute).UnixMilli()
	waiting.items = []ChatItem{{ID: "q1", Kind: ChatPermission, PermissionState: permissionPending,
		PermissionNote: "preview 域名方案"}}
	waiting.touchItems()
	gamma := newChatState("Docs pass", "jijm")
	gamma.meta.BotID = "jijm"
	gamma.meta.Updated = now.Add(-23 * time.Hour).UnixMilli()
	beta := newChatState("Review the git split", "website")
	beta.meta.Updated = now.Add(-4 * time.Hour).UnixMilli()
	botChat := newChatState("Bot", "jijm")
	botChat.meta.Role, botChat.meta.BotID = ChatRoleBot, "jijm"
	botChat.meta.Updated = now.Add(-48 * time.Hour).UnixMilli()
	a.chats = []*chatState{alpha, waiting, gamma, beta, botChat}
	a.activeChatID = alpha.meta.ID
	a.loadActiveMirror(alpha)
	a.selectedProjectID = "jijm"
	a.runs = []Run{
		{ID: "r1", Terminal: "t7", Name: "ui-refine", State: "live",
			Status: "working", ChatID: alpha.meta.ID, Project: "jijm",
			CreatedMS: uint64(now.Add(-2 * time.Hour).UnixMilli())},
		{ID: "r2", Terminal: "box/t8", Name: "review-layout", State: "live",
			Status: "blocked", Project: "jijm", Host: "box",
			CreatedMS: uint64(now.Add(-4 * time.Hour).UnixMilli())},
	}
	a.terminals.items = []*terminalItem{
		{address: "t9", name: "docs", projectID: "jijm", phase: shellLive},
	}
	tt := ui.NewTester(a.View, 1440, 900)
	tt.Frame()
	captureRenderEvidence(t, outDir, "sidebar-switcher-default.png", tt)

	a.sidebarWidth = 200
	tt.Frame()
	captureRenderEvidence(t, outDir, "sidebar-switcher-narrow.png", tt)

	a.sidebarWidth = 284
	tt.Frame()

	if err := tt.Click("sidebar all projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	captureRenderEvidence(t, outDir, "sidebar-projects-menu.png", tt)
}
