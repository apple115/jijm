package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

// A chat created now starts on the product default engine, with the default
// effort; chatEngineID reads the stored row value, which is what the composer
// chip and the start path both use.
func TestNewChatStartsOnTheDefaultEngine(t *testing.T) {
	old := newChatEngine
	newChatEngine = defaultChatEngine
	t.Cleanup(func() { newChatEngine = old })
	settingsFile(t)
	a := New("")
	c := a.active()
	if c.meta.Engine != defaultChatEngine || chatEngineID(c.meta).Name() != "Pi" {
		t.Fatalf("new chat engine = %q", c.meta.Engine)
	}
	if c.meta.Effort != defaultEffort {
		t.Fatalf("new chat effort = %q", c.meta.Effort)
	}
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
