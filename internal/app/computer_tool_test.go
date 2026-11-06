package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

type computerResultCall struct {
	requestID int
	ok        bool
	payload   json.RawMessage
	errText   string
}

// computerSession is a sidecar that records the bridge's answers.
type computerSession struct {
	fakeOrch
	results chan computerResultCall
}

func (s *computerSession) ComputerResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	s.results <- computerResultCall{requestID, ok, payload, errText}
	return nil
}

func newComputerApp(session claudeSession) (*App, *chatState) {
	a := New("")
	c := newChatState("chat", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	c.orch = session
	return a, c
}

func TestComputerToolHookDefaultsToNil(t *testing.T) {
	if ComputerToolHook != nil {
		t.Fatalf("default ComputerToolHook is set, want nil so the built-in tool runs")
	}
}

func TestComputerRequestAnswersWithTheHookError(t *testing.T) {
	oldHook := ComputerToolHook
	ComputerToolHook = func(context.Context, string, map[string]any) (map[string]any, error) {
		return nil, errors.New("hook failed")
	}
	t.Cleanup(func() { ComputerToolHook = oldHook })

	session := &computerSession{results: make(chan computerResultCall, 1)}
	a, c := newComputerApp(session)

	a.onClaudeFor(c, claude.Message{
		Type:      "computer_request",
		RequestID: 9,
		Op:        "list",
		Args:      json.RawMessage(`{}`),
	})

	select {
	case call := <-session.results:
		if call.requestID != 9 || call.ok || call.payload != nil {
			t.Fatalf("answer %+v", call)
		}
		if !strings.Contains(call.errText, "hook failed") {
			t.Fatalf("answer error %q", call.errText)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("computer_request was never answered")
	}
}

func TestComputerRequestWithBadArgumentsAnswersAnError(t *testing.T) {
	session := &computerSession{results: make(chan computerResultCall, 1)}
	a, c := newComputerApp(session)

	a.onClaudeFor(c, claude.Message{
		Type:      "computer_request",
		RequestID: 10,
		Op:        "click",
		Args:      json.RawMessage(`{"x":`),
	})

	select {
	case call := <-session.results:
		if call.requestID != 10 || call.ok || call.payload != nil || call.errText == "" {
			t.Fatalf("answer %+v", call)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bad computer_request arguments were never answered")
	}
}
