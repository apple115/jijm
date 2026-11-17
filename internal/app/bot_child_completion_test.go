package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// botChildCompletionFixture sets up the bot-event fixture with the child's
// result id pinned, so one child turn has a stable turn id across repeated
// turn_end frames.
func botChildCompletionFixture(t *testing.T) *botEventFixture {
	t.Helper()
	f := newBotEventFixture(t)
	f.holdTicks()
	if f.app.notifications.turns == nil {
		f.app.notifications.turns = make(map[string]notificationTurn)
	}
	f.app.notifications.turns[f.work.meta.ID] = notificationTurn{resultID: "result-child-1"}
	return f
}

// TestBotChildChatCompletionReachesParentWithFullWatches is the regression for
// the missed wake. chat_new marks the brief turn as the bot's own action, but
// that turn is the child's work: its end is the completion the delegation flow
// waits for. Even with every watch slot taken and no watch for the child, the
// parent bot must get exactly one done event, and a repeated turn_end for the
// same turn must not enqueue it twice.
func TestBotChildChatCompletionReachesParentWithFullWatches(t *testing.T) {
	f := botChildCompletionFixture(t)
	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < BotWatchLimit; i++ {
		chatID := fmt.Sprintf("aaaa%04d", i)
		if _, err := registerBotWatch(root, "p1", "p1", chatID, time.Now(), BotWatchLimit); err != nil {
			t.Fatalf("fill watch %d: %v", i, err)
		}
	}
	watches, err := loadBotWatches(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(watches) != BotWatchLimit {
		t.Fatalf("watches = %d, want the full %d", len(watches), BotWatchLimit)
	}
	for _, watch := range watches {
		if watch.ChatID == f.work.meta.ID {
			t.Fatalf("the child chat consumed a watch slot: %+v", watches)
		}
	}

	// What chat_new does before it sends the brief.
	f.app.markBotTurnSource(f.work.meta.ID, "p1")
	f.app.botChatTurnEnd(f.work, false)

	pending := botEventPending(t, f)
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want one completion event", pending)
	}
	event := pending[0]
	if event.ChatID != f.work.meta.ID || event.State != "done" || event.TurnID != "result-child-1" {
		t.Fatalf("completion event = %+v", event)
	}
	if !strings.Contains(string(event.Payload), f.work.meta.ID) {
		t.Fatalf("payload does not name the child: %s", event.Payload)
	}

	// The same turn_end arriving twice is the same completion.
	f.app.botChatTurnEnd(f.work, false)
	if pending := botEventPending(t, f); len(pending) != 1 {
		t.Fatalf("repeated completion enqueued %d events: %+v", len(pending), pending)
	}

	// The event is not just durable: it wakes the parent bot once, and the
	// turn it sends names the child and its done state.
	f.releaseTicks()
	f.app.TickProjectBot(context.Background(), "p1")
	text := botEventWaitTurn(t, f)
	botEventWaitFinished(t, f)
	if !strings.Contains(text, "chat "+f.work.meta.ID) || !strings.Contains(text, "state=done") {
		t.Fatalf("bot turn does not carry the completion: %q", text)
	}
	if runs := f.rt.Engine().Runs().Latest(); len(runs) != 1 {
		t.Fatalf("runs = %+v, want one completion run", runs)
	}
}

// TestBotChildChatErrorReachesParent: an anomaly in the brief turn is also
// news. The bot must see the error state once even though it started the turn.
func TestBotChildChatErrorReachesParent(t *testing.T) {
	f := botChildCompletionFixture(t)

	f.app.markBotTurnSource(f.work.meta.ID, "p1")
	f.app.botChatTurnError(f.work, "sidecar crashed")

	pending := botEventPending(t, f)
	if len(pending) != 1 {
		t.Fatalf("pending = %+v, want one anomaly event", pending)
	}
	event := pending[0]
	if event.ChatID != f.work.meta.ID || event.State != "error" {
		t.Fatalf("error event = %+v", event)
	}
	if !strings.Contains(string(event.Payload), "sidecar crashed") {
		t.Fatalf("payload does not carry the cause: %s", event.Payload)
	}

	f.app.botChatTurnError(f.work, "sidecar crashed")
	if pending := botEventPending(t, f); len(pending) != 1 {
		t.Fatalf("repeated error enqueued %d events: %+v", len(pending), pending)
	}
}

// TestBotChildChatWorkerTurnDuringBotTurnReachesParent: a worker turn inside a
// chat_new child can end before the brief turn ends. The bot started the brief
// turn, but the worker's turn is still news, so the same attribution that
// suppresses a non-child chat must not swallow it.
func TestBotChildChatWorkerTurnDuringBotTurnReachesParent(t *testing.T) {
	f := botChildCompletionFixture(t)
	f.app.markBotTurnSource(f.work.meta.ID, "p1")
	terminal := parkedTerminal("t7", "live", 3, parkLabels(f.work.meta.ID))

	if !f.app.routeParkWakeToBot(f.work, terminal, 3, "done", "turn") {
		t.Fatal("the child chat was not routed to the inbox")
	}
	pending := botEventPending(t, f)
	if len(pending) != 1 || pending[0].ChatID != f.work.meta.ID || pending[0].State != "done" ||
		pending[0].TurnID != "t7#3" {
		t.Fatalf("worker turn event = %+v", pending)
	}

	// Repeating the same worker turn stays one event.
	f.app.routeParkWakeToBot(f.work, terminal, 3, "done", "turn")
	if pending := botEventPending(t, f); len(pending) != 1 {
		t.Fatalf("repeated worker turn enqueued %d events: %+v", len(pending), pending)
	}
}

// TestBotChildChatWatchIsCoveredWithoutSlot: chat_new children are owned, so
// their state already flows without a watch. chat_watch must say so instead of
// spending the last slot or failing at the cap.
func TestBotChildChatWatchIsCoveredWithoutSlot(t *testing.T) {
	f := newBotToolFixture(t)
	old := botWatchLimit
	botWatchLimit = 1
	t.Cleanup(func() { botWatchLimit = old })

	// A chat the bot did not create takes the only slot.
	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": f.person.meta.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if first := raw.(botWatchResult); !first.Watching || !first.Added || first.Watched != 1 {
		t.Fatalf("first watch %+v", first)
	}

	// The child is already reported through ownership, so the call succeeds
	// without consuming the full registry.
	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatWatch, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID,
	}))
	if err != nil {
		t.Fatalf("child watch at the cap: %v", err)
	}
	child := raw.(botWatchResult)
	if !child.Watching || child.Added || child.Watched != 1 || child.Limit != 1 {
		t.Fatalf("child watch %+v", child)
	}

	root, err := BotRuntimeRoot("p1")
	if err != nil {
		t.Fatal(err)
	}
	watches, err := loadBotWatches(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(watches) != 1 || watches[0].ChatID != f.person.meta.ID {
		t.Fatalf("watches = %+v, want only the person chat", watches)
	}
}
