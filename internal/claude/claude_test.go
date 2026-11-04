package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeSidecar is a shell stand-in for main.mjs: it answers with one
// ready frame and echoes each turn as an event.
func writeFakeSidecar(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-sidecar.sh")
	script := `#!/bin/sh
printf '%s\n' '{"type":"ready","pid":1}'
printf '%s\n' '{"type":"ready","session_id":"sess-9"}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"turn"'*) printf '{"type":"event","event":%s}\n' "$line" ;;
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSessionStartTurnAndClose(t *testing.T) {
	path := writeFakeSidecar(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	session, err := Start(ctx, Options{
		NodePath:    "/bin/sh",
		SidecarPath: path,
		Cwd:         t.TempDir(),
		Resume:      "old",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	// The first ready carries no id; the second one does.
	first := waitMessage(t, session.Events())
	if first.Type != "ready" {
		t.Fatalf("first frame %+v", first)
	}
	second := waitMessage(t, session.Events())
	if second.Type != "ready" || second.SessionID != "sess-9" {
		t.Fatalf("second frame %+v", second)
	}
	if got := session.SessionID(); got != "sess-9" {
		t.Fatalf("session id %q", got)
	}

	if err := session.Turn(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	echo := waitMessage(t, session.Events())
	if echo.Type != "event" {
		t.Fatalf("event %+v", echo)
	}
	var event struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(echo.Event, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != "turn" || event.Text != "hello" {
		t.Fatalf("event %+v", event)
	}

	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-session.Events():
		if ok {
			// A process may emit one last frame; drain until closed.
			for range session.Events() {
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("events did not close after Close")
	}
	if err := session.Turn(ctx, "after close"); err != ErrClosed {
		t.Fatalf("turn after close: %v", err)
	}
}

func TestFindUsesEnvironment(t *testing.T) {
	path := writeFakeSidecar(t)
	t.Setenv("JIJM_SIDECAR", path)
	got, err := Find()
	if err != nil || got != path {
		t.Fatalf("Find() = %q, %v", got, err)
	}
}

func TestFindMissingEnvironmentFails(t *testing.T) {
	t.Setenv("JIJM_SIDECAR", filepath.Join(t.TempDir(), "nope.mjs"))
	if _, err := Find(); err == nil || !strings.Contains(err.Error(), "JIJM_SIDECAR") {
		t.Fatalf("Find() error %v", err)
	}
}

func waitMessage(t *testing.T, events <-chan Message) Message {
	t.Helper()
	select {
	case m, ok := <-events:
		if !ok {
			t.Fatal("events closed")
		}
		return m
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for a sidecar frame")
		return Message{}
	}
}
