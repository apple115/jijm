package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

// parkWakeSession is the fake sidecar a wake turn must reach. Turn records
// each delivered text and signals on calls without blocking the sender.
type parkWakeSession struct {
	mu    sync.Mutex
	turns []string
	calls chan string
}

func newParkWakeSession() *parkWakeSession {
	return &parkWakeSession{calls: make(chan string, 8)}
}

func (s *parkWakeSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	s.mu.Lock()
	s.turns = append(s.turns, text)
	s.mu.Unlock()
	s.calls <- text
	return nil
}

func (s *parkWakeSession) Interrupt(context.Context) error { return nil }
func (s *parkWakeSession) SetModel(string, int) error      { return nil }
func (s *parkWakeSession) Close() error                    { return nil }
func (s *parkWakeSession) Events() <-chan claude.Message   { return nil }

func (s *parkWakeSession) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.turns)
}

func parkLabels(chatID string) map[string]string {
	return map[string]string{"jijm.wait": "1", "jijm.chat": chatID}
}

// workerLabels mark an agent worker: jijm.kind alone is enough to wake the
// chat it belongs to, with no jijm.wait.
func workerLabels(chatID string) map[string]string {
	return map[string]string{"jijm.kind": "claude", "jijm.chat": chatID}
}

func parkedTerminal(address, state string, turn uint64, labels map[string]string) hc.Terminal {
	return hc.Terminal{Address: address, State: state, Turn: turn, Labels: labels}
}

func requireParkWake(t *testing.T, s *parkWakeSession) string {
	t.Helper()
	select {
	case text := <-s.calls:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("the wait terminal finished but no turn reached the sidecar")
		return ""
	}
}

func requireNoParkWake(t *testing.T, s *parkWakeSession) {
	t.Helper()
	select {
	case text := <-s.calls:
		t.Fatalf("an unexpected wake turn reached the sidecar: %q", text)
	case <-time.After(50 * time.Millisecond):
	}
}
