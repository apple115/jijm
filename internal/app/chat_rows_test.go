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
		if len(rows[i].process) > 0 {
			covered += len(rows[i].process)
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

func TestChatRowsGroupsTurnProcessAndKeepsFinalReply(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser, Text: "hi"},
		{ID: "asst:1", Kind: ChatAssistant, Text: "let me check"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "go test ./...", true, true),
		{ID: "asst:2", Kind: ChatAssistant, Text: "now checking more"},
		toolItem("tool:3", "ls", true, true),
		{ID: "asst:final", Kind: ChatAssistant, Text: "all done"},
		{ID: "notice", Kind: ChatNotice, Text: "boom"},
		toolItem("tool:4", "pwd", true, true),
	}

	rows := chatRows(items)
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want 5: %+v", len(rows), rows)
	}
	// Row 0: user
	// Row 1: process [asst:1, tool:1, tool:2, asst:2, tool:3]
	// Row 2: asst:final
	// Row 3: notice
	// Row 4: process [tool:4]
	if rows[0].item.ID != "user" || rows[1].key() != "asst:1" || rows[2].item.ID != "asst:final" || rows[3].item.ID != "notice" || rows[4].key() != "tool:4" {
		t.Fatalf("unexpected rows %+v", rows)
	}
	if len(rows[1].process) != 5 || rows[1].process[0].ID != "asst:1" || rows[1].process[4].ID != "tool:3" {
		t.Fatalf("first process window %+v", rows[1])
	}
	if len(rows[4].process) != 1 || rows[4].process[0].ID != "tool:4" {
		t.Fatalf("trailing tool process %+v", rows[4])
	}

	// A pure text turn with no tools stays plain rows.
	plain := chatRows([]ChatItem{
		{ID: "u", Kind: ChatUser, Text: "hello"},
		{ID: "a", Kind: ChatAssistant, Text: "hi"},
	})
	if len(plain) != 2 || len(plain[1].process) != 0 || plain[1].item.ID != "a" {
		t.Fatalf("pure text turn wrapped in process: %+v", plain)
	}
}

func TestChatRowKeyMatchesRows(t *testing.T) {
	items := []ChatItem{
		{ID: "user", Kind: ChatUser},
		{ID: "asst:pre", Kind: ChatAssistant, Text: "checking"},
		toolItem("tool:1", "ls", true, true),
		toolItem("tool:2", "pwd", true, true),
		{ID: "asst:mid", Kind: ChatAssistant, Text: "almost"},
		toolItem("tool:3", "solo", true, true),
		{ID: "asst", Kind: ChatAssistant, Text: "final"},
	}
	rows := chatRows(items)
	for i := range rows {
		if got, want := chatRowKey(items, i), rows[i].key(); got != want {
			t.Fatalf("key %d = %q, want %q", i, got, want)
		}
	}
}

func TestTurnProcessWindowRendersScrollableStepsAndDetails(t *testing.T) {
	a := New("")
	t1 := toolItem("tool:1", "git status", true, true)
	t1.ToolSummary = "clean tree"
	t2 := toolItem("tool:2", "go test ./...", true, false)
	t2.ToolSummary = "FAIL pkg/foo"
	a.chat = []ChatItem{
		{ID: "user:1", Kind: ChatUser, Text: "check the repo"},
		{ID: "asst:1", Kind: ChatAssistant, Text: "先看下仓库状态"},
		t1,
		t2,
		{ID: "asst:final", Kind: ChatAssistant, Text: "最终结论：测试失败"},
	}
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	// Collapsed by default: only the quiet summary and final reply are visible.
	if !tt.HasText("已执行 2 个步骤") || !tt.HasText("· 1 项失败") {
		t.Fatalf("process summary missing: %q", tt.Texts())
	}
	if tt.HasText("先看下仓库状态") || tt.HasText("git status") {
		t.Fatalf("collapsed process window should hide steps: %q", tt.Texts())
	}
	if !tt.HasText("最终结论：测试失败") {
		t.Fatalf("final reply missing: %q", tt.Texts())
	}

	// Clicking the chip pops out the floating card with the bounded step list.
	if err := tt.Click("turn process 执行过程 2 步 · 1 项失败"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("先看下仓库状态") || !tt.HasText("git status") || !tt.HasText("go test ./...") {
		t.Fatalf("process steps missing after open: %q", tt.Texts())
	}
	if !tt.HasText("FAIL pkg/foo") {
		t.Fatalf("failed tool summary should be visible inline: %q", tt.Texts())
	}
	if _, ok := tt.Find("turn process card scroll"); !ok {
		t.Fatalf("expected scrollable process card viewport")
	}

	// Clicking a step reveals its Input/Output detail inside the card.
	if err := tt.Click("process step Bash git status"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("clean tree") || !a.toolGroups["tool:1"] {
		t.Fatalf("clicking process step did not open detail: open=%v texts=%q", a.toolGroups["tool:1"], tt.Texts())
	}
	if err := tt.Click("process step Bash git status"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("clean tree") || a.toolGroups["tool:1"] {
		t.Fatalf("clicking process step again did not close detail: open=%v texts=%q", a.toolGroups["tool:1"], tt.Texts())
	}
}

func TestProcessCardFollowsALiveTurn(t *testing.T) {
	a := New("")
	a.chat = []ChatItem{
		{ID: "msg:1", Kind: ChatUser, Text: "go"},
		toolItem("tool:1", "git status", true, true),
		toolItem("tool:2", "sleep 1", false, false),
	}
	a.orchWorking = true
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("turn process 执行过程 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("git status") || !tt.HasText("sleep 1") {
		t.Fatalf("process card misses its steps: %q", tt.Texts())
	}

	a.chat[2].ToolDone, a.chat[2].ToolOK = true, true
	a.chat[2].ToolEnd = time.Now()
	a.chat = append(a.chat, toolItem("tool:3", "go vet ./...", false, false))
	tt.Frame()
	if !tt.HasText("go vet ./...") {
		t.Fatalf("process card missed a new step of the live turn: %q", tt.Texts())
	}
	if !tt.HasText("3 步") {
		t.Fatalf("process card header did not follow the step count: %q", tt.Texts())
	}
	if !tt.HasText("执行中 · 3 步") {
		t.Fatalf("chip did not stay live: %q", tt.Texts())
	}
}

func TestProcessCardStateAcrossChatSwitchAndReplay(t *testing.T) {
	session := []transcript.Item{
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"git status"}`},
		{UUID: "u1", ToolResult: "clean", ToolOK: true},
		{UUID: "u1", Role: "assistant", ToolName: "Bash", ToolInput: `{"command":"go test ./..."}`},
		{UUID: "u1", ToolResult: "ok", ToolOK: true},
	}
	items := historyItems(session)
	if key := chatRows(items)[0].key(); key != "hist:tool:u1:0" {
		t.Fatalf("history process key %q", key)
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
	tt.Frame()
	if err := tt.Click("turn process 执行过程 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !a.processCard.open || a.processCard.key != "hist:tool:u1:0" || a.processCard.chatID != first.meta.ID {
		t.Fatalf("process card state %+v", a.processCard)
	}

	// A step's detail stays open in the app's fold state, not the card's.
	if err := tt.Click("process step Bash git status"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.toolGroups["hist:tool:u1:0"] {
		t.Fatalf("step detail did not open: %+v", a.toolGroups)
	}

	// Switching chats closes the modal card.
	a.activeChatID = second.meta.ID
	a.loadActiveMirror(second)
	tt.Frame()
	tt.Advance(320 * time.Millisecond)
	if a.processCard.open {
		t.Fatalf("process card stayed open across a chat switch: %+v", a.processCard)
	}

	// Back to the first chat; a replay rebuilds the same keys, and the step
	// detail is still where the person left it.
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)
	a.chat = historyItems(session)
	tt.Frame()
	if err := tt.Click("turn process 执行过程 2 步"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(320 * time.Millisecond)
	if !tt.HasText("clean") {
		t.Fatalf("replayed process card lost the open step detail: %q", tt.Texts())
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
	if !tt.HasText("run the checks") || !tt.HasText("已执行 4 个步骤") {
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
