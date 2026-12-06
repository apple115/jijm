package app

import (
	"context"
	"strings"
	"testing"

	"jijm/internal/claude"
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

// TestBotChatSidecarStartUsesBotPrompt checks both halves of the start gate:
// a role=bot chat starts under the bot system prompt with the bot MCP flag, and
// an ordinary chat keeps the supervisor prompt with the flag off.
func TestBotChatSidecarStartUsesBotPrompt(t *testing.T) {
	f := newBotChatFixture(t)
	started := make(chan claude.Options, 2)
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		started <- opts
		return &fakeOrch{turns: make(chan string, 1)}, nil
	}

	f.ui.do(t, func() { f.app.startChatOrchestrator(f.botChat) })
	botOpts := waitOptions(t, started)
	for _, want := range []string{
		"## Instructions",
		"只派活，不搬砖。",
		"## Project scene",
		"项目一",
		"the project manager bot",
	} {
		if !strings.Contains(botOpts.SystemPrompt, want) {
			t.Errorf("bot chat prompt is missing %q:\n%s", want, botOpts.SystemPrompt)
		}
	}
	for _, unwanted := range []string{
		"You are jijm's supervisor",
		"Every worker you start belongs to this chat",
		"## Events in this run",
	} {
		if strings.Contains(botOpts.SystemPrompt, unwanted) {
			t.Errorf("bot chat prompt carries %q", unwanted)
		}
	}
	if !botOpts.BotChat {
		t.Error("the bot chat sidecar did not get the bot_chat flag")
	}
	if len(botOpts.SystemPrompt) > 64<<10 {
		t.Errorf("bot chat prompt is unexpectedly large: %d bytes", len(botOpts.SystemPrompt))
	}

	f.ui.do(t, func() { f.app.startChatOrchestrator(f.normal) })
	normalOpts := waitOptions(t, started)
	if normalOpts.BotChat {
		t.Error("an ordinary chat must not get the bot_chat flag")
	}
	if !strings.Contains(normalOpts.SystemPrompt, "You are running inside jijm") {
		t.Error("an ordinary chat lost its supervisor prompt")
	}
	if strings.Contains(normalOpts.SystemPrompt, "## Instructions") {
		t.Error("an ordinary chat must not get the bot prompt")
	}
}
