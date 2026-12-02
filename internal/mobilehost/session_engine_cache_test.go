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
