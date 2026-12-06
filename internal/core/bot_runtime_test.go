package core

import (
	"os"
	"path/filepath"
	"testing"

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
