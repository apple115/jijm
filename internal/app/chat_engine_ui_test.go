package app

import (
	"testing"

	"jijm/internal/chatengine"
)

func TestLocalChatSessionCapsFollowEngine(t *testing.T) {
	c := newChatState("engines", "")
	session := localChatSession{app: New(""), chat: c}
	if caps := session.Caps(); !caps.LiveModel || !caps.LiveEffort || !caps.LivePermission || !caps.Commands {
		t.Fatalf("Claude caps = %+v", caps)
	}
	c.meta.Engine = "agy"
	if caps := session.Caps(); !caps.LiveModel || !caps.LiveEffort || !caps.LivePermission || caps.Commands {
		t.Fatalf("agy caps = %+v", caps)
	}
	c.meta.Engine = "codex"
	if caps := session.Caps(); !caps.LiveModel || !caps.LiveEffort || !caps.LivePermission || caps.Commands {
		t.Fatalf("codex caps = %+v", caps)
	}
}

func TestComposerSendSupportsImagesForCodex(t *testing.T) {
	a := New("")
	c := newChatState("images", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	c.meta.Engine = "agy"
	a.draftImages = []ChatImage{{Name: "one.png", MediaType: "image/png", Data: []byte{1, 2, 3}}}
	if ready, note := a.composerSendReady(c); !ready {
		t.Fatalf("agy image send should be ready, got %v %q", ready, note)
	}
	c.meta.Engine = "codex"
	if ready, note := a.composerSendReady(c); !ready {
		t.Fatalf("codex image send = %v %q", ready, note)
	}
	a.draftImages = nil
	if ready, _ := a.composerSendReady(c); !ready {
		t.Fatal("codex text send is not ready")
	}
}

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
