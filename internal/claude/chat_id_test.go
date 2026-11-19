package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestStartIncludesChatID pins chat_id to the start command. It is logging
// context only: the sidecar must never echo it in a frame.
func TestStartIncludesChatID(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "start.json")
	sidecar := filepath.Join(dir, "fake-sidecar.sh")
	script := `#!/bin/sh
IFS= read -r line
printf '%s' "$line" > "$CHAT_ID_START_OUT"
printf '%s\n' '{"type":"ready","pid":1}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(sidecar, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CHAT_ID_START_OUT", out)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Start(ctx, Options{
		NodePath:    "/bin/sh",
		SidecarPath: sidecar,
		Cwd:         t.TempDir(),
		AutoTitle:   true,
		ChatID:      "chat-abc-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	deadline := time.Now().Add(2 * time.Second)
	var raw []byte
	for time.Now().Before(deadline) {
		raw, err = os.ReadFile(out)
		if err == nil && len(raw) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	var start struct {
		Type      string `json:"type"`
		AutoTitle bool   `json:"auto_title"`
		ChatID    string `json:"chat_id"`
	}
	if err := json.Unmarshal(raw, &start); err != nil {
		t.Fatalf("decode start: %v (%s)", err, raw)
	}
	if start.Type != "start" || !start.AutoTitle || start.ChatID != "chat-abc-123" {
		t.Fatalf("start command %+v", start)
	}
}
