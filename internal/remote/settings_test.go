package remote

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

type chatSettingsBody struct {
	ChatID   string       `json:"chat_id"`
	Settings ChatSettings `json:"settings"`
}

func readChatSettingsEvent(t *testing.T, client *testClient) chatSettingsBody {
	t.Helper()
	var body chatSettingsBody
	if err := json.Unmarshal(client.readEvent(t, "chat.settings", 2*time.Second), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

// expectNoEvent drains frames until the timeout and fails only if the named
// event shows up. Other pushes, such as the first resync of the lists, are
// allowed.
func expectNoEvent(t *testing.T, client *testClient, name string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		raw, err := client.readFrame(time.Until(deadline))
		if err != nil {
			return
		}
		var msg serverMessage
		if json.Unmarshal(raw, &msg) == nil && msg.Event == name {
			t.Fatalf("event %q was pushed", name)
		}
	}
}

func TestServerChatSettings(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.settings", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.settings failed: %+v", resp.Error)
	}
	var settings ChatSettings
	if err := json.Unmarshal(resp.Result, &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Model != "sonnet" || settings.ModelName != "Sonnet 4.5" || !settings.ModelsLoaded {
		t.Fatalf("settings = %+v", settings)
	}
	if len(settings.Models) != 2 || settings.Models[0] != (ChatSettingsChoice{Name: "默认"}) {
		t.Fatalf("models = %+v", settings.Models)
	}
	if settings.Effort != "high" || settings.EffortName != "high" ||
		settings.Mode != "default" || settings.ModeName != "询问" {
		t.Fatalf("settings = %+v", settings)
	}
	if settings.ModelPending || settings.EffortPending || settings.ModePending {
		t.Fatalf("settings start pending: %+v", settings)
	}

	resp = client.request(t, "chat.settings", map[string]any{"chat_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("unknown chat response = %+v", resp)
	}
	resp = client.request(t, "chat.settings", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing chat_id response = %+v", resp)
	}
}

func TestServerChatSetters(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		method string
		value  string
		check  func(ChatSettings) bool
	}{
		{"chat.set_model", "opus", func(s ChatSettings) bool { return s.Model == "opus" && s.ModelPending }},
		{"chat.set_model", "", func(s ChatSettings) bool { return s.Model == "" && s.ModelPending }},
		{"chat.set_effort", "max", func(s ChatSettings) bool { return s.Effort == "max" && s.EffortPending }},
		{"chat.set_permission", "plan", func(s ChatSettings) bool { return s.Mode == "plan" && s.ModePending }},
		{"chat.set_engine", "codex", func(s ChatSettings) bool { return s.Engine == "codex" }},
		{"chat.set_engine", "pi", func(s ChatSettings) bool { return s.Engine == "pi" }},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, map[string]any{"chat_id": "chat-1", "value": tc.value})
		if !resp.OK {
			t.Fatalf("%s(%q) failed: %+v", tc.method, tc.value, resp.Error)
		}
		var settings ChatSettings
		if err := json.Unmarshal(resp.Result, &settings); err != nil {
			t.Fatal(err)
		}
		if !tc.check(settings) {
			t.Fatalf("%s(%q) settings = %+v", tc.method, tc.value, settings)
		}
	}
	models, efforts, permissions := backend.settingsWrites()
	if !reflect.DeepEqual(models, []string{"opus", ""}) {
		t.Fatalf("model writes = %v", models)
	}
	if !reflect.DeepEqual(efforts, []string{"max"}) {
		t.Fatalf("effort writes = %v", efforts)
	}
	if !reflect.DeepEqual(permissions, []string{"plan"}) {
		t.Fatalf("permission writes = %v", permissions)
	}
	if engines := backend.engineWrites(); !reflect.DeepEqual(engines, []string{"codex", "pi"}) {
		t.Fatalf("engine writes = %v", engines)
	}
}

func TestServerChatSettersRejectUnknownValues(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		method string
		value  string
	}{
		{"chat.set_effort", "turbo"},
		{"chat.set_effort", "HIGH"},
		{"chat.set_permission", "turbo"},
		{"chat.set_permission", ""},
		{"chat.set_engine", "turbo"},
		{"chat.set_engine", ""},
	}
	for _, tc := range cases {
		resp := client.request(t, tc.method, map[string]any{"chat_id": "chat-1", "value": tc.value})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s(%q) response = %+v", tc.method, tc.value, resp)
		}
	}
	if models, efforts, permissions := backend.settingsWrites(); len(models)+len(efforts)+len(permissions) != 0 {
		t.Fatalf("rejected values reached the backend: %v %v %v", models, efforts, permissions)
	}
	if engines := backend.engineWrites(); len(engines) != 0 {
		t.Fatalf("rejected engine values reached the backend: %v", engines)
	}

	resp := client.request(t, "chat.set_model", map[string]any{"chat_id": "missing", "value": "opus"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("unknown chat setter response = %+v", resp)
	}
	resp = client.request(t, "chat.set_effort", map[string]any{"value": "max"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("missing chat_id response = %+v", resp)
	}
}

func TestChatSettingsPushedOnOpenAndChange(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	opened := readChatSettingsEvent(t, client)
	if opened.ChatID != "chat-1" || opened.Settings.Model != "sonnet" {
		t.Fatalf("open settings = %+v", opened)
	}

	changed := opened.Settings
	changed.Model = "opus"
	changed.ModelName = "Opus 5.5"
	backend.setSettings("chat-1", changed)
	srv.Publish()

	next := readChatSettingsEvent(t, client)
	if next.Settings.Model != "opus" || next.Settings.ModelName != "Opus 5.5" {
		t.Fatalf("changed settings = %+v", next)
	}

	// The signature was stored, so the same values are not pushed again.
	srv.Publish()
	expectNoEvent(t, client, "chat.settings", 200*time.Millisecond)
}

func TestChatSettingsPushedAgainAfterCloseAndReopen(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	readChatSettingsEvent(t, client)
	if resp := client.request(t, "chat.close", nil); !resp.OK {
		t.Fatalf("chat.close failed: %+v", resp.Error)
	}
	// A closed connection must not receive settings on the next tick.
	srv.Publish()
	expectNoEvent(t, client, "chat.settings", 200*time.Millisecond)

	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("reopen failed: %+v", resp.Error)
	}
	if opened := readChatSettingsEvent(t, client); opened.Settings.Model != "sonnet" {
		t.Fatalf("reopened settings = %+v", opened)
	}
}
