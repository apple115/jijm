package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestChatRowsMemoReusesOneBuildPerChange proves the frame pass reads the
// conversation once per change: a second call with nothing changed reuses
// the same slices, and an item change rebuilds them.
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

	// A change the row renderer reads must invalidate the memo.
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

// TestChatRowsMemoInvalidatesOnItemChanges covers the places that change
// items in place: an appended message, a streamed assistant text update, a
// finished tool call, and a replayed history.
func TestChatRowsMemoInvalidatesOnItemChanges(t *testing.T) {
	a := New("")
	c := loadedChats(a, "chat 1")[0]

	a.appendUserFor(c, "first", nil)
	rows, keys := a.activeChatRowsAndKeys()
	if len(rows) != 1 || keys[0] != "msg:1" {
		t.Fatalf("appended message rows %v keys %v", rows, keys)
	}
	rowsPointer := &rows[0]

	a.appendAssistantFor(c, "as:1", "reply")
	rows, keys = a.activeChatRowsAndKeys()
	if len(rows) != 2 || keys[1] != "as:1" {
		t.Fatalf("appended assistant rows %v keys %v", rows, keys)
	}
	if &rows[0] == rowsPointer {
		t.Fatal("an append reused the old rows")
	}

	// A streamed reply replaces the same item's text; the cached row copy
	// must be rebuilt or it would keep the old text.
	a.appendAssistantFor(c, "as:1", "reply, extended")
	rows, _ = a.activeChatRowsAndKeys()
	if got := rows[1].item.Text; got != "reply, extended" {
		t.Fatalf("streamed text stayed %q", got)
	}

	// Two consecutive calls fold into one row whose header state is
	// gathered at build time.
	c.items = append(c.items, toolItem("tool:t1", "ls", false, false), toolItem("tool:t2", "pwd", false, false))
	c.touchItems()
	a.mirrorActive(c)
	rows, _ = a.activeChatRowsAndKeys()
	if len(rows) != 3 || !rows[2].status.running {
		t.Fatalf("group before finishing: %+v", rows)
	}
	a.finishToolFor(c, "t1", json.RawMessage(`"ok"`), false)
	rows, _ = a.activeChatRowsAndKeys()
	if !rows[2].status.running {
		t.Fatalf("one call still running but the group is not: %+v", rows[2].status)
	}
	a.finishToolFor(c, "t2", json.RawMessage(`"ok"`), false)
	rows, _ = a.activeChatRowsAndKeys()
	if running, failed, _ := rows[2].status.result(); running || failed {
		t.Fatalf("finished group still reads running=%v failed=%v", running, failed)
	}
}

// TestChatRowsMemoInvalidatesOnReplay primes an empty chat's memo, then
// installs a replayed transcript and checks the rows follow it.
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

// TestChatRowsMemoFollowsActiveChatAfterDelete switches the conversation by
// deleting the active chat: the frame must draw the neighbour's rows, not
// the removed chat's cached ones.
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

// TestChatRowsMemoSurvivesGroupToggle covers state the rows do not own:
// opening and closing a folded group changes the frame between items, so
// the cached rows and keys must stay as they are while the drawing changes.
func TestChatRowsMemoSurvivesGroupToggle(t *testing.T) {
	a := New("")
	c := loadedChats(a, "chat 1")[0]
	c.items = []ChatItem{
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
	}
	c.touchItems()
	a.loadActiveMirror(c)

	// Prime the memo, then count what later frames read.
	rows, keys := a.activeChatRowsAndKeys()
	var visits int
	rowItemVisit = func(int) { visits++ }
	defer func() { rowItemVisit = nil }()

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if visits != 0 {
		t.Fatalf("a frame rebuilt %d rows from the items", visits)
	}
	if tt.HasText("git status") {
		t.Fatalf("a collapsed group shows its first command: %q", tt.Texts())
	}

	tt.Frame()
	if visits != 0 {
		t.Fatalf("an unchanged frame read %d items", visits)
	}

	if err := tt.Click("tool group go test ./... · 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	after, afterKeys := a.activeChatRowsAndKeys()
	if &rows[0] != &after[0] {
		t.Fatal("toggling a group rebuilt the rows")
	}
	if len(keys) != len(afterKeys) || keys[0] != afterKeys[0] {
		t.Fatalf("toggling a group changed the keys: %v then %v", keys, afterKeys)
	}
	if !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("an open group misses a command: %q", tt.Texts())
	}

	if err := tt.Click("tool group go test ./... · 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("git status") {
		t.Fatalf("a collapsed group still shows its first command: %q", tt.Texts())
	}
}

// TestSyncChatsKeepsMemoForRunDataOnly proves an hc event that only
// changes a run's fields does not invalidate the chat's rows: the run card
// reads the live run when it draws, so its item did not change.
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

	// A new run routed to the chat does add a card, so it must invalidate.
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
