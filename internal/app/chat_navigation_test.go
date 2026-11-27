package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/transcript"
)

func navigationFixture(turns int) *App {
	a := New("")
	chat := a.active()
	chat.meta.Title = "Navigation"
	chat.orch = &fakeOrch{}
	for i := 0; i < turns; i++ {
		chat.items = append(chat.items,
			ChatItem{ID: fmt.Sprintf("user:%d", i), Kind: ChatUser, Text: fmt.Sprintf("Question %d — 检查聊天布局", i)},
			ChatItem{ID: fmt.Sprintf("reply:%d", i), Kind: ChatAssistant, Text: strings.Repeat("The response wraps naturally at the current width.\n\n", 1+i%4)},
			ChatItem{ID: fmt.Sprintf("tool:%d:1", i), Kind: ChatTool, ToolName: "Bash", ToolDetail: "go test", ToolDone: true, ToolOK: true},
			ChatItem{ID: fmt.Sprintf("tool:%d:2", i), Kind: ChatTool, ToolName: "Bash", ToolDetail: "git diff", ToolDone: true, ToolOK: true})
	}
	chat.touchItems()
	a.mirrorActive(chat)
	return a
}

func TestChatNavigationActualTurns(t *testing.T) {
	items := historyItems([]transcript.Item{
		{UUID: "caveat", Role: "user", Text: "<local-command-caveat>ignore</local-command-caveat>"},
		{UUID: "command", Role: "user", Text: "<command-name>/model</command-name>\n<command-message>model</command-message><command-args>opus</command-args>"},
		{UUID: "stdout", Role: "user", Text: "<local-command-stdout>changed</local-command-stdout>"},
		{UUID: "system", Role: "user", Text: "<system-reminder>environment</system-reminder>"},
		{UUID: "one", Role: "user", Text: "<system-reminder>environment</system-reminder>\nFirst actual question"},
		{UUID: "one", Role: "user", Text: "a second block in the same message"},
		{UUID: "a", Role: "assistant", Text: "reply"},
		{UUID: "t1", Role: "assistant", ToolName: "Bash", ToolID: "t1"},
		{UUID: "t2", Role: "assistant", ToolName: "Bash", ToolID: "t2"},
		{UUID: "two", Role: "user", Images: 1},
		{UUID: "three", Role: "user", Text: "Explain <system-reminder> literally"},
	})
	anchors := navigationAnchors(chatRows(items))
	if len(anchors) != 3 || anchors[0].key != "hist:user:one:0" || anchors[0].tip != "First actual question" ||
		anchors[1].key != "hist:user:two:0" || anchors[2].key != "hist:user:three:0" {
		t.Fatalf("actual turns: %+v", anchors)
	}
	old := append(chatRows(items), chatRow{item: ChatItem{ID: "doc:old", Kind: ChatUser, Text: compactContextSummary}})
	if got := navigationAnchors(old); len(got) != 3 {
		t.Fatalf("a compaction record became a turn: %+v", got)
	}
	if got := navigationPreview(strings.Repeat("中文\n", 100)); len([]rune(got)) > 75 || strings.Contains(got, "\n") {
		t.Fatalf("unbounded tooltip: %q", got)
	}
}

func TestChatNavigationClickScrollAndStreaming(t *testing.T) {
	a := navigationFixture(18)
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find("current chat turn user:17"); !ok {
		t.Fatal("initial end is not highlighted")
	}
	if err := tt.Click("chat turn user:5"); err != nil {
		t.Fatal(err)
	}
	first, last := a.chatList.Visible()
	if !(first <= 15 && last >= 15) || a.chatList.AtEnd() {
		t.Fatalf("click did not show row 15: %d..%d end=%v", first, last, a.chatList.AtEnd())
	}
	if _, ok := tt.Find("current chat turn user:5"); !ok {
		t.Fatalf("clicked turn is not highlighted; visible=%d..%d", first, last)
	}
	rail, _ := tt.Find("chat navigation")
	tt.Scroll(rail.X+rail.W/2, rail.Y+rail.H/2, 0, 500)
	moved, _ := a.chatList.Visible()
	if moved <= first {
		t.Fatalf("wheel over rail did not reach the conversation: %d -> %d", first, moved)
	}
	if _, ok := tt.Find("current chat turn user:5"); ok {
		t.Fatal("scroll left the old turn highlighted")
	}
	before, _ := a.chatList.Visible()
	a.appendAssistantFor(a.active(), "reply:17", strings.Repeat("streamed reply\n\n", 40))
	a.appendUser("A new question")
	tt.Frame()
	after, _ := a.chatList.Visible()
	if before != after || a.chatList.AtEnd() {
		t.Fatalf("streaming forced a scroll: %d -> %d", before, after)
	}
	if len(a.chatNavigation.anchors) != 19 {
		t.Fatalf("new turn missing: %d", len(a.chatNavigation.anchors))
	}
}

func TestChatNavigationLongHistoryAndSwitch(t *testing.T) {
	a := navigationFixture(2400)
	firstChat := a.active()
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	count := 0
	for _, text := range tt.Texts() {
		if strings.HasPrefix(text, "chat turn ") {
			count++
		}
	}
	if count > chatNavigationLimit || count < 2 {
		t.Fatalf("long history built %d marks", count)
	}
	if err := tt.Click("chat turn user:0"); err != nil {
		t.Fatal(err)
	}
	if first, _ := a.chatList.Visible(); first != 0 {
		t.Fatalf("long jump missed first row: %d", first)
	}
	if err := tt.Click("chat turn user:20"); err != nil {
		t.Fatal(err)
	}
	position, _ := a.chatList.Visible()
	other := newChatState("Other", "")
	other.items = []ChatItem{
		{ID: "user:0", Kind: ChatUser, Text: "Different first question"},
		{ID: "user:20", Kind: ChatUser, Text: "Different second question"},
	}
	other.touchItems()
	a.chats = append(a.chats, other)
	a.stashActiveMirror()
	a.loadActiveMirror(other)
	tt.Frame()
	if len(a.chatNavigation.anchors) != 2 || a.chatNavigation.anchors[0].tip != "Different first question" {
		t.Fatalf("anchors leaked between chats: %+v", a.chatNavigation.anchors)
	}
	a.jumpChatNavigation(firstChat.meta.ID, "user:20")
	tt.Frame()
	if start, _ := a.chatList.Visible(); start != 0 {
		t.Fatalf("stale click moved the other chat: %d", start)
	}
	a.stashActiveMirror()
	a.loadActiveMirror(firstChat)
	tt.Frame()
	if restored, _ := a.chatList.Visible(); restored != position {
		t.Fatalf("return lost list position: %d -> %d", position, restored)
	}
	// Replayed rows change row indexes but preserve the live message ID.
	replay := []ChatItem{{ID: "hist:user:older:0", Kind: ChatUser, Text: "Older history"}}
	firstChat.items = mergeHistoryRows(replay, firstChat.items)
	firstChat.touchItems()
	a.mirrorActive(firstChat)
	a.jumpChatNavigation(firstChat.meta.ID, "user:20")
	tt.Frame()
	first, last := a.chatList.Visible()
	if first > 61 || last < 61 {
		t.Fatalf("replay jump used a stale row: %d..%d", first, last)
	}
}

func TestChatNavigationHairlinesRemainVisible(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		a := navigationFixture(18)
		a.cfg.Theme = theme
		tt := ui.NewTester(a.View, 1100, 720)
		tt.Frame()
		button, ok := tt.Find("chat turn user:3")
		if !ok {
			t.Fatal("missing inactive turn")
		}
		image := tt.Image()
		background := image.RGBAAt(int(button.X), int(button.Y))
		ink := 0
		for y := int(button.Y); y < int(button.Y+button.H); y++ {
			for x := int(button.X); x < int(button.X+button.W); x++ {
				if image.RGBAAt(x, y) != background {
					ink++
				}
			}
		}
		if ink < 12 {
			t.Fatalf("%s: inactive 0.5px mark disappeared (%d pixels)", theme, ink)
		}
	}
}

func TestChatNavigationLayoutAndEmpty(t *testing.T) {
	a := navigationFixture(18)
	a.inspector.docked = false
	tt := ui.NewTester(a.View, 1400, 800)
	for _, sample := range []struct {
		width, height int
	}{
		{1400, 800}, {820, 520}, {640, 480},
	} {
		a.git.open = false
		tt.SetSize(sample.width, sample.height)
		tt.Frame()
		rail, ok := tt.Find("chat navigation")
		if !ok || rail.H <= 0 {
			// The shared column needs room for the tool strip plus three
			// marks; a pane shorter than that keeps the card alone.
			if float32(sample.height) >= chatNavigationMinPane() {
				t.Fatalf("%+v: the ruler is missing though the pane has room: %+v ok=%v", sample, rail, ok)
			}
			continue
		}
		list, _ := tt.Find("chat messages")
		composer, _ := tt.Find("composer")
		if rail.X < list.X || rail.X+rail.W > list.X+list.W || rail.Y < list.Y || rail.Y+rail.H > composer.Y+1 {
			t.Fatalf("%+v: rail=%+v list=%+v composer=%+v", sample, rail, list, composer)
		}
		if err := tt.Click("chat turn user:3"); err != nil {
			t.Fatal(err)
		}
		first, last := a.chatList.Visible()
		if first > 9 || last < 9 {
			t.Fatalf("%+v: narrowed click missed row 9: %d..%d", sample, first, last)
		}
	}
	// The expanded card owns the corner, so the ruler yields to it instead
	// of drawing under the panel or stealing its clicks.
	a.git.open = true
	tt.SetSize(1400, 800)
	tt.Frame()
	if _, ok := tt.Find("chat navigation"); ok {
		t.Fatal("the ruler still draws under the expanded card")
	}
	card, _ := tt.Find("tool card")
	pane, _ := tt.Find("chat pane")
	if card.X+card.W > pane.X+pane.W || card.X < pane.X {
		t.Fatalf("card %+v left the chat pane %+v", card, pane)
	}
	a.git.open = false
	tt.Frame()
	a.active().items = nil
	a.active().touchItems()
	a.mirrorActive(a.active())
	tt.Frame()
	if _, ok := tt.Find("chat navigation"); ok {
		t.Fatal("empty chat kept a meaningless rail")
	}
}
