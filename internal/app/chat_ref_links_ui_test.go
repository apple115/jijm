package app

import (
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
	text := "`8dea3ed6`\n\n`a83c5d84`\n\njijm://chat/7ee7f716"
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

func TestChatRefUIArchivedOpensWithNotice(t *testing.T) {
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
	if !tt.HasText("已归档") {
		t.Fatalf("no archived hint on screen: %q", tt.Texts())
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
