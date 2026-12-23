package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
)

func longAssistant(id, marker string) ChatItem {
	var b strings.Builder
	b.WriteString(marker + "\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "filler line %d of %s with enough words to wrap around the reading width of the transcript column\n", i, id)
	}
	return ChatItem{ID: id, Kind: ChatAssistant, Text: b.String()}
}

func settleFrames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
	}
}

func glideFrames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// TestScrolledUpTranscriptStaysWhileRunning: a single wheel notch up from
// the end must move the view and stay moved — while a turn runs (each new
// step rebuilds rows), after later steps arrive, and after a turn-mark
// jump. Before the fix, a small scroll up from the end was snapped back on
// the next layout because the list still counted as at its end.
func TestScrolledUpTranscriptStaysWhileRunning(t *testing.T) {
	a := New("")
	c := a.active()
	for turn := 1; turn <= 3; turn++ {
		reply := longAssistant(fmt.Sprintf("a%d", turn), fmt.Sprintf("turn%d assistant marker", turn))
		if turn == 3 {
			// The last row is short (a process preview or a brief reply):
			// at the end, the view shows the tail of the tall row before
			// it plus this short row, exactly filling the view.
			reply.Text = "turn3 assistant marker\nshort reply\n"
		}
		c.items = append(c.items,
			ChatItem{ID: fmt.Sprintf("u%d", turn), Kind: ChatUser, Text: fmt.Sprintf("turn%d user marker", turn)},
			reply,
		)
	}
	c.touchItems()
	a.mirrorActive(c)
	tt := ui.NewTester(a.View, 1200, 800)
	settleFrames(tt, 12)
	center := ui.Point{X: 600, Y: 400}
	joined := func() string { return strings.Join(tt.Texts(), "\n") }
	markY := func() float32 {
		r, ok := tt.Find("turn3 user marker")
		if !ok {
			t.Fatalf("turn3 user marker not shown: %q", tt.Texts())
		}
		return r.Y
	}
	y0 := markY()
	// One wheel notch up (40 DIPs, as macOS lines come in).
	tt.SendScroll(center, ui.ScrollEvent{DY: -40})
	glideFrames(tt, 14)
	settleFrames(tt, 4)
	if y := markY(); y < y0+20 {
		t.Fatalf("one wheel notch up snapped back: marker Y %v -> %v", y0, y)
	}
	// A running turn appends steps; each append rebuilds the rows.
	for i := 0; i < 6; i++ {
		c.items = append(c.items, toolItem(fmt.Sprintf("live%d", i), fmt.Sprintf("echo step %d", i), true, true))
		c.touchItems()
		a.mirrorActive(c)
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
	}
	settleFrames(tt, 6)
	if y := markY(); y < y0+20 {
		t.Fatalf("running steps yanked scrolled-up view back to end: marker Y %v -> %v", y0, y)
	}
	// Scrolling on up reaches the first turn and stays there.
	for i := 0; i < 80; i++ {
		if strings.Contains(joined(), "turn1 user marker") && !strings.Contains(joined(), "turn3 user marker") {
			break
		}
		tt.SendScroll(center, ui.ScrollEvent{DY: -40})
		glideFrames(tt, 12)
	}
	settleFrames(tt, 4)
	if !strings.Contains(joined(), "turn1 user marker") || strings.Contains(joined(), "turn3 user marker") {
		t.Fatalf("scroll up should reach turn1 and leave turn3: %q", tt.Texts())
	}
	// A turn-mark jump must survive later rebuilds too.
	a.chatList.ScrollTo(0, style.Start)
	settleFrames(tt, 8)
	c.items = append(c.items, toolItem("live9", "echo step 9", true, true))
	c.touchItems()
	a.mirrorActive(c)
	tt.Frame()
	settleFrames(tt, 6)
	if !strings.Contains(joined(), "turn1 user marker") {
		t.Fatalf("ScrollTo(0) did not hold across rebuilds: %q", tt.Texts())
	}
}

// TestMobileFingerScrollUpStopsFollowing: on iPhone the transcript is
// scrolled with a finger, and the app must notice the list left its end.
// FollowEnd() re-engages following on every call, so if chatFollowEnd
// stayed true, any rebuild of the list section would snap the view back
// to the end and the page would feel unscrollable while rows stream in.
func TestMobileFingerScrollUpStopsFollowing(t *testing.T) {
	dir := t.TempDir()
	core.SetAppDataDir(dir)
	t.Cleanup(func() { core.SetAppDataDir("") })

	a := NewMobile()
	c := newChatState("Follow chat", "")
	for turn := 1; turn <= 4; turn++ {
		reply := longAssistant(fmt.Sprintf("a%d", turn), fmt.Sprintf("turn%d assistant marker", turn))
		if turn == 4 {
			reply.Text = "turn4 assistant marker\nshort reply\n"
		}
		c.items = append(c.items,
			ChatItem{ID: fmt.Sprintf("u%d", turn), Kind: ChatUser, Text: fmt.Sprintf("turn%d user marker", turn)},
			reply,
		)
	}
	c.touchItems()
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	a.phonePush(phoneRoute{kind: phoneRouteChat, chatID: c.meta.ID})
	a.publishChatRows()
	a.publishUI()

	tt := ui.NewTester(a.MobileView, 390, 844)
	settleFrames(tt, 12)
	if !a.chatFollowEnd {
		t.Fatal("at the end on open: chatFollowEnd must be true")
	}
	markY := func() float32 {
		r, ok := tt.Find("turn4 user marker")
		if !ok {
			t.Fatalf("turn4 user marker not shown: %q", tt.Texts()[:min(8, len(tt.Texts()))])
		}
		return r.Y
	}
	y0 := markY()

	tt.FingerDown(ui.Point{X: 150, Y: 350})
	for i := 1; i <= 8; i++ {
		tt.FingerMove(ui.Point{X: 150, Y: 350 + float32(i)*20})
		tt.Frame()
	}
	tt.FingerUp(ui.Point{X: 150, Y: 510})
	glideFrames(tt, 14)
	settleFrames(tt, 4)
	if y := markY(); y < y0+40 {
		t.Fatalf("finger drag did not scroll up: marker Y %v -> %v", y0, y)
	}
	if a.chatFollowEnd {
		t.Fatal("scrolled up by finger: chatFollowEnd must be false so rebuilds do not re-engage FollowEnd")
	}
	if a.chatByID(c.meta.ID).list.FollowEnd {
		t.Fatal("scrolled up: the chat's saved follow state must be false")
	}

	// Rows streaming in while scrolled up must not snap back to the end.
	for i := 0; i < 4; i++ {
		c.items = append(c.items, toolItem(fmt.Sprintf("live%d", i), fmt.Sprintf("echo step %d", i), true, true))
		c.touchItems()
		a.mirrorActive(c)
		a.publishChatRows()
		a.publishUI()
		tt.Frame()
	}
	settleFrames(tt, 6)
	if y := markY(); y < y0+40 {
		t.Fatalf("streamed rows snapped scrolled-up view back to end: marker Y %v -> %v", y0, y)
	}
	if a.chatFollowEnd {
		t.Fatal("still scrolled up after streamed rows: chatFollowEnd must stay false")
	}

	// Back at the end, following resumes.
	a.chatList.ScrollToEnd()
	settleFrames(tt, 6)
	if !a.chatFollowEnd {
		t.Fatal("back at the end: chatFollowEnd must be true again")
	}
}
