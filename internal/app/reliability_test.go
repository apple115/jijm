package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"jijm/internal/claude"
)

func TestNotifyKeyOnlyTracksWorkerBlockers(t *testing.T) {
	if key := notifyKey(Run{Terminal: "t1", Turn: 3, Status: "done"}); key != "" {
		t.Fatalf("done key %q, want none", key)
	}
	for _, status := range []string{"error", "lost", "removed"} {
		if key := notifyKey(Run{Terminal: "t1", Turn: 3, Status: status}); key != "" {
			t.Fatalf("%s key %q, want none", status, key)
		}
	}
}

type closeRecorderSidecar struct {
	closed chan struct{}
	once   sync.Once
}

func (o *closeRecorderSidecar) Turn(context.Context, string, ...claude.Image) error { return nil }
func (o *closeRecorderSidecar) Interrupt(context.Context) error                     { return nil }
func (o *closeRecorderSidecar) Events() <-chan claude.Message                       { return nil }
func (o *closeRecorderSidecar) Close() error {
	o.once.Do(func() { close(o.closed) })
	return nil
}

type failingTurnSidecar struct {
	err error
}

func (f *failingTurnSidecar) Turn(context.Context, string, ...claude.Image) error { return f.err }
func (f *failingTurnSidecar) Interrupt(context.Context) error                     { return nil }
func (f *failingTurnSidecar) Close() error                                        { return nil }
func (f *failingTurnSidecar) Events() <-chan claude.Message                       { return nil }

type gatedTurnSidecar struct {
	entered chan struct{}
	release chan struct{}
	err     error
}

func (g *gatedTurnSidecar) Turn(context.Context, string, ...claude.Image) error {
	g.entered <- struct{}{}
	<-g.release
	return g.err
}

func (g *gatedTurnSidecar) Interrupt(context.Context) error { return nil }
func (g *gatedTurnSidecar) Close() error                    { return nil }
func (g *gatedTurnSidecar) Events() <-chan claude.Message   { return nil }

func undeliveredRow(c *chatState, id string) *ChatItem {
	for i := range c.items {
		if c.items[i].ID == id && c.items[i].Kind == ChatUser {
			return &c.items[i]
		}
	}
	return nil
}

type gatedRecordingSidecar struct {
	mu      sync.Mutex
	turns   []string
	failAt  int
	entered chan struct{}
	release chan struct{}
}

func (g *gatedRecordingSidecar) Turn(_ context.Context, text string, _ ...claude.Image) error {
	g.mu.Lock()
	g.turns = append(g.turns, text)
	n := len(g.turns)
	g.mu.Unlock()
	if n == 1 {
		select {
		case g.entered <- struct{}{}:
		default:
		}
		<-g.release
	}
	if g.failAt > 0 && n > g.failAt {
		return errors.New("boom")
	}
	return nil
}

func (g *gatedRecordingSidecar) Interrupt(context.Context) error { return nil }
func (g *gatedRecordingSidecar) Close() error                    { return nil }
func (g *gatedRecordingSidecar) Events() <-chan claude.Message   { return nil }

func (g *gatedRecordingSidecar) sent() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.turns...)
}

type flushProbeSidecar struct {
	mu         sync.Mutex
	turns      []string
	blocked    int
	maxBlocked int
	entered    chan string
	gate       chan struct{}
	failFrom   int
}

func newFlushProbe() *flushProbeSidecar {
	return &flushProbeSidecar{
		entered: make(chan string, 8),
		gate:    make(chan struct{}, 8),
	}
}

func (f *flushProbeSidecar) Turn(ctx context.Context, text string, _ ...claude.Image) error {
	f.mu.Lock()
	f.turns = append(f.turns, text)
	n := len(f.turns)
	f.blocked++
	if f.blocked > f.maxBlocked {
		f.maxBlocked = f.blocked
	}
	f.mu.Unlock()

	f.entered <- text
	select {
	case <-f.gate:
	case <-ctx.Done():
	}

	f.mu.Lock()
	f.blocked--
	f.mu.Unlock()
	if f.failFrom > 0 && n >= f.failFrom {
		return errors.New("boom")
	}
	return nil
}

func (f *flushProbeSidecar) Interrupt(context.Context) error { return nil }
func (f *flushProbeSidecar) Close() error                    { return nil }
func (f *flushProbeSidecar) Events() <-chan claude.Message   { return nil }

func (f *flushProbeSidecar) release() { f.gate <- struct{}{} }

func (f *flushProbeSidecar) waitEntered(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-f.entered:
		if got != want {
			t.Fatalf("turn %q entered, want %q", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("turn %q never reached the sidecar", want)
	}
}

func (f *flushProbeSidecar) record() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.turns...)
}

func (f *flushProbeSidecar) peak() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxBlocked
}

type flushTest struct {
	app    *App
	chat   *chatState
	posted chan func()
	ids    map[string]string
}

func newFlushTest(t *testing.T, texts ...string) *flushTest {
	t.Helper()
	a := New("")
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	c := newChatState("chat 1", "")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.loadActiveMirror(c)
	f := &flushTest{app: a, chat: c, posted: posted, ids: map[string]string{}}
	for _, text := range texts {
		f.ids[text] = a.appendUserFor(c, text, nil)
	}
	return f
}
