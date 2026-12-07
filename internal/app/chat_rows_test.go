package app

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/transcript"
)

// randomChatItems builds a conversation mixing people's messages, the
// orchestrator's text, notices and runs of tool calls, with unique IDs.
func randomChatItems(seed int64, n int) []ChatItem {
	r := rand.New(rand.NewSource(seed))
	items := make([]ChatItem, 0, n)
	for len(items) < n {
		switch r.Intn(4) {
		case 0:
			items = append(items, ChatItem{ID: fmt.Sprintf("user:%d", len(items)), Kind: ChatUser, Text: "hi"})
		case 1:
			items = append(items, ChatItem{ID: fmt.Sprintf("asst:%d", len(items)), Kind: ChatAssistant, Text: "ok"})
		case 2:
			// A run of one to five calls: lone ones must stay normal rows.
			for k := r.Intn(5); k >= 0 && len(items) < n; k-- {
				items = append(items, toolItem(fmt.Sprintf("tool:%d", len(items)), "ls", true, true))
			}
		default:
			items = append(items, ChatItem{ID: fmt.Sprintf("notice:%d", len(items)), Kind: ChatNotice, Text: "note"})
		}
	}
	return items
}

// chatRows is the rows-only form tests assert against.
func chatRows(items []ChatItem) []chatRow {
	rows, _ := chatRowsAndKeys(items)
	return rows
}

func TestChatRowsAndKeysMatchChatRowKey(t *testing.T) {
	items := randomChatItems(7, 2000)
	rows, keys := chatRowsAndKeys(items)
	if len(rows) != len(keys) {
		t.Fatalf("rows = %d, keys = %d", len(rows), len(keys))
	}
	covered := 0
	for i := range rows {
		want := chatRowKey(items, i)
		if keys[i] != want {
			t.Fatalf("key %d = %q, want %q", i, keys[i], want)
		}
		if got := rows[i].key(); got != want {
			t.Fatalf("row %d key = %q, want %q", i, got, want)
		}
		if len(rows[i].tools) > 0 {
			covered += len(rows[i].tools)
		} else {
			covered++
		}
	}
	if covered != len(items) {
		t.Fatalf("rows cover %d items, want %d", covered, len(items))
	}
}

// TestChatRowsAndKeysReadsEachItemOnce counts the builder's reads: the row
// and key pass must look at every item exactly once, as a single pass,
// rather than recounting from the start for each key.
func TestChatRowsAndKeysReadsEachItemOnce(t *testing.T) {
	items := randomChatItems(11, 2000)
	var visits []int
	rowItemVisit = func(index int) { visits = append(visits, index) }
	defer func() { rowItemVisit = nil }()

	chatRowsAndKeys(items)

	if len(visits) != len(items) {
		t.Fatalf("%d visits for %d items", len(visits), len(items))
	}
	for i, got := range visits {
		if got != i {
			t.Fatalf("visit %d read item %d", i, got)
		}
	}
}

func toolItem(id, cmd string, done, ok bool) ChatItem {
	return ChatItem{ID: id, Kind: ChatTool, ToolName: "Bash", ToolDetail: cmd, ToolDone: done, ToolOK: ok}
}

func TestChatRowsGroupsConsecutiveToolsOnly(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser, Text: "hi"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
		{ID: "asst", Kind: ChatAssistant, Text: "done"},
		toolItem("tool:3", "ls", true, true),
		toolItem("tool:4", "pwd", true, true),
		toolItem("tool:5", "whoami", true, true),
		{ID: "notice", Kind: ChatNotice, Text: "boom"},
	}

	rows := chatRows(items)
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5: %+v", len(rows), rows)
	}
	if rows[0].item.ID != "user" || rows[1].key() != "tool:1" || rows[2].item.ID != "asst" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	if len(rows[1].tools) != 2 || rows[1].tools[0].ID != "tool:1" || rows[1].tools[1].ID != "tool:2" {
		t.Fatalf("first group %+v", rows[1])
	}
	if len(rows[3].tools) != 3 || rows[3].key() != "tool:3" {
		t.Fatalf("second group %+v", rows[3])
	}
	// A lone tool never folds: it stays the normal toolMessage row.
	for _, item := range []ChatItem{toolItem("tool:solo", "ls", true, true)} {
		lone := chatRows([]ChatItem{item})
		if len(lone) != 1 || len(lone[0].tools) != 0 || lone[0].item.ID != "tool:solo" {
			t.Fatalf("lone tool folded: %+v", lone)
		}
	}
}

func TestChatRowKeyMatchesRows(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser},
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "pwd", true, true),
		toolItem("tool:3", "solo", true, true),
		{ID: "asst", Kind: ChatAssistant},
	}
	rows := chatRows(items)
	for i := range rows {
		if got, want := chatRowKey(items, i), rows[i].key(); got != want {
			t.Fatalf("key %d = %q, want %q", i, got, want)
		}
	}
}

func TestToolGroupExpandsAndCollapses(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))

	if tt.HasText("git status") {
		t.Fatalf("a collapsed group should hide its first command: %q", tt.Texts())
	}
	if !tt.HasText("go test ./...") {
		t.Fatalf("the header should summarize the last command: %q", tt.Texts())
	}
	if err := tt.Click("tool group go test ./... · 2 步"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("expanded group misses a command: %q", tt.Texts())
	}
	if !a.toolGroups["tool:1"] {
		t.Fatalf("the group's open state was not stored: %+v", a.toolGroups)
	}

	if err := tt.Click("tool group go test ./... · 2 步"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("git status") {
		t.Fatalf("collapsed group still shows its first command: %q", tt.Texts())
	}
	if a.toolGroups["tool:1"] {
		t.Fatalf("the group's closed state was not stored: %+v", a.toolGroups)
	}
}

// TestToolFoldFootersCollapseEachKind gives every open fold one quiet way
// out at its end: the group, a lone call, and the failure card all close
// from the footer, and the header still toggles afterwards.
func TestToolFoldFootersCollapseEachKind(t *testing.T) {
	t.Run("group", func(t *testing.T) {
		a := New("")
		a.chat = []ChatItem{
			toolItem("tool:1", "git status", true, true),
			toolItem("tool:2", "go test ./...", true, true),
		}
		tt := ui.NewTester(a.View, float32(1100), float32(720))
		tt.Frame()
		const header = "tool group go test ./... · 2 步"
		const footer = "collapse tool group tool:1"
		if _, ok := tt.Find(footer); ok {
			t.Fatalf("a closed group drew its footer: %q", tt.Texts())
		}
		if err := tt.Click(header); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if !tt.HasText("git status") || !tt.HasText("收起") {
			t.Fatalf("open group misses a detail or its footer: %q", tt.Texts())
		}
		if _, ok := tt.Find(footer); !ok {
			t.Fatalf("open group misses its footer: %q", tt.Texts())
		}
		if err := tt.Click(footer); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if a.toolGroups["tool:1"] || tt.HasText("git status") || tt.HasText("收起") {
			t.Fatalf("footer did not close the group: open=%v texts=%q", a.toolGroups["tool:1"], tt.Texts())
		}
		if _, ok := tt.Find(footer); ok {
			t.Fatalf("closed group kept its footer: %q", tt.Texts())
		}
		// The header keeps doing what it did before the footer existed.
		if err := tt.Click(header); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if !a.toolGroups["tool:1"] || !tt.HasText("git status") {
			t.Fatalf("header no longer opens the group: %q", tt.Texts())
		}
	})

	t.Run("lone tool", func(t *testing.T) {
		a := New("")
		item := toolItem("tool:1", "cat README.md", true, true)
		item.ToolSummary = "secret output"
		a.chat = []ChatItem{item}
		tt := ui.NewTester(a.View, float32(1100), float32(720))
		tt.Frame()
		const header = "tool row cat README.md"
		const footer = "collapse tool row tool:1"
		if err := tt.Click(header); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if !tt.HasText("secret output") || !tt.HasText("收起") {
			t.Fatalf("open lone call misses its detail or footer: %q", tt.Texts())
		}
		if err := tt.Click(footer); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if a.toolGroups["tool:1"] || tt.HasText("secret output") || tt.HasText("收起") {
			t.Fatalf("footer did not close the lone call: open=%v texts=%q", a.toolGroups["tool:1"], tt.Texts())
		}
	})

	t.Run("failure", func(t *testing.T) {
		a := New("")
		a.chat = []ChatItem{
			{ID: "tool:1", Kind: ChatTool, ToolName: "Bash", ToolDetail: "false-cmd",
				ToolDone: true, ToolOK: false},
			{ID: "tool:2", Kind: ChatTool, ToolName: "Bash", ToolDetail: "true-cmd",
				ToolDone: true, ToolOK: true},
		}
		tt := ui.NewTester(a.View, float32(1100), float32(720))
		tt.Frame()
		const header = "tool group failure tool:1"
		const footer = "collapse tool failure tool:1"
		if err := tt.Click(header); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if !tt.HasText("true-cmd") || !tt.HasText("收起") {
			t.Fatalf("open failure card misses its detail or footer: %q", tt.Texts())
		}
		if err := tt.Click(footer); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if a.toolGroups["tool:1"] || tt.HasText("true-cmd") || tt.HasText("收起") {
			t.Fatalf("footer did not close the failure card: open=%v texts=%q", a.toolGroups["tool:1"], tt.Texts())
		}
	})
}

func TestToolGroupOpenStateSurvivesChatSwitchAndReplay(t *testing.T) {
	session := []transcript.Item{
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"git status"}`},
		{UUID: "u1", ToolResult: "clean", ToolOK: true},
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"go test ./..."}`},
		{UUID: "u1", ToolResult: "ok", ToolOK: true},
	}
	items := historyItems(session)
	if key := chatRows(items)[0].key(); key != "hist:tool:u1:0" {
		t.Fatalf("history group key %q", key)
	}

	a := New("")
	first := newChatState("chat 1", "")
	first.items = items
	second := newChatState("chat 2", "")
	second.items = []ChatItem{{ID: "msg:2", Kind: ChatUser, Text: "other"}}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)

	tt := ui.NewTester(a.View, float32(1100), float32(720))
	if err := tt.Click("tool group go test ./... · 2 步"); err != nil {
		t.Fatal(err)
	}
	if !a.toolGroups["hist:tool:u1:0"] {
		t.Fatalf("open state keyed by the first tool: %+v", a.toolGroups)
	}

	// Switch away and back: the same group stays open.
	a.loadActiveMirror(second)
	a.loadActiveMirror(first)
	tt.Frame()
	if !tt.HasText("git status") {
		t.Fatalf("group lost its open state on switch: %q", tt.Texts())
	}

	// A replay rebuilds the same keys from the transcript.
	a.chat = historyItems(session)
	tt.Frame()
	if !tt.HasText("git status") {
		t.Fatalf("group lost its open state on replay: %q", tt.Texts())
	}
}

func TestToolGroupsPruneDeletedAndReplayedKeys(t *testing.T) {
	a := New("")
	first := newChatState("chat 1", "")
	first.items = []ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "pwd", true, true),
		{ID: "as:1", Kind: ChatAssistant, Text: "one"},
	}
	second := newChatState("chat 2", "")
	second.items = []ChatItem{
		toolItem("tool:3", "id", true, true),
		toolItem("tool:4", "whoami", true, true),
		{ID: "as:2", Kind: ChatAssistant, Text: "two"},
	}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)
	a.toolGroups["tool:1"] = true
	a.toolGroups["tool:3"] = true
	a.toolGroups["gone:1"] = true
	a.fileMore["as:1"] = true
	a.fileMore["as:2"] = true
	a.fileMore["gone:as"] = true

	// Switching chats keeps every live group's state but drops a dead key.
	a.loadActiveMirror(second)
	if a.toolGroups["gone:1"] {
		t.Fatalf("a dead key survived the switch: %+v", a.toolGroups)
	}
	if !a.toolGroups["tool:1"] || !a.toolGroups["tool:3"] {
		t.Fatalf("a live group lost its state: %+v", a.toolGroups)
	}
	if a.fileMore["gone:as"] {
		t.Fatalf("a dead file toggle survived the switch: %+v", a.fileMore)
	}
	if !a.fileMore["as:1"] || !a.fileMore["as:2"] {
		t.Fatalf("a live file toggle lost its state: %+v", a.fileMore)
	}

	// A replay that replaces the rows drops the old group's state.
	req := &historyItem{chatID: first.meta.ID, generation: first.generation, seq: first.seq}
	first.items = nil
	a.applyChatHistory(req, []ChatItem{{ID: "hist:user:x", Kind: ChatUser, Text: "new"}}, nil)
	if a.toolGroups["tool:1"] {
		t.Fatalf("a replayed-away group kept its state: %+v", a.toolGroups)
	}
	if !a.toolGroups["tool:3"] {
		t.Fatalf("another chat's group lost its state: %+v", a.toolGroups)
	}
	if a.fileMore["as:1"] {
		t.Fatalf("a replayed-away file toggle kept its state: %+v", a.fileMore)
	}
	if !a.fileMore["as:2"] {
		t.Fatalf("another chat's file toggle lost its state: %+v", a.fileMore)
	}

	// Deleting a chat drops only that chat's group state.
	a.deleteChat(second.meta.ID)
	if a.toolGroups["tool:3"] {
		t.Fatalf("a deleted chat's group kept its state: %+v", a.toolGroups)
	}
	if a.fileMore["as:2"] {
		t.Fatalf("a deleted chat's file toggle kept its state: %+v", a.fileMore)
	}
}

func TestToolGroupRenderSmoke(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		{ID: "u", Kind: ChatUser, Text: "run the checks"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go build ./...", true, true),
		{ID: "a", Kind: ChatAssistant, Text: "done"},
		toolItem("tool:3", "go vet ./...", true, true),
		toolItem("tool:4", "go test ./...", false, false),
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	tt.Frame()
	if !tt.HasText("run the checks") || !tt.HasText("done") {
		t.Fatalf("chat rows missing: %q", tt.Texts())
	}
}

func TestTouchItemsAdvancesTheRevision(t *testing.T) {
	c := &chatState{}
	c.touchItems()
	if c.itemsRev != 1 {
		t.Fatalf("itemsRev = %d, want 1", c.itemsRev)
	}
	c.touchItems()
	if c.itemsRev != 2 {
		t.Fatalf("itemsRev = %d, want 2", c.itemsRev)
	}
}
