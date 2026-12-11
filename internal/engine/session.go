package engine

import (
	"strings"

	"jijm/internal/chatengine"
)

// SessionMissing reports whether a start error says the native session the
// chat was resuming no longer exists. Every engine answers a resume with its
// own words, so the engines tag the ones that mean "gone" and the Claude
// sidecar reports it as a turn result instead (SessionMissingText).
func SessionMissing(err error) bool {
	if err == nil {
		return false
	}
	if chatengine.SessionNotFound(err) {
		return true
	}
	return SessionMissingText(err.Error())
}

// SessionMissingText reports whether engine error text names a native session
// the engine could not find. Claude answers --resume with
// "No conversation found with session ID: ..." as an ordinary result error,
// so the runtimes have to read it there.
func SessionMissingText(text string) bool {
	return mentionsAny(text,
		"no conversation found",
		"conversation not found",
		"session does not exist",
		"is not a uuid",
	)
}

func mentionsAny(text string, needles ...string) bool {
	if text == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, needle := range needles {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
