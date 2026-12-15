package hostcore

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type completedTurn struct {
	meta     core.Chat
	turnID   string
	state    string
	lastText string
	idle     bool
}

func TestCompletionSoundOnlyForSuccessfulIdleTurns(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c0de0002")
	loop := newSessionLoop()
	defer loop.stop()
	r, _, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)
	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.turn = &runtimeTurn{}
		r.chatTurnEnded(c, "first", "done", "")
		check := func() {
			if got := r.SummaryListState()[0].CompletedTurnID; got != "first" {
				t.Errorf("completion changed to %q", got)
			}
		}
		check()
		r.chatTurnEnded(c, "failed", "error", "")
		check()
		r.chatTurnEnded(c, "automated", "done", "bot")
		check()
		c.pending = []runtimePending{{id: "next"}}
		r.chatTurnEnded(c, "busy", "done", "")
		check()
		c.pending = nil
		c.turn.replyAttention = &remote.ChatReplyAttention{Kind: core.ChatReplyBlocked}
		r.chatTurnEnded(c, "blocked", "done", "")
		check()
		c.turn = nil
	})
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
		if err := r.Send(meta.ID, "first", "", nil, nil); err != nil {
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
	loop.do(t, func() {
		snapshot := WorkspaceSnapshot(1, nil, nil, r.SummaryListState())
		for _, chat := range snapshot.Chats {
			if chat.ID == meta.ID && chat.CompletedTurnID == call.turnID {
				return
			}
		}
		t.Errorf("missing completed turn %q in chat list", call.turnID)
	})
}
