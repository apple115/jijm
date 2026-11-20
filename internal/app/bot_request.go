package app

import (
	"encoding/json"
	"fmt"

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
// valid; the ordinary tools are local reads and small writes and need no
// goroutine, while an image-carrying call reads its files on one and returns
// through submit.
func (a *App) onBotRequest(c *chatState, m claude.Message) {
	session, ok := c.orch.(botResultSession)
	if !ok {
		return
	}
	chatID := ""
	if c != nil {
		chatID = c.meta.ID
	}
	if !botToolNeedsImages(m.Op) {
		value, err := a.handleBotTool(chatID, m.Op, m.Args)
		answerBot(session, m.RequestID, value, err)
		return
	}
	// An image-carrying call reads and decodes its files off the UI thread;
	// the call itself lands back here through submit. The request id keys the
	// in-flight call, so a repeated frame cannot create a second chat or
	// append a second turn while the first is still reading.
	key := fmt.Sprintf("%s/%d", chatID, m.RequestID)
	if a.botImageCalls == nil {
		a.botImageCalls = make(map[string]bool)
	}
	if a.botImageCalls[key] {
		return
	}
	a.botImageCalls[key] = true
	op, args := m.Op, m.Args
	go func() {
		images, err := preloadBotToolImages(op, args)
		a.submit(func() {
			delete(a.botImageCalls, key)
			if err != nil {
				answerBot(session, m.RequestID, nil, err)
				return
			}
			value, callErr := a.handleBotToolImages(chatID, op, args, images)
			answerBot(session, m.RequestID, value, callErr)
		})
	}()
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
