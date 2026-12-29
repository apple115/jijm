package core

import (
	"encoding/json"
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

func TestBotPromptNamesTheBotsPosition(t *testing.T) {
	single := BotPrompt(BotPromptParts{BotName: "PM", ProjectID: "p1", ProjectName: "jijm"})
	if !strings.Contains(single, "You belong to that project and to no other") {
		t.Fatalf("single-project bot lost its position: %s", single)
	}
	if strings.Contains(single, "only your own storage") {
		t.Fatal("a single-project bot called its project storage")
	}

	home := BotPrompt(BotPromptParts{
		BotName: "Lead", ProjectID: "home", ProjectName: "Lead",
		MultiProject: true, BotHome: true,
	})
	if !strings.Contains(home, "only your own storage") {
		t.Fatalf("a standalone bot did not name its home as storage: %s", home)
	}
	if strings.Contains(home, "You belong to that project") {
		t.Fatal("a standalone bot claimed its home was its work project")
	}

	owner := BotPrompt(BotPromptParts{
		BotName: "Helper", ProjectID: "client", ProjectName: "Client",
		MultiProject: true,
	})
	if strings.Contains(owner, "only your own storage") {
		t.Fatal("a bot with a work project home called that project storage")
	}
	if !strings.Contains(owner, "You also work in the projects listed") {
		t.Fatalf("a multi-project bot did not name its added projects: %s", owner)
	}

	for _, want := range []string{
		`project_board: args {"project_id"`,
		`chat_new: args {"project_id"`,
		`"scope":"bot|project|project_shared|global"`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("multi-project tool list does not contain %q", want)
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

func TestBotSceneIsolatesActiveChatsAndListsPeerBots(t *testing.T) {
	iosBot := Bot{ID: "bot-ios", ProjectID: "p1", Name: "iOS Bot", Instructions: "负责 iOS 客户端和 TestFlight"}
	beBot := Bot{ID: "bot-be", ProjectID: "p1", Name: "后端 Bot", Instructions: "负责 Go API 和数据库"}
	snap := BotRunSnapshot{
		ProjectID:   "p1",
		ProjectName: "jijm",
		Bot:         iosBot,
		PeerBots:    []Bot{beBot},
		Chats: []BoardChat{
			{ID: "c1", Title: "修 iOS 列表卡顿", ProjectID: "p1", Role: ChatRoleWork, BotID: "bot-ios", Turns: 3, Running: true},
			{ID: "c2", Title: "改后端鉴权", ProjectID: "p1", Role: ChatRoleWork, BotID: "bot-be", Turns: 4, Running: true},
			{ID: "c3", Title: "用户自建对话", ProjectID: "p1", Role: ChatRoleWork, BotID: "", Turns: 2},
		},
	}
	scene := BotPromptPartsFor(snap, bot.RunRequest{}).Scene
	if !strings.Contains(scene, "Other bots in this project") || !strings.Contains(scene, "后端 Bot: 负责 Go API 和数据库") {
		t.Fatalf("scene missing peer bot directory:\n%s", scene)
	}
	if !strings.Contains(scene, "修 iOS 列表卡顿") {
		t.Fatalf("scene missing own active chat:\n%s", scene)
	}
	if strings.Contains(scene, "改后端鉴权") || strings.Contains(scene, "用户自建对话") {
		t.Fatalf("scene leaked other bot or unowned chats into Active chats:\n%s", scene)
	}
}

func TestBotPromptDocumentsPhoneNotify(t *testing.T) {
	prompt := BotPrompt(BotPromptParts{})
	for _, want := range []string{"- notify: args", "Bark", "never for routine progress"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt does not contain %q", want)
		}
	}
}

func TestBotCronEventPreservesFullInstruction(t *testing.T) {
	instruction := strings.Repeat("看", 1990) + "检查项目"
	payload, err := json.Marshal(bot.CronEvent{Instruction: instruction})
	if err != nil {
		t.Fatal(err)
	}
	got := BotEventsText(BotRunSnapshot{}, bot.RunRequest{
		Groups: []bot.EventGroup{{Events: []bot.Event{{Type: bot.CronEventType, Payload: payload}}}},
	})
	if !strings.Contains(got, instruction) {
		t.Fatal("bot turn truncated the cron instruction")
	}
}

func TestBotSceneIncludesRecentUserChatsWithoutLeakingOtherBots(t *testing.T) {
	iosBot := Bot{ID: "bot-ios", ProjectID: "p1", Name: "iOS Bot"}
	snap := BotRunSnapshot{
		ProjectID:   "p1",
		ProjectName: "jijm",
		Bot:         iosBot,
		Chats: []BoardChat{
			{ID: "u1", Title: "我自己排查缓存问题", ProjectID: "p1", Role: ChatRoleUser, Turns: 4, UpdatedMS: 2000},
			{ID: "b2", Title: "别的 Bot 的任务", ProjectID: "p1", Role: ChatRoleWork, BotID: "bot-be", Turns: 3, UpdatedMS: 3000},
		},
	}
	scene := BotPromptPartsFor(snap, bot.RunRequest{}).Scene
	if !strings.Contains(scene, "Recent user chats") || !strings.Contains(scene, "我自己排查缓存问题") {
		t.Fatalf("scene missing recent user chat:\n%s", scene)
	}
	if strings.Contains(scene, "别的 Bot 的任务") {
		t.Fatalf("scene leaked other bot work chat:\n%s", scene)
	}
}

func TestClassifyUserPresenceAndEventsText(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 30, 0, 0, time.UTC)
	if got := ClassifyUserPresence(now.Add(-20*time.Second), now); got != PresenceActive {
		t.Fatalf("20s ago = %q, want active", got)
	}
	if got := ClassifyUserPresence(now.Add(-5*time.Minute), now); got != PresenceNormal {
		t.Fatalf("5m ago = %q, want normal", got)
	}
	if got := ClassifyUserPresence(now.Add(-45*time.Minute), now); got != PresenceAway {
		t.Fatalf("45m ago = %q, want away", got)
	}
	snap := BotRunSnapshot{Now: now, LastUserAt: now.Add(-15 * time.Second)}
	req := bot.RunRequest{
		ID:     "run-2",
		Groups: []bot.EventGroup{{ChatID: "c1", Events: []bot.Event{{ID: "e1", Type: "chat_state", State: "done"}}}},
	}
	text := BotEventsText(snap, req)
	if !strings.Contains(text, "User presence: active") {
		t.Fatalf("BotEventsText missing active presence:\n%s", text)
	}
}
