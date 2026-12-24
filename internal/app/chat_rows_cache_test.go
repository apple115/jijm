package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestChatRowsMemoReusesOneBuildPerChange(t *testing.T) {
	c := newChatState("chat 1", "")
	c.items = randomChatItems(5, 400)
	c.touchItems()

	var visits int
	rowItemVisit = func(int) { visits++ }
	defer func() { rowItemVisit = nil }()

	first, firstKeys := c.rowsAndKeys()
	if visits != len(c.items) {
		t.Fatalf("first build read %d items, want %d", visits, len(c.items))
	}
	if len(first) == 0 || len(firstKeys) != len(first) {
		t.Fatalf("first build: %d rows, %d keys", len(first), len(firstKeys))
	}

	visits = 0
	second, secondKeys := c.rowsAndKeys()
	if visits != 0 {
		t.Fatalf("a cached frame read %d items", visits)
	}
	if &first[0] != &second[0] || &firstKeys[0] != &secondKeys[0] {
		t.Fatal("rows or keys were rebuilt between frames")
	}

	c.touchItems()
	visits = 0
	third, _ := c.rowsAndKeys()
	if visits != len(c.items) {
		t.Fatalf("changed build read %d items, want %d", visits, len(c.items))
	}
	if &first[0] == &third[0] {
		t.Fatal("a stale rows slice survived an item change")
	}
}

func TestChatRowsMemoInvalidatesOnReplay(t *testing.T) {
	a := New("")
	c := loadedChats(a, "chat 1")[0]
	if rows, _ := a.activeChatRowsAndKeys(); len(rows) != 0 {
		t.Fatalf("a fresh chat has rows: %+v", rows)
	}

	req := &historyItem{
		chatID:     c.meta.ID,
		generation: c.generation,
		sessionID:  c.meta.SessionID,
		projectID:  c.meta.ProjectID,
		seq:        c.seq,
	}
	a.applyChatHistory(req, []ChatItem{
		{ID: "hist:user:1", Kind: ChatUser, Text: "hello"},
		{ID: "hist:as:1", Kind: ChatAssistant, Text: "hi"},
	}, nil)

	rows, keys := a.activeChatRowsAndKeys()
	if len(rows) != 2 || keys[0] != "hist:user:1" || keys[1] != "hist:as:1" {
		t.Fatalf("replayed rows %+v keys %v", rows, keys)
	}
	if rows[0].item.Text != "hello" {
		t.Fatalf("replayed row text %q", rows[0].item.Text)
	}
}

func TestChatRowsMemoFollowsActiveChatAfterDelete(t *testing.T) {
	a := New("")
	chats := loadedChats(a, "chat 1", "chat 2")
	first, second := chats[0], chats[1]
	first.items = []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "one"}}
	first.touchItems()
	second.items = []ChatItem{{ID: "msg:2", Kind: ChatUser, Text: "two"}}
	second.touchItems()
	a.loadActiveMirror(first)

	rows, keys := a.activeChatRowsAndKeys()
	if len(rows) != 1 || keys[0] != "msg:1" {
		t.Fatalf("first chat rows %v keys %v", rows, keys)
	}

	a.deleteChat(first.meta.ID)
	if a.activeChatID != second.meta.ID {
		t.Fatalf("active chat after delete %q", a.activeChatID)
	}
	rows, keys = a.activeChatRowsAndKeys()
	if len(rows) != 1 || keys[0] != "msg:2" || rows[0].item.Text != "two" {
		t.Fatalf("removed chat's rows survived: %+v keys %v", rows, keys)
	}
}

func TestChatRowsMemoSurvivesGroupToggle(t *testing.T) {
	a := New("")
	c := loadedChats(a, "chat 1")[0]
	c.items = []ChatItem{
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
	}
	c.touchItems()
	a.loadActiveMirror(c)

	rows, keys := a.activeChatRowsAndKeys()
	var visits int
	rowItemVisit = func(int) { visits++ }
	defer func() { rowItemVisit = nil }()

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if visits != 0 {
		t.Fatalf("a frame rebuilt %d rows from the items", visits)
	}
	if tt.HasText("git status") {
		t.Fatalf("collapsed turn process window shows its first command: %q", tt.Texts())
	}

	tt.Frame()
	if visits != 0 {
		t.Fatalf("an unchanged frame read %d items", visits)
	}

	if err := tt.Click("turn process 2 steps"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	after, afterKeys := a.activeChatRowsAndKeys()
	if &rows[0] != &after[0] {
		t.Fatal("opening the timeline rebuilt the rows")
	}
	if len(keys) != len(afterKeys) || keys[0] != afterKeys[0] {
		t.Fatalf("opening the timeline changed the keys: %v then %v", keys, afterKeys)
	}
	if !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("open turn timeline misses a command: %q", tt.Texts())
	}

	tt.Key(0, ui.KeyEscape)
	tt.Advance(320 * time.Millisecond)
	if tt.HasText("git status") {
		t.Fatalf("closed turn timeline still shows its command: %q", tt.Texts())
	}
}

func TestSyncChatsKeepsMemoForRunDataOnly(t *testing.T) {
	a := New("")
	c := loadedChats(a, "chat 1")[0]
	c.items = []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "hi"},
		{ID: "run:r1", Kind: ChatRun, RunID: "r1"},
	}
	c.touchItems()
	a.runs = []Run{{ID: "r1", ChatID: c.meta.ID, State: "live"}}
	a.syncChats()
	if rows, keys := a.activeChatRowsAndKeys(); len(rows) != 2 || keys[1] != "run:r1" {
		t.Fatalf("run card rows %+v keys %v", rows, keys)
	}
	rev := c.itemsRev

	a.runs[0].State = "finished"
	a.syncChats()
	if c.itemsRev != rev {
		t.Fatal("a run-only update invalidated the rows")
	}

	a.runs = append(a.runs, Run{ID: "r2", ChatID: c.meta.ID, State: "live"})
	a.syncChats()
	if c.itemsRev == rev {
		t.Fatal("a new run card did not invalidate the rows")
	}
	rows, keys := a.activeChatRowsAndKeys()
	if len(rows) != 3 || keys[2] != "run:r2" {
		t.Fatalf("new run card rows %+v keys %v", rows, keys)
	}
}
