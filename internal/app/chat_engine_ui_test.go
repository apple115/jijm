package app

import (
	"testing"

	"jijm/internal/chatengine"
)

// TestChatHostRebindResetsEngineToClaude keeps the row honest: the host
// executes Claude, so a chat that moves there cannot keep an agy label and
// a native agy session it will never use.
func TestChatHostRebindResetsEngineToClaude(t *testing.T) {
	settingsFile(t)
	a := New("")
	c := newChatState("rebind", "")
	c.meta.Engine = "agy"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.applyChatHostBinding(c, "another-host")
	if c.meta.Engine != "" || chatEngineID(c.meta) != chatengine.Claude {
		t.Fatalf("engine after rebind = %q", c.meta.Engine)
	}
}
