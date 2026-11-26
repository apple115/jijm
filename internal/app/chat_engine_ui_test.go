package app

import (
	"testing"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

func TestComposerEngineSelectorShowsCurrentEngineAndSwitches(t *testing.T) {
	settingsFile(t)
	oldFind := findChatEngine
	t.Cleanup(func() { findChatEngine = oldFind })
	findChatEngine = func(chatengine.ID, string) error { return nil }

	_, chat, tt := composerFixture(t)
	tt.Frame()
	if _, ok := tt.Find("chat engine"); !ok {
		t.Fatalf("engine chip missing: %q", tt.Texts())
	}
	if !tt.HasText("Claude Code") {
		t.Fatalf("current engine label missing: %q", tt.Texts())
	}
	if err := tt.Click("chat engine"); err != nil {
		t.Fatal(err)
	}
	requireComposerPopup(t, tt, "engine palette", true)
	for _, id := range chatEngineChoices {
		if _, ok := tt.Find("chat engine " + string(id)); !ok {
			t.Fatalf("engine choice %q missing: %q", string(id), tt.Texts())
		}
	}
	if err := tt.Click("chat engine agy"); err != nil {
		t.Fatal(err)
	}
	if chatEngineID(chat.meta) != chatengine.Agy || chat.meta.Engine != "agy" {
		t.Fatalf("selection = %+v", chat.meta)
	}
	requireComposerPopup(t, tt, "engine palette", false)
	tt.Frame()
	if _, ok := tt.Find("chat model"); !ok {
		t.Fatalf("agy model chip missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat effort"); !ok {
		t.Fatalf("agy effort chip missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("chat permission"); !ok {
		t.Fatalf("agy permission chip missing: %q", tt.Texts())
	}
	if !tt.HasText("agy") {
		t.Fatalf("agy label missing after switch: %q", tt.Texts())
	}
	if err := tt.Click("chat engine"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat engine " + string(chatengine.Codex)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"chat model", "chat effort", "chat permission", "attach image"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("Codex control %q missing: %q", label, tt.Texts())
		}
	}
	chat.modelsLoaded = true
	chat.models = []claude.ModelInfo{{Value: "gpt-6.2-sol", Reasoning: &claude.ModelReasoning{
		IsDefault: true, Efforts: []string{"medium", "xhigh"},
	}}}
	if err := tt.Click("chat model"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat model gpt-6.2-sol"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat effort"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("chat effort max"); ok {
		t.Fatal("Codex picker offered a reasoning effort outside the model catalog")
	}
	if err := tt.Click("chat effort xhigh"); err != nil {
		t.Fatal(err)
	}
	if chat.meta.Model != "gpt-6.2-sol" || chat.meta.Effort != "xhigh" {
		t.Fatalf("Codex choices were not saved: %+v", chat.meta)
	}
	if err := tt.Click("chat engine"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("chat engine " + string(chatengine.Claude)); err != nil {
		t.Fatal(err)
	}
	if chatEngineID(chat.meta) != chatengine.Claude || chat.meta.Engine != "" {
		t.Fatalf("switch back = %+v", chat.meta)
	}
}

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
