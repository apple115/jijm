package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/bot"
	"jijm/internal/claude"
)

// botChatFixture is one project with a role=bot chat, a work chat and an
// ordinary chat, on a real test UI loop so app callbacks run in order exactly
// as they do on the window.
type botChatFixture struct {
	app     *App
	ui      *testUILoop
	botChat *chatState
	work    *chatState
	normal  *chatState
	orch    *fakeOrch
	starts  atomic.Int32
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
	work := newChatState("修登录", "p1")
	work.meta.ID = "cccc0001"
	work.meta.Role = ChatRoleWork
	work.meta.BotID = "p1"
	work.meta.ParentChat = botChat.meta.ID
	normal := newChatState("我的会话", "p1")
	normal.meta.ID = "dddd0001"
	a.chats = []*chatState{botChat, work, normal}
	a.activeChatID = botChat.meta.ID

	f := &botChatFixture{app: a, botChat: botChat, work: work, normal: normal}
	f.orch = &fakeOrch{turns: make(chan string, 8)}
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	startSidecar = func(context.Context, claude.Options) (engineSession, error) {
		f.starts.Add(1)
		return f.orch, nil
	}
	f.ui = newTestUILoop(a)
	t.Cleanup(f.ui.stop)
	return f
}

// waitTurn reads the next turn the fake sidecar received.
func (f *botChatFixture) waitTurn(t *testing.T) string {
	t.Helper()
	select {
	case text := <-f.orch.turns:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("no turn reached the bot chat's sidecar")
		return ""
	}
}

// startBotSidecar starts the bot chat's ordinary sidecar and waits for the
// chat to own it. The check never fails inside the UI callback: t.Fatal there
// would stop the loop goroutine the rest of the test needs.
func (f *botChatFixture) startBotSidecar(t *testing.T) {
	t.Helper()
	f.ui.do(t, func() { f.app.startChatOrchestrator(f.botChat) })
	deadline := time.Now().Add(2 * time.Second)
	for {
		var owned bool
		f.ui.do(t, func() { owned = f.botChat.orch == f.orch })
		if owned {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the bot chat never took the started sidecar: orchErr=%q starting=%v starts=%d",
				f.botChat.orchErr, f.botChat.orchStarting, f.starts.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// openRuntime opens a bot runtime whose only turn driver is the app's chat
// path, as botRuntimeFor does in production.
func (f *botChatFixture) openRuntime(t *testing.T) *BotRuntime {
	t.Helper()
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := OpenBotRuntime(BotRuntimeConfig{
		ProjectID: "p1",
		BotID:     "p1",
		Root:      root,
		Turn:      f.app.botChatEventTurn,
		OnSession: f.app.noteBotChatSession,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.app.bots.put("p1", rt)
	return rt
}

// snapshot captures the run snapshot on the UI thread, as a tick does.
func (f *botChatFixture) snapshot(t *testing.T) BotRunSnapshot {
	t.Helper()
	var snap BotRunSnapshot
	f.ui.do(t, func() {
		got, err := f.app.botRunSnapshot("p1", "p1", time.Now())
		if err != nil {
			t.Errorf("botRunSnapshot: %v", err)
			return
		}
		snap = got
	})
	return snap
}

// tickAsync runs one engine tick in the background.
func (f *botChatFixture) tickAsync(rt *BotRuntime, snap BotRunSnapshot) <-chan bot.TickResult {
	done := make(chan bot.TickResult, 1)
	go func() {
		result, _ := rt.Tick(context.Background(), snap)
		done <- result
	}()
	return done
}

func (f *botChatFixture) enqueue(t *testing.T, rt *BotRuntime) {
	t.Helper()
	if _, appended, err := rt.Enqueue(bot.Event{
		Type: botEventChatState, ChatID: f.work.meta.ID, TurnID: "turn-1", State: botEventStateDone,
	}); err != nil || !appended {
		t.Fatalf("enqueue appended=%v err=%v", appended, err)
	}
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

// TestBotEventRunReusesTheOpenChatSidecar checks ownership: an engine run
// delivers its batch through the bot chat's own sidecar, starts no second one,
// and leaves the reply on the chat exactly once.
func TestBotEventRunReusesTheOpenChatSidecar(t *testing.T) {
	f := newBotChatFixture(t)
	f.startBotSidecar(t)
	// The chat's sidecar owns the session; the run must reuse it, not mint one.
	f.ui.do(t, func() {
		f.app.onClaudeFor(f.botChat, claude.Message{Type: "ready", SessionID: "sess-bot"})
	})
	rt := f.openRuntime(t)
	f.enqueue(t, rt)

	snap := f.snapshot(t)
	done := f.tickAsync(rt, snap)
	text := f.waitTurn(t)
	if !strings.Contains(text, "Events for this run") || !strings.Contains(text, "chat_state") {
		t.Fatalf("event turn text = %q", text)
	}
	f.ui.do(t, func() {
		f.app.onClaudeFor(f.botChat, botAssistantFrame("看板已更新"))
		f.app.onClaudeFor(f.botChat, claude.Message{Type: "turn_end"})
	})
	select {
	case result := <-done:
		if !result.Ran || result.RunError != "" {
			t.Fatalf("tick result = %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the bot run never finished")
	}
	if got := f.starts.Load(); got != 1 {
		t.Fatalf("sidecar starts = %d, want the one open bot chat sidecar", got)
	}
	if got := rt.Engine().Inbox().Cursor(); got != 1 {
		t.Fatalf("inbox cursor = %d, want 1", got)
	}
	runs := rt.Engine().Runs().Latest()
	if len(runs) != 1 || runs[0].Status != bot.RunStatusCompleted || runs[0].SessionID != "sess-bot" {
		t.Fatalf("run journal = %+v, want the chat's session", runs)
	}
	if got := f.botChat.meta.SessionID; got != "sess-bot" {
		t.Fatalf("bot chat session = %q, want sess-bot", got)
	}
	replyRows := 0
	for _, item := range f.botChat.items {
		if item.Kind == ChatAssistant && strings.TrimSpace(item.Text) == "看板已更新" {
			replyRows++
		}
	}
	if replyRows != 1 {
		t.Fatalf("assistant reply rows = %d, want exactly one", replyRows)
	}
}

// TestBotUserTurnAndEventRunSerialize checks that a typed turn and an event run
// never overlap on the bot chat's sidecar: the batch waits for the typed turn's
// turn_end and only then becomes a turn, still on the same session.
func TestBotUserTurnAndEventRunSerialize(t *testing.T) {
	f := newBotChatFixture(t)
	f.startBotSidecar(t)
	rt := f.openRuntime(t)

	f.ui.do(t, func() { f.app.sendTurnFor(f.botChat, "帮我拆一下发布", nil, "") })
	if text := f.waitTurn(t); !strings.HasPrefix(text, "Current time: ") || !strings.HasSuffix(text, "\n\n帮我拆一下发布") {
		t.Fatalf("first turn = %q", text)
	}

	f.enqueue(t, rt)
	done := f.tickAsync(rt, f.snapshot(t))
	time.Sleep(100 * time.Millisecond)
	select {
	case text := <-f.orch.turns:
		t.Fatalf("the event run overlapped the typed turn: %q", text)
	default:
	}

	// The typed turn ends. The event batch becomes the next turn, in order.
	f.ui.do(t, func() { f.app.onClaudeFor(f.botChat, claude.Message{Type: "turn_end"}) })
	text := f.waitTurn(t)
	if !strings.Contains(text, "Events for this run") {
		t.Fatalf("second turn = %q, want the event batch", text)
	}
	if got := f.starts.Load(); got != 1 {
		t.Fatalf("sidecar starts = %d, want 1", got)
	}

	f.ui.do(t, func() {
		f.app.onClaudeFor(f.botChat, botAssistantFrame("拆好了"))
		f.app.onClaudeFor(f.botChat, claude.Message{Type: "turn_end"})
	})
	select {
	case result := <-done:
		if !result.Ran || result.RunError != "" {
			t.Fatalf("tick result = %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the serialized bot run never finished")
	}
	if got := f.starts.Load(); got != 1 {
		t.Fatalf("sidecar starts after the run = %d, want 1", got)
	}
}
