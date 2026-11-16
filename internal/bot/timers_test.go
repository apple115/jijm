package bot

import (
	"context"
	"encoding/json"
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
	if event.DedupeKey != "timer:"+timer.ID {
		t.Fatalf("timer event dedupe key = %q", event.DedupeKey)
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
