package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func TestComposerChipNamesTheModelTheEngineRuns(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{
		Engine:         "pi",
		ModelsLoaded:   true,
		Models:         []remote.ChatSettingsChoice{{Value: "fixture/run", Name: "Run Model"}},
		EffectiveModel: "fixture/run",
		ModelName:      "Run Model",
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "the chat to take the host's settings", 10*time.Second, func() bool {
		var loaded bool
		f.ui.do(t, func() { loaded = f.app.chatByID(f.chatID).modelsLoaded })
		return loaded
	})

	var tt *ui.Tester
	var texts []string
	var hasRun, hasDefault bool
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, float32(1100), float32(720))
		tt.Frame()
		texts = tt.Texts()
		hasRun = tt.HasText("Run Model")
		hasDefault = tt.HasText("Default")
	})
	if !hasRun {
		t.Fatalf("the chip does not name the model the engine runs: %q", texts)
	}
	if hasDefault {
		t.Fatalf("a named model still reads as Default: %q", texts)
	}
}

func TestComposerChipKeepsDefaultWhenTheHostNamesNothing(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{
		Engine:       "pi",
		ModelsLoaded: true,
		Models:       []remote.ChatSettingsChoice{{Value: "fixture/run", Name: "Run Model"}},
		ModelName:    "默认",
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "the chat to take the host's settings", 10*time.Second, func() bool {
		var loaded bool
		f.ui.do(t, func() { loaded = f.app.chatByID(f.chatID).modelsLoaded })
		return loaded
	})

	var tt *ui.Tester
	var texts []string
	var hasDefault bool
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, float32(1100), float32(720))
		tt.Frame()
		texts = tt.Texts()
		hasDefault = tt.HasText("Default")
	})
	if !hasDefault {
		t.Fatalf("an unreported model = %q, want Default", texts)
	}
}

func TestNewChatNamesTheModelFromTheCatalogItsHostAlreadyReported(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{
		Engine:         "pi",
		ModelsLoaded:   true,
		Models:         []remote.ChatSettingsChoice{{Value: "fixture/plain", Name: "Plain"}, {Value: "fixture/run", Name: "Run Model"}},
		DefaultModel:   "fixture/run",
		EffectiveModel: "fixture/run",
		ModelName:      "Run Model",
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	waitFor(t, "the watched chat to take the host's catalog", 10*time.Second, func() bool {
		var loaded bool
		f.ui.do(t, func() { loaded = f.app.chatByID(f.chatID).modelsLoaded })
		return loaded
	})
	f.ui.do(t, func() {
		draft := &chatState{meta: Chat{ID: "draft001", Title: "New chat", Engine: "pi", HostID: f.app.chatByID(f.chatID).meta.HostID}}
		f.app.chats = append(f.app.chats, draft)
		f.app.activeChatID = draft.meta.ID
		f.app.chat = draft.items
		f.app.adoptEngineCatalog(draft)
	})

	var tt *ui.Tester
	var texts []string
	var hasRun bool
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, float32(1100), float32(720))
		tt.Frame()
		texts = tt.Texts()
		hasRun = tt.HasText("Run Model")
	})
	if !hasRun {
		t.Fatalf("a chat the host has not been asked about reads as Default: %q", texts)
	}
}
