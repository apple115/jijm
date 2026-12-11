package app

import (
	"context"
	"sync/atomic"
	"testing"

	"jijm/internal/claude"
)

type idleFakeSession struct {
	closed atomic.Int32
}

func (*idleFakeSession) Turn(context.Context, string, ...claude.Image) error { return nil }
func (*idleFakeSession) Interrupt(context.Context) error                     { return nil }
func (*idleFakeSession) SetModel(string, int) error                          { return nil }
func (s *idleFakeSession) Close() error                                      { s.closed.Add(1); return nil }
func (*idleFakeSession) Events() <-chan claude.Message                       { return nil }

func idleTestApp(t *testing.T) (*App, *testUILoop) {
	t.Helper()
	a := New("")
	a.runCtx = context.Background()
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	return a, loop
}

func attachIdleChat(a *App, c *chatState) {
	a.chats = append(a.chats, c)
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
}
