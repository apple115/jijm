package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestChatItemStreamingOnlyLastAssistantWhileWorking(t *testing.T) {
	a := New("")
	c := a.active()
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "q"},
		{ID: "as1", Kind: ChatAssistant, Text: "first"},
		{ID: "t1", Kind: ChatTool, Text: "tool"},
		{ID: "as2", Kind: ChatAssistant, Text: "second"},
	}
	if a.chatItemStreaming(c.items[3]) {
		t.Fatal("not working: streaming must be off")
	}
	c.sending = true
	if !a.chatItemStreaming(c.items[3]) {
		t.Fatal("last assistant while working must stream")
	}
	if a.chatItemStreaming(c.items[1]) {
		t.Fatal("earlier assistant must not stream")
	}
	c.items = append(c.items, toolItem("t2", "ls", false, false))
	if a.chatItemStreaming(c.items[3]) {
		t.Fatal("assistant followed by a tool must not stream")
	}
	c.sending = false
	c.items = c.items[:len(c.items)-1]
	if a.chatItemStreaming(c.items[3]) {
		t.Fatal("finished turn must not stream")
	}
}

func TestStreamingReplyFrontierAdvancesWithoutNewText(t *testing.T) {
	a := New("")
	c := a.active()
	c.sending = true
	var b strings.Builder
	b.WriteString("headmarker ")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "word%d ", i)
	}
	b.WriteString("tailmarker")
	c.items = append(c.items,
		ChatItem{ID: "u1", Kind: ChatUser, Text: "question"},
		ChatItem{ID: "as1", Kind: ChatAssistant, Text: b.String()},
	)
	c.touchItems()
	a.mirrorActive(c)
	tt := ui.NewTester(a.View, 1200, 800)
	joined := func() string { return strings.Join(tt.Texts(), "\n") }
	for i := 0; i < 3; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if strings.Contains(joined(), "tailmarker") {
		t.Fatalf("frontier reached the tail within 3 frames: %q", tt.Texts())
	}
	for i := 0; i < 40 && !strings.Contains(joined(), "tailmarker"); i++ {
		tt.Advance(50 * time.Millisecond)
		tt.Frame()
	}
	if !strings.Contains(joined(), "tailmarker") {
		t.Fatalf("frontier never reached the tail: %q", tt.Texts())
	}
	if !strings.Contains(joined(), "headmarker") {
		t.Fatalf("head missing after reveal: %q", tt.Texts())
	}
}

func TestChatStreamDoneSticksOnceStreamingStarted(t *testing.T) {
	a := New("")
	c := a.active()
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "q"},
		{ID: "as1", Kind: ChatAssistant, Text: "reply"},
	}
	if done := a.chatStreamDone(c.items[1]); done != nil {
		t.Fatal("before the turn runs, the row must render as View")
	}
	c.sending = true
	done := a.chatStreamDone(c.items[1])
	if done == nil {
		t.Fatal("while streaming, the row must render as Stream")
	}
	if done() {
		t.Fatal("done must be false while the turn runs")
	}
	c.sending = false
	if done := a.chatStreamDone(c.items[1]); done == nil {
		t.Fatal("once streaming started, the row must stay Stream")
	} else if !done() {
		t.Fatal("done must report true after the turn ends")
	}
	if done := a.chatStreamDone(c.items[0]); done != nil {
		t.Fatal("user rows must never stream")
	}
}
