package app

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
	"jijm/internal/claude"
)

// TestBotPromptPutsThinkFirstBeforeEveryToolCall checks the rule that makes a
// bot say one visible line before its first tool call (perf: first visible text
// 12.4s -> 5.6s median). It goes first in the Instructions section so the Bot
// record instructions cannot bury it.
func TestBotPromptPutsThinkFirstBeforeEveryToolCall(t *testing.T) {
	snap := botTestSnapshot(t)
	snap.Bot.Instructions = "只派活，不搬砖。"
	system := botSystemPrompt(snap, snap.promptParts(bot.RunRequest{}))

	rule := claude.BotThinkFirstRule
	if rule == "" {
		t.Fatal("BotThinkFirstRule is empty")
	}
	at := strings.Index(system, rule)
	if at < 0 {
		t.Fatal("the bot system prompt does not carry the think-first rule")
	}
	if own := strings.Index(system, "只派活，不搬砖。"); own >= 0 && own < at {
		t.Fatal("the Bot record instructions precede the think-first rule")
	}
	if !strings.Contains(system, "确认之后再调用工具") {
		t.Fatal("the rule lost the instruction to call the tool after confirming")
	}
}

// TestBotSystemPromptCarriesNoClock checks that the scene carries no time at
// all: it is the system prompt prefix, so a date here both missed the provider
// cache and went stale in a long-lived sidecar. Every bot turn carries the
// exact local time instead.
func TestBotSystemPromptCarriesNoClock(t *testing.T) {
	morning := botTestSnapshot(t)
	morning.Now = time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	evening := botTestSnapshot(t)
	evening.Now = time.Date(2026, 11, 16, 21, 30, 0, 0, time.UTC)
	nextDay := botTestSnapshot(t)
	nextDay.Now = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	a := botSystemPrompt(morning, morning.promptParts(bot.RunRequest{}))
	b := botSystemPrompt(evening, evening.promptParts(bot.RunRequest{}))
	c := botSystemPrompt(nextDay, nextDay.promptParts(bot.RunRequest{}))
	if a != b || a != c {
		t.Fatal("the system prompt changes with the clock")
	}
	for _, unwanted := range []string{"Current date:", "Current time:"} {
		if strings.Contains(a, unwanted) {
			t.Fatalf("the system prompt carries %q: %s", unwanted, a)
		}
	}
}

// TestBotTypedTurnCarriesTheLocalClock checks the other half: a turn typed
// straight into a bot chat gets the local exact time on the wire, in the
// offset form that also names the local day. A work chat is unchanged.
func TestBotTypedTurnCarriesTheLocalClock(t *testing.T) {
	now := time.Date(2026, 11, 19, 0, 30, 0, 0, time.FixedZone("CST", 8*3600))
	got := botTurnText(ChatRoleBot, "现在几点？", now)
	want := "Current time: 2026-11-19T00:30:00+08:00\n\n现在几点？"
	if got != want {
		t.Fatalf("bot turn wire text = %q, want %q", got, want)
	}
	if got := botTurnText(ChatRoleWork, "现在几点？", now); got != "现在几点？" {
		t.Fatalf("a work turn was rewritten: %q", got)
	}
}

// TestBotTypedTurnKeepsTheClockOffTheRow checks the send path itself: the
// sidecar receives the timestamped text while the stored row keeps exactly
// what the person typed.
func TestBotTypedTurnKeepsTheClockOffTheRow(t *testing.T) {
	a := New("")
	c := newChatState("bot", "")
	c.meta.Role = ChatRoleBot
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	orch := &fakeOrch{turns: make(chan string, 1)}
	c.orch = orch
	c.generation = 7
	a.sendTurnFor(c, "现在几点？", nil, "")
	var wire string
	select {
	case wire = <-orch.turns:
	case <-time.After(2 * time.Second):
		t.Fatal("the bot turn was never written")
	}
	if !strings.HasPrefix(wire, "Current time: ") || !strings.HasSuffix(wire, "\n\n现在几点？") {
		t.Fatalf("wire text = %q", wire)
	}
	row := c.items[0]
	if row.Kind != ChatUser || row.Text != "现在几点？" {
		t.Fatalf("the visible row changed: %+v", row)
	}
	a.disarmTurnWatchdog(c)
}

// TestBotEventsTurnCarriesTheCurrentTime checks the trade that makes the system
// prompt stable: the exact clock moves to the run user turn.
func TestBotEventsTurnCarriesTheCurrentTime(t *testing.T) {
	snap := botTestSnapshot(t)
	snap.Now = time.Date(2026, 11, 16, 10, 0, 0, 0, time.UTC)
	req := bot.RunRequest{ID: "run-1", Groups: []bot.EventGroup{{
		ChatID: "cccc0001",
		Events: []bot.Event{{
			ID: "evt-1", Type: "chat_state", ChatID: "cccc0001", State: "done",
			At: time.Date(2026, 11, 16, 9, 59, 0, 0, time.UTC),
		}},
	}}}
	turn := claude.BotEventsTurn(botEventsText(snap, req))
	if !strings.Contains(turn, "Current time: 2026-11-16T10:00:00Z") {
		t.Fatalf("the event turn lost the current time: %s", turn)
	}
	if !strings.Contains(turn, "chat_state") {
		t.Fatalf("the event turn lost its batch: %s", turn)
	}
}
