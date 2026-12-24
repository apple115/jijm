package app

import (
	"testing"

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

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Run Model") {
		t.Fatalf("the chip does not name the model the engine runs: %q", tt.Texts())
	}
	if tt.HasText("Default") {
		t.Fatalf("a named model still reads as Default: %q", tt.Texts())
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

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Default") {
		t.Fatalf("an unreported model = %q, want Default", tt.Texts())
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

	f.ui.do(t, func() {
		if !f.app.chatByID(f.chatID).modelsLoaded {
			t.Fatal("the watched chat never took the host's catalog")
		}
		draft := &chatState{meta: Chat{ID: "draft001", Title: "New chat", Engine: "pi", HostID: f.app.chatByID(f.chatID).meta.HostID}}
		f.app.chats = append(f.app.chats, draft)
		f.app.activeChatID = draft.meta.ID
		f.app.chat = draft.items
		f.app.adoptEngineCatalog(draft)
	})

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Run Model") {
		t.Fatalf("a chat the host has not been asked about reads as Default: %q", tt.Texts())
	}
}
