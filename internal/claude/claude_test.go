package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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

// TestTurnEncodesImages checks the wire contract with the sidecar: text may
// be empty, each image carries its media type, and its bytes are base64.
func TestTurnEncodesImages(t *testing.T) {
	path := writeFakeSidecar(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	waitMessage(t, session.Events()) // ready
	waitMessage(t, session.Events()) // ready with session id

	raw := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}
	if err := session.Turn(ctx, "", Image{MediaType: "image/png", Data: raw}); err != nil {
		t.Fatal(err)
	}
	echo := waitMessage(t, session.Events())
	var event struct {
		Type   string `json:"type"`
		Text   string `json:"text"`
		Images []struct {
			MediaType string `json:"media_type"`
			Data      string `json:"data"`
		} `json:"images"`
	}
	if err := json.Unmarshal(echo.Event, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != "turn" || event.Text != "" {
		t.Fatalf("event %+v", event)
	}
	if len(event.Images) != 1 || event.Images[0].MediaType != "image/png" {
		t.Fatalf("images %+v", event.Images)
	}
	if want := base64.StdEncoding.EncodeToString(raw); event.Images[0].Data != want {
		t.Fatalf("data %q, want %q", event.Images[0].Data, want)
	}

	// Text beside an image keeps both.
	if err := session.Turn(ctx, "what is this?", Image{MediaType: "image/jpeg", Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	echo = waitMessage(t, session.Events())
	if err := json.Unmarshal(echo.Event, &event); err != nil {
		t.Fatal(err)
	}
	if event.Text != "what is this?" || len(event.Images) != 1 ||
		event.Images[0].MediaType != "image/jpeg" {
		t.Fatalf("event %+v", event)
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

func TestSettingsEnvReadsClaudeConfig(t *testing.T) {
	dir := t.TempDir()
	settings := `{"env":{
		"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425",
		"ANTHROPIC_AUTH_TOKEN":"magpie",
		"NOT_A_STRING":42
	}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", dir)

	env := settingsEnv()
	if env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:3425" || env["ANTHROPIC_AUTH_TOKEN"] != "magpie" {
		t.Fatalf("settingsEnv() = %v", env)
	}
	if _, ok := env["NOT_A_STRING"]; ok {
		t.Fatalf("kept a non-string env value: %v", env)
	}
}

func TestSettingsEnvMissingFileIsEmpty(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	if env := settingsEnv(); len(env) != 0 {
		t.Fatalf("settingsEnv() = %v", env)
	}
}

func TestWithSettingsEnvReplacesAndAppends(t *testing.T) {
	got := withSettingsEnv(
		[]string{"PATH=/bin", "ANTHROPIC_BASE_URL=http://old", "HC_ROLE=worker"},
		map[string]string{
			"ANTHROPIC_BASE_URL":   "http://new",
			"ANTHROPIC_AUTH_TOKEN": "magpie",
			"ANTHROPIC_API_KEY":    "key",
		},
	)
	want := map[string]string{
		"PATH":                 "/bin",
		"ANTHROPIC_BASE_URL":   "http://new",
		"HC_ROLE":              "worker",
		"ANTHROPIC_AUTH_TOKEN": "magpie",
		"ANTHROPIC_API_KEY":    "key",
	}
	if len(got) != len(want) {
		t.Fatalf("withSettingsEnv() = %v", got)
	}
	seen := make(map[string]int)
	for _, kv := range got {
		key, value, _ := strings.Cut(kv, "=")
		seen[key]++
		if want[key] != value {
			t.Fatalf("%s = %q, want %q", key, value, want[key])
		}
	}
	for key, n := range seen {
		if n != 1 {
			t.Fatalf("%s appears %d times", key, n)
		}
	}
}

func TestCleanEnvDropsHCAndChildSession(t *testing.T) {
	got := cleanEnv([]string{
		"PATH=/bin",
		"HC_ROLE=worker",
		"HC_RUN_ID=0123456789abcdef",
		"CLAUDE_CODE_CHILD_SESSION=parent-session",
		"HOME=/tmp",
	})
	want := []string{"PATH=/bin", "HOME=/tmp"}
	if !slices.Equal(got, want) {
		t.Fatalf("cleanEnv() = %v, want %v", got, want)
	}
}

func TestWithForcedPersistenceAddsDefault(t *testing.T) {
	got := withForcedPersistence([]string{"PATH=/bin"})
	want := []string{"PATH=/bin", "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE=1"}
	if !slices.Equal(got, want) {
		t.Fatalf("withForcedPersistence() = %v, want %v", got, want)
	}
}

func TestWithForcedPersistenceKeepsExistingValue(t *testing.T) {
	env := []string{"PATH=/bin", "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE=0"}
	got := withForcedPersistence(env)
	if !slices.Equal(got, env) {
		t.Fatalf("withForcedPersistence() = %v, want %v", got, env)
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

func TestQueuedFrameCarriesTheInputQueueDepth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queued-sidecar.sh")
	script := `#!/bin/sh
printf '%s\n' '{"type":"ready","pid":1}'
printf '%s\n' '{"type":"queued","count":2}'
printf '%s\n' '{"type":"queued","count":0}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Start(ctx, Options{NodePath: "/bin/sh", SidecarPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	ready := waitMessage(t, session.Events())
	if ready.Type != "ready" || ready.Queued != nil {
		t.Fatalf("ready frame %+v", ready)
	}
	two := waitMessage(t, session.Events())
	if two.Type != "queued" || two.Queued == nil || *two.Queued != 2 {
		t.Fatalf("first queued frame %+v", two)
	}
	zero := waitMessage(t, session.Events())
	if zero.Type != "queued" || zero.Queued == nil || *zero.Queued != 0 {
		t.Fatalf("drained queued frame %+v", zero)
	}
}
