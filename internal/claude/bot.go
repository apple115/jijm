package claude

import "encoding/json"

// BotResult answers one bot_request. ok reports whether the tool call
// succeeded, payload is its JSON result and errText explains a failure. Like
// BrowserResult and ComputerResult, the answer is single-use and correlated by
// the request id the sidecar issued. The frame is bot_response; the sidecar
// accepts the result under either result or payload (sidecar/main.mjs).
func (s *Session) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	return s.write(command{Type: "bot_response", RequestID: requestID, OK: &ok, Payload: payload, Error: errText})
}
