package hostcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/localstore"
)

// TestChatSettingsNamesTheCatalogDefaultBeforeATurn pins what the composer
// shows while a chat's model is still "default": the row the catalog marks as
// what the engine picks, not the word "默认". An explicit selection then wins
// over it.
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
	// A client keeps this row to name the model for a chat the host has no
	// row for yet, so it has to travel even while the selection is empty.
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

// TestCatalogDefaultOnlyCountsAnExplicitMark keeps the fallback honest: a
// catalog that never says which row it picks leaves the name unknown rather
// than presenting the first row as the running model.
func TestCatalogDefaultOnlyCountsAnExplicitMark(t *testing.T) {
	if _, ok := runtimeCatalogDefault([]engine.Model{{Value: "a"}, {Value: "b"}}); ok {
		t.Fatal("an unmarked catalog reported a default row")
	}
	if model, ok := runtimeCatalogDefault([]engine.Model{{Value: "a"}, {Value: "b", Default: true}}); !ok || model.Value != "b" {
		t.Fatalf("marked catalog default = %+v, %v; want b, true", model, ok)
	}

	// Claude's empty selection is the configured model, because that is the
	// value its Options send; a catalog chat with no mark stays empty.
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

// TestSubscribeChatDoesNotRetryAFailedProbe keeps opening a chat from paying
// for a catalog read the host already failed: the picker's retry is the one
// place that asks again, so a broken engine does not spawn a process on every
// open.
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

	// A bot chat never probes: its model comes from the bot's own snapshot.
	bot := createProjectChat(t, svc, "open-bot", "", core.ChatRoleBot)
	botChat := rt.chat(bot.ID)
	if err := rt.SubscribeChat(bot.ID); err != nil {
		t.Fatalf("SubscribeChat(bot): %v", err)
	}
	if botChat.modelProbe != nil {
		t.Fatal("a bot chat probed its engine on open")
	}
}

// TestOpeningAClaudeChatReadsItsCatalogWithoutAProcess covers the engine whose
// catalog costs nothing: Claude's list comes from its settings file, so a chat
// that is only opened already knows its display name. The configured model is
// the effective one even though the chat itself selected nothing.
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

// TestNewChatInheritsTheCatalogOneOpenAlreadyRead is the caching half: once
// any chat's engine answered, a chat created afterwards is born knowing its
// model, with no probe of its own.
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

// waitCatalog applies the runtime's posted work until the chat has a catalog.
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

// TestSubscribeChatAsksTheCatalogBeforeAnyTurn covers the open path: a fresh
// chat is probed once, on open, so its model is named before the first
// message starts an engine. The probe is a catalog read, not a session.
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
	if len(settings.Models) < 2 || !strings.HasPrefix(settings.Models[1].Value, "fixture/") {
		t.Fatalf("catalog after open = %+v, want the fixture model", settings.Models)
	}
	// The catalog names the row the engine would pick, so opening the chat is
	// already enough to say which model it runs.
	if settings.EffectiveModel == "" || settings.ModelName == "默认" {
		t.Fatalf("opened chat = effective:%q name:%q, want a named model", settings.EffectiveModel, settings.ModelName)
	}
	if settings.EffectiveModel != settings.Models[1].Value {
		t.Fatalf("effective model = %q, want the catalog's only model %q", settings.EffectiveModel, settings.Models[1].Value)
	}
}
