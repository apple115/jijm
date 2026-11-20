package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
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

func TestSessionCapabilityFramesAndSetModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capabilities-sidecar.sh")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"start"'*)
      printf '%s\n' '{"type":"ready","session_id":"cap-session"}'
      printf '%s\n' '{"type":"commands","commands":[{"name":"usage","description":"Usage","argument_hint":"<scope>","aliases":["cost","stats"],"builtin":true},{"name":"review","description":"Review","argument_hint":""}]}'
      printf '%s\n' '{"type":"models","models":[{"value":"sonnet","display_name":"Sonnet","description":"Model","resolved_model":"claude-sonnet-test"},{"value":"custom","display_name":"Custom","description":"Proxy model"}]}'
      ;;
    *'"type":"set_model"'*)
      printf '{"type":"event","event":%s}\n' "$line"
      case "$line" in
        *'"model":"bad"'*) printf '%s\n' '{"type":"error","scope":"set_model","request_id":7,"error":"model rejected"}' ;;
        *'"model":"sonnet"'*) printf '%s\n' '{"type":"model","request_id":7,"model":"sonnet"}' ;;
        *) printf '%s\n' '{"type":"model","request_id":7,"model":""}' ;;
      esac
      ;;
    *'"type":"turn"'*)
      printf '%s\n' '{"type":"commands","commands":[]}'
      printf '%s\n' '{"type":"event","event":{"type":"system","subtype":"commands_changed","commands":[]}}'
      printf '%s\n' '{"type":"error","scope":"models","error":"models unavailable"}'
      printf '%s\n' '{"type":"error","scope":"commands","error":"commands unavailable"}'
      printf '%s\n' '{"type":"turn_end","session_id":"cap-session","subtype":"success"}'
      ;;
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
	waitMessage(t, session.Events()) // ready
	commands := waitMessage(t, session.Events())
	if commands.Type != "commands" || len(commands.Commands) != 2 {
		t.Fatalf("commands frame %+v", commands)
	}
	first := commands.Commands[0]
	if first.Name != "usage" || first.Description != "Usage" || first.ArgumentHint != "<scope>" ||
		!first.Builtin || !slices.Equal(first.Aliases, []string{"cost", "stats"}) {
		t.Fatalf("command %+v", first)
	}
	if custom := commands.Commands[1]; custom.Builtin || custom.Aliases != nil || custom.ArgumentHint != "" {
		t.Fatalf("custom command %+v", custom)
	}
	models := waitMessage(t, session.Events())
	if models.Type != "models" || len(models.Models) != 2 || models.Models[0] != (ModelInfo{
		Value: "sonnet", DisplayName: "Sonnet", Description: "Model", ResolvedModel: "claude-sonnet-test",
	}) || models.Models[1].ResolvedModel != "" {
		t.Fatalf("models frame %+v", models)
	}
	for _, model := range []string{"sonnet", "bad", ""} {
		if err := session.SetModel(model, 7); err != nil {
			t.Fatal(err)
		}
		echo := waitMessage(t, session.Events())
		var request command
		if err := json.Unmarshal(echo.Event, &request); err != nil {
			t.Fatal(err)
		}
		if echo.Type != "event" || request.Type != "set_model" || request.Model != model || request.RequestID != 7 {
			t.Fatalf("set model request %+v", request)
		}
		response := waitMessage(t, session.Events())
		if response.RequestID != 7 {
			t.Fatalf("set model response lost its request id: %+v", response)
		}
		if model == "bad" {
			if response.Type != "error" || response.Scope != "set_model" || response.Error != "model rejected" {
				t.Fatalf("set model error %+v", response)
			}
		} else if response.Type != "model" || response.Model != model || response.Scope != "" {
			t.Fatalf("model frame %+v", response)
		}
	}
	if err := session.Turn(ctx, "continue after model error"); err != nil {
		t.Fatal(err)
	}
	empty := waitMessage(t, session.Events())
	if empty.Type != "commands" || empty.Commands == nil || len(empty.Commands) != 0 {
		t.Fatalf("empty replacement %+v", empty)
	}
	changed := waitMessage(t, session.Events())
	if changed.Type != "event" || !strings.Contains(string(changed.Event), "commands_changed") {
		t.Fatalf("changed event %+v", changed)
	}
	for _, scope := range []string{"models", "commands"} {
		failure := waitMessage(t, session.Events())
		if failure.Type != "error" || failure.Scope != scope || failure.Error != scope+" unavailable" {
			t.Fatalf("capability error %+v", failure)
		}
	}
	end := waitMessage(t, session.Events())
	if end.Type != "turn_end" || end.SessionID != "cap-session" || session.SessionID() != "cap-session" {
		t.Fatalf("session after scoped errors %+v", end)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if err := session.SetModel("sonnet", 0); !errors.Is(err, ErrClosed) {
		t.Fatalf("set model after close: %v", err)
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

func TestSettingsEnvForSidecarExtractsAndValidatesEffort(t *testing.T) {
	for _, test := range []struct {
		name       string
		effort     string // JSON fragment; empty leaves the key out
		inherited  string
		configured bool
	}{
		{name: "valid", effort: `"CLAUDE_CODE_EFFORT_LEVEL":"xhigh"`, inherited: "xhigh", configured: true},
		{name: "invalid", effort: `"CLAUDE_CODE_EFFORT_LEVEL":"extreme"`, configured: true},
		{name: "absent"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			env := `"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425","ANTHROPIC_AUTH_TOKEN":"magpie"`
			if test.effort != "" {
				env += "," + test.effort
			}
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{`+env+`}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CLAUDE_CONFIG_DIR", dir)

			overlay, inherited := settingsEnvForSidecar()
			if inherited != test.inherited {
				t.Fatalf("inherited = %q, want %q", inherited, test.inherited)
			}
			if _, ok := overlay["CLAUDE_CODE_EFFORT_LEVEL"]; ok {
				t.Fatalf("effort env was left in the sidecar overlay: %v", overlay)
			}
			// Every other configured key still reaches the sidecar.
			if overlay["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:3425" || overlay["ANTHROPIC_AUTH_TOKEN"] != "magpie" {
				t.Fatalf("other env keys changed: %v", overlay)
			}
		})
	}
}

func TestValidEffort(t *testing.T) {
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		if !validEffort(level) {
			t.Fatalf("validEffort(%q) = false", level)
		}
	}
	for _, level := range []string{"", "extreme", "MAX", " high"} {
		if validEffort(level) {
			t.Fatalf("validEffort(%q) = true", level)
		}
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

func TestSupervisorPromptKeepsTheContractUnambiguous(t *testing.T) {
	for _, want := range []string{
		"Run only hc commands",
		"jijm_browser has open, read, screenshot",
		"navigate and eval",
		"acts on the current page of the active Browser tab",
		"eval runs JavaScript in the page",
		"jijm_computer's tools",
		"zoom_in, zoom_out and move change the visible view",
		"use zoom_in around the likely target",
		"with factor 8 to fit the full frame",
		"mirror chooses one",
		"opens the Computer tab",
		"act only on that mirrored window",
		"hc run --bg --no-parent --name <unique-name> --cwd <cwd>",
		"its own `hc exec openssl rand -hex 8` call",
		"pass the value literally",
		"never write `--label jijm.run=$(...)`",
		"Only chain\n  complete hc commands",
		"jijm.kind=<claude|codex|pi>",
		"hc wait <address>",
		"hc read <address> --lines N",
		"Park and wake",
		"jijm.wait=1",
		"non-worker wait",
		"A worker can park itself",
		"each turn end, finished or lost wakes",
		"hc label <address> jijm.chat=",
		"end the turn",
		"On a wake, read the resource first",
		"hc read <address> --lines 200",
		"reason=timeout is a check-in, not a failure",
		"Never infer success",
		"End every turn with",
		"the person answers",
		"in-chat approval channel",
		"Approvals are one-time",
	} {
		if !strings.Contains(SupervisorPrompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, SupervisorPrompt)
		}
	}
	// The orchestrator is not an hc terminal: it has no $HC_TERMINAL_ID and
	// no children, so it must not be told to use either. The inline run id
	// is the shape a headless dontAsk host refuses, so the prompt must not
	// recommend it.
	for _, bad := range []string{
		"$HC_TERMINAL_ID", "--children", "may be inline",
		"--label jijm.run=$(hc exec openssl rand -hex 8)",
	} {
		if strings.Contains(SupervisorPrompt, bad) {
			t.Errorf("prompt claims a facility the orchestrator lacks: %q", bad)
		}
	}
}

// TestBrowserFramesDecode checks the wire shape the sidecar uses for one
// built-in browser tool call and its answer.
func TestBrowserFramesDecode(t *testing.T) {
	var request Message
	const requestFrame = `{"type":"browser_request","request_id":12,"op":"read","args":{"selector":"main"}}`
	if err := json.Unmarshal([]byte(requestFrame), &request); err != nil {
		t.Fatal(err)
	}
	if request.Type != "browser_request" || request.RequestID != 12 || request.Op != "read" {
		t.Fatalf("request frame %+v", request)
	}
	var args struct {
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal(request.Args, &args); err != nil || args.Selector != "main" {
		t.Fatalf("request args %s, err %v", request.Args, err)
	}

	var success Message
	const successFrame = `{"type":"browser_result","request_id":12,"ok":true,"payload":{"url":"https://example.test/","title":"T","text":"body"}}`
	if err := json.Unmarshal([]byte(successFrame), &success); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		URL   string `json:"url"`
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if err := json.Unmarshal(success.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if success.Type != "browser_result" || success.RequestID != 12 || !success.OK ||
		payload.URL != "https://example.test/" || payload.Text != "body" || success.Error != "" {
		t.Fatalf("success frame %+v", success)
	}

	var failure Message
	const failureFrame = `{"type":"browser_result","request_id":13,"ok":false,"error":"the Browser tab has no page open"}`
	if err := json.Unmarshal([]byte(failureFrame), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.OK || failure.RequestID != 13 || failure.Error != "the Browser tab has no page open" {
		t.Fatalf("failure frame %+v", failure)
	}
}

// TestTitleFrameDecodes checks the sidecar's best-effort title frame: the
// host needs the text, the session it belongs to and whether it came from
// this turn (generated) or a resumed session (existing).
func TestTitleFrameDecodes(t *testing.T) {
	var m Message
	const frame = `{"type":"title","title":"Fix the login bug","session_id":"sess-9","source":"generated"}`
	if err := json.Unmarshal([]byte(frame), &m); err != nil {
		t.Fatal(err)
	}
	if m.Type != "title" || m.Title != "Fix the login bug" || m.SessionID != "sess-9" ||
		m.Source != "generated" {
		t.Fatalf("title frame %+v", m)
	}
}

// TestAutoTitleTravelsInStartCommand checks the start command's auto_title
// gate: true reaches the sidecar, and false omits the key so a sidecar built
// before the field behaves exactly as it did.
func TestAutoTitleTravelsInStartCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "start-echo.sh")
	script := `#!/bin/sh
read line
printf '{"type":"event","event":%s}\n' "$line"
while IFS= read -r line; do
  case "$line" in
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		autoTitle bool
		wantKey   bool
	}{
		{"enabled", true, true},
		{"disabled", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session, err := Start(ctx, Options{
				NodePath:    "/bin/sh",
				SidecarPath: path,
				AutoTitle:   tc.autoTitle,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			echo := waitMessage(t, session.Events())
			var start command
			if err := json.Unmarshal(echo.Event, &start); err != nil {
				t.Fatal(err)
			}
			if start.Type != "start" || start.AutoTitle != tc.autoTitle {
				t.Fatalf("start command %+v", start)
			}
			if got := strings.Contains(string(echo.Event), `"auto_title":true`); got != tc.wantKey {
				t.Fatalf("auto_title key present = %v, want %v: %s", got, tc.wantKey, echo.Event)
			}
		})
	}
}

// TestBotChatTravelsInStartCommand checks the bot chat gate: true reaches the
// sidecar as bot_chat, and false omits the key so an ordinary chat never asks
// for the jijm_bot server.
func TestBotChatTravelsInStartCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "start-echo.sh")
	script := `#!/bin/sh
read line
printf '{"type":"event","event":%s}\n' "$line"
while IFS= read -r line; do
  case "$line" in
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		botChat bool
		wantKey bool
	}{
		{"bot chat", true, true},
		{"ordinary chat", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session, err := Start(ctx, Options{
				NodePath:    "/bin/sh",
				SidecarPath: path,
				BotChat:     tc.botChat,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			echo := waitMessage(t, session.Events())
			var start command
			if err := json.Unmarshal(echo.Event, &start); err != nil {
				t.Fatal(err)
			}
			if start.Type != "start" || start.BotChat != tc.botChat {
				t.Fatalf("start command %+v", start)
			}
			if got := strings.Contains(string(echo.Event), `"bot_chat":true`); got != tc.wantKey {
				t.Fatalf("bot_chat key present = %v, want %v: %s", got, tc.wantKey, echo.Event)
			}
		})
	}
}

// TestBrowserResultEncodesThroughTheSession checks that an answer reaches
// the sidecar with its request id, ok flag, payload and error text. A false
// answer must still carry "ok":false rather than omitting it.
func TestBrowserResultEncodesThroughTheSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "browser-sidecar.sh")
	script := `#!/bin/sh
printf '%s\n' '{"type":"ready"}'
while IFS= read -r line; do
  case "$line" in
    *'"type":"browser_result"'*) printf '{"type":"event","event":%s}\n' "$line" ;;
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
	waitMessage(t, session.Events()) // ready

	if err := session.BrowserResult(12, false, nil, "the Browser tab has no page open"); err != nil {
		t.Fatal(err)
	}
	echo := waitMessage(t, session.Events())
	var failed command
	if err := json.Unmarshal(echo.Event, &failed); err != nil {
		t.Fatal(err)
	}
	if failed.Type != "browser_result" || failed.RequestID != 12 ||
		failed.OK == nil || *failed.OK || failed.Error != "the Browser tab has no page open" || failed.Payload != nil {
		t.Fatalf("failed result frame %+v", failed)
	}

	if err := session.BrowserResult(13, true, json.RawMessage(`{"url":"https://example.test/"}`), ""); err != nil {
		t.Fatal(err)
	}
	echo = waitMessage(t, session.Events())
	var succeeded command
	if err := json.Unmarshal(echo.Event, &succeeded); err != nil {
		t.Fatal(err)
	}
	if succeeded.Type != "browser_result" || succeeded.RequestID != 13 ||
		succeeded.OK == nil || !*succeeded.OK || succeeded.Error != "" ||
		string(succeeded.Payload) != `{"url":"https://example.test/"}` {
		t.Fatalf("successful result frame %+v", succeeded)
	}
}

func TestEnvironmentPromptStatesCwdAndMachine(t *testing.T) {
	got := EnvironmentPrompt("/work/app")
	for _, want := range []string{
		"Shell cwd: /work/app",
		"start workers with --cwd /work/app",
		"hc machine ls",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt %q lacks %q", got, want)
		}
	}
	// An unknown cwd must not be presented as a real path.
	if empty := EnvironmentPrompt("  "); strings.Contains(empty, "Shell cwd:") ||
		!strings.Contains(empty, "hc machine ls") {
		t.Errorf("empty-cwd prompt %q", empty)
	}
}

// The agent invokes `hc` itself, so the resolved executable must win over
// whatever PATH the sidecar inherited or read from Claude's settings.
func TestStartPrependsHCToTheSidecarPath(t *testing.T) {
	dir := t.TempDir()
	hcDir := filepath.Join(dir, "hcbin")
	script := filepath.Join(dir, "path-sidecar.sh")
	body := `#!/bin/sh
printf '{"type":"ready","session_id":"%s"}\n' "$PATH"
while IFS= read -r line; do
  case "$line" in
    *'"type":"close"'*) exit 0 ;;
  esac
done
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := Start(ctx, Options{
		NodePath:    "/bin/sh",
		SidecarPath: script,
		HCPath:      filepath.Join(hcDir, "hc"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	ready := waitMessage(t, session.Events())
	if !strings.HasPrefix(ready.SessionID, hcDir+string(os.PathListSeparator)) {
		t.Fatalf("sidecar PATH %q does not start with %q", ready.SessionID, hcDir)
	}
}

func TestWithHCPathPrependsTheResolvedDirectory(t *testing.T) {
	sep := string(os.PathListSeparator)
	got := withHCPath([]string{"HOME=/h", "PATH=/usr/bin:/bin"}, "/opt/hc/bin/hc")
	want := []string{"HOME=/h", "PATH=" + "/opt/hc/bin" + sep + "/usr/bin:/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("withHCPath() = %v, want %v", got, want)
	}

	// Already first: untouched.
	env := []string{"PATH=/opt/hc/bin:/usr/bin"}
	if got := withHCPath(env, "/opt/hc/bin/hc"); !slices.Equal(got, env) {
		t.Fatalf("withHCPath() = %v, want %v", got, env)
	}

	// No absolute path, or no PATH at all, is still safe.
	if got := withHCPath([]string{"PATH=/bin"}, ""); !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("empty hc path changed the env: %v", got)
	}
	if got := withHCPath([]string{"HOME=/h"}, "/opt/hc/bin/hc"); !slices.Equal(got,
		[]string{"HOME=/h", "PATH=/opt/hc/bin"}) {
		t.Fatalf("missing PATH: %v", got)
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

// stubNodeLookup replaces the filesystem and PATH seams for one test.
func stubNodeLookup(t *testing.T, exists func(string) bool, lookup func(string) (string, error), home string) {
	t.Helper()
	oldExists, oldLookup, oldHome := fileExists, lookupPath, userHomeDir
	t.Cleanup(func() { fileExists, lookupPath, userHomeDir = oldExists, oldLookup, oldHome })
	fileExists = exists
	lookupPath = lookup
	userHomeDir = func() (string, error) { return home, nil }
}

func TestFindNodePriority(t *testing.T) {
	home := "/home/tester"
	present := map[string]bool{
		"/env/node":                    true,
		"/settings/node":               true,
		"/path/node":                   true,
		"/opt/homebrew/bin/node":       true,
		"/usr/local/bin/node":          true,
		"/home/tester/.local/bin/node": true,
	}
	stubNodeLookup(t,
		func(p string) bool { return present[filepath.Clean(p)] },
		func(string) (string, error) { return "/path/node", nil },
		home,
	)
	t.Setenv("JIJM_NODE", "/env/node")
	t.Setenv("JIJM_SIDECAR", "")
	t.Setenv("JIJM_HC", "")

	// JIJM_NODE beats settings and PATH.
	if got, err := FindNode("/settings/node"); err != nil || got != "/env/node" {
		t.Fatalf("env: %q, %v", got, err)
	}

	// Settings beat PATH.
	t.Setenv("JIJM_NODE", "")
	if got, err := FindNode("/settings/node"); err != nil || got != "/settings/node" {
		t.Fatalf("settings: %q, %v", got, err)
	}

	// PATH beats the fixed directories.
	if got, err := FindNode(""); err != nil || got != "/path/node" {
		t.Fatalf("PATH: %q, %v", got, err)
	}

	// Without PATH, the Homebrew location is tried first.
	stubNodeLookup(t,
		func(p string) bool { return present[filepath.Clean(p)] },
		func(string) (string, error) { return "", exec.ErrNotFound },
		home,
	)
	if got, err := FindNode(""); err != nil || got != "/opt/homebrew/bin/node" {
		t.Fatalf("fixed: %q, %v", got, err)
	}
}

func TestFindNodeFindsNvmNewestFirst(t *testing.T) {
	home := t.TempDir()
	for _, version := range []string{"v9.0.0", "v20.1.0"} {
		path := filepath.Join(home, ".nvm", "versions", "node", version, "bin", "node")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Only the temporary home exists; the real /opt/homebrew must not win.
	stubNodeLookup(t,
		func(p string) bool {
			_, err := os.Stat(p)
			return err == nil && strings.HasPrefix(p, home)
		},
		func(string) (string, error) { return "", exec.ErrNotFound },
		home,
	)
	t.Setenv("JIJM_NODE", "")

	want := filepath.Join(home, ".nvm", "versions", "node", "v20.1.0", "bin", "node")
	if got, err := FindNode(""); err != nil || got != want {
		t.Fatalf("nvm: %q, %v; want %q", got, err, want)
	}
}

func TestFindNodeMissingErrorIsActionable(t *testing.T) {
	stubNodeLookup(t,
		func(string) bool { return false },
		func(string) (string, error) { return "", exec.ErrNotFound },
		"/home/tester",
	)
	t.Setenv("JIJM_NODE", "")

	_, err := FindNode("")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error %v is not ErrUnavailable", err)
	}
	for _, want := range []string{"在设置里指定 Node 路径", "已搜索", "/opt/homebrew/bin/node", ".nvm", "/usr/bin/node"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestFindSidecarPrefersBundleThenDevTree(t *testing.T) {
	oldExists, oldExe, oldWD := fileExists, executablePath, workingDir
	t.Cleanup(func() { fileExists, executablePath, workingDir = oldExists, oldExe, oldWD })
	fileExists = oldExists
	t.Setenv("JIJM_SIDECAR", "")

	root := t.TempDir()
	exe := filepath.Join(root, "MyApp.app", "Contents", "MacOS", "jijm")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("go binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(root, "MyApp.app", "Contents", "Resources", "sidecar", "main.mjs")
	if err := os.MkdirAll(filepath.Dir(bundle), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundle, []byte("// sidecar"), 0o644); err != nil {
		t.Fatal(err)
	}
	executablePath = func() (string, error) { return exe, nil }
	workingDir = func() (string, error) { return t.TempDir(), nil }

	if got, err := FindSidecar(""); err != nil || got != bundle {
		t.Fatalf("bundle: %q, %v; want %q", got, err, bundle)
	}

	// Without a bundle file the development tree is the fallback.
	if err := os.Remove(bundle); err != nil {
		t.Fatal(err)
	}
	dev := t.TempDir()
	devSidecar := filepath.Join(dev, "sidecar", "main.mjs")
	if err := os.MkdirAll(filepath.Dir(devSidecar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(devSidecar, []byte("// sidecar"), 0o644); err != nil {
		t.Fatal(err)
	}
	workingDir = func() (string, error) { return dev, nil }
	if got, err := FindSidecar(""); err != nil || got != devSidecar {
		t.Fatalf("dev: %q, %v; want %q", got, err, devSidecar)
	}

	// Settings win over both, and JIJM_SIDECAR wins over settings.
	configured := filepath.Join(t.TempDir(), "main.mjs")
	if err := os.WriteFile(configured, []byte("// configured"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := FindSidecar(configured); err != nil || got != configured {
		t.Fatalf("settings: %q, %v", got, err)
	}
	fromEnv := filepath.Join(t.TempDir(), "main.mjs")
	if err := os.WriteFile(fromEnv, []byte("// env"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_SIDECAR", fromEnv)
	if got, err := FindSidecar(configured); err != nil || got != fromEnv {
		t.Fatalf("env: %q, %v", got, err)
	}
}
