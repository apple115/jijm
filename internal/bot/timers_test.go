package bot

import (
	"context"
	"encoding/json"
	"fmt"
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
