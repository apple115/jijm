package app

import (
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func chatRefFixture(t *testing.T, text string) (*App, *ui.Tester) {
	t.Helper()
	a := New("")
	for _, spec := range []struct{ id, title string }{
		{"8dea3ed6", "设计讨论"},
		{"a83c5d84", "第二个对话"},
		{"7ee7f716", "第三个对话"},
	} {
		c := newChatState(spec.title, "")
		c.meta.ID = spec.id
		a.chats = append(a.chats, c)
	}
	a.appendAssistant("as:refs", text)
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	return a, tt
}

func clickChatRef(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	rect, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no text box for %q; texts %q", label, tt.Texts())
	}
	tt.ClickAt(rect.X+10, rect.Y+rect.H/2)
	tt.Advance(time.Millisecond)
}

func TestChatRefUIClickSwitchesChat(t *testing.T) {
	text := "给你三个：`8dea3ed6`、`a83c5d84` 和 jijm://chat/7ee7f716"
	for _, tc := range []struct{ label, id string }{
		{"8dea3ed6", "8dea3ed6"},
		{"a83c5d84", "a83c5d84"},
		{"jijm://chat/7ee7f716", "7ee7f716"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			a, tt := chatRefFixture(t, text)
			clickChatRef(t, tt, tc.label)
			if a.activeChatID != tc.id {
				t.Fatalf("active chat = %q, want %q", a.activeChatID, tc.id)
			}
		})
	}
}

func TestChatRefUIArchivedOpensWithBadge(t *testing.T) {
	a := New("")
	archived := newChatState("旧对话", "")
	archived.meta.ID = "7ee7f716"
	archived.meta.ArchivedAt = 1
	a.chats = append(a.chats, archived)
	a.appendAssistant("as:refs", "jijm://chat/7ee7f716")
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	clickChatRef(t, tt, "jijm://chat/7ee7f716")
	if a.activeChatID != "7ee7f716" {
		t.Fatalf("archived chat did not open: active %q", a.activeChatID)
	}
	if _, ok := tt.Find("已归档"); !ok {
		t.Fatalf("no archived badge on screen: %q", tt.Texts())
	}
}

func TestChatRefUIDeadIDStaysText(t *testing.T) {
	a, tt := chatRefFixture(t, "`deadbee1`\n\ndeadbee1")
	if !tt.HasText("deadbee1") {
		t.Fatalf("missing dead id text: %q", tt.Texts())
	}
	before := a.activeChatID
	rect, ok := tt.Find("deadbee1")
	if !ok {
		t.Fatalf("dead id has no text box: %q", tt.Texts())
	}
	tt.ClickAt(rect.X+10, rect.Y+rect.H/2)
	tt.Advance(time.Millisecond)
	if a.activeChatID != before {
		t.Fatalf("dead id switched chat: %q -> %q", before, a.activeChatID)
	}
	if got := tt.OpenedURLs(); len(got) != 0 {
		t.Fatalf("dead id opened %v", got)
	}
}

func TestChatRefUIExplicitDeadLinkNoExternal(t *testing.T) {
	a, tt := chatRefFixture(t, "[deadbee1](jijm://chat/deadbee1)")
	before := a.activeChatID
	rect, ok := tt.Find("deadbee1")
	if !ok {
		t.Fatalf("dead link has no text box: %q", tt.Texts())
	}
	tt.ClickAt(rect.X+10, rect.Y+rect.H/2)
	tt.Advance(time.Millisecond)
	if len(tt.OpenedURLs()) != 0 {
		t.Fatalf("dead link opened %v", tt.OpenedURLs())
	}
	if a.activeChatID != before {
		t.Fatalf("dead link switched chat: %q", a.activeChatID)
	}
}

func TestChatRefHoverShowsChatTitle(t *testing.T) {
	a := New("")
	hidden := newChatState("隐藏的标题", "")
	hidden.meta.ID = "8dea3ed6"
	hidden.meta.ArchivedAt = 1
	a.chats = append(a.chats, hidden)
	a.appendAssistant("as:refs", "`8dea3ed6`")
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	rect, ok := tt.Find("8dea3ed6")
	if !ok {
		t.Fatalf("no link to hover: %q", tt.Texts())
	}
	tt.Move(rect.X+10, rect.Y+rect.H/2)
	if got := tt.Cursor(); got != ui.CursorPointer {
		t.Fatalf("pointer over a chat link = %v, want the link cursor", got)
	}
	for range 12 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText("隐藏的标题") {
		t.Fatalf("no chat title while the pointer rests: %q", tt.Texts())
	}
}

func TestChatRefCitationScrollsToEntry(t *testing.T) {
	const docID = "0123456789abcdef"
	a := New("")
	target := newChatState("引用目标", "")
	target.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, target)
	for i := range 80 {
		id := "as:" + strconv.Itoa(i)
		a.appendAssistantFor(target, id, "row "+strconv.Itoa(i))
	}
	target.items[40].ID = docRowPrefix + docID
	target.items[40].DocID = docID
	citation := "jijm://chat/8dea3ed6/message/" + docRowPrefix + docID
	a.appendAssistant("as:refs", citation)
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	clickChatRef(t, tt, citation)
	tt.Frame()
	if a.activeChatID != "8dea3ed6" {
		t.Fatalf("citation did not open its chat: %q", a.activeChatID)
	}
	rows, _ := a.activeChatRowsAndKeys()
	want := -1
	for i, row := range rows {
		if row.item.ID == docRowPrefix+docID {
			want = i
			break
		}
	}
	if want < 0 {
		t.Fatal("citation row missing from the target chat")
	}
	first, last := a.chatList.Visible()
	if first > want || want > last {
		t.Fatalf("cited row %d not shown: %d..%d", want, first, last)
	}
}

func TestChatRefUIBoundaries(t *testing.T) {
	a, tt := chatRefFixture(t, "0123456789abcdef\n\n8dea3ed6-1234-5678-9abc-def012345678\n\n8dea3ed6.json\n\n2026-11-29\n\n```\n8dea3ed6\n```")
	before := a.activeChatID
	for _, label := range []string{
		"0123456789abcdef",
		"8dea3ed6-1234-5678-9abc-def012345678",
		"8dea3ed6.json",
		"2026-11-29",
		"8dea3ed6",
	} {
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q; texts %q", label, tt.Texts())
		}
		tt.Move(rect.X+10, rect.Y+rect.H/2)
		if tt.Cursor() == ui.CursorPointer {
			t.Errorf("%q shows a link pointer", label)
		}
		tt.ClickAt(rect.X+10, rect.Y+rect.H/2)
		tt.Advance(time.Millisecond)
		if a.activeChatID != before {
			t.Fatalf("clicking %q switched chat", label)
		}
	}
}

func TestChatRefUICopyKeepsOriginalText(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"`8dea3ed6`", "8dea3ed6"},
		{"jijm://chat/7ee7f716", "jijm://chat/7ee7f716"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			_, tt := chatRefFixture(t, tc.text)
			rect, ok := tt.Find(tc.want)
			if !ok {
				t.Fatalf("missing %q; texts %q", tc.want, tt.Texts())
			}
			tt.ClickAt(rect.X+rect.W-10, rect.Y+rect.H/2)
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Key(ui.Cmd, ui.KeyC)
			if got := tt.Clipboard(); got != tc.want {
				t.Fatalf("copied %q, want %q", got, tc.want)
			}
		})
	}
}

func TestChatRefStreamingRowLinks(t *testing.T) {
	a := New("")
	target := newChatState("流式目标", "")
	target.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, target)
	live := a.active()
	a.appendAssistantFor(live, "as:live", "`8dea3ed6`")
	live.stream = &chatStream{
		live:  map[string]bool{"as:live": true},
		shown: map[string]string{"as:live": "`8dea3ed6`"},
	}
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	clickChatRef(t, tt, "8dea3ed6")
	if a.activeChatID != "8dea3ed6" {
		t.Fatalf("streaming link did not switch chat: %q", a.activeChatID)
	}
}

func TestChatRefArchivedHeaderBadge(t *testing.T) {
	a := New("")
	archived := newChatState("旧对话", "")
	archived.meta.ID = "7ee7f716"
	archived.meta.ArchivedAt = 1
	a.chats = append(a.chats, archived)
	a.appendAssistant("as:refs", "jijm://chat/7ee7f716")
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	clickChatRef(t, tt, "jijm://chat/7ee7f716")
	if _, ok := tt.Find("已归档"); !ok {
		t.Fatalf("archived chat has no header badge: %q", tt.Texts())
	}
}

func TestChatRefCitationWaitsForHistory(t *testing.T) {
	const docID = "0123456789abcdef"
	a := New("")
	target := newChatState("引用目标", "")
	target.meta.ID = "8dea3ed6"
	a.chats = append(a.chats, target)
	citation := "jijm://chat/8dea3ed6/message/" + docRowPrefix + docID
	a.appendAssistant("as:refs", citation)
	a.post = func(func()) {}
	tt := ui.NewTester(a.View, 1200, 760)
	tt.Frame()
	clickChatRef(t, tt, citation)
	if a.activeChatID != "8dea3ed6" {
		t.Fatalf("citation did not open its chat: %q", a.activeChatID)
	}
	for i := range 80 {
		a.appendAssistantFor(target, "as:"+strconv.Itoa(i), "row "+strconv.Itoa(i))
	}
	target.items[40].ID = docRowPrefix + docID
	target.items[40].DocID = docID
	tt.Frame()
	rows, _ := a.activeChatRowsAndKeys()
	want := -1
	for i, row := range rows {
		if row.item.ID == docRowPrefix+docID {
			want = i
			break
		}
	}
	if want < 0 {
		t.Fatal("citation row missing after history arrived")
	}
	first, last := a.chatList.Visible()
	if first > want || want > last {
		t.Fatalf("history arrival did not scroll: cited row %d not in %d..%d", want, first, last)
	}
}
