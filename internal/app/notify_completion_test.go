package app

import (
	"testing"

	"jijm/internal/bark"
)

func newCompletionFixture(t *testing.T) (*App, *chatState) {
	t.Helper()
	f := newBotChatsFixture(t)
	c := f.work
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "修一下登录"},
		{ID: "a1", Kind: ChatAssistant, Text: "修好了，已提交。"},
	}
	c.touchItems()
	f.app.cfg.Bark = &bark.Config{Key: "k1", Server: "https://bark.example.com"}
	f.app.activeChatID = f.bot.meta.ID
	return f.app, c
}
