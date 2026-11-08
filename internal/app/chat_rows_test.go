package app

import (
	"fmt"
	"math/rand"
	"testing"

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

// TestChatListKeysStayWithRowsAcrossInteraction drives the real list and
// checks that each row keeps its key as the person chooses a row, opens
// and closes a folded group, a tool finishes, and the list scrolls.
func TestChatListKeysStayWithRowsAcrossInteraction(t *testing.T) {
	a := New("")
	const messages = 60
	for i := 0; i < messages; i++ {
		kind := ChatUser
		if i%2 == 1 {
			kind = ChatAssistant
		}
		a.chat = append(a.chat, ChatItem{
			ID:   fmt.Sprintf("msg:%d", i),
			Kind: kind,
			Text: fmt.Sprintf("message %d", i),
		})
	}
	a.chat = append(a.chat,
		toolItem("tool:a", "git status", true, true),
		toolItem("tool:b", "go test ./...", true, true),
		ChatItem{ID: "msg:done", Kind: ChatAssistant, Text: "done"},
	)

	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	_, stable := chatRowsAndKeys(a.chat)
	for i := range stable {
		if got := chatRowKey(a.chat, i); got != stable[i] {
			t.Fatalf("key %d = %q, reference %q", i, stable[i], got)
		}
	}
	check := func(step string) {
		t.Helper()
		for i, want := range stable {
			got, ok := a.chatList.Key(i).(string)
			if !ok {
				t.Fatalf("%s: key %d has type %T", step, i, a.chatList.Key(i))
			}
			if got != want {
				t.Fatalf("%s: key %d = %q, want %q", step, i, got, want)
			}
		}
	}
	check("first frame")

	// Choosing a row follows its key rather than staying at an index.
	sel := -1
	a.chatList.Selected = &sel
	tt.Frame()
	// Click the row, not the selectable text in it.
	r, ok := tt.Find("message 59")
	if !ok {
		t.Fatal("message 59 is not shown")
	}
	tt.ClickAt(1050, r.Y+r.H/2)
	tt.Frame()
	if sel < 0 {
		t.Fatalf("click did not choose a row: %d", sel)
	}
	check("row choice")

	// Opening and closing a folded group redraws its row, not its identity.
	group := "tool group 2 go test ./..."
	if err := tt.Click(group); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.toolGroups["tool:a"] {
		t.Fatalf("group did not open: %+v", a.toolGroups)
	}
	check("group open")
	if err := tt.Click(group); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.toolGroups["tool:a"] {
		t.Fatalf("group did not close: %+v", a.toolGroups)
	}
	check("group closed")

	// A tool finishing changes the header glyph, not the row's key.
	a.chat[messages].ToolDone = false
	a.chat[messages].ToolOK = false
	tt.Frame()
	check("group running")

	// Scrolling asks for the keys of other rows; they stay the same.
	tt.Scroll(650, 400, 0, -600)
	tt.Frame()
	check("scrolled")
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
	tt := ui.NewTester(a.View, 1100, 720)

	if tt.HasText("git status") {
		t.Fatalf("a collapsed group should hide its first command: %q", tt.Texts())
	}
	if !tt.HasText("go test ./...") {
		t.Fatalf("the header should summarize the last command: %q", tt.Texts())
	}
	if err := tt.Click("tool group 2 go test ./..."); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("expanded group misses a command: %q", tt.Texts())
	}
	if !a.toolGroups["tool:1"] {
		t.Fatalf("the group's open state was not stored: %+v", a.toolGroups)
	}

	if err := tt.Click("tool group 2 go test ./..."); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("git status") {
		t.Fatalf("collapsed group still shows its first command: %q", tt.Texts())
	}
	if a.toolGroups["tool:1"] {
		t.Fatalf("the group's closed state was not stored: %+v", a.toolGroups)
	}
}

func TestToolGroupHeaderShowsWorkWhileCollapsed(t *testing.T) {
	running, failed, unknown := toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", false, false),
	})
	if !running || failed || unknown {
		t.Fatalf("a group whose last call runs should be running, failed=%v unknown=%v", failed, unknown)
	}
	running, failed, unknown = toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", true, false),
	})
	if running || !failed || unknown {
		t.Fatalf("a group whose last call failed should be failed, running=%v unknown=%v", running, unknown)
	}

	// A failure anywhere wins, even when a later call is still running.
	running, failed, unknown = toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, false),
		toolItem("tool:2", "go test ./...", false, false),
	})
	if running || !failed || unknown {
		t.Fatalf("an earlier failure must win: running=%v failed=%v unknown=%v", running, failed, unknown)
	}

	// A replayed call without a result is unknown, not running.
	replayed := toolItem("hist:tool:u:0", "ls", false, false)
	replayed.ToolUnknown = true
	running, failed, unknown = toolGroupStatus([]ChatItem{
		toolItem("tool:1", "git status", true, true),
		replayed,
	})
	if running || failed || !unknown {
		t.Fatalf("a replayed unfinished call must be unknown: running=%v failed=%v unknown=%v", running, failed, unknown)
	}

	running, failed, unknown = toolGroupStatus([]ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "pwd", true, true),
	})
	if running || failed || unknown {
		t.Fatalf("a fully successful group is success: running=%v failed=%v unknown=%v", running, failed, unknown)
	}

	a := New("")
	a.chat = []ChatItem{
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "go test ./...", false, false),
	}
	tt := ui.NewTester(a.View, 1100, 720)
	if tt.HasText("git status") {
		t.Fatalf("running group should still start collapsed: %q", tt.Texts())
	}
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

	tt := ui.NewTester(a.View, 1100, 720)
	if err := tt.Click("tool group 2 go test ./..."); err != nil {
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
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	tt.Frame()
	if !tt.HasText("run the checks") || !tt.HasText("done") {
		t.Fatalf("chat rows missing: %q", tt.Texts())
	}
}
