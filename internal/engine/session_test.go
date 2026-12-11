package engine

import (
	"errors"
	"fmt"
	"testing"

	"jijm/internal/chatengine"
)

// Every engine reports a session it no longer has in its own words. The
// runtimes decide from these two, so the words are pinned here.
func TestSessionMissingCoversEveryEngine(t *testing.T) {
	missing := []error{
		fmt.Errorf("%w: Codex thread/resume: no rollout found for thread id x", chatengine.ErrSessionNotFound),
		fmt.Errorf("%w: agy session/resume: Failed to read session x; retry, or load it with session/load", chatengine.ErrSessionNotFound),
		fmt.Errorf("%w: Pi session x is not in /tmp/w", chatengine.ErrSessionNotFound),
		errors.New("No conversation found with session ID: 11111111-2222-3333-4444-555555555555"),
		errors.New(`--resume requires a valid session ID: Provided value "x" is not a UUID and does not match any session title`),
	}
	for _, err := range missing {
		if !SessionMissing(err) {
			t.Fatalf("%v is not read as a lost session", err)
		}
	}
	// A resume that failed for another reason must keep its id: clearing it
	// would throw away a conversation the engine still has.
	for _, err := range []error{
		nil,
		errors.New("Codex thread/resume: timed out reading rollout"),
		errors.New("agy session/resume: rate limited, retry later"),
		errors.New("node not found in PATH"),
	} {
		if SessionMissing(err) {
			t.Fatalf("%v is read as a lost session", err)
		}
	}
}
