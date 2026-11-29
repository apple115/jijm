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

	tt := ui.NewTester(a.View, 760, 720)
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
	columnW := list.W - 2*chatMessagePadding - (toolRailWidth + toolRailInset + 8)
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
	// A person's turn is a card that starts on the message column; its text
	// sits one padding inside the card.
	card, ok := tt.Find("user turn")
	if !ok {
		t.Fatalf("turn card missing: %q", tt.Texts())
	}
	if diff := card.X - composer.X; diff < -0.01 || diff > 0.01 {
		t.Fatalf("turn card X %.1f is off the message column X %.1f", card.X, composer.X)
	}
	text, ok := tt.Find("check the column")
	if !ok {
		t.Fatalf("turn text missing: %q", tt.Texts())
	}
	if text.X < card.X+1 || text.X+text.W > card.X+card.W-1 {
		t.Fatalf("turn text %+v is not inside its card %+v", text, card)
	}
	pane, ok := tt.Find("chat pane")
	if !ok {
		t.Fatalf("chat pane missing: %q", tt.Texts())
	}
	nav, ok := tt.Find("chat navigation")
	if !ok {
		t.Fatalf("turn navigation missing: %q", tt.Texts())
	}
	// The turn ruler shares the tool rail's column at the thread's right
	// edge instead of owning a second strip beside it.
	if edge := pane.X + pane.W; nav.X+nav.W > edge-toolRailInset+0.5 || nav.X+nav.W < edge-toolRailInset-0.5 {
		t.Fatalf("turn navigation %+v is not %v in from the pane ending at %.1f", nav, toolRailInset, edge)
	}
	if nav.W != toolRailWidth {
		t.Fatalf("turn navigation %+v does not keep the tool column width %v", nav, toolRailWidth)
	}
}

// composerBottomGap is the air the frame leaves under the composer block: the
// window's bottom edge minus the composer's own bottom edge.
func composerBottomGap(t *testing.T, tt *ui.Tester, height float32) float32 {
	t.Helper()
	composer, ok := tt.Find("composer")
	if !ok {
		t.Fatalf("composer missing: %q", tt.Texts())
	}
	return height - (composer.Y + composer.H)
}

// TestComposerKeepsABottomGap pins the composer block's bottom inset. The
// input and its capability line are the chat column's last row, so they stop
// composerBottomInset short of the window's bottom edge instead of touching
// it. The gap holds at every window width, and the worker count line rides
// above the composer rather than filling that bottom edge. A remote chat
// keeps its own host-shell row at the window's edge, so there the same inset
// is the composer's distance to that row.
func TestComposerKeepsABottomGap(t *testing.T) {
	settingsFile(t)
	a := New("")
	chat := a.active()
	// One worker, so the count line is on the frame beside the composer.
	a.runs = []Run{{
		ID: "r1", Terminal: "t7", Name: "fix-auth", State: "live",
		Status: "working", ChatID: chat.meta.ID,
	}}
	for _, size := range []struct{ w, h int }{{1100, 720}, {820, 520}, {680, 460}} {
		tt := ui.NewTester(a.View, size.w, size.h)
		tt.Frame()
		if gap := composerBottomGap(t, tt, float32(size.h)); gap < composerBottomInset-0.5 || gap > composerBottomInset+0.5 {
			t.Fatalf("%dx%d: composer sits %v from the bottom edge, want %v: %q", size.w, size.h, gap, composerBottomInset, tt.Texts())
		}
		line, ok := tt.Find("worker line")
		if !ok {
			t.Fatalf("%dx%d: worker line missing: %q", size.w, size.h, tt.Texts())
		}
		composer, _ := tt.Find("composer")
		if line.Y+line.H > composer.Y {
			t.Fatalf("%dx%d: worker line %+v does not end above the composer %+v", size.w, size.h, line, composer)
		}
	}

	// A host-bound chat has no shell row under its composer any more: the
	// person's terminals live in the sidebar, so the composer keeps the
	// window's bottom edge itself.
	chat.meta.HostID = "hosty"
	chat.meta.Host = "hosty"
	remote := ui.NewTester(a.View, 1100, 720)
	remote.Frame()
	composer, ok := remote.Find("composer")
	if !ok {
		t.Fatalf("remote composer missing: %q", remote.Texts())
	}
	if _, ok := remote.Find("open shell"); ok {
		t.Fatalf("the remote chat still draws its shell row: %q", remote.Texts())
	}
	if gap := float32(720) - (composer.Y + composer.H); gap < composerBottomInset-0.5 {
		t.Fatalf("remote composer sits %v from the bottom edge, want at least %v", gap, composerBottomInset)
	}
}
