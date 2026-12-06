package app

import (
	"context"
	"path/filepath"
	"testing"
)

// botChatsFixture is one project with a bot chat and a bot-created work chat,
// installed in a fresh in-memory document store.
type botChatsFixture struct {
	app  *App
	bot  *chatState
	work *chatState
}

func newBotChatsFixture(t *testing.T) *botChatsFixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "conf", "settings.json"))
	t.Setenv("JIJM_DOCS", "")

	store := &chatDocStore{version: 1}
	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	a.projects = []Project{
		{ID: "p1", Name: "Project One", Path: filepath.Join(dir, "p1"),
			Bot: &Bot{ProjectID: "p1", Name: "PM", MemoryScope: BotMemoryScopeProject,
				ProactiveLevel: BotProactiveQuiet}},
	}

	bot := newChatState("PM bot", "p1")
	bot.meta.ID = "bbbb0001"
	bot.meta.Role = ChatRoleBot
	bot.meta.BotID = "p1"
	bot.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "拆一下发布"},
		{ID: "u2", Kind: ChatUser, Text: "再拆一下"},
	}
	bot.seq = 2

	work := newChatState("修登录", "p1")
	work.meta.ID = "cccc0001"
	work.meta.Role = ChatRoleWork
	work.meta.BotID = "p1"
	work.meta.ParentChat = bot.meta.ID

	a.chats = []*chatState{bot, work}
	a.activeChatID = bot.meta.ID
	metas := a.ChatMetas()
	if _, err := SaveChats(context.Background(), store, metas, 1, nil); err != nil {
		t.Fatal(err)
	}
	a.chatsLoaded = true
	a.chatsVersion = 2
	a.chatsBaseline = cloneChats(metas)
	return &botChatsFixture{app: a, bot: bot, work: work}
}
