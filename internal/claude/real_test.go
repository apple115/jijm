package claude

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRealSidecar(t *testing.T) {
	if os.Getenv("JIJM_REAL_SIDECAR") == "" {
		t.Skip("set JIJM_REAL_SIDECAR=1 to call the real SDK")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	s, err := Start(ctx, Options{
		Cwd:          t.TempDir(),
		SystemPrompt: "Reply with exactly: ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.Turn(ctx, "Say ok"); err != nil {
		t.Fatal(err)
	}

	var text strings.Builder
	for {
		select {
		case m, ok := <-s.Events():
			if !ok {
				t.Fatalf("closed before turn_end; text %q", text.String())
			}
			if m.Type == "error" {
				t.Fatalf("sidecar error: %s", m.Error)
			}
			if m.Type != "event" {
				t.Logf("frame %s %s", m.Type, m.SessionID)
				if m.Type == "turn_end" {
					if text.String() != "ok" {
						t.Fatalf("assistant said %q", text.String())
					}
					if s.SessionID() == "" {
						t.Fatal("no session id")
					}
					return
				}
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Message *struct {
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			_ = json.Unmarshal(m.Event, &msg)
			if msg.Type == "assistant" && msg.Message != nil {
				for _, b := range msg.Message.Content {
					if b.Type == "text" {
						text.WriteString(b.Text)
					}
				}
			}
		case <-ctx.Done():
			t.Fatalf("timeout; text %q", text.String())
		}
	}
}

func TestRealSupervisorCanRunHC(t *testing.T) {
	if os.Getenv("JIJM_REAL_HC") == "" {
		t.Skip("set JIJM_REAL_HC=1 to exercise Bash(hc:*)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	s, err := Start(ctx, Options{
		Cwd:          t.TempDir(),
		SystemPrompt: SupervisorPrompt,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if err := s.Turn(ctx, "Run `hc ls` once and reply with how many terminals it listed."); err != nil {
		t.Fatal(err)
	}

	sawBash, denied, text := false, false, strings.Builder{}
	for {
		select {
		case m, ok := <-s.Events():
			if !ok {
				t.Fatalf("closed; text %q", text.String())
			}
			if m.Type == "error" {
				t.Fatalf("sidecar error: %s", m.Error)
			}
			if m.Type == "turn_end" {
				if m.IsError {
					t.Fatalf("turn failed; text %q", text.String())
				}
				if !sawBash {
					t.Fatalf("no Bash tool call; text %q", text.String())
				}
				if denied {
					t.Fatal("hc was denied by the permission rules")
				}
				t.Logf("answer: %s", text.String())
				return
			}
			if m.Type != "event" {
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Message *struct {
					Content []struct {
						Type  string          `json:"type"`
						Name  string          `json:"name"`
						Text  string          `json:"text"`
						Input json.RawMessage `json:"input"`
					} `json:"content"`
				} `json:"message"`
				PermissionDenials []json.RawMessage `json:"permission_denials"`
			}
			_ = json.Unmarshal(m.Event, &msg)
			if msg.Type == "assistant" && msg.Message != nil {
				for _, b := range msg.Message.Content {
					if b.Type == "tool_use" && b.Name == "Bash" {
						sawBash = true
						t.Logf("bash: %s", b.Input)
					}
					if b.Type == "text" {
						text.WriteString(b.Text)
					}
				}
			}
			if len(msg.PermissionDenials) > 0 {
				denied = true
			}
		case <-ctx.Done():
			t.Fatalf("timeout; text %q", text.String())
		}
	}
}

// runTurn sends one message and returns the assistant text when the turn
// ends.
func runTurn(t *testing.T, ctx context.Context, s *Session, prompt string) string {
	t.Helper()
	if err := s.Turn(ctx, prompt); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for {
		select {
		case m, ok := <-s.Events():
			if !ok {
				t.Fatalf("closed; text %q", text.String())
			}
			if m.Type == "error" {
				t.Fatalf("sidecar error: %s", m.Error)
			}
			if m.Type == "turn_end" {
				if m.IsError {
					t.Fatalf("turn failed; text %q", text.String())
				}
				return text.String()
			}
			if m.Type != "event" {
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Message *struct {
					Content []struct {
						Type string `json:"type"`
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			_ = json.Unmarshal(m.Event, &msg)
			if msg.Type == "assistant" && msg.Message != nil {
				for _, b := range msg.Message.Content {
					if b.Type == "text" {
						text.WriteString(b.Text)
					}
				}
			}
		case <-ctx.Done():
			t.Fatalf("timeout; text %q", text.String())
		}
	}
}

func TestRealResume(t *testing.T) {
	if os.Getenv("JIJM_REAL_RESUME") == "" {
		t.Skip("set JIJM_REAL_RESUME=1 to exercise session resume")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	cwd := t.TempDir()

	first, err := Start(ctx, Options{Cwd: cwd, SystemPrompt: SupervisorPrompt})
	if err != nil {
		t.Fatal(err)
	}
	runTurn(t, ctx, first, "Remember the word mango. Reply with exactly: stored")
	id := first.SessionID()
	first.Close()
	if id == "" {
		t.Fatal("no session id after the first turn")
	}

	second, err := Start(ctx, Options{Cwd: cwd, Resume: id, SystemPrompt: SupervisorPrompt})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	answer := runTurn(t, ctx, second, "What word did I ask you to remember? Reply with just that word.")
	if !strings.Contains(strings.ToLower(answer), "mango") {
		t.Fatalf("resumed answer %q", answer)
	}
	t.Logf("resumed answer: %s", answer)
}

func TestRealMultiTurn(t *testing.T) {
	if os.Getenv("JIJM_REAL_MULTI") == "" {
		t.Skip("set JIJM_REAL_MULTI=1 to keep one session across turns")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	s, err := Start(ctx, Options{Cwd: t.TempDir(), SystemPrompt: SupervisorPrompt})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if got := runTurn(t, ctx, s, "Reply with exactly: one"); !strings.Contains(got, "one") {
		t.Fatalf("turn one %q", got)
	}
	if got := runTurn(t, ctx, s, "Reply with exactly: two"); !strings.Contains(got, "two") {
		t.Fatalf("turn two %q", got)
	}
	if s.SessionID() == "" {
		t.Fatal("no session id")
	}
}
