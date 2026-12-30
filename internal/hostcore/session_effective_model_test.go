package hostcore

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/localstore"
)

func TestChatSettingsNamesTheCatalogDefaultBeforeATurn(t *testing.T) {
	dir := t.TempDir()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	meta := core.Chat{ID: "c-default-model", Title: "pi default", Engine: string(chatengine.Pi), Created: 1000, Updated: 1000}
	if err := svc.CreateChatRow(meta); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatalf("UpdateChatFields: %v", err)
	}

	rt := NewChatRuntime(SessionConfig{Engine: testEngineAdapter{},
		Docs:     svc,
		Settings: filepath.Join(dir, "settings.json"),
		Post:     func(fn func()) { fn() },
	})
	rt.ctx = t.Context()
	c := rt.chat(meta.ID)
	rt.onEvent(c, c.gen, engine.Event{Kind: engine.Models, Models: []engine.Model{
		{Value: "fixture/plain", DisplayName: "Plain"},
		{Value: "fixture/picked", DisplayName: "Picked", Default: true},
	}})

	settings, err := rt.ChatSettings(meta.ID)
	if err != nil {
		t.Fatalf("ChatSettings: %v", err)
	}
	if settings.Model != "" || settings.EffectiveModel != "fixture/picked" || settings.ModelName != "Picked" {
		t.Fatalf("default model = model:%q effective:%q name:%q, want empty / fixture/picked / Picked",
			settings.Model, settings.EffectiveModel, settings.ModelName)
	}

	if settings.DefaultModel != "fixture/picked" {
		t.Fatalf("default model row = %q, want fixture/picked", settings.DefaultModel)
	}

	if err := rt.SetChatModel(meta.ID, "fixture/plain"); err != nil {
		t.Fatalf("SetChatModel: %v", err)
	}
	settings, err = rt.ChatSettings(meta.ID)
	if err != nil {
		t.Fatalf("ChatSettings(after selection): %v", err)
	}
	if settings.EffectiveModel != "fixture/plain" || settings.ModelName != "Plain" {
		t.Fatalf("after selection = effective:%q name:%q, want fixture/plain / Plain", settings.EffectiveModel, settings.ModelName)
	}
}

func TestCatalogDefaultOnlyCountsAnExplicitMark(t *testing.T) {
	if _, ok := runtimeCatalogDefault([]engine.Model{{Value: "a"}, {Value: "b"}}); ok {
		t.Fatal("an unmarked catalog reported a default row")
	}
	if model, ok := runtimeCatalogDefault([]engine.Model{{Value: "a"}, {Value: "b", Default: true}}); !ok || model.Value != "b" {
		t.Fatalf("marked catalog default = %+v, %v; want b, true", model, ok)
	}

	claude := &runtimeSession{meta: core.Chat{ID: "c-claude"}}
	rt := &ChatRuntime{cfg: SessionConfig{Engine: testEngineAdapter{}, Model: "sonnet"}}
	if got := rt.runtimeEffectiveModel(claude); got != "sonnet" {
		t.Fatalf("Claude effective model = %q, want sonnet", got)
	}
	catalog := &runtimeSession{meta: core.Chat{ID: "c-pi", Engine: string(chatengine.Pi)}}
	if got := rt.runtimeEffectiveModel(catalog); got != "" {
		t.Fatalf("catalog effective model with no mark = %q, want empty", got)
	}
}

func TestSubscribeChatDoesNotRetryAFailedProbe(t *testing.T) {
	dir := t.TempDir()
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "open-broken")
	meta.Engine = string(chatengine.Pi)
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatal(err)
	}
	rt := NewChatRuntime(SessionConfig{Engine: testEngineAdapter{}, Docs: svc, Settings: filepath.Join(dir, "settings.json"), Post: func(fn func()) { fn() }})
	rt.ctx = t.Context()

	c := rt.chat(meta.ID)
	c.modelsErr = "catalog read failed"
	if err := rt.SubscribeChat(meta.ID); err != nil {
		t.Fatalf("SubscribeChat: %v", err)
	}
	if c.modelProbe != nil {
		t.Fatal("a chat whose catalog read already failed started another probe")
	}

	bot := createProjectChat(t, svc, "open-bot", "", core.ChatRoleBot)
	botChat := rt.chat(bot.ID)
	if err := rt.SubscribeChat(bot.ID); err != nil {
		t.Fatalf("SubscribeChat(bot): %v", err)
	}
	if botChat.modelProbe == nil {
		t.Fatal("a bot chat did not discover its engine models on open")
	}
}

func TestOpeningAClaudeChatReadsItsCatalogWithoutAProcess(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "open-claude")
	posted := make(chan func(), 4)
	rt := NewChatRuntime(SessionConfig{Engine: testEngineAdapter{}, Context: t.Context(), Docs: svc, Model: "opus", Settings: filepath.Join(dir, "settings.json"), Post: func(f func()) { posted <- f }})

	if err := rt.SubscribeChat(meta.ID); err != nil {
		t.Fatalf("SubscribeChat: %v", err)
	}
	deadline := time.After(10 * time.Second)
	for {
		settings, err := rt.ChatSettings(meta.ID)
		if err != nil {
			t.Fatalf("ChatSettings: %v", err)
		}
		if settings.ModelsLoaded {
			if settings.EffectiveModel != "opus" || settings.ModelName != "Opus" {
				t.Fatalf("opened Claude chat = effective:%q name:%q, want opus / Opus", settings.EffectiveModel, settings.ModelName)
			}
			if len(settings.Models) < 4 {
				t.Fatalf("Claude catalog after open = %+v, want the alias rows", settings.Models)
			}
			return
		}
		select {
		case apply := <-posted:
			apply()
		case <-deadline:
			t.Fatal("opening the chat never read its catalog")
		}
	}
}

func TestNewChatInheritsTheCatalogOneOpenAlreadyRead(t *testing.T) {
	if _, err := chatengine.Find(chatengine.Pi); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	config := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:1","apiKey":"fixture","models":[{"id":"show"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "cache-source")
	meta.Engine = string(chatengine.Pi)
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 8)
	rt := NewChatRuntime(SessionConfig{Engine: testEngineAdapter{}, Context: t.Context(), Docs: svc, Cwd: dir, Settings: filepath.Join(dir, "settings.json"), Post: func(f func()) { posted <- f }})
	if err := rt.SubscribeChat(meta.ID); err != nil {
		t.Fatalf("SubscribeChat: %v", err)
	}
	waitCatalog(t, rt, meta.ID, posted)

	fresh, err := rt.createChat("", "", "born knowing", "", nil)
	if err != nil {
		t.Fatalf("createChat: %v", err)
	}
	settings, err := rt.ChatSettings(fresh)
	if err != nil {
		t.Fatalf("ChatSettings(new): %v", err)
	}
	if !settings.ModelsLoaded || settings.EffectiveModel == "" || settings.ModelName == "默认" {
		t.Fatalf("a chat created after one probe = %+v, want the catalog's model already named", settings)
	}
	if probe := rt.chat(fresh).modelProbe; probe != nil {
		t.Fatal("a chat created from the cache started a probe of its own")
	}
}

func waitCatalog(t *testing.T, rt *ChatRuntime, chatID string, posted <-chan func()) {
	t.Helper()
	deadline := time.After(15 * time.Second)
	for {
		settings, err := rt.ChatSettings(chatID)
		if err != nil {
			t.Fatalf("ChatSettings: %v", err)
		}
		if settings.ModelsLoaded {
			return
		}
		select {
		case apply := <-posted:
			apply()
		case <-deadline:
			t.Fatal("the chat never read its catalog")
		}
	}
}

func TestSubscribeChatAsksTheCatalogBeforeAnyTurn(t *testing.T) {
	if _, err := chatengine.Find(chatengine.Pi); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	config := `{"providers":{"fixture":{"api":"openai-completions","baseUrl":"http://127.0.0.1:1","apiKey":"fixture","models":[{"id":"show"}]}}}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "open-pi")
	meta.Engine = string(chatengine.Pi)
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatal(err)
	}
	posted := make(chan func(), 4)
	rt := NewChatRuntime(SessionConfig{Engine: testEngineAdapter{}, Context: t.Context(), Docs: svc, Cwd: dir, Settings: filepath.Join(dir, "settings.json"), Post: func(f func()) { posted <- f }})

	if err := rt.SubscribeChat(meta.ID); err != nil {
		t.Fatalf("SubscribeChat: %v", err)
	}
	waitCatalog(t, rt, meta.ID, posted)
	settings, err := rt.ChatSettings(meta.ID)
	if err != nil {
		t.Fatalf("ChatSettings: %v", err)
	}
	fixture := false
	for _, m := range settings.Models {
		if m.Value == "fixture/show" {
			fixture = true
			break
		}
	}
	if !fixture {
		t.Fatalf("catalog after open = %+v, want the fixture model", settings.Models)
	}

	if settings.EffectiveModel == "" || settings.ModelName == "默认" {
		t.Fatalf("opened chat = effective:%q name:%q, want a named model", settings.EffectiveModel, settings.ModelName)
	}
	named := false
	for _, m := range settings.Models[1:] {
		if m.Value == settings.EffectiveModel {
			named = true
			break
		}
	}
	if !named {
		t.Fatalf("effective model %q is not in the catalog %+v", settings.EffectiveModel, settings.Models)
	}
}
