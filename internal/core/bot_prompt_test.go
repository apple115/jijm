package core

import (
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
)

func TestBotPromptAdvertisesSelfScheduledWork(t *testing.T) {
	prompt := BotPrompt(BotPromptParts{})
	for _, want := range []string{
		"- wait: args",
		"goal.check",
		"Every run must end with a next step",
		"separate chat bubble",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt does not contain %q", want)
		}
	}
}

func TestFormatBotRecentHistoryCollapsesConsecutiveAssistantFragments(t *testing.T) {
	t1 := time.Date(2026, 12, 2, 13, 35, 0, 0, time.Local)
	t2 := time.Date(2026, 12, 2, 13, 54, 0, 0, time.Local)
	items := []ChatItem{
		{Kind: ChatUser, Text: "查一下 aefeb7ad", Time: t1},
		{Kind: ChatAssistant, Text: "收到，我先查。", Time: t2},
		{Kind: ChatAssistant, Text: "刚才超时了，重试。", Time: t2},
		{Kind: ChatAssistant, Text: "装机已成功并归档旧任务。", Time: t2},
	}
	got := FormatBotRecentHistory(items, nil)
	if !strings.Contains(got, "[User 13:35]: 查一下 aefeb7ad") {
		t.Fatalf("missing timestamped user entry: %s", got)
	}
	if strings.Count(got, "[Assistant 13:54]:") != 1 {
		t.Fatalf("expected consecutive assistant fragments to collapse into 1 entry: %s", got)
	}
	if !strings.Contains(got, "装机已成功并归档旧任务。") {
		t.Fatalf("missing trailing conclusion: %s", got)
	}
}

func TestBotEventsTextIncludesLiveChatStatus(t *testing.T) {
	snap := BotRunSnapshot{
		Now: time.Date(2026, 12, 2, 13, 54, 0, 0, time.UTC),
		Chats: []BoardChat{{
			ID: "aefeb7ad", Title: "装机验证", Turns: 5, Running: false,
		}},
	}
	req := bot.RunRequest{
		ID: "run-1",
		Groups: []bot.EventGroup{{
			ChatID: "aefeb7ad",
			Events: []bot.Event{{ID: "e1", Type: "timer.follow_up", ChatID: "aefeb7ad"}},
		}},
	}
	got := BotEventsText(snap, req)
	if !strings.Contains(got, "### chat aefeb7ad — 装机验证 [空闲, 5 turns]") {
		t.Fatalf("event header missing live chat status: %s", got)
	}
	turn := BotEventsTurn(got)
	if !strings.Contains(turn, "NOT a user message") {
		t.Fatalf("event turn missing background framing: %s", turn)
	}
}
