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

// TestBotSystemPromptKeepsTheClockOutOfTheCachePrefix checks that the scene
// carries the day, not the minute: two runs on the same day must produce the
// same system prompt so the provider prefix cache can hit, while a run on the
// next day still sees a different date.
func TestBotSystemPromptKeepsTheClockOutOfTheCachePrefix(t *testing.T) {
	morning := botTestSnapshot(t)
	morning.Now = time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	evening := botTestSnapshot(t)
	evening.Now = time.Date(2026, 11, 16, 21, 30, 0, 0, time.UTC)
	nextDay := botTestSnapshot(t)
	nextDay.Now = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

	a := botSystemPrompt(morning, morning.promptParts(bot.RunRequest{}))
	b := botSystemPrompt(evening, evening.promptParts(bot.RunRequest{}))
	if a != b {
		t.Fatalf("same-day prompts differ:\n--- 09:00 ---\n%s\n--- 21:30 ---\n%s", a, b)
	}
	if !strings.Contains(a, "Current date: 2026-11-16") {
		t.Fatalf("the scene lost the current date: %s", a)
	}
	if strings.Contains(a, "Current time:") {
		t.Fatalf("the system prompt still carries a clock: %s", a)
	}
	c := botSystemPrompt(nextDay, nextDay.promptParts(bot.RunRequest{}))
	if c == a {
		t.Fatal("the next day still produces the same system prompt")
	}
	if !strings.Contains(c, "Current date: 2026-11-17") {
		t.Fatalf("the next day scene does not name its date: %s", c)
	}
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
