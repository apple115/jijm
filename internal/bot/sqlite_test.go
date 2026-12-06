package bot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func openSQLiteTestEngine(t *testing.T, dbPath string, runner Runner, opts ...Option) *Engine {
	t.Helper()
	engine, err := OpenSQLite(dbPath, runner, opts...)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	return engine
}

func TestSQLiteReopenPersistsInboxCursorAndAttempts(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	failing := RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		return RunResult{}, errors.New("boom")
	})
	engine := openSQLiteTestEngine(t, dbPath, failing, WithClock(clock), WithMaxAttempts(5))
	if _, _, err := engine.Enqueue(Event{ID: "e1", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.RunError != "boom" {
		t.Fatalf("tick = %+v", result)
	}
	if engine.Inbox().Cursor() != 0 || engine.Inbox().Attempts("e1") != 1 {
		t.Fatalf("cursor=%d attempts=%d", engine.Inbox().Cursor(), engine.Inbox().Attempts("e1"))
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	success := &recordingRunner{}
	reopened := openSQLiteTestEngine(t, dbPath, success, WithClock(clock), WithMaxAttempts(5))
	if reopened.Inbox().Cursor() != 0 || len(reopened.Inbox().Pending(0)) != 1 {
		t.Fatalf("after reopen cursor=%d pending=%d", reopened.Inbox().Cursor(), len(reopened.Inbox().Pending(0)))
	}
	if reopened.Inbox().Attempts("e1") != 1 {
		t.Fatalf("attempts after reopen = %d, want 1", reopened.Inbox().Attempts("e1"))
	}
	result, err = reopened.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || success.count() != 1 {
		t.Fatalf("reopened tick = %+v calls=%d", result, success.count())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	third := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock), WithMaxAttempts(5))
	if third.Inbox().Cursor() != 1 || len(third.Inbox().Pending(0)) != 0 {
		t.Fatalf("final cursor=%d pending=%d", third.Inbox().Cursor(), len(third.Inbox().Pending(0)))
	}
	if third.Inbox().Attempts("e1") != 0 {
		t.Fatalf("attempts after success = %d, want 0", third.Inbox().Attempts("e1"))
	}
	records := third.Runs().Latest()
	if len(records) != 2 || records[0].Status != RunStatusFailed || records[1].Status != RunStatusCompleted {
		t.Fatalf("run records = %+v", records)
	}
}

func TestSQLiteReopenPersistsTimersOutboxAndRuns(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	timer, err := engine.ScheduleFollowUp("c1", testNow.Add(time.Hour), []byte(`{"note":"check"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "review please"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{ID: "e1", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Tick(context.Background())
	if err != nil || !result.Ran {
		t.Fatalf("tick = %+v err=%v", result, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	timers := reopened.Timers().All()
	if len(timers) != 1 || timers[0].ID != timer.ID || !timers[0].FireAt.Equal(timer.FireAt) {
		t.Fatalf("timers after reopen = %+v", timers)
	}
	messages := reopened.Outbox().Pending()
	if len(messages) != 1 || messages[0].Text != "review please" || messages[0].Class != ClassWaiting {
		t.Fatalf("outbox after reopen = %+v", messages)
	}
	records := reopened.Runs().Latest()
	if len(records) != 1 || records[0].Status != RunStatusCompleted || records[0].SessionID != "" {
		t.Fatalf("runs after reopen = %+v", records)
	}
	if len(records[0].EventIDs) != 1 || records[0].EventIDs[0] != "e1" {
		t.Fatalf("run event ids = %v", records[0].EventIDs)
	}
}

func TestSQLiteCrashRecoveryMarksRunningInterrupted(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	engine := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	started := testNow.Add(-time.Minute)
	if err := engine.Runs().Append(RunRecord{ID: "r1", Status: RunStatusRunning, StartedAt: started}); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	record, ok := reopened.Runs().Record("r1")
	if !ok || record.Status != RunStatusInterrupted || record.FinishedAt == nil {
		t.Fatalf("record after reopen = %+v ok=%v", record, ok)
	}
	if record.StartedAt.UnixMilli() != started.UnixMilli() {
		t.Fatalf("started at = %v, want %v", record.StartedAt, started)
	}
}

func TestSQLiteDedupeCollapsesAcrossReopen(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	engine := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	first, appended, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"})
	if err != nil || !appended {
		t.Fatalf("first append: appended=%v err=%v", appended, err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	if reopened.Inbox().Len() != 1 {
		t.Fatalf("inbox len after reopen = %d, want 1", reopened.Inbox().Len())
	}
	dup, appended, err := reopened.Enqueue(Event{ID: "duplicate", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"})
	if err != nil || appended {
		t.Fatalf("duplicate appended=%v err=%v", appended, err)
	}
	if dup.ID != first.ID {
		t.Fatalf("duplicate id = %q, want %q", dup.ID, first.ID)
	}
	if reopened.Inbox().Len() != 1 {
		t.Fatalf("inbox len after duplicate = %d, want 1", reopened.Inbox().Len())
	}
}

func TestSQLiteTimerFiresAfterRestart(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	timer, err := engine.ScheduleFollowUp("c1", testNow.Add(5*time.Minute), []byte(`{"note":"check the build"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	result, err := reopened.Tick(context.Background())
	if err != nil || result.Ran || result.TimersFired != 0 {
		t.Fatalf("tick before due = %+v err=%v", result, err)
	}
	clock.Advance(5 * time.Minute)
	result, err = reopened.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Ran || result.TimersFired != 1 || runner.count() != 1 {
		t.Fatalf("tick at due = %+v calls=%d", result, runner.count())
	}
	event := runner.reqs[0].Events()[0]
	if event.Type != timerEventType || event.ChatID != "c1" || event.DedupeKey != fmt.Sprintf("timer:%s:%d", timer.ID, timer.FireAt.UnixNano()) {
		t.Fatalf("timer event = %+v", event)
	}
	if len(reopened.Timers().All()) != 0 {
		t.Fatalf("timers after fire = %+v", reopened.Timers().All())
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	final := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	if len(final.Timers().All()) != 0 || final.Inbox().Cursor() != 1 || len(final.Inbox().Pending(0)) != 0 {
		t.Fatalf("after final reopen timers=%d cursor=%d pending=%d",
			len(final.Timers().All()), final.Inbox().Cursor(), len(final.Inbox().Pending(0)))
	}
}

func TestSQLiteOutboxDispatchAndRateSurviveRestart(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	var sent []Outbound
	sender := SenderFunc(func(ctx context.Context, msg Outbound) error {
		sent = append(sent, msg)
		return nil
	})
	engine := openSQLiteTestEngine(t, dbPath, nil,
		WithClock(clock), WithSender(sender), WithRatePolicy(RatePolicy{PerChat: 10 * time.Second}))
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.DispatchOutbox(context.Background())
	if err != nil || len(result.Delivered) != 1 || len(sent) != 1 {
		t.Fatalf("first dispatch = %+v sent=%d err=%v", result, len(sent), err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, nil,
		WithClock(clock), WithSender(sender), WithRatePolicy(RatePolicy{PerChat: 10 * time.Second}))
	if _, err := reopened.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "second"}); err != nil {
		t.Fatal(err)
	}
	result, err = reopened.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 0 || len(result.Deferred) != 1 || len(sent) != 1 {
		t.Fatalf("rate-limited after restart = %+v sent=%d", result, len(sent))
	}
	clock.Advance(10 * time.Second)
	result, err = reopened.DispatchOutbox(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Delivered) != 1 || len(sent) != 2 || sent[1].Text != "second" {
		t.Fatalf("after window = %+v sent=%+v", result, sent)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	final := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock), WithRatePolicy(RatePolicy{PerChat: 10 * time.Second}))
	if final.Outbox().Len() != 0 {
		t.Fatalf("outbox after final reopen = %d", final.Outbox().Len())
	}
}

func TestSQLiteSchemaPrivacyAndWAL(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "bot.db")
	clock := newFakeClock(testNow)
	runner := &recordingRunner{}
	engine := openSQLiteTestEngine(t, dbPath, runner, WithClock(clock))
	if _, _, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done", Payload: json.RawMessage(`{"x":1}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.ScheduleFollowUp("c1", testNow.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	if mode := mustFileMode(t, dbPath); mode != 0600 {
		t.Errorf("database mode = %o, want 0600", mode)
	}
	if mode := mustFileMode(t, root); mode&0077 != 0 {
		t.Errorf("root mode = %o, want private", mode)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var journal string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}
	for _, table := range []string{"bot_events", "bot_state", "bot_timers", "bot_outbox", "bot_runs"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("table %s missing", table)
		}
	}
	var payload []byte
	if err := db.QueryRow(`SELECT payload FROM bot_events`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var event Event
	if err := json.Unmarshal(payload, &event); err != nil {
		t.Fatalf("event payload is not JSON: %v", err)
	}
	if event.ChatID != "c1" || string(event.Payload) != `{"x":1}` {
		t.Fatalf("event payload = %+v", event)
	}
	var cursor int
	var attempts, rate string
	if err := db.QueryRow(`SELECT cursor, attempts, outbox_rate FROM bot_state WHERE id = 1`).Scan(&cursor, &attempts, &rate); err != nil {
		t.Fatal(err)
	}
	if cursor != 1 || attempts == "" || rate == "" {
		t.Fatalf("bot_state cursor=%d attempts=%q rate=%q", cursor, attempts, rate)
	}
	var timers, messages, runs int
	for table, dst := range map[string]*int{"bot_timers": &timers, "bot_outbox": &messages, "bot_runs": &runs} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	if timers != 1 || messages != 1 || runs != 2 {
		t.Fatalf("rows timers=%d outbox=%d runs=%d", timers, messages, runs)
	}
}

func TestSQLiteImportsLegacyFileState(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	fileEngine, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, appended, err := fileEngine.Enqueue(Event{ID: "legacy-1", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil || !appended {
		t.Fatalf("legacy enqueue appended=%v err=%v", appended, err)
	}
	if _, err := fileEngine.ScheduleFollowUp("c1", testNow.Add(time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := fileEngine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "legacy note"}); err != nil {
		t.Fatal(err)
	}
	if err := fileEngine.Runs().Append(RunRecord{ID: "legacy-run", Status: RunStatusCompleted, StartedAt: testNow}); err != nil {
		t.Fatal(err)
	}

	dbPath := filepath.Join(root, "bot.db")
	engine := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	if engine.Inbox().Len() != 1 || len(engine.Inbox().Pending(0)) != 1 {
		t.Fatalf("imported inbox len=%d pending=%d", engine.Inbox().Len(), len(engine.Inbox().Pending(0)))
	}
	if got := eventIDs(engine.Inbox().Pending(0)); !slices.Equal(got, []string{"legacy-1"}) {
		t.Fatalf("imported pending = %v", got)
	}
	if timers := engine.Timers().All(); len(timers) != 1 {
		t.Fatalf("imported timers = %+v", timers)
	}
	if messages := engine.Outbox().Pending(); len(messages) != 1 || messages[0].Text != "legacy note" {
		t.Fatalf("imported outbox = %+v", messages)
	}
	if records := engine.Runs().Latest(); len(records) != 1 || records[0].ID != "legacy-run" {
		t.Fatalf("imported runs = %+v", records)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}

	reopened := openSQLiteTestEngine(t, dbPath, nil, WithClock(clock))
	if reopened.Inbox().Len() != 1 || len(reopened.Timers().All()) != 1 || reopened.Outbox().Len() != 1 || len(reopened.Runs().Latest()) != 1 {
		t.Fatalf("second open re-imported state: inbox=%d timers=%d outbox=%d runs=%d",
			reopened.Inbox().Len(), len(reopened.Timers().All()), reopened.Outbox().Len(), len(reopened.Runs().Latest()))
	}
}

func TestSQLiteEmptyPathIsRejected(t *testing.T) {
	if _, err := OpenSQLite("", nil); err == nil {
		t.Fatal("OpenSQLite accepted an empty path")
	}
}
