package app

import (
	"context"
	"testing"
)

// botChatFixture is one project with a role=bot chat and an ordinary chat, on
// a real test UI loop so app callbacks run in order exactly as they do on the
// window.
type botChatFixture struct {
	app     *App
	ui      *testUILoop
	botChat *chatState
	normal  *chatState
}

func newBotChatFixture(t *testing.T) *botChatFixture {
	t.Helper()
	settingsFile(t)
	a := New("")
	a.runCtx = context.Background()
	a.chatsLoaded = true
	a.projectsLoaded = true
	a.projects = []Project{{
		ID: "p1", Name: "项目一", Path: t.TempDir(),
		Bot: &Bot{ProjectID: "p1", Name: "PM",
			Instructions:   "只派活，不搬砖。先写验收再开 chat。",
			MemoryScope:    BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet},
	}}
	botChat := newChatState("PM", "p1")
	botChat.meta.ID = "bbbb0001"
	botChat.meta.Role = ChatRoleBot
	botChat.meta.BotID = "p1"
	botChat.meta.AutoTitle = false
	normal := newChatState("我的会话", "p1")
	normal.meta.ID = "dddd0001"
	a.chats = []*chatState{botChat, normal}
	a.activeChatID = botChat.meta.ID

	f := &botChatFixture{app: a, botChat: botChat, normal: normal}
	f.ui = newTestUILoop(a)
	t.Cleanup(f.ui.stop)
	return f
}
