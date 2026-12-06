package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func TestFollowUpTimerFiresIntoInbox(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	timer, err := engine.ScheduleFollowUp("c1", testNow.Add(5*time.Minute), []byte(`{"note":"check the build"}`))
	if err != nil {
		t.Fatal(err)
	}
	if timer.ID == "" || timer.EventType != timerEventType {
		t.Fatalf("timer = %+v", timer)
	}

	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Ran || result.TimersFired != 0 || len(engine.Timers().All()) != 1 {
		t.Fatalf("tick before due = %+v timers=%d", result, len(engine.Timers().All()))
	}

	clock.Advance(5 * time.Minute)
	due := engine.Due(clock.Now())
	if len(due) != 1 || due[0].ID != timer.ID {
		t.Fatalf("due = %+v", due)
	}
	result, err = engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.TimersFired != 1 {
		t.Fatalf("tick at due = %+v", result)
	}
	if len(engine.Timers().All()) != 0 {
		t.Fatalf("timers after firing = %+v", engine.Timers().All())
	}
	req := runner.reqs[0]
	if len(req.Groups) != 1 || len(req.Groups[0].Events) != 1 {
		t.Fatalf("run groups = %+v", req.Groups)
	}
	event := req.Groups[0].Events[0]
	if event.Type != timerEventType || event.ChatID != "c1" || event.State != "due" {
		t.Fatalf("timer event = %+v", event)
	}
	if want := fmt.Sprintf("timer:%s:%d", timer.ID, timer.FireAt.UnixNano()); event.DedupeKey != want {
		t.Fatalf("timer event dedupe key = %q, want %q", event.DedupeKey, want)
	}
	var payload timerEventPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.TimerID != timer.ID || string(payload.Payload) != `{"note":"check the build"}` {
		t.Fatalf("timer event payload = %+v", payload)
	}
	if got := eventIDs(engine.Inbox().Pending(0)); len(got) != 0 {
		t.Fatalf("pending after timer run = %v", got)
	}

	// Firing is durable: a restart must not resurrect the timer.
	reopened, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if len(reopened.Timers().All()) != 0 {
		t.Fatalf("timers after restart = %+v", reopened.Timers().All())
	}
}

func TestTimerUpsertReplacesThePendingWake(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	engine, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Timers().Upsert(Timer{
		ID: "wake-c1", ChatID: "c1", FireAt: testNow.Add(5 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Timers().Upsert(Timer{
		ID: "goal-g1", ChatID: "c2", FireAt: testNow.Add(3 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Timers().Upsert(Timer{
		ID: "wake-c1", ChatID: "c1", FireAt: testNow.Add(10 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	timers := engine.Timers().All()
	if len(timers) != 2 {
		t.Fatalf("timers after upsert = %+v", timers)
	}
	byID := map[string]Timer{}
	for _, timer := range timers {
		byID[timer.ID] = timer
	}
	if !byID["wake-c1"].FireAt.Equal(testNow.Add(10*time.Minute)) || !byID["goal-g1"].FireAt.Equal(testNow.Add(3*time.Minute)) {
		t.Fatalf("timers after upsert = %+v", timers)
	}
	if due := engine.Due(testNow.Add(8 * time.Minute)); len(due) != 1 || due[0].ID != "goal-g1" {
		t.Fatalf("old fire time still due = %+v", due)
	}
}

func TestSameTimerIDFiresAgainAfterUpsert(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Timers().Upsert(Timer{
		ID: "wake-c1", ChatID: "c1", FireAt: testNow.Add(5 * time.Minute),
		Payload: []byte(`{"reason":"first"}`),
	}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Minute)
	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.TimersFired != 1 {
		t.Fatalf("first firing = %+v", result)
	}

	if _, err := engine.Timers().Upsert(Timer{
		ID: "wake-c1", ChatID: "c1", FireAt: clock.Now().Add(5 * time.Minute),
		Payload: []byte(`{"reason":"second"}`),
	}); err != nil {
		t.Fatal(err)
	}
	clock.Advance(5 * time.Minute)
	result, err = engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.TimersFired != 1 {
		t.Fatalf("second firing = %+v", result)
	}
	if runner.count() != 2 {
		t.Fatalf("runs = %d, want 2", runner.count())
	}
}

func TestTimerSurvivesRestartWhenNotDue(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	engine, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	timer, err := engine.ScheduleFollowUp("c9", testNow.Add(time.Hour), nil)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	timers := reopened.Timers().All()
	if len(timers) != 1 || timers[0].ID != timer.ID || !timers[0].FireAt.Equal(timer.FireAt) {
		t.Fatalf("timers after restart = %+v", timers)
	}
	if due := reopened.Due(testNow); len(due) != 0 {
		t.Fatalf("unexpected due timers = %+v", due)
	}
	clock.Advance(time.Hour)
	due := reopened.Due(clock.Now())
	if len(due) != 1 || !slices.Equal([]string{due[0].ID}, []string{timer.ID}) {
		t.Fatalf("due after clock advance = %+v", due)
	}
}

func TestCronTimerPersistsAndSkipsMissedOccurrences(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(time.Date(2026, 12, 3, 0, 59, 30, 0, time.UTC))
	runner := &recordingRunner{}
	engine, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	timer, err := engine.Timers().SaveCron("", "bot-chat", CronSchedule{
		Title: "Daily brief", Expression: "0 9 * * *", Zone: "Asia/Shanghai", Instruction: "Read the board.",
	})
	if err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	if !timer.FireAt.Equal(first) {
		t.Fatalf("first time = %v, want %v", timer.FireAt, first)
	}
	clock.Advance(30 * time.Second)
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runner.reqs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runner.reqs))
	}
	events := runner.reqs[0].Events()
	if len(events) != 1 || events[0].Type != "timer.cron" || events[0].ChatID != "bot-chat" {
		t.Fatalf("events = %+v", events)
	}

	clock.Advance(2*24*time.Hour + 10*time.Minute)
	engine, err = Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runner.reqs) != 1 {
		t.Fatalf("missed times created %d extra runs", len(runner.reqs)-1)
	}
	wantNext := time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC)
	timers := engine.Timers().All()
	if len(timers) != 1 || timers[0].ID != timer.ID || !timers[0].FireAt.Equal(wantNext) {
		t.Fatalf("timers after restart = %+v, want next %v", timers, wantNext)
	}
}

func TestCronTimerDoesNotRepeatAfterInboxWriteAndRestart(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(time.Date(2026, 12, 3, 8, 59, 0, 0, time.UTC))
	runner := &recordingRunner{}
	engine, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	rule, err := engine.Timers().SaveCron("", "bot-chat", CronSchedule{
		Title: "Daily brief", Expression: "0 9 * * *", Zone: "UTC", Instruction: "Read the board.",
	})
	if err != nil {
		t.Fatal(err)
	}
	timerFile := timersPath(root)
	before, err := os.ReadFile(timerFile)
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)
	if _, err := engine.Timers().FireDue(clock.Now(), engine.Inbox()); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after the inbox write and before the timer file update.
	if err := os.WriteFile(timerFile, before, 0600); err != nil {
		t.Fatal(err)
	}
	engine, err = Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runner.reqs) != 1 || len(runner.reqs[0].Events()) != 1 {
		t.Fatalf("runs after restart = %+v, want one event", runner.reqs)
	}
	event := runner.reqs[0].Events()[0]
	var payload CronEvent
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.TimerID != rule.ID || payload.Instruction != "Read the board." || !payload.ScheduledAt.Equal(rule.FireAt) {
		t.Fatalf("event payload = %+v", payload)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runner.reqs) != 1 {
		t.Fatalf("repeated runs = %d", len(runner.reqs))
	}
}
