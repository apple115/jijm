package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/bot"
)

func TestOpenBotRuntimePersistsInSQLite(t *testing.T) {
	root := t.TempDir()
	cfg := BotRuntimeConfig{ProjectID: "p1", Root: root}
	rt, err := OpenBotRuntime(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rt.Enqueue(bot.Event{ID: "e1", Type: "turn.end", ChatID: "c1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, BotRuntimeDBFileName)); err != nil {
		t.Fatalf("runtime database: %v", err)
	}

	reopened, err := OpenBotRuntime(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	pending := reopened.Engine().Inbox().Pending(0)
	if len(pending) != 1 || pending[0].ID != "e1" {
		t.Fatalf("pending after reopen = %+v", pending)
	}
}

func TestOpenBotRuntimeUsesConfiguredDatabasePath(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "custom", "state.db")
	rt, err := OpenBotRuntime(BotRuntimeConfig{ProjectID: "p1", Root: root, DBPath: dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("configured database: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, BotRuntimeDBFileName)); !os.IsNotExist(err) {
		t.Fatalf("default database unexpectedly created: %v", err)
	}
}

func TestBotRuntimeHoldingUpdatesSchedulesAndClearsFlushTimer(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clock := bot.ClockFunc(func() time.Time { return now })
	var prompts []string
	var nextResult BotTurnResult

	rt, err := OpenBotRuntime(BotRuntimeConfig{
		ProjectID: "p1",
		Root:      t.TempDir(),
		Clock:     clock,
		Turn: func(_ context.Context, _ BotRunSnapshot, text string) (BotTurnResult, error) {
			prompts = append(prompts, text)
			return nextResult, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	snap := BotRunSnapshot{
		ProjectID: "p1",
		BotChat:   Chat{ID: "bot1", Role: ChatRoleBot},
		Now:       now,
	}

	// Turn 1: Bot decides to hold updates.
	nextResult = BotTurnResult{Silence: string(bot.SilenceHoldingUpdates), HoldNote: "任务 A 已完成，等任务 B"}
	if _, _, err := rt.Enqueue(bot.Event{ID: "e1", Type: "chat_state", ChatID: "w1", TurnID: "t1", State: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Tick(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	timers := rt.Engine().Timers().All()
	if len(timers) != 1 || timers[0].ID != bot.HoldTimerID || timers[0].EventType != bot.HoldFlushEventType {
		t.Fatalf("timers after holding_updates = %+v", timers)
	}
	if !timers[0].FireAt.Equal(now.Add(bot.HoldFlushDelay)) {
		t.Fatalf("hold timer FireAt = %v, want %v", timers[0].FireAt, now.Add(bot.HoldFlushDelay))
	}

	// Turn 2: Time limit wake fires; Bot sees held note and replies -> timer cleared.
	now = now.Add(bot.HoldFlushDelay + time.Second)
	snap.Now = now
	nextResult = BotTurnResult{Reply: "任务 A 和 B 都已完成"}
	if _, err := rt.Tick(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "任务 A 已完成，等任务 B") {
		t.Fatalf("second turn prompt missing held note:\n%v", prompts)
	}
	if remaining := rt.Engine().Timers().All(); len(remaining) != 0 {
		t.Fatalf("hold timer was not cleared after reply: %+v", remaining)
	}

	// Turn 3: nothing_to_add does not schedule any hold timer.
	nextResult = BotTurnResult{Silence: string(bot.SilenceNothingToAdd)}
	if _, _, err := rt.Enqueue(bot.Event{ID: "e2", Type: "chat_state", ChatID: "w2", TurnID: "t2", State: "done"}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Tick(context.Background(), snap); err != nil {
		t.Fatal(err)
	}
	if remaining := rt.Engine().Timers().All(); len(remaining) != 0 {
		t.Fatalf("nothing_to_add unexpectedly scheduled timer: %+v", remaining)
	}
}
