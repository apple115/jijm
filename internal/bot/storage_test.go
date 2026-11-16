package bot

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStateFilesArePrivateAndHumanReadable(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	engine, err := Open(root, RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		return RunResult{SessionID: "session-1", Summary: "did the thing"}, nil
	}), WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.ScheduleFollowUp("c1", testNow.Add(time.Minute), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Outbox().Enqueue(Outbound{ChatID: "c1", Class: ClassWaiting, Text: "review please"}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{
		inboxPath(root),
		inboxStatePath(root),
		runsPath(root),
		timersPath(root),
		outboxPath(root),
	} {
		if mode := mustFileMode(t, path); mode != 0600 {
			t.Errorf("%s mode = %o, want 0600", path, mode)
		}
	}
	if mode := mustFileMode(t, root); mode&0077 != 0 {
		t.Errorf("root mode = %o, want private", mode)
	}

	outboxData, err := os.ReadFile(outboxPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(outboxData), "\n  \"version\": 1") {
		t.Fatalf("outbox is not indented JSON: %s", outboxData)
	}
	var file outboxFile
	if err := json.Unmarshal(outboxData, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Messages) != 1 || file.Messages[0].Text != "review please" {
		t.Fatalf("outbox file = %+v", file)
	}

	inboxData, err := os.ReadFile(inboxPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(inboxData), "\n") != 1 {
		t.Fatalf("inbox should be one compact JSONL record: %q", inboxData)
	}
}

func TestOpenMovesRunsRecordAfterSuccessfulTick(t *testing.T) {
	root := t.TempDir()
	clock := newFakeClock(testNow)
	engine, err := Open(root, RunnerFunc(func(ctx context.Context, req RunRequest) (RunResult, error) {
		return RunResult{SessionID: "s1", Summary: "ok"}, nil
	}), WithClock(clock))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	result, err := engine.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	record, ok := engine.Runs().Record(result.RunID)
	if !ok {
		t.Fatalf("missing run record %q", result.RunID)
	}
	if record.Status != RunStatusCompleted || record.SessionID != "s1" || record.Summary != "ok" || record.FinishedAt == nil {
		t.Fatalf("completed record = %+v", record)
	}
	if len(record.EventIDs) != 1 || record.EventIDs[0] == "" {
		t.Fatalf("event ids = %v", record.EventIDs)
	}
	if len(record.ChatIDs) != 1 || record.ChatIDs[0] != "c1" {
		t.Fatalf("chat ids = %v", record.ChatIDs)
	}
}

func TestTruncatedSnapshotsDoNotBlockOpen(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{inboxStatePath(root), timersPath(root), outboxPath(root), runsPath(root)} {
		if err := os.WriteFile(path, []byte(`{"version":1,"timers":[`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	clock := newFakeClock(testNow)
	engine, err := Open(root, nil, WithClock(clock))
	if err != nil {
		t.Fatalf("Open with truncated snapshots: %v", err)
	}
	if len(engine.Timers().All()) != 0 || engine.Outbox().Len() != 0 {
		t.Fatalf("truncated state was not ignored: timers=%+v outbox=%+v", engine.Timers().All(), engine.Outbox().Pending())
	}
	if engine.Inbox().Cursor() != 0 {
		t.Fatalf("truncated inbox cursor = %d, want 0", engine.Inbox().Cursor())
	}
	if _, _, err := engine.Enqueue(Event{Type: "turn.end", ChatID: "c1"}); err != nil {
		t.Fatalf("append after truncated state: %v", err)
	}
}
