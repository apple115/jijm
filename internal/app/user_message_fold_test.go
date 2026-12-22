package app

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func renderUserMessage(t *testing.T, item ChatItem) *ui.Tester {
	t.Helper()
	a := New("")
	view := func() {
		a.applyTheme()
		ui.Column().Style(s.Width(660), s.Padding(20)).Children(func() {
			a.userMessage(item)
		})
	}
	tt := ui.NewTester(view, 900, 1400)
	tt.Frame()
	return tt
}

func TestUserMessageLongTextClampsWidthAndFolds(t *testing.T) {
	long := strings.Repeat("longline_"+strings.Repeat("x", 200)+"\n", 12)
	item := ChatItem{ID: "u-long", Kind: ChatUser, Text: long}
	tt := renderUserMessage(t, item)

	bubble, ok := tt.Find("user turn")
	if !ok {
		t.Fatal("missing user bubble")
	}
	if bubble.W > userMessageMaxWidth+0.5 {
		t.Fatalf("bubble width = %.1f, want <= %.1f", bubble.W, userMessageMaxWidth)
	}
	if bubble.H > 260 {
		t.Fatalf("long message should fold by default, height = %.1f", bubble.H)
	}
	if !tt.HasText("展开全文") {
		t.Fatalf("missing expand control: %q", tt.Texts())
	}
	if !chatFoldKeys([]ChatItem{item})[chatUserFoldKey(item)] {
		t.Fatalf("pruning would drop the user message fold key %q", chatUserFoldKey(item))
	}

	if err := tt.Click("toggle user message u-long"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	expanded, _ := tt.Find("user turn")
	if expanded.W > userMessageMaxWidth+0.5 {
		t.Fatalf("expanded bubble width = %.1f, want <= %.1f", expanded.W, userMessageMaxWidth)
	}
	if expanded.H <= bubble.H {
		t.Fatalf("expanded bubble height = %.1f, want > folded %.1f", expanded.H, bubble.H)
	}
	if !tt.HasText("收起") {
		t.Fatalf("missing collapse control: %q", tt.Texts())
	}

	if err := tt.Click("toggle user message u-long"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	folded, _ := tt.Find("user turn")
	if folded.H >= expanded.H {
		t.Fatalf("folded bubble height = %.1f, want < expanded %.1f", folded.H, expanded.H)
	}
	if !tt.HasText("展开全文") {
		t.Fatalf("missing expand control after collapse: %q", tt.Texts())
	}
}

func TestUserMessageShortTextHasNoFoldControl(t *testing.T) {
	tt := renderUserMessage(t, ChatItem{ID: "u-short", Kind: ChatUser, Text: "short message"})
	if tt.HasText("展开全文") || tt.HasText("收起") {
		t.Fatalf("short message should not show a fold control: %q", tt.Texts())
	}
	if _, ok := tt.Find("toggle user message u-short"); ok {
		t.Fatal("short message should not show a fold button")
	}
}

func TestBotOutgoingLongTextClampsWidthAndFolds(t *testing.T) {
	a := New("")
	long := strings.Repeat("log_"+strings.Repeat("y", 200)+"\n", 12)
	item := ChatItem{ID: "u-bot-long", Kind: ChatUser, Text: long}
	view := func() {
		a.applyTheme()
		ui.Column().Style(s.Width(660), s.Padding(20)).Children(func() {
			a.botOutgoingRow(item)
		})
	}
	tt := ui.NewTester(view, 900, 1400)
	tt.Frame()
	bubble, ok := tt.Find("bot bubble outgoing u-bot-long")
	if !ok {
		t.Fatal("missing bot outgoing bubble")
	}
	if bubble.W > 600 {
		t.Fatalf("bot bubble width = %.1f, want within the message column", bubble.W)
	}
	if bubble.H > 260 {
		t.Fatalf("long bot message should fold by default, height = %.1f", bubble.H)
	}
	if err := tt.Click("toggle user message u-bot-long"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	expanded, _ := tt.Find("bot bubble outgoing u-bot-long")
	if expanded.H <= bubble.H || !tt.HasText("收起") {
		t.Fatalf("bot message did not expand: %.1f -> %.1f, texts=%q", bubble.H, expanded.H, tt.Texts())
	}
}
