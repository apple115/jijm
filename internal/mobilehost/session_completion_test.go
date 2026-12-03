package mobilehost

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"jijm/internal/core"
)

type completedTurn struct {
	meta     core.Chat
	turnID   string
	state    string
	lastText string
	idle     bool
}

func TestChatRuntimeReportsCompletedTurn(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createProjectChat(t, svc, "c0de0001", "", core.ChatRoleWork)
	loop := newSessionLoop()
	defer loop.stop()
	oldStart := startRuntimeSession
	startRuntimeSession = func(context.Context, runtimeStart) (chatSession, error) {
		return newFakeRuntimeChat("sess-complete"), nil
	}
	t.Cleanup(func() { startRuntimeSession = oldStart })

	var mu sync.Mutex
	var got []completedTurn
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
		TurnCompleted: func(meta core.Chat, turnID, state, lastText string, idle bool) {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, completedTurn{meta: meta, turnID: turnID, state: state, lastText: lastText, idle: idle})
		},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "first", "", nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "completed turn", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got) == 1
	})
	mu.Lock()
	call := got[0]
	mu.Unlock()
	if call.meta.ID != meta.ID || call.state != "done" || !call.idle {
		t.Fatalf("completion = %+v", call)
	}
	if call.lastText != "reply to first" {
		t.Fatalf("lastText = %q", call.lastText)
	}
	if call.turnID == "" {
		t.Fatal("completion without a turn id")
	}
}
