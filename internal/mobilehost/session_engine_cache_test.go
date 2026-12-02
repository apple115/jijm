package mobilehost

import (
	"path/filepath"
	"testing"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/localstore"
)

func TestSetChatEngineCachesModelsAndResetsCommands(t *testing.T) {
	dir := t.TempDir()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	chatID := "c100"
	if err := svc.CreateChatRow(core.Chat{ID: chatID, Title: "switch test", Created: 1000, Updated: 1000}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	rt := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Settings: filepath.Join(dir, "settings.json"),
		Post:     func(fn func()) { fn() },
	})
	rt.ctx = t.Context()

	// Seed Claude models and commands as if Claude had already loaded.
	c := rt.chat(chatID)
	rt.onMessage(c, c.gen, claude.Message{
		Type:     "commands",
		Commands: []claude.SlashCommand{{Name: "compact"}},
	})
	rt.onMessage(c, c.gen, claude.Message{
		Type: "models",
		Models: []claude.ModelInfo{
			{Value: "sonnet", DisplayName: "Sonnet 4.5"},
		},
	})
	// Pre-populate AGY cache as if another chat already discovered AGY models.
	rt.engineModels[chatengine.Agy] = []claude.ModelInfo{
		{Value: "gemini-pro", DisplayName: "Gemini Pro"},
	}

	// Switch Claude -> AGY: should reset cmdLoaded and immediately serve cached AGY models.
	if err := rt.SetChatEngine(chatID, string(chatengine.Agy)); err != nil {
		t.Fatalf("SetChatEngine(agy): %v", err)
	}
	if c.cmdLoaded {
		t.Fatal("SetChatEngine did not reset cmdLoaded")
	}
	settings, err := rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(agy): %v", err)
	}
	if settings.Engine != string(chatengine.Agy) || !settings.ModelsLoaded {
		t.Fatalf("ChatSettings(agy) = engine:%q modelsLoaded:%v, want agy / true", settings.Engine, settings.ModelsLoaded)
	}
	if len(settings.Models) < 2 || settings.Models[1].Value != "gemini-pro" {
		t.Fatalf("ChatSettings(agy) models = %+v, want cached gemini-pro", settings.Models)
	}

	// Switch AGY -> Claude: should immediately serve cached Claude models.
	if err := rt.SetChatEngine(chatID, string(chatengine.Claude)); err != nil {
		t.Fatalf("SetChatEngine(claude): %v", err)
	}
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(claude): %v", err)
	}
	if settings.Engine != string(chatengine.Claude) || !settings.ModelsLoaded {
		t.Fatalf("ChatSettings(claude) = engine:%q modelsLoaded:%v, want claude / true", settings.Engine, settings.ModelsLoaded)
	}
	if len(settings.Models) < 2 || settings.Models[1].Value != "sonnet" {
		t.Fatalf("ChatSettings(claude) models = %+v, want cached sonnet", settings.Models)
	}

	// A brand new chat bound to AGY should also inherit cached AGY models immediately.
	chat2 := "c200"
	meta2 := core.Chat{ID: chat2, Title: "new agy", Engine: string(chatengine.Agy), Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(meta2); err != nil {
		t.Fatalf("CreateChatRow c200: %v", err)
	}
	if err := svc.UpdateChatFields(meta2); err != nil {
		t.Fatalf("UpdateChatFields c200: %v", err)
	}
	settings2, err := rt.ChatSettings(chat2)
	if err != nil {
		t.Fatalf("ChatSettings(c200): %v", err)
	}
	if !settings2.ModelsLoaded || len(settings2.Models) < 2 || settings2.Models[1].Value != "gemini-pro" {
		t.Fatalf("new AGY chat did not inherit cached models: %+v", settings2)
	}
}

func TestSetChatModelClearsStaleLiveModelNameAndResolvesDisplayName(t *testing.T) {
	dir := t.TempDir()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	chatID := "c-model"
	meta := core.Chat{ID: chatID, Title: "model test", Engine: string(chatengine.Agy), Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatalf("UpdateChatFields: %v", err)
	}

	rt := NewChatRuntime(SessionConfig{
		Docs:     svc,
		Settings: filepath.Join(dir, "settings.json"),
		Post:     func(fn func()) { fn() },
	})
	rt.ctx = t.Context()

	c := rt.chat(chatID)
	fake := newFakeRuntimeChat("sess-agy")
	c.orch = fake
	c.ready = true

	rt.onMessage(c, c.gen, claude.Message{
		Type: "models",
		Models: []claude.ModelInfo{
			{Value: "gemini-4-neon", DisplayName: "Gemini 4 Neon"},
			{Value: "gemini-4-hydrogen", DisplayName: "Gemini 4 Hydrogen"},
		},
	})
	rt.onMessage(c, c.gen, claude.Message{
		Type:  "model",
		Model: "gemini-4-neon",
	})

	settings, err := rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(initial): %v", err)
	}
	if settings.ModelName != "Gemini 4 Neon" {
		t.Fatalf("initial ModelName = %q, want Gemini 4 Neon", settings.ModelName)
	}

	// Switching while idle must close the live session, clear the stale live
	// model name, and resolve the new selection's display name immediately.
	if err := rt.SetChatModel(chatID, "gemini-4-hydrogen"); err != nil {
		t.Fatalf("SetChatModel(hydrogen): %v", err)
	}
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(after idle switch): %v", err)
	}
	if settings.Model != "gemini-4-hydrogen" || settings.ModelName != "Gemini 4 Hydrogen" || settings.ModelPending {
		t.Fatalf("after idle switch = %+v, want model=gemini-4-hydrogen model_name=Gemini 4 Hydrogen pending=false", settings)
	}

	// Switching to default ("") must show "默认" instead of an empty string or stale model.
	if err := rt.SetChatModel(chatID, ""); err != nil {
		t.Fatalf("SetChatModel(default): %v", err)
	}
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(default): %v", err)
	}
	if settings.Model != "" || settings.ModelName != "默认" {
		t.Fatalf("after default switch = %+v, want model=\"\" model_name=默认", settings)
	}

	// Switching while a turn is running keeps the live model with ModelPending=true,
	// then clears the stale live model once the turn finishes and closes the old session.
	fake2 := newFakeRuntimeChat("sess-agy-2")
	c.orch = fake2
	c.ready = true
	c.working = true
	c.turn = &runtimeTurn{}
	rt.onMessage(c, c.gen, claude.Message{
		Type:  "model",
		Model: "gemini-4-neon",
	})
	if err := rt.SetChatModel(chatID, "gemini-4-hydrogen"); err != nil {
		t.Fatalf("SetChatModel(busy): %v", err)
	}
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(while busy): %v", err)
	}
	if settings.Model != "gemini-4-hydrogen" || settings.ModelName != "Gemini 4 Neon" || !settings.ModelPending {
		t.Fatalf("while busy = %+v, want model=gemini-4-hydrogen model_name=Gemini 4 Neon pending=true", settings)
	}

	rt.finishTurn(c, claude.Message{Type: "turn_end"})
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(after turn_end): %v", err)
	}
	if settings.Model != "gemini-4-hydrogen" || settings.ModelName != "Gemini 4 Hydrogen" || settings.ModelPending {
		t.Fatalf("after turn_end = %+v, want model=gemini-4-hydrogen model_name=Gemini 4 Hydrogen pending=false", settings)
	}

	// Switching engines must also drop any leftover live model from the previous engine.
	rt.onMessage(c, c.gen, claude.Message{Type: "model", Model: "gemini-4-neon"})
	if err := rt.SetChatEngine(chatID, string(chatengine.Claude)); err != nil {
		t.Fatalf("SetChatEngine(claude): %v", err)
	}
	settings, err = rt.ChatSettings(chatID)
	if err != nil {
		t.Fatalf("ChatSettings(after engine switch): %v", err)
	}
	if settings.ModelName != "默认" {
		t.Fatalf("after engine switch ModelName = %q, want 默认", settings.ModelName)
	}
}
