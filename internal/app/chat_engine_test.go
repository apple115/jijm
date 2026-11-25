package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

func TestChatEngineSwitchPreservesNativeSessionsAndHandsOffMissingText(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	oldFind := findChatEngine
	t.Cleanup(func() { findChatEngine = oldFind })
	findChatEngine = func(chatengine.ID, string) error { return nil }

	a := New("")
	c := newChatState("Original chat", "")
	c.meta.SessionID = "claude-thread"
	a.chats = []*chatState{c}
	originalID := c.meta.ID
	c.items = []ChatItem{
		{ID: "u1", Kind: ChatUser, Text: "first question"},
		{ID: "r1", Kind: ChatAssistant, Text: "first answer"},
	}
	if err := a.switchChatEngine(c, chatengine.Agy, true); err != nil {
		t.Fatal(err)
	}
	if c.meta.ID != originalID || c.meta.Title != "Original chat" || len(c.items) != 2 {
		t.Fatalf("switch changed chat history or identity: %+v", c.meta)
	}
	if carry := a.chatEngineInput(c, "u2", "follow-up", nil).Handoff; !strings.Contains(carry, "first answer") {
		t.Fatalf("agy handoff = %q", carry)
	}
	a.noteNativeChatSession(c, "agy-thread")
	c.items = append(c.items, ChatItem{ID: "u2", Kind: ChatUser, Text: "follow-up"}, ChatItem{ID: "r2", Kind: ChatAssistant, Text: "agy answer"})
	a.noteChatEngineCompletion(c)
	if err := a.switchChatEngine(c, chatengine.Claude, true); err != nil {
		t.Fatal(err)
	}
	carry := a.chatEngineInput(c, "u3", "keep going", nil).Handoff
	if !strings.Contains(carry, "agy answer") || strings.Contains(carry, "first answer") || c.meta.SessionID != "claude-thread" {
		t.Fatalf("Claude session=%q handoff=%q", c.meta.SessionID, carry)
	}
	if err := a.switchChatEngine(c, chatengine.Agy, true); err != nil {
		t.Fatal(err)
	}
	reopened := &chatState{meta: c.meta, items: c.items}
	if ref := a.chatEngineReference(reopened, chatengine.Agy); ref.ID != "agy-thread" || ref.Through != "r2" {
		t.Fatalf("saved agy session = %+v", ref)
	}
}

func TestChatEngineSwitchLeavesBusyAndUnavailableChatInPlace(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	oldFind := findChatEngine
	t.Cleanup(func() { findChatEngine = oldFind })
	findChatEngine = func(chatengine.ID, string) error { return errors.New("missing") }
	a := New("")
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	c.orchWorking = true
	if err := a.switchChatEngine(c, chatengine.Agy, true); !errors.Is(err, errChatEngineBusy) {
		t.Fatalf("busy switch = %v", err)
	}
	c.orchWorking = false
	c.orchQueued = 1
	if err := a.switchChatEngine(c, chatengine.Agy, true); !errors.Is(err, errChatEngineBusy) {
		t.Fatalf("queued switch = %v", err)
	}
	c.orchQueued = 0
	if err := a.switchChatEngine(c, chatengine.Agy, true); err == nil || chatEngineID(c.meta) != chatengine.Claude {
		t.Fatalf("missing engine changed the selection: %v, %+v", err, c.meta)
	}
}

// TestChatEngineSwitchAdoptsLegacySidecar pins the restart decision onto the
// chat: a sidecar still mirrored only on the App would otherwise keep running
// and receive the first turn after the switch.
func TestChatEngineSwitchAdoptsLegacySidecar(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	oldFind := findChatEngine
	t.Cleanup(func() { findChatEngine = oldFind })
	findChatEngine = func(chatengine.ID, string) error { return nil }
	a := New("")
	c := newChatState("legacy", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	legacy := &fakeOrch{}
	a.orch = legacy
	if err := a.switchChatEngine(c, chatengine.Agy, true); err != nil {
		t.Fatal(err)
	}
	if c.orch != legacy {
		t.Fatalf("legacy sidecar not adopted by the chat: %v", c.orch)
	}
}

type fakePermEngineSession struct {
	events    chan chatengine.Event
	decisions chan struct {
		id    int
		allow bool
	}
}

func (s *fakePermEngineSession) Send(context.Context, chatengine.TurnInput) error { return nil }
func (s *fakePermEngineSession) Stop(context.Context, string) error               { return nil }
func (s *fakePermEngineSession) Events() <-chan chatengine.Event                  { return s.events }
func (s *fakePermEngineSession) Close() error                                     { close(s.events); return nil }
func (s *fakePermEngineSession) DecidePermission(requestID int, allow bool) error {
	s.decisions <- struct {
		id    int
		allow bool
	}{id: requestID, allow: allow}
	return nil
}

func TestChatEnginePermissionBridgeRoundTrip(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	c := newChatState("agy-perm", "")
	c.meta.Engine = "agy"
	c.generation = 2
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	raw := &fakePermEngineSession{
		events: make(chan chatengine.Event, 4),
		decisions: make(chan struct {
			id    int
			allow bool
		}, 2),
	}
	sidecar := newChatEngineSidecar(raw, "")
	c.orch = sidecar

	raw.events <- chatengine.Event{
		Kind:      chatengine.PermissionRequest,
		RequestID: 7,
		ToolID:    "call-7",
		ToolName:  "run_command",
		Text:      "echo hi",
		Data:      json.RawMessage(`{"CommandLine":"echo hi"}`),
	}
	msg := <-sidecar.Events()
	if msg.Type != "permission_request" || msg.RequestID != 7 {
		t.Fatalf("translated permission_request = %+v", msg)
	}
	a.onClaudeFor(c, msg)

	item, ok := firstPendingPermission(c)
	if !ok {
		t.Fatalf("no pending permission card after onClaudeFor: %+v", c.items)
	}
	if item.ToolName != "run_command" || item.ToolDetail != "echo hi" || item.PermissionID != 7 {
		t.Fatalf("permission card = %+v", item)
	}

	a.decidePermission(c, item, true)
	select {
	case got := <-raw.decisions:
		if got.id != 7 || !got.allow {
			t.Fatalf("decision = %+v, want id=7 allow=true", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for DecidePermission")
	}
	if state, ok := a.permissionCardState(c, item.ID); !ok || state != permissionAllowed {
		t.Fatalf("card state = %q (%v), want allowed", state, ok)
	}

	raw.events <- chatengine.Event{Kind: chatengine.PermissionRequest, RequestID: 8, ToolName: "write_file", Data: json.RawMessage(`{"Path":"/tmp/a.txt"}`)}
	a.onClaudeFor(c, <-sidecar.Events())
	raw.events <- chatengine.Event{Kind: chatengine.PermissionExpired, RequestID: 8}
	a.onClaudeFor(c, <-sidecar.Events())
	if state, ok := a.permissionCardState(c, permissionCardID(c.generation, 8)); !ok || state != permissionExpired {
		t.Fatalf("expired card state = %q (%v), want expired", state, ok)
	}
	_ = sidecar.Close()
}

type scriptedEngineSession struct {
	events chan chatengine.Event
	sent   chan chatengine.TurnInput

	mu     sync.Mutex
	active string
	closed bool
}

func newScriptedEngineSession() *scriptedEngineSession {
	return &scriptedEngineSession{
		events: make(chan chatengine.Event, 32),
		sent:   make(chan chatengine.TurnInput, 8),
	}
}

func (s *scriptedEngineSession) Send(_ context.Context, input chatengine.TurnInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return chatengine.ErrClosed
	}
	if s.active != "" {
		return chatengine.ErrBusy
	}
	s.active = input.ID
	s.sent <- input
	return nil
}

func (s *scriptedEngineSession) Stop(context.Context, string) error { return nil }
func (s *scriptedEngineSession) Events() <-chan chatengine.Event    { return s.events }
func (s *scriptedEngineSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}

func (s *scriptedEngineSession) complete(turnID, reply string, includeTool bool) {
	replyID := fmt.Sprintf("as:agy:%s:0", turnID)
	if includeTool {
		s.events <- chatengine.Event{
			Kind:     chatengine.ToolStart,
			TurnID:   turnID,
			ToolID:   "call-1",
			ToolName: "read_file",
			Data:     json.RawMessage(`{"Path":"a.go"}`),
		}
		s.events <- chatengine.Event{
			Kind:   chatengine.ToolEnd,
			TurnID: turnID,
			ToolID: "call-1",
			Status: chatengine.Completed,
			Data:   json.RawMessage(`"ok"`),
		}
	}
	s.events <- chatengine.Event{Kind: chatengine.TextDelta, TurnID: turnID, ReplyID: replyID, Text: reply}
	s.events <- chatengine.Event{Kind: chatengine.TextFinal, TurnID: turnID, ReplyID: replyID, Text: reply}
	s.mu.Lock()
	if s.active == turnID {
		s.active = ""
	}
	s.mu.Unlock()
	s.events <- chatengine.Event{Kind: chatengine.TurnEnd, TurnID: turnID, Status: chatengine.Completed}
}

func drainSidecarUntilTurnEnd(t *testing.T, a *App, c *chatState, sidecar *chatEngineSidecar) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg, ok := <-sidecar.Events():
			if !ok {
				t.Fatal("sidecar events closed before turn_end")
			}
			a.onClaudeFor(c, msg)
			if msg.Type == "turn_end" {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for turn_end")
		}
	}
}

func waitScriptedTurn(t *testing.T, ch <-chan chatengine.TurnInput) chatengine.TurnInput {
	t.Helper()
	select {
	case turn := <-ch:
		return turn
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for engine turn")
		return chatengine.TurnInput{}
	}
}

func TestChatEngineSidecarRestartDoesNotOverwritePriorReply(t *testing.T) {
	settingsFile(t)
	a := New("")
	c := newChatState("agy-restart", "")
	c.meta.Engine = "agy"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	firstRaw := newScriptedEngineSession()
	firstSidecar := newChatEngineSidecar(firstRaw, "")
	defer firstSidecar.Close()
	c.orch = firstSidecar

	a.appendUserFor(c, "question one", nil)
	if err := firstSidecar.Turn(context.Background(), "question one"); err != nil {
		t.Fatal(err)
	}
	t1 := waitScriptedTurn(t, firstRaw.sent)
	firstRaw.complete(t1.ID, "first reply", true)
	drainSidecarUntilTurnEnd(t, a, c, firstSidecar)

	// Simulate a sidecar restart: a brand-new chatEngineSidecar starts fresh
	// on the same chat and runs its own first turn.
	secondRaw := newScriptedEngineSession()
	secondSidecar := newChatEngineSidecar(secondRaw, "")
	defer secondSidecar.Close()
	c.orch = secondSidecar

	a.appendUserFor(c, "question two", nil)
	if err := secondSidecar.Turn(context.Background(), "question two"); err != nil {
		t.Fatal(err)
	}
	t2 := waitScriptedTurn(t, secondRaw.sent)
	if t1.ID == t2.ID {
		t.Fatalf("restarted sidecar reused turn ID %q", t2.ID)
	}
	secondRaw.complete(t2.ID, "second reply", true)
	drainSidecarUntilTurnEnd(t, a, c, secondSidecar)

	var replies []string
	tools := 0
	for _, item := range c.items {
		switch item.Kind {
		case ChatAssistant:
			replies = append(replies, item.Text)
		case ChatTool:
			tools++
		}
	}
	if len(replies) != 2 || replies[0] != "first reply" || replies[1] != "second reply" {
		t.Fatalf("assistant replies = %#v, want [first reply, second reply]", replies)
	}
	if tools != 2 {
		t.Fatalf("tool rows = %d, want 2 distinct rows across restart", tools)
	}
}

func TestChatEngineSidecarQueuesFollowUpTurnsInOrder(t *testing.T) {
	settingsFile(t)
	a := New("")
	c := newChatState("agy-queue", "")
	c.meta.Engine = "agy"
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	raw := newScriptedEngineSession()
	sidecar := newChatEngineSidecar(raw, "")
	defer sidecar.Close()
	c.orch = sidecar

	if err := sidecar.Turn(context.Background(), "first"); err != nil {
		t.Fatal(err)
	}
	t1 := waitScriptedTurn(t, raw.sent)
	c.orchWorking = true

	// Sending while turn 1 is still active queues in FIFO order without ErrBusy.
	if err := sidecar.Turn(context.Background(), "second"); err != nil {
		t.Fatalf("second turn failed while busy: %v", err)
	}
	if err := sidecar.Turn(context.Background(), "third"); err != nil {
		t.Fatalf("third turn failed while busy: %v", err)
	}
	select {
	case extra := <-raw.sent:
		t.Fatalf("queued turn %q dispatched before first turn ended", extra.Text)
	case <-time.After(50 * time.Millisecond):
	}

	raw.complete(t1.ID, "reply 1", false)
	drainSidecarUntilTurnEnd(t, a, c, sidecar)
	if c.orchQueued != 2 {
		t.Fatalf("orchQueued on first turn_end = %d, want 2", c.orchQueued)
	}

	t2 := waitScriptedTurn(t, raw.sent)
	if t2.Text != "second" {
		t.Fatalf("second dispatched turn = %q, want second", t2.Text)
	}
	// Drain the queued(1) update emitted once turn 2 starts.
	msg := <-sidecar.Events()
	a.onClaudeFor(c, msg)
	if msg.Type != "queued" || c.orchQueued != 1 || !c.orchWorking {
		t.Fatalf("after starting turn 2: msg=%+v queued=%d working=%v", msg, c.orchQueued, c.orchWorking)
	}

	raw.complete(t2.ID, "reply 2", false)
	drainSidecarUntilTurnEnd(t, a, c, sidecar)

	t3 := waitScriptedTurn(t, raw.sent)
	if t3.Text != "third" {
		t.Fatalf("third dispatched turn = %q, want third", t3.Text)
	}
	msg = <-sidecar.Events()
	a.onClaudeFor(c, msg)
	if msg.Type != "queued" || c.orchQueued != 0 || !c.orchWorking {
		t.Fatalf("after starting turn 3: msg=%+v queued=%d working=%v", msg, c.orchQueued, c.orchWorking)
	}

	raw.complete(t3.ID, "reply 3", false)
	drainSidecarUntilTurnEnd(t, a, c, sidecar)
	if c.orchWorking || c.orchQueued != 0 {
		t.Fatalf("final state working=%v queued=%d, want false/0", c.orchWorking, c.orchQueued)
	}

	var replies []string
	for _, item := range c.items {
		if item.Kind == ChatAssistant {
			replies = append(replies, item.Text)
		}
	}
	if len(replies) != 3 || replies[0] != "reply 1" || replies[1] != "reply 2" || replies[2] != "reply 3" {
		t.Fatalf("replies = %#v, want [reply 1, reply 2, reply 3]", replies)
	}
}

type busyStubSession struct {
	closed bool
	events chan claude.Message
}

func (s *busyStubSession) Turn(context.Context, string, ...claude.Image) error {
	return chatengine.ErrBusy
}
func (s *busyStubSession) Interrupt(context.Context) error { return nil }
func (s *busyStubSession) SetModel(string, int) error      { return nil }
func (s *busyStubSession) Close() error                    { s.closed = true; return nil }
func (s *busyStubSession) Events() <-chan claude.Message   { return s.events }

func TestSendTurnForErrBusyKeepsRunningSidecarAlive(t *testing.T) {
	settingsFile(t)
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.runCtx = context.Background()

	c := newChatState("busy-keepalive", "")
	stub := &busyStubSession{events: make(chan claude.Message)}
	c.orch = stub
	c.generation = 4
	c.orchWorking = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.sendTurnFor(c, "follow-up", nil, "")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sendTurnFor callback")
	}

	if stub.closed {
		t.Fatal("ErrBusy closed the live sidecar")
	}
	if c.orch != stub || c.generation != 4 {
		t.Fatalf("ErrBusy replaced sidecar: orch=%v gen=%d", c.orch, c.generation)
	}
	if !c.orchWorking {
		t.Fatal("ErrBusy cleared orchWorking while a turn is still running")
	}
}
