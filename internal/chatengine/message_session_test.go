package chatengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type fakeEngineSession struct {
	events chan Event
}

func (f *fakeEngineSession) Send(_ context.Context, input TurnInput) error {
	f.events <- Event{Kind: TextFinal, TurnID: input.ID, Text: "Here is the fix."}
	f.events <- Event{Kind: TurnEnd, TurnID: input.ID, Status: Completed}
	return nil
}

func (f *fakeEngineSession) Stop(context.Context, string) error { return nil }
func (f *fakeEngineSession) Events() <-chan Event               { return f.events }
func (f *fakeEngineSession) Close() error                       { close(f.events); return nil }

func TestMessageSessionEmitsAutoTitleAfterTurn(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	fakeClaude := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat >/dev/null\nprintf '%s\\n' '{\"is_error\":false,\"result\":\"Codex/Agy 标题生成\"}'\n"
	if err := os.WriteFile(fakeClaude, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	raw := &fakeEngineSession{events: make(chan Event, 8)}
	ms := NewMessageSession(raw, "")
	ms.mu.Lock()
	ms.autoTitle = true
	ms.claudePath = fakeClaude
	ms.chatID = "chat-eng-1"
	ms.mu.Unlock()
	defer ms.Close()

	raw.events <- Event{Kind: SessionReady, SessionID: "eng-sess-1"}
	if err := ms.Turn(context.Background(), "帮我修复 codex 和 agy 的标题生成"); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	deadline := time.After(5 * time.Second)
	for {
		select {
		case msg := <-ms.Events():
			if msg.Type == "title" {
				if msg.Title != "Codex/Agy 标题生成" || msg.SessionID != "eng-sess-1" || msg.Source != "generated" {
					t.Fatalf("unexpected title message: %+v", msg)
				}
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for title event from MessageSession")
		}
	}
}
