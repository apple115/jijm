package app

import (
	"context"
	"encoding/json"

	"jijm/internal/claude"
)

// ComputerToolHook overrides how a jijm_computer operation runs. It is the
// test and embedding seam; production leaves it nil, which selects the
// built-in implementation on the Computer manager (computer_tool_impl.go).
var ComputerToolHook func(context.Context, string, map[string]any) (map[string]any, error)

// computerResultSession is the optional part of a sidecar session that
// answers a computer_request. A session without it (an old test fake) simply
// receives no answer.
type computerResultSession interface {
	ComputerResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

// onComputerRequest runs one built-in computer tool call off the UI thread
// and writes the answer back. The sidecar expires an unanswered call after
// 30 seconds, so every path answers: a bad argument frame and a failed hook
// both become an error result.
func (a *App) onComputerRequest(c *chatState, m claude.Message) {
	session, ok := c.orch.(computerResultSession)
	if !ok {
		return
	}
	args := map[string]any{}
	if len(m.Args) > 0 {
		if err := json.Unmarshal(m.Args, &args); err != nil {
			go answerComputer(session, m.RequestID, nil, err)
			return
		}
	}
	// The chat identity and the mirror owner are UI-thread state; capture
	// both before leaving so the goroutine never reads either from the app.
	chatID, ownerChatID := c.meta.ID, a.computer.ownerChatID
	go func() {
		var payload map[string]any
		var err error
		if ComputerToolHook != nil {
			payload, err = ComputerToolHook(context.Background(), m.Op, args)
		} else {
			payload, err = a.computerToolFor(chatID, ownerChatID, context.Background(), m.Op, args)
		}
		answerComputer(session, m.RequestID, payload, err)
	}()
}

// answerComputer marshals one result and writes it. A payload that will not
// marshal becomes a failure, never an empty success.
func answerComputer(session computerResultSession, requestID int, payload map[string]any, hookErr error) {
	var raw json.RawMessage
	errText := ""
	if hookErr != nil {
		errText = hookErr.Error()
	} else if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			errText = err.Error()
		} else {
			raw = encoded
		}
	}
	// A failed write means the sidecar is gone; its close path already tells
	// the person, and there is no session left to correct.
	_ = session.ComputerResult(requestID, errText == "", raw, errText)
}
