package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

// TestRealChatInUI drives the actual SDK sidecar through the chat
// projection and the window tester. It calls the API, so it is opt-in.
func TestRealChatInUI(t *testing.T) {
	if os.Getenv("JIJM_REAL_CHAT") == "" {
		t.Skip("set JIJM_REAL_CHAT=1 to call the real SDK")
	}
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	session, err := claude.Start(ctx, claude.Options{
		Cwd:          t.TempDir(),
		SystemPrompt: claude.SupervisorPrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	a := New("")
	a.cwd = t.TempDir()
	a.orch = session
	tt := ui.NewTester(a.View, float32(1100), float32(720))
	tt.Frame()

	a.send("Reply with exactly: pong")
	if len(a.chat) != 1 || a.chat[0].Kind != ChatUser {
		t.Fatalf("chat %+v", a.chat)
	}

	deadline := time.Now().Add(90 * time.Second)
	for {
		select {
		case m, ok := <-session.Events():
			if !ok {
				t.Fatalf("sidecar closed; chat %+v", a.chat)
			}
			a.onClaude(m)
			tt.Frame()
			if m.Type == "turn_end" {
				if m.IsError || a.orchWorking {
					t.Fatalf("turn failed: %+v", m)
				}
				var answer strings.Builder
				for _, item := range a.chat {
					if item.Kind == ChatAssistant {
						answer.WriteString(item.Text)
					}
				}
				if !strings.Contains(answer.String(), "pong") {
					t.Fatalf("assistant answer %q", answer.String())
				}
				if !tt.HasText("pong") {
					t.Fatalf("answer not rendered: %q", tt.Texts())
				}
				return
			}
		case <-time.After(time.Until(deadline)):
			t.Fatalf("timeout; chat %+v", a.chat)
		}
	}
}
