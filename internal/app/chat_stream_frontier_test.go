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

func chatTranscriptText(tt *ui.Tester) string {
	texts := tt.Texts()
	start := -1
	for i, s := range texts {
		if s == "chat messages" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return ""
	}
	end := len(texts)
	for i := start; i < len(texts); i++ {
		if texts[i] == "composer outbox" || texts[i] == "composer status line" || texts[i] == "composer" {
			end = i
			break
		}
	}
	return strings.Join(texts[start:end], "\n")
}

func TestStreamingReplyAppendsWithoutFlashOrReset(t *testing.T) {
	a := New("")
	c := a.active()
	c.sending = true
	chunk1 := "alpha01 beta02 gamma03 delta04 "
	chunk2 := "epsilon05 zeta06 eta07 theta08 "
	chunk3 := "iota09 kappa10 lambda11 mu12"
	c.items = append(c.items,
		ChatItem{ID: "u1", Kind: ChatUser, Text: "question"},
		ChatItem{ID: "as1", Kind: ChatAssistant, Text: chunk1},
	)
	c.touchItems()
	a.mirrorActive(c)
	tt := ui.NewTester(a.View, 1200, 800)
	transcript := func() string { return chatTranscriptText(tt) }

	for i := 0; i < 30 && !strings.Contains(transcript(), "delta04"); i++ {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
	}
	if !strings.Contains(transcript(), "alpha01") || !strings.Contains(transcript(), "delta04") {
		t.Fatalf("chunk1 never revealed: %q", transcript())
	}

	c.items[1].Text = chunk1 + chunk2
	c.touchItems()
	a.mirrorActive(c)
	a.publishChatRows()
	a.publishUI()
	tt.Frame()
	if !strings.Contains(transcript(), "alpha01") || !strings.Contains(transcript(), "delta04") {
		t.Fatalf("chunk2 append flashed or reset chunk1 on immediate frame: %q", transcript())
	}
	for i := 0; i < 30 && !strings.Contains(transcript(), "theta08"); i++ {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		if !strings.Contains(transcript(), "alpha01") || !strings.Contains(transcript(), "delta04") {
			t.Fatalf("chunk1 disappeared at frame %d while revealing chunk2: %q", i, transcript())
		}
	}
	if !strings.Contains(transcript(), "theta08") {
		t.Fatalf("chunk2 never revealed: %q", transcript())
	}

	c.items[1].Text = chunk1 + chunk2 + chunk3
	c.touchItems()
	a.mirrorActive(c)
	a.publishChatRows()
	a.publishUI()
	tt.Frame()
	if !strings.Contains(transcript(), "alpha01") || !strings.Contains(transcript(), "theta08") {
		t.Fatalf("chunk3 append flashed or reset earlier chunks: %q", transcript())
	}

	c.sending = false
	a.publishUI()
	for i := 0; i < 30 && !strings.Contains(transcript(), "mu12"); i++ {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		if !strings.Contains(transcript(), "alpha01") || !strings.Contains(transcript(), "theta08") {
			t.Fatalf("earlier chunks disappeared after turn end at frame %d: %q", i, transcript())
		}
	}
	if !strings.Contains(transcript(), "mu12") {
		t.Fatalf("chunk3 tail never finished revealing after turn end: %q", transcript())
	}
}

func TestStreamingReplyMidRevealAppendAndTableTransition(t *testing.T) {
	a := New("")
	c := a.active()
	c.sending = true
	var b strings.Builder
	b.WriteString("prefix00 ")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "mid%02d ", i)
	}
	b.WriteString("endchunk1 ")
	chunk1 := b.String()
	chunk2 := "afterchunk2 `https://example.com/docs`\n\n| ColA | ColB |\n| --- | --- |\n| valA | valB |\n"
	c.items = append(c.items,
		ChatItem{ID: "u1", Kind: ChatUser, Text: "question"},
		ChatItem{ID: "as1", Kind: ChatAssistant, Text: chunk1},
	)
	c.touchItems()
	a.mirrorActive(c)
	tt := ui.NewTester(a.View, 1200, 800)
	transcript := func() string { return chatTranscriptText(tt) }

	for i := 0; i < 3; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if !strings.Contains(transcript(), "prefix00") {
		t.Fatalf("expected prefix00 to be revealed mid-chunk1: %q", transcript())
	}
	if strings.Contains(transcript(), "endchunk1") {
		t.Fatalf("expected chunk1 to still be mid-reveal before appending chunk2: %q", transcript())
	}

	c.items[1].Text = chunk1 + chunk2
	c.touchItems()
	a.mirrorActive(c)
	a.publishChatRows()
	a.publishUI()
	tt.Frame()
	if !strings.Contains(transcript(), "prefix00") {
		t.Fatalf("mid-reveal chunk2 append flashed prefix00 away: %q", transcript())
	}

	c.sending = false
	a.publishUI()
	for i := 0; i < 60 && !strings.Contains(transcript(), "valB"); i++ {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		if !strings.Contains(transcript(), "prefix00") {
			t.Fatalf("prefix00 disappeared during reveal/table finish at frame %d: %q", i, transcript())
		}
	}
	got := transcript()
	if !strings.Contains(got, "endchunk1") || !strings.Contains(got, "afterchunk2") || !strings.Contains(got, "valB") {
		t.Fatalf("streamed reply with table never finished revealing: %q", got)
	}
	if !strings.Contains(got, "chat link https://example.com/docs") {
		t.Fatalf("live link chip did not appear for streamed link: %q", got)
	}
}
