package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"testing"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

func TestChatSettingsMapping(t *testing.T) {
	a, c := mobileTestApp(t)
	c.meta.Model = "opus"
	// The live sidecar reports sonnet; the name must prefer that report
	// over the stored (pending) selection.
	c.currentModel = "sonnet"
	c.models = []claude.ModelInfo{
		{Value: "sonnet", DisplayName: "Sonnet 4.5"},
		{Value: "weird"},
		{Value: "claude-x", DisplayName: "Claude X"},
	}
	c.modelsLoaded = true
	c.meta.Effort = "high"
	c.meta.Mode = ""
	c.modelPending = true
	c.modelError = "model failed"
	c.effortPending = true
	c.effortError = "effort failed"
	c.modePending = true
	c.modeError = "mode failed"

	settings, err := a.ChatSettings(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Model != "opus" {
		t.Fatalf("model = %q, want the stored choice", settings.Model)
	}
	if settings.ModelName != "Sonnet 4.5" {
		t.Fatalf("model_name = %q, want the live model's name", settings.ModelName)
	}
	if !settings.ModelsLoaded {
		t.Fatal("models_loaded = false")
	}
	wantModels := []remote.ChatSettingsChoice{
		{Name: "默认"},
		{Value: "sonnet", Name: "Sonnet 4.5"},
		{Value: "weird", Name: "weird"},
		{Value: "claude-x", Name: "Claude X"},
	}
	if !reflect.DeepEqual(settings.Models, wantModels) {
		t.Fatalf("models = %+v", settings.Models)
	}

	if settings.Effort != "high" || settings.EffortName != "high" {
		t.Fatalf("effort = %q/%q", settings.Effort, settings.EffortName)
	}
	wantEfforts := make([]remote.ChatSettingsChoice, 0, len(effortChoices))
	for _, choice := range effortChoices {
		wantEfforts = append(wantEfforts, remote.ChatSettingsChoice{Value: choice, Name: effortName(choice)})
	}
	if !reflect.DeepEqual(settings.Efforts, wantEfforts) {
		t.Fatalf("efforts = %+v", settings.Efforts)
	}
	if settings.Efforts[0].Name != "继承" {
		t.Fatalf("default effort name = %q", settings.Efforts[0].Name)
	}

	// An empty stored mode resolves to dontAsk, exactly as the sidecar runs.
	if settings.Mode != "dontAsk" || settings.ModeName != "仅 hc" {
		t.Fatalf("mode = %q/%q", settings.Mode, settings.ModeName)
	}
	if len(settings.Modes) != len(permissionModeChoices) {
		t.Fatalf("modes = %+v", settings.Modes)
	}
	for i, choice := range permissionModeChoices {
		mode := settings.Modes[i]
		if mode.Value != choice || mode.Name != permissionModeName(choice) ||
			mode.Description != permissionModeDescription(choice) {
			t.Fatalf("mode %d = %+v, want %q", i, mode, choice)
		}
	}

	if !settings.ModelPending || settings.ModelError != "model failed" ||
		!settings.EffortPending || settings.EffortError != "effort failed" ||
		!settings.ModePending || settings.ModeError != "mode failed" {
		t.Fatalf("pending/error fields = %+v", settings)
	}
}

// TestChatSettingsJSONFieldNames pins the wire names the iOS client decodes.
func TestChatSettingsJSONFieldNames(t *testing.T) {
	a, c := mobileTestApp(t)
	settings, err := a.ChatSettings(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	want := []string{
		"effort", "effort_error", "effort_name", "effort_pending", "efforts",
		"mode", "mode_error", "mode_name", "mode_pending",
		"model", "model_error", "model_name", "model_pending", "models", "models_loaded",
		"modes",
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("json keys = %v, want %v", keys, want)
	}
}

func TestChatSettingsUnknownChat(t *testing.T) {
	a, _ := mobileTestApp(t)
	if _, err := a.ChatSettings("missing"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("err = %v, want ErrUnknownChat", err)
	}
}

// TestSetChatPermissionReachesTheLiveSidecar covers the host half of a
// remote chip change: the backend setter writes the choice to the chat's
// running sidecar through set_permission_mode.
func TestSetChatPermissionReachesTheLiveSidecar(t *testing.T) {
	a := New("")
	c := a.active()
	s := &permissionSession{modes: make(chan permissionModeCall, 1)}
	c.orch, c.generation = s, 3
	a.mirrorActive(c)

	if err := a.SetChatPermission(c.meta.ID, "plan"); err != nil {
		t.Fatal(err)
	}
	call := waitPermissionMode(t, s.modes)
	if call.mode != "plan" {
		t.Fatalf("set_permission_mode = %q, want plan", call.mode)
	}
	if c.meta.Mode != "plan" || c.orch != s {
		t.Fatalf("mode=%q orch=%v, want the live sidecar kept", c.meta.Mode, c.orch)
	}
}

// TestChatSnapshotCarriesAHostPermissionCard covers the host projection the
// client receives: a permission request from the sidecar is a pending card
// with its permission id, so approval.resolve can answer it.
func TestChatSnapshotCarriesAHostPermissionCard(t *testing.T) {
	a := New("")
	c := a.active()
	a.onClaudeFor(c, claude.Message{
		Type: "permission_request", RequestID: 7, ToolName: "Bash",
		Input: json.RawMessage(`{"command":"make test"}`),
	})
	snapshot, err := a.Chat(c.meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snapshot.Items {
		if item.Kind == string(ChatPermission) && item.PermissionID == 7 {
			if item.PermissionState != permissionPending || item.ToolName != "Bash" ||
				item.ToolDetail != "make test" {
				t.Fatalf("card = %+v", item)
			}
			return
		}
	}
	t.Fatalf("snapshot has no permission card: %+v", snapshot.Items)
}

func TestSetChatSettingsThroughBackend(t *testing.T) {
	a, c := mobileTestApp(t)

	if err := a.SetChatModel(c.meta.ID, "opus"); err != nil {
		t.Fatal(err)
	}
	if c.meta.Model != "opus" {
		t.Fatalf("model = %q", c.meta.Model)
	}
	if err := a.SetChatEffort(c.meta.ID, "max"); err != nil {
		t.Fatal(err)
	}
	if c.meta.Effort != "max" {
		t.Fatalf("effort = %q", c.meta.Effort)
	}
	if err := a.SetChatPermission(c.meta.ID, "plan"); err != nil {
		t.Fatal(err)
	}
	if c.meta.Mode != "plan" {
		t.Fatalf("mode = %q", c.meta.Mode)
	}

	if err := a.SetChatModel("missing", "opus"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("SetChatModel err = %v", err)
	}
	if err := a.SetChatEffort("missing", "max"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("SetChatEffort err = %v", err)
	}
	if err := a.SetChatPermission("missing", "plan"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("SetChatPermission err = %v", err)
	}
}
