package app

import (
	"encoding/json"

	"jijm/internal/claude"
)

// The sidecar's third built-in MCP server, jijm_bot, sends one bot_request
// frame per tool call and waits for a bot_response. Only the Go side can see
// the project's chats, memory and goals, and every tool entry point has to
// enforce the project boundary there, so the answer goes through
// handleBotTool exactly like a direct call (docs/project-bot.md 6, 7).
//
// This mirrors the browser and computer bridges: an optional part of the
// session type answers the frame, so an old test fake that does not implement
// it simply receives no answer.

// botResultSession is the optional part of a sidecar session that answers a
// bot_request. The answer is single-use and correlated by the request id.
type botResultSession interface {
	BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error
}

// onBotRequest runs one project-bot tool call and writes the answer back. It
// runs on the UI thread, where handleBotTool's chat and project lookups are
// valid; bot tools are local reads and small writes, so unlike the browser and
// computer bridges they need no goroutine of their own.
func (a *App) onBotRequest(c *chatState, m claude.Message) {
	session, ok := c.orch.(botResultSession)
	if !ok {
		return
	}
	chatID := ""
	if c != nil {
		chatID = c.meta.ID
	}
	value, err := a.handleBotTool(chatID, m.Op, m.Args)
	answerBot(session, m.RequestID, value, err)
}

// answerBot marshals one tool result and writes it. A value that will not
// marshal becomes a failure, never an empty success.
func answerBot(session botResultSession, requestID int, value any, callErr error) {
	var raw json.RawMessage
	errText := ""
	if callErr != nil {
		errText = callErr.Error()
	} else if value != nil {
		encoded, err := json.Marshal(value)
		if err != nil {
			errText = err.Error()
		} else {
			raw = encoded
		}
	}
	// A failed write means the sidecar is gone; its close path already tells
	// the person, and there is no session left to correct.
	_ = session.BotResult(requestID, errText == "", raw, errText)
}
