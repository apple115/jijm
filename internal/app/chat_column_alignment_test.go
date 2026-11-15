package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The composer and its strips sit on the same horizontal guide as the
// conversation rows. At a narrow pane the list insets the column by
// chatMessagePadding on both sides, so a composer that only subtracts a
// fixed gutter floats wider than everything above it.
func TestComposerAlignsWithChatColumn(t *testing.T) {
	settingsFile(t)
	a := New("")
	chat := newChatState("alpha", "")
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	for i := 0; i < 2; i++ {
		a.appendChatItem(chat, ChatItem{
			ID:         "tool:" + string(rune('a'+i)),
			Kind:       ChatTool,
			ToolName:   "Bash",
			ToolDetail: "go test ./...",
			ToolDone:   true,
			ToolOK:     true,
			Time:       time.Now(),
		})
	}
	// Two user turns draw the navigation rail beside the column. Its
	// gutter must not push the rows off the composer's guide.
	for i := 0; i < 2; i++ {
		a.appendChatItem(chat, ChatItem{
			ID:   "msg:" + string(rune('a'+i)),
			Kind: ChatUser,
			Text: "check the column",
			Time: time.Now(),
		})
	}

	tt := ui.NewTester(a.View, 820, 720)
	tt.Frame()
	group, ok := tt.Find("tool group go test ./... · 2 步")
	if !ok {
		t.Fatalf("tool group missing: %q", tt.Texts())
	}
	composer, ok := tt.Find("composer")
	if !ok {
		t.Fatalf("composer missing: %q", tt.Texts())
	}
	if group.W <= 0 || composer.W <= 0 {
		t.Fatalf("empty column: group=%+v composer=%+v", group, composer)
	}
	// The tool rail takes its width from the thread column, not from the
	// composer, so the list's inner width is the guide every transcript row
	// follows. Machine events sit behind the guide line, inset from that
	// message column; the composer still shares its left edge.
	list, ok := tt.Find("chat messages")
	if !ok {
		t.Fatalf("chat list missing: %q", tt.Texts())
	}
	columnX := list.X + chatMessagePadding
	columnW := list.W - 2*chatMessagePadding
	if diff := composer.X - columnX; diff < -0.01 || diff > 0.01 {
		t.Fatalf("composer X %.1f is off the message column X %.1f", composer.X, columnX)
	}
	guide := chatGuideWidth + chatGuideInset
	if diff := group.X - (columnX + guide); diff < -0.01 || diff > 0.01 {
		t.Fatalf("tool group X %.1f is off the guide line at %.1f", group.X, columnX+guide)
	}
	if diff := group.W - (columnW - guide); diff < -0.01 || diff > 0.01 {
		t.Fatalf("tool group width %.1f is off the guided column width %.1f", group.W, columnW-guide)
	}
	turn, ok := tt.Find("check the column")
	if !ok {
		t.Fatalf("turn divider missing: %q", tt.Texts())
	}
	if diff := turn.X - composer.X; diff < -0.01 || diff > 0.01 {
		t.Fatalf("turn text X %.1f is off the message column X %.1f", turn.X, composer.X)
	}
	pane, ok := tt.Find("chat pane")
	if !ok {
		t.Fatalf("chat pane missing: %q", tt.Texts())
	}
	nav, ok := tt.Find("chat navigation")
	if !ok {
		t.Fatalf("turn navigation missing: %q", tt.Texts())
	}
	// The turn ruler shares the floating tool card's column at the thread's
	// right edge instead of owning a second strip beside it.
	if edge := pane.X + pane.W; nav.X+nav.W > edge-toolRailInset+0.5 || nav.X+nav.W < edge-toolRailInset-0.5 {
		t.Fatalf("turn navigation %+v is not %v in from the pane ending at %.1f", nav, toolRailInset, edge)
	}
	if nav.W != toolRailWidth {
		t.Fatalf("turn navigation %+v does not keep the tool column width %v", nav, toolRailWidth)
	}
}
