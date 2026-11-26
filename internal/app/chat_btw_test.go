package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

type fakeBtwSession struct {
	mu          sync.Mutex
	turns       []string
	interrupted int
	closed      int
	events      chan claude.Message
}

func newFakeBtwSession() *fakeBtwSession {
	return &fakeBtwSession{events: make(chan claude.Message, 32)}
}

func (f *fakeBtwSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	f.mu.Lock()
	f.turns = append(f.turns, text)
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) Interrupt(_ context.Context) error {
	f.mu.Lock()
	f.interrupted++
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) SetModel(_ string, _ int) error { return nil }

func (f *fakeBtwSession) Close() error {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	return nil
}

func (f *fakeBtwSession) Events() <-chan claude.Message { return f.events }

func TestParseBtwCommand(t *testing.T) {
	cases := []struct {
		in     string
		wantQ  string
		wantOK bool
	}{
		{"/btw 看下 git diff", "看下 git diff", true},
		{"  /btw\n看下 claude.go  ", "看下 claude.go", true},
		{"/btw", "", true},
		{"/btwx foo", "", false},
		{"hello /btw", "", false},
	}
	for _, tc := range cases {
		gotQ, gotOK := parseBtwCommand(tc.in)
		if gotQ != tc.wantQ || gotOK != tc.wantOK {
			t.Errorf("parseBtwCommand(%q) = (%q, %v), want (%q, %v)", tc.in, gotQ, gotOK, tc.wantQ, tc.wantOK)
		}
	}
}

func TestChatBtwForkFollowUpEscapeAndInsert(t *testing.T) {
	origStart := startSidecar
	origIdle := btwIdleTimeout
	defer func() {
		startSidecar = origStart
		btwIdleTimeout = origIdle
	}()
	btwIdleTimeout = 0

	var starts int
	var gotOpts claude.Options
	fakeSess := newFakeBtwSession()
	startSidecar = func(_ context.Context, opts claude.Options) (engineSession, error) {
		starts++
		gotOpts = opts
		return fakeSess, nil
	}

	a := New("")
	c := a.active()
	c.meta.SessionID = "sess-main-42"
	c.meta.Model = "sonnet"
	c.meta.Effort = "high"
	c.meta.Mode = "bypassPermissions"
	// Simulate an active main turn: /btw must still work without blocking.
	c.sending = true
	a.mirrorActive(c)

	a.send("/btw 帮我看下 git diff")

	if !c.btw.open || !c.btw.working || len(c.btw.turns) != 1 {
		t.Fatalf("btw state after send = open:%v working:%v turns:%d", c.btw.open, c.btw.working, len(c.btw.turns))
	}
	if len(c.items) != 0 {
		t.Fatalf("main chat items polluted by /btw: %d", len(c.items))
	}
	if starts != 1 {
		t.Fatalf("startSidecar calls = %d, want 1", starts)
	}
	if gotOpts.Resume != "sess-main-42" || !gotOpts.ForkSession || !gotOpts.NoSessionPersistence {
		t.Fatalf("fork options = %+v", gotOpts)
	}
	if gotOpts.Model != "sonnet" || gotOpts.Effort != "high" || gotOpts.PermissionMode != "bypassPermissions" {
		t.Fatalf("inherited chat options = %+v", gotOpts)
	}

	// Stream tool_use + text_delta + turn_end.
	gen := c.btw.generation
	toolEv, _ := json.Marshal(sdkMessage{
		Type: "stream_event",
		Event: &sdkStreamEvent{
			Type:         "content_block_start",
			ContentBlock: &sdkBlock{Type: "tool_use", Name: "Bash"},
		},
	})
	deltaEv, _ := json.Marshal(sdkMessage{
		Type: "stream_event",
		Event: &sdkStreamEvent{
			Type:  "content_block_delta",
			Delta: &sdkStreamDelta{Type: "text_delta", Text: "改动了 claude.go (+38 -14)"},
		},
	})
	a.onBtwClaude(c, gen, claude.Message{Type: "event", Event: toolEv})
	a.onBtwClaude(c, gen, claude.Message{Type: "event", Event: deltaEv})
	a.onBtwClaude(c, gen, claude.Message{Type: "turn_end"})

	if c.btw.working {
		t.Fatal("expected working=false after turn_end")
	}
	if c.btw.turns[0].Answer != "改动了 claude.go (+38 -14)" {
		t.Fatalf("answer = %q", c.btw.turns[0].Answer)
	}
	if len(c.btw.turns[0].Tools) != 1 || c.btw.turns[0].Tools[0] != "Bash" {
		t.Fatalf("tools = %v", c.btw.turns[0].Tools)
	}

	// Follow-up in A1 mode (no /btw prefix needed) reuses same forked process
	// and auto-collapses turn #1 (L1).
	a.send("退避时间怎么算的？")
	if starts != 1 {
		t.Fatalf("follow-up spawned new sidecar: starts=%d", starts)
	}
	if len(c.btw.turns) != 2 {
		t.Fatalf("turns = %d, want 2", len(c.btw.turns))
	}
	if !c.btw.turns[0].Collapsed || c.btw.turns[1].Collapsed {
		t.Fatalf("collapse flags = [%v, %v], want [true, false]", c.btw.turns[0].Collapsed, c.btw.turns[1].Collapsed)
	}

	// First Esc while working interrupts without closing.
	if !a.handleBtwEscape(c) {
		t.Fatal("handleBtwEscape returned false while working")
	}
	if !c.btw.open || c.btw.working {
		t.Fatalf("after first Esc: open=%v working=%v", c.btw.open, c.btw.working)
	}

	// Populate turn #2 answer and test "插入主对话".
	c.btw.turns[1].Answer = "100ms -> 200ms -> 400ms"
	a.insertBtwIntoComposer(c)
	if c.btw.open {
		t.Fatal("expected btw card closed after insert")
	}
	if !strings.Contains(a.draft, "100ms -> 200ms -> 400ms") {
		t.Fatalf("draft missing inserted btw answer: %q", a.draft)
	}

	// Wait briefly for async Close() goroutine.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		fakeSess.mu.Lock()
		closed := fakeSess.closed
		fakeSess.mu.Unlock()
		if closed > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	fakeSess.mu.Lock()
	closed := fakeSess.closed
	fakeSess.mu.Unlock()
	if closed == 0 {
		t.Fatal("expected forked btw sidecar Close() to be called on card close")
	}
}

func TestChatBtwUIAndHostBackend(t *testing.T) {
	a := New("")
	c := a.active()
	c.btw.open = true
	c.btw.turns = []chatBtwTurn{
		{ID: "btw-1", Question: "看 git diff", Answer: "改了 2 个文件", Tools: []string{"Bash"}, Collapsed: true},
		{ID: "btw-2", Question: "退避时间多少？", Answer: "100ms 起步"},
	}

	// Host snapshot parity check.
	snap, err := a.ChatBtwSnapshot(c.meta.ID)
	if err != nil {
		t.Fatalf("ChatBtwSnapshot: %v", err)
	}
	if !snap.Open || len(snap.Turns) != 2 || snap.Turns[1].Answer != "100ms 起步" {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Verify UI renders floating card, collapsed turn, expand button, and /btw composer mode.
	tt := ui.NewTester(func(ctx *ui.Context) {
		ui.Column(ctx).Fill().Children(func() {
			a.chatBtwCard(ctx)
			a.composer(ctx)
		})
	}, 900, 760)

	if _, ok := tt.Find("btw card"); !ok {
		t.Fatal("btw card not rendered")
	}
	if _, ok := tt.Find("btw collapsed turn"); !ok {
		t.Fatal("collapsed older turn not rendered")
	}
	if err := tt.Click("btw expand"); err != nil {
		t.Fatalf("click btw expand: %v", err)
	}
	if !c.btw.expanded {
		t.Fatal("expected btw.expanded=true after clicking expand")
	}
	if err := tt.Click("btw collapsed turn"); err != nil {
		t.Fatalf("click collapsed turn: %v", err)
	}
	if c.btw.turns[0].Collapsed {
		t.Fatal("expected turn #1 to expand on click")
	}

	// Remote projection preserves manual collapse toggle.
	var _ remote.ChatBtwBackend = a
}
