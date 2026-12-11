package app

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/claude"
)

type projectSwitchSession struct {
	messages    chan claude.Message
	turns       chan string
	closed      atomic.Int32
	interrupted atomic.Int32
	once        sync.Once
}

func newProjectSwitchSession() *projectSwitchSession {
	return &projectSwitchSession{messages: make(chan claude.Message, 16), turns: make(chan string, 16)}
}

func (s *projectSwitchSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	s.turns <- text
	return nil
}
func (s *projectSwitchSession) Interrupt(context.Context) error {
	s.interrupted.Add(1)
	return nil
}
func (s *projectSwitchSession) SetModel(string, int) error    { return nil }
func (s *projectSwitchSession) Events() <-chan claude.Message { return s.messages }
func (s *projectSwitchSession) Close() error {
	s.closed.Add(1)
	s.once.Do(func() { close(s.messages) })
	return nil
}

type projectSwitchStart struct {
	opts    claude.Options
	session *projectSwitchSession
}

func waitProjectSwitchStart(t *testing.T, started <-chan projectSwitchStart) projectSwitchStart {
	t.Helper()
	select {
	case call := <-started:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("target chat did not start its sidecar")
		return projectSwitchStart{}
	}
}
