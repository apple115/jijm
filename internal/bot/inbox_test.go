package bot

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"
)

func TestTickConsumesInOrderAndAdvancesOffset(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine, err := Open(root, runner, WithClock(clock), WithMaxEventsPerRun(10))
	if err != nil {
		t.Fatal(err)
	}
	e1, appended, err := engine.Enqueue(Event{ID: "e1", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"})
	if err != nil || !appended || e1.ID != "e1" {
		t.Fatalf("enqueue e1 = %+v appended=%v err=%v", e1, appended, err)
	}
	if _, appended, err := engine.Enqueue(Event{ID: "e2", Type: "worker.state", ChatID: "c2", TurnID: "t1", State: "blocked"}); err != nil || !appended {
		t.Fatalf("enqueue e2 appended=%v err=%v", appended, err)
	}

	// Enqueue is durable before any consumer runs.
	lines, err := readJSONLines[Event](inboxPath(root))
	if err != nil || len(lines) != 2 {
		t.Fatalf("inbox before Tick = %d lines, err=%v", len(lines), err)
	}
	if got := eventIDs(engine.Inbox().Pending(0)); !slices.Equal(got, []string{"e1", "e2"}) {
		t.Fatalf("pending before Tick = %v", got)
	}

	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.Events != 2 || result.Groups != 2 {
		t.Fatalf("tick result = %+v", result)
	}
	if runner.count() != 1 {
		t.Fatalf("runner calls = %d, want 1", runner.count())
	}
	req := runner.reqs[0]
	if got := eventIDs(req.Events()); !slices.Equal(got, []string{"e1", "e2"}) {
		t.Fatalf("run event order = %v", got)
	}
	if engine.Inbox().Cursor() != 2 || len(engine.Inbox().Pending(0)) != 0 {
		t.Fatalf("after success cursor=%d pending=%d", engine.Inbox().Cursor(), len(engine.Inbox().Pending(0)))
	}

	records, err := readJSONLines[RunRecord](runsPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Status != RunStatusRunning || records[1].Status != RunStatusCompleted {
		t.Fatalf("run journal = %+v", records)
	}

	// A restart must not replay a committed batch.
	reopened, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Inbox().Cursor() != 2 || len(reopened.Inbox().Pending(0)) != 0 {
		t.Fatalf("reopened cursor=%d pending=%d", reopened.Inbox().Cursor(), len(reopened.Inbox().Pending(0)))
	}
}

func TestDedupeCollapsesAndConsecutiveChatsMerge(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	in, err := OpenInbox(root, clock, 3)
	if err != nil {
		t.Fatal(err)
	}
	first, appended, err := in.Append(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"})
	if err != nil || !appended {
		t.Fatalf("append first: appended=%v err=%v", appended, err)
	}
	dup, appended, err := in.Append(Event{ID: "duplicate", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"})
	if err != nil || appended {
		t.Fatalf("duplicate appended=%v err=%v", appended, err)
	}
	if dup.ID != first.ID {
		t.Fatalf("duplicate returned id %q, want %q", dup.ID, first.ID)
	}
	if in.Len() != 1 {
		t.Fatalf("inbox len after duplicate = %d, want 1", in.Len())
	}
	if _, appended, err := in.Append(Event{Type: "turn.end", ChatID: "c1", TurnID: "t2", State: "done"}); err != nil || !appended {
		t.Fatalf("append c1t2: appended=%v err=%v", appended, err)
	}
	if _, appended, err := in.Append(Event{Type: "turn.end", ChatID: "c2", TurnID: "t1", State: "done"}); err != nil || !appended {
		t.Fatalf("append c2: appended=%v err=%v", appended, err)
	}
	if _, appended, err := in.Append(Event{Type: "turn.end", ChatID: "c1", TurnID: "t3", State: "done"}); err != nil || !appended {
		t.Fatalf("append c1t3: appended=%v err=%v", appended, err)
	}

	batch, err := in.Claim(10)
	if err != nil {
		t.Fatal(err)
	}
	if batch.Len() != 4 {
		t.Fatalf("batch len = %d, want 4", batch.Len())
	}
	if len(batch.Groups) != 3 {
		t.Fatalf("groups = %+v, want 3", batch.Groups)
	}
	if batch.Groups[0].ChatID != "c1" || len(batch.Groups[0].Events) != 2 {
		t.Fatalf("first group = %+v", batch.Groups[0])
	}
	if batch.Groups[1].ChatID != "c2" || len(batch.Groups[1].Events) != 1 {
		t.Fatalf("second group = %+v", batch.Groups[1])
	}
	if batch.Groups[2].ChatID != "c1" || len(batch.Groups[2].Events) != 1 {
		t.Fatalf("third group = %+v", batch.Groups[2])
	}

	if err := in.Complete(batch); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenInbox(root, clock, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, appended, err := reopened.Append(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil || appended {
		t.Fatalf("dedupe after restart appended=%v err=%v", appended, err)
	}
}

func TestEventBudgetLimitsOneBatch(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	in, err := OpenInbox(root, clock, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i, chat := range []string{"c1", "c2", "c3", "c4"} {
		if _, _, err := in.Append(Event{Type: "turn.end", ChatID: chat, TurnID: string(rune('a' + i)), State: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := in.Claim(2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Len() != 2 || len(first.Groups) != 2 {
		t.Fatalf("first batch = %+v", first)
	}
	if err := in.Complete(first); err != nil {
		t.Fatal(err)
	}
	second, err := in.Claim(2)
	if err != nil {
		t.Fatal(err)
	}
	if second.Len() != 2 || len(second.Groups) != 2 {
		t.Fatalf("second batch = %+v", second)
	}
	if err := in.Complete(second); err != nil {
		t.Fatal(err)
	}
	if len(in.Pending(0)) != 0 {
		t.Fatalf("pending after two batches = %d", len(in.Pending(0)))
	}
}

func TestInboxToleratesTruncatedFinalLine(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	path := inboxPath(root)
	content := `{"id":"a","type":"turn.end","chat_id":"c1"}` + "\n" + `{"id":"b","type":"turn.end","chat_id":"c2"`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	in, err := OpenInbox(root, clock, 3)
	if err != nil {
		t.Fatal(err)
	}
	if in.Len() != 1 {
		t.Fatalf("parsed len = %d, want 1", in.Len())
	}
	if _, appended, err := in.Append(Event{ID: "c", Type: "turn.end", ChatID: "c3"}); err != nil || !appended {
		t.Fatalf("append after truncated tail appended=%v err=%v", appended, err)
	}
	reopened, err := OpenInbox(root, clock, 3)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Len() != 2 {
		t.Fatalf("parsed len after append = %d, want 2", reopened.Len())
	}
	if got := eventIDs(reopened.Pending(0)); !slices.Equal(got, []string{"a", "c"}) {
		t.Fatalf("pending = %v", got)
	}
}

func TestTickSerializesRuns(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	started := make(chan struct{})
	release := make(chan struct{})
	runner := RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		close(started)
		<-release
		return RunResult{}, nil
	})
	engine, err := Open(root, runner, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := engine.Tick(context.Background())
		done <- err
	}()
	<-started
	if _, err := engine.Tick(context.Background()); !errors.Is(err, ErrRunInProgress) {
		t.Fatalf("second Tick error = %v, want ErrRunInProgress", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first Tick: %v", err)
	}
	if engine.Inbox().Cursor() != 1 {
		t.Fatalf("cursor = %d, want 1", engine.Inbox().Cursor())
	}
}

func TestCrashRecoveryRetriesPendingBatch(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	failing := RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		return RunResult{}, errors.New("runner stopped")
	})
	engine, err := Open(root, failing, WithClock(clock), WithMaxAttempts(5))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{ID: "e1", Type: "worker.state", ChatID: "c1", TurnID: "t1", State: "blocked"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.RunError != "runner stopped" {
		t.Fatalf("tick result = %+v", result)
	}
	if engine.Inbox().Cursor() != 0 || len(engine.Inbox().Pending(0)) != 1 {
		t.Fatalf("after failure cursor=%d pending=%d", engine.Inbox().Cursor(), len(engine.Inbox().Pending(0)))
	}
	if engine.Inbox().Attempts("e1") != 1 {
		t.Fatalf("attempts = %d, want 1", engine.Inbox().Attempts("e1"))
	}

	// The process stops here. A new Engine sees the same pending event and the
	// failed run record; the next successful run advances the offset.
	success := &recordingRunner{}
	restarted, err := Open(root, success, WithClock(clock), WithMaxAttempts(5))
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Inbox().Attempts("e1") != 1 {
		t.Fatalf("attempts after restart = %d, want 1", restarted.Inbox().Attempts("e1"))
	}
	if got := eventIDs(restarted.Inbox().Pending(0)); !slices.Equal(got, []string{"e1"}) {
		t.Fatalf("pending after restart = %v", got)
	}
	result, err = restarted.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || success.count() != 1 {
		t.Fatalf("restarted tick = %+v calls=%d", result, success.count())
	}
	if restarted.Inbox().Cursor() != 1 || len(restarted.Inbox().Pending(0)) != 0 {
		t.Fatalf("after recovery cursor=%d pending=%d", restarted.Inbox().Cursor(), len(restarted.Inbox().Pending(0)))
	}
	records := restarted.Runs().Latest()
	if len(records) != 2 || records[0].Status != RunStatusFailed || records[1].Status != RunStatusCompleted {
		t.Fatalf("run records = %+v", records)
	}
}

func TestCrashRecoveryMarksRunningRecordInterrupted(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	runs, err := OpenRuns(root)
	if err != nil {
		t.Fatal(err)
	}
	started := testNow.Add(-time.Minute)
	if err := runs.Append(RunRecord{ID: "r1", Status: RunStatusRunning, StartedAt: started}); err != nil {
		t.Fatal(err)
	}
	engine, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	record, ok := engine.Runs().Record("r1")
	if !ok || record.Status != RunStatusInterrupted || record.FinishedAt == nil {
		t.Fatalf("record = %+v ok=%v", record, ok)
	}
}

func TestRetryEscalatesToAnomaly(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	calls := 0
	runner := RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		calls++
		if calls <= 2 {
			return RunResult{}, errors.New("still failing")
		}
		return RunResult{}, nil
	})
	engine, err := Open(root, runner, WithClock(clock), WithMaxAttempts(2), WithMaxEventsPerRun(10))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{ID: "bad", Type: "worker.state", ChatID: "c1", TurnID: "t1", State: "blocked"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if engine.Inbox().Attempts("bad") != 1 || len(engine.Inbox().Pending(0)) != 1 {
		t.Fatalf("after first failure attempts=%d pending=%d", engine.Inbox().Attempts("bad"), len(engine.Inbox().Pending(0)))
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	pending := engine.Inbox().Pending(0)
	if len(pending) != 1 || pending[0].Type != TypeAnomaly {
		t.Fatalf("pending after escalation = %+v", pending)
	}
	if pending[0].ChatID != "c1" || pending[0].DedupeKey == "" {
		t.Fatalf("anomaly event = %+v", pending[0])
	}
	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || len(engine.Inbox().Pending(0)) != 0 {
		t.Fatalf("anomaly tick = %+v pending=%d", result, len(engine.Inbox().Pending(0)))
	}
	if calls != 3 {
		t.Fatalf("runner calls = %d, want 3", calls)
	}
}
