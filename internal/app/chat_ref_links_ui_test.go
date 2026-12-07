package app

import (
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()
	return a, tt
}

// linkPoint finds the chat link for sub by its hover preview: it walks the
// paragraph, rests on each link it crosses and looks for the chat's title.
func linkPoint(t *testing.T, tt *ui.Tester, sub, title string) (ui.Point, bool) {
	t.Helper()
	for _, text := range tt.Texts() {
		if !strings.Contains(text, sub) {
			continue
		}
		rect, ok := tt.Find(text)
		if !ok {
			continue
		}
		last := false
		for x := rect.X + 2; x < rect.X+rect.W-2; x += 2 {
			p := ui.Point{X: x, Y: rect.Y + rect.H/2}
			tt.MoveTo(p)
			onLink := tt.Cursor() == s.CursorPointer
			if onLink && !last {
				for range 12 {
					tt.Advance(100 * time.Millisecond)
					tt.Frame()
				}
				if tt.HasText(title) {
					return p, true
				}
				tt.MoveTo(ui.Point{X: rect.X + 1, Y: rect.Y + 1})
				tt.Advance(300 * time.Millisecond)
			}
			last = onLink
		}
	}
	return ui.Point{}, false
}

// linkRuns lists where the pointer becomes a link across the paragraph
// holding sub.
func linkRuns(t *testing.T, tt *ui.Tester, sub string) []ui.Point {
	t.Helper()
	var out []ui.Point
	for _, text := range tt.Texts() {
		if !strings.Contains(text, sub) {
			continue
		}
		rect, ok := tt.Find(text)
		if !ok {
			continue
		}
		last := false
		for x := rect.X + 2; x < rect.X+rect.W-2; x += 2 {
			p := ui.Point{X: x, Y: rect.Y + rect.H/2}
			tt.MoveTo(p)
			on := tt.Cursor() == s.CursorPointer
			if on && !last {
				out = append(out, p)
			}
			last = on
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

func clickChatRef(t *testing.T, a *App, tt *ui.Tester, label, wantID string) {
	t.Helper()
	orig := a.activeChatID
	runs := linkRuns(t, tt, label)
	if len(runs) == 0 {
		t.Fatalf("no chat link for %q; texts %q", label, tt.Texts())
	}
	for _, p := range runs {
		tt.ClickAt(p)
		tt.Advance(time.Millisecond)
		if a.activeChatID == wantID {
			return
		}
		if a.activeChatID != orig {
			a.openChatInWorkbench(orig)
			tt.Frame()
			tt.Advance(time.Millisecond)
		}
	}
	t.Fatalf("none of %d links opened %q", len(runs), wantID)
}

func TestChatRefUIClickSwitchesChat(t *testing.T) {
	text := "给你三个：`8dea3ed6`、`a83c5d84` 和 jijm://chat/7ee7f716"
	for _, tc := range []struct{ label, id, title string }{
		{"8dea3ed6", "8dea3ed6", "设计讨论"},
		{"a83c5d84", "a83c5d84", "第二个对话"},
		{"jijm://chat/7ee7f716", "7ee7f716", "第三个对话"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			a, tt := chatRefFixture(t, text)
			clickChatRef(t, a, tt, tc.label, tc.id)
			if a.activeChatID != tc.id {
				t.Fatalf("active chat = %q, want %q", a.activeChatID, tc.id)
			}
		})
	}
}

func TestChatRefUIDeadIDStaysText(t *testing.T) {
	a, tt := chatRefFixture(t, "`deadbee1`\n\ndeadbee1")
	if !tt.HasText("deadbee1") {
		t.Fatalf("missing dead id text: %q", tt.Texts())
	}
	before := a.activeChatID
	p, ok := firstParagraphPoint(t, tt, "deadbee1")
	if !ok {
		t.Fatalf("dead id has no text box: %q", tt.Texts())
	}
	tt.ClickAt(p)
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
	p, ok := firstParagraphPoint(t, tt, "deadbee1")
	if !ok {
		t.Fatalf("dead link has no text box: %q", tt.Texts())
	}
	tt.ClickAt(p)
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
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()
	p, ok := linkPoint(t, tt, "8dea3ed6", "隐藏的标题")
	if !ok {
		t.Fatalf("no link to hover: %q", tt.Texts())
	}
	tt.MoveTo(p)
	if got := tt.Cursor(); got != s.CursorPointer {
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
		found := false
		for _, text := range tt.Texts() {
			if !strings.Contains(text, label) {
				continue
			}
			rect, ok := tt.Find(text)
			if !ok {
				continue
			}
			found = true
			for x := rect.X + 2; x < rect.X+rect.W-2; x += 2 {
				tt.MoveTo(ui.Point{X: x, Y: rect.Y + rect.H/2})
				if tt.Cursor() == s.CursorPointer {
					t.Errorf("%q shows a link pointer", label)
					break
				}
			}
		}
		if !found {
			t.Fatalf("missing %q; texts %q", label, tt.Texts())
		}
	}
	if a.activeChatID != before {
		t.Fatalf("boundary text switched chat")
	}
}

func firstParagraphPoint(t *testing.T, tt *ui.Tester, sub string) (ui.Point, bool) {
	t.Helper()
	for _, text := range tt.Texts() {
		if !strings.Contains(text, sub) {
			continue
		}
		if rect, ok := tt.Find(text); ok {
			return ui.Point{X: rect.X + 2, Y: rect.Y + rect.H/2}, true
		}
	}
	return ui.Point{}, false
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
	tt := ui.NewTester(a.View, float32(1200), float32(760))
	tt.Frame()
	clickChatRef(t, a, tt, "8dea3ed6", "8dea3ed6")
	if a.activeChatID != "8dea3ed6" {
		t.Fatalf("streaming link did not switch chat: %q", a.activeChatID)
	}
}
