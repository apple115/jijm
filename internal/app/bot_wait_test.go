package app

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
)

func TestHandleBotToolWaitSchedulesOneWakePerChat(t *testing.T) {
	f := newBotToolFixture(t)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 10,
		"reason":     "回来看 CI",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var first struct {
		TimerID   string `json:"timer_id"`
		ChatID    string `json:"chat_id"`
		FireAt    string `json:"fire_at"`
		InMinutes int    `json:"in_minutes"`
	}
	body, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatal(err)
	}
	if first.TimerID != "wake-"+f.bot.meta.ID || first.ChatID != f.bot.meta.ID || first.InMinutes != 10 {
		t.Fatalf("wait result = %+v", first)
	}
	fireAt, err := time.Parse(time.RFC3339, first.FireAt)
	if err != nil {
		t.Fatalf("fire_at %q: %v", first.FireAt, err)
	}
	if d := time.Until(fireAt); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("fire_at %s is %v away", fireAt, d)
	}

	timers := botTimersForTest(t, f)
	if len(timers) != 1 {
		t.Fatalf("timers after first wait = %+v", timers)
	}
	if timers[0].ID != first.TimerID || timers[0].ChatID != f.bot.meta.ID ||
		timers[0].EventType != "timer.follow_up" {
		t.Fatalf("first timer = %+v", timers[0])
	}
	if !strings.Contains(string(timers[0].Payload), "回来看 CI") {
		t.Fatalf("timer payload = %s", timers[0].Payload)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 20,
		"reason":     "再看一次",
	})); err != nil {
		t.Fatal(err)
	}
	timers = botTimersForTest(t, f)
	if len(timers) != 1 || !timers[0].FireAt.After(fireAt) {
		t.Fatalf("timers after replacing wait = %+v", timers)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 5,
		"reason":     "检查工作 chat",
		"chat_id":    f.work.meta.ID,
	})); err != nil {
		t.Fatal(err)
	}
	timers = botTimersForTest(t, f)
	if len(timers) != 2 {
		t.Fatalf("timers after waiting on two chats = %+v", timers)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 5,
		"reason":     "越界",
		"chat_id":    f.other.meta.ID,
	})); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign chat error = %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 0,
		"reason":     "太短",
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("zero minutes error = %v", err)
	}
	if _, err := f.app.handleBotTool(f.bot.meta.ID, "wait", botToolJSON(t, map[string]any{
		"in_minutes": 5,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("missing reason error = %v", err)
	}
}

func TestGoalUpdateSchedulesAndCancelsGoalCheck(t *testing.T) {
	f := newBotToolFixture(t)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"title": "发布 v1",
		"plan":  []map[string]any{{"text": "实现工具"}, {"text": "写测试", "done": true}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	created := raw.(botToolGoalResult)

	timers := botTimersForTest(t, f)
	if len(timers) != 1 {
		t.Fatalf("timers after active goal = %+v", timers)
	}
	timer := timers[0]
	if timer.ID != "goal-"+created.GoalID || timer.EventType != "goal.check" {
		t.Fatalf("goal timer = %+v", timer)
	}
	if d := time.Until(timer.FireAt); d < 29*time.Minute || d > 31*time.Minute {
		t.Fatalf("goal check is %v away", d)
	}
	if !strings.Contains(string(timer.Payload), created.GoalID) {
		t.Fatalf("goal timer payload = %s", timer.Payload)
	}

	// A second update replaces the same timer instead of stacking another.
	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"goal_id": created.GoalID,
		"plan":    []map[string]any{{"text": "实现工具"}, {"text": "写测试"}},
	})); err != nil {
		t.Fatal(err)
	}
	if timers = botTimersForTest(t, f); len(timers) != 1 {
		t.Fatalf("timers after second goal update = %+v", timers)
	}

	if _, err := f.app.handleBotTool(f.bot.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"goal_id":  created.GoalID,
		"status":   "done",
		"progress": "发布完成",
	})); err != nil {
		t.Fatal(err)
	}
	if timers = botTimersForTest(t, f); len(timers) != 0 {
		t.Fatalf("timers after done goal = %+v", timers)
	}
}

func botTimersForTest(t *testing.T, f *botToolFixture) []bot.Timer {
	t.Helper()
	rt, err := f.app.botRuntimeFor("p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	return rt.Engine().Timers().All()
}
