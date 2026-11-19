package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

// TestSilentTurnWritesANoticeAndKeepsTheRow covers the local watchdog: a turn
// the sidecar accepted but never answered must not leave only a spinner. The
// notice marks the row resendable, and nothing is cancelled or restarted.
func TestSilentTurnWritesANoticeAndKeepsTheRow(t *testing.T) {
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	id := a.appendUserFor(c, "hello", nil)
	c.orchWorking = true
	c.sending = true
	c.sendingGen = c.generation

	a.armTurnWatchdogFor(c, id, 10*time.Millisecond)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the silence watchdog never fired")
	}

	row := undeliveredRow(c, id)
	if row == nil || row.Text != "hello" {
		t.Fatalf("the user row is gone: %+v", c.items)
	}
	if !row.Undelivered {
		t.Fatalf("the silent row is not marked undelivered: %+v", row)
	}
	last := c.items[len(c.items)-1]
	if last.Kind != ChatNotice || !last.IsErr ||
		!strings.Contains(last.Text, "没有任何回应") ||
		!strings.Contains(last.Text, "可重发或点停止") {
		t.Fatalf("no silence notice: %+v", last)
	}
	if !c.orchWorking {
		t.Fatal("the watchdog cancelled the turn")
	}
	if c.orch != nil {
		t.Fatal("the watchdog started a sidecar")
	}
}

// TestTurnFrameDisarmsTheSilenceNotice checks the other half: a frame that
// shows the turn itself is progressing stops the notice.
func TestTurnFrameDisarmsTheSilenceNotice(t *testing.T) {
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	id := a.appendUserFor(c, "hello", nil)
	c.orchWorking = true
	c.sending = true
	c.sendingGen = c.generation

	a.armTurnWatchdogFor(c, id, 10*time.Millisecond)
	a.onClaudeFor(c, claude.Message{Type: "event", Event: json.RawMessage(
		`{"type":"assistant","uuid":"u9","message":{"id":"msg_9","role":"assistant","content":[{"type":"text","text":"hi"}]}}`)})
	if c.turnWatchdog != nil {
		t.Fatal("a turn frame did not stop the watchdog")
	}
	time.Sleep(60 * time.Millisecond)
	select {
	case fn := <-posted:
		fn()
		t.Fatal("the silence notice fired after a turn frame")
	default:
	}
	if row := undeliveredRow(c, id); row == nil || row.Undelivered {
		t.Fatalf("a quiet but alive turn was marked undelivered: %+v", c.items)
	}
}

// TestQueuedFrameKeepsTheSilenceWatchdog covers the sidecar input ack: it says
// the turn was taken, not that the model is working, so a turn that only ever
// sees queued must still produce the silence notice.
func TestQueuedFrameKeepsTheSilenceWatchdog(t *testing.T) {
	a := New("")
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	id := a.appendUserFor(c, "hello", nil)
	c.orchWorking = true
	c.sending = true
	c.sendingGen = c.generation

	a.armTurnWatchdogFor(c, id, 10*time.Millisecond)
	a.onClaudeFor(c, queuedFrame(1))
	if c.turnWatchdog == nil {
		t.Fatal("the queued ack disarmed the watchdog")
	}
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("the silence watchdog never fired after queued")
	}
	row := undeliveredRow(c, id)
	if row == nil || !row.Undelivered {
		t.Fatalf("a turn that never answered was not marked undelivered: %+v", c.items)
	}
	last := c.items[len(c.items)-1]
	if last.Kind != ChatNotice || !strings.Contains(last.Text, "没有任何回应") {
		t.Fatalf("no silence notice after queued: %+v", last)
	}
}

// TestBotRunTimeoutReplacesTheSidecarAndFreesTheTurn covers the deadlock the
// audit found: a sent event turn whose run timed out stayed on c.botEvent
// forever, so every retry failed with "already queued". The timeout now
// replaces the sidecar and clears the slot.
func TestBotRunTimeoutReplacesTheSidecarAndFreesTheTurn(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("stub start")
	}

	a := New("")
	a.runCtx = context.Background()
	c := newChatState("bot", "")
	c.meta.Role = ChatRoleBot
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	oldSidecar := &closeRecorderSidecar{closed: make(chan struct{})}
	c.orch = oldSidecar
	c.orchWorking = true
	turn := newBotEventTurn("events")
	turn.sent = true
	c.botEvent = turn

	a.abandonBotEventTurn(c.meta.ID, turn, context.DeadlineExceeded)

	select {
	case out := <-turn.done:
		if out.Err == nil {
			t.Fatal("the timed-out run reported no error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the timed-out run never finished")
	}
	if c.botEvent != nil {
		t.Fatalf("the timed-out turn still occupies the bot slot: %+v", c.botEvent)
	}
	select {
	case <-oldSidecar.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the wedged sidecar was not replaced")
	}

	// The next batch must be accepted instead of hitting "already queued".
	next := newBotEventTurn("next")
	a.queueBotEventTurn(c.meta.ID, next)
	if c.botEvent != next {
		t.Fatalf("the next event batch was refused: %+v", c.botEvent)
	}
}

// TestCancelledBotRunLeavesASentTurnAlone: only the run timeout replaces a
// sidecar; an ordinary cancellation waits for the turn end.
func TestCancelledBotRunLeavesASentTurnAlone(t *testing.T) {
	a := New("")
	c := newChatState("bot", "")
	c.meta.Role = ChatRoleBot
	sidecar := &closeRecorderSidecar{closed: make(chan struct{})}
	c.orch = sidecar
	turn := newBotEventTurn("events")
	turn.sent = true
	c.botEvent = turn

	a.abandonBotEventTurn(c.meta.ID, turn, context.Canceled)

	if c.botEvent != turn {
		t.Fatal("a cancellation released the written turn")
	}
	select {
	case <-sidecar.closed:
		t.Fatal("a cancellation replaced the sidecar")
	default:
	}
}

// TestResultFrameLogsTurnUsage checks the per-turn usage line: cache counters
// are the only visible proof of whether the prompt prefix was reused.
func TestResultFrameLogsTurnUsage(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_LOG_DIR", dir)
	a := New("")
	c := newChatState("chat 1", "")
	a.applySDKFor(c, json.RawMessage(`{
		"type":"result","subtype":"success",
		"usage":{"input_tokens":11,"output_tokens":7,"cache_creation_input_tokens":3,"cache_read_input_tokens":5},
		"modelUsage":{"auto/deepseek-v4.1-flash[1m]":{"input_tokens":11,"output_tokens":7}},
		"num_turns":2,"total_cost_usd":0.0123
	}`))
	raw, err := os.ReadFile(filepath.Join(dir, "sidecar.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("turn-usage chat=%s gen=%d in=11 out=7 cache_read=5 cache_write=3 num_turns=2 cost_usd=0.0123",
		c.meta.ID, c.generation)
	if !strings.Contains(string(raw), want) {
		t.Fatalf("usage line missing\nwant %s\ngot %s", want, raw)
	}
}
