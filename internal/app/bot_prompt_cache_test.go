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
	system := botSystemPrompt(snap, snap.PromptParts(bot.RunRequest{}))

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
	if !strings.Contains(system, "简短的中文确认") {
		t.Fatal("the rule lost the instruction to confirm before calling tools")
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

	a := botSystemPrompt(morning, morning.PromptParts(bot.RunRequest{}))
	b := botSystemPrompt(evening, evening.PromptParts(bot.RunRequest{}))
	c := botSystemPrompt(nextDay, nextDay.PromptParts(bot.RunRequest{}))
	if a != b || a != c {
		t.Fatal("the system prompt changes with the clock")
	}
	for _, unwanted := range []string{"Current date:", "Current time:"} {
		if strings.Contains(a, unwanted) {
			t.Fatalf("the system prompt carries %q: %s", unwanted, a)
		}
	}
}
