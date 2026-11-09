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
	group, ok := tt.Find("tool group 2 go test ./...")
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
	if diff := group.X - composer.X; diff < -0.01 || diff > 0.01 {
		t.Fatalf("composer X %.1f is off the message column X %.1f", composer.X, group.X)
	}
	if diff := group.W - composer.W; diff < -0.01 || diff > 0.01 {
		t.Fatalf("composer width %.1f is off the message column width %.1f", composer.W, group.W)
	}
	pane, ok := tt.Find("chat pane")
	if !ok {
		t.Fatalf("chat pane missing: %q", tt.Texts())
	}
	nav, ok := tt.Find("chat navigation")
	if !ok {
		t.Fatalf("turn navigation missing: %q", tt.Texts())
	}
	if right := group.X + group.W; nav.X < right-0.01 {
		t.Fatalf("turn navigation %+v overlaps the message column ending at %.1f", nav, right)
	}
	if edge := pane.X + pane.W; nav.X+nav.W > edge+0.01 {
		t.Fatalf("turn navigation %+v leaves the pane ending at %.1f", nav, edge)
	}
}
