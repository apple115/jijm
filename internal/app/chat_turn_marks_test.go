package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The transcript's scroll bar marks every user turn: hovering a mark shows
// that turn's prompt and clicking it scrolls the transcript to the turn.
func TestChatTurnMarksHoverAndJump(t *testing.T) {
	settingsFile(t)
	a := New("")
	chat := newChatState("scroll", "p1")
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	a.projectsLoaded = true
	a.chats = []*chatState{chat}
	a.activeChatID = chat.meta.ID
	a.loadActiveMirror(chat)
	now := time.Now()
	for i := 1; i <= 12; i++ {
		a.appendChatItem(chat, ChatItem{
			ID: fmt.Sprintf("u%d", i), Kind: ChatUser, Time: now.Add(-time.Duration(30-i) * time.Minute),
			Text: fmt.Sprintf("第 %02d 轮：请帮我检查一下这个模块现在的状态，并告诉我下一步最适合做什么。", i),
		})
		a.appendChatItem(chat, ChatItem{
			ID: fmt.Sprintf("a%d", i), Kind: ChatAssistant, Time: now.Add(-time.Duration(30-i)*time.Minute + 30*time.Second),
			Text: fmt.Sprintf("第 %02d 轮的回复：\n\n- 当前状态正常；\n- 还有一个待确认的小问题；\n- 建议下一步先跑一遍测试，再继续推进。", i),
		})
	}
	tt := ui.NewTester(a.View, 1200, 800)
	tt.SetScale(2)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	rect, ok := tt.Find("chat messages")
	if !ok {
		t.Fatal("no chat messages")
	}
	// The list starts at the end; earlier turns are out of view.
	first := "第 02 轮：请帮我检查"
	if tt.HasText(first) {
		t.Fatal("turn 02 should be above the visible transcript before jumping")
	}
	// Move along the bar near its edge until a turn mark's preview shows.
	var markY float32
	found := false
	for y := rect.Y + 12; y < rect.Y+rect.H-8; y += 2 {
		tt.MoveTo(ui.Point{X: rect.X + rect.W - 4, Y: y})
		tt.Frame()
		if _, ok := tt.Find("turn mark preview"); ok {
			found = true
			markY = y
			break
		}
	}
	if !found {
		t.Fatalf("no turn mark preview on hover; texts: %q", tt.Texts())
	}
	if !tt.HasText("第 02 轮：请帮我检查") {
		t.Fatalf("hover preview did not show turn 02's prompt: %q", tt.Texts())
	}
	// Clicking the mark jumps the transcript to that turn.
	tt.ClickAt(ui.Point{X: rect.X + rect.W - 4, Y: markY})
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	if !tt.HasText(first) {
		t.Fatalf("after clicking the mark, turn 02 is not in view: %q", tt.Texts())
	}
	if _, ok := tt.Find("turn mark preview"); ok {
		t.Fatal("the preview stayed after the jump")
	}
}
