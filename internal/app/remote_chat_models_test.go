package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func TestRemoteChatModelPaletteOpenWarmsHostModels(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	var loaded, orchLocal bool
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		loaded, orchLocal = c.modelsLoaded, c.orch != nil || c.orchStarting
	})
	if loaded || orchLocal {
		t.Fatalf("fresh remote chat = modelsLoaded %v, local orchestrator %v", loaded, orchLocal)
	}

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatalf("opening the model palette: %v", err)
	}
	waitFor(t, "the host to be asked for its models", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		if c.orch != nil || c.orchStarting {
			t.Error("opening a remote model palette started a local orchestrator")
		}
	})

	f.backend.setChatSettings(remote.ChatSettings{
		ModelsLoaded: true,
		Models: []remote.ChatSettingsChoice{
			{Name: "默认"},
			{Value: "sonnet", Name: "Sonnet 4.5"},
			{Value: "opus-wire", Name: "Opus 4.5"},
		},
	})
	f.server.Publish()
	waitFor(t, "the host's models to reach the chat", 10*time.Second, func() bool {
		var loaded bool
		f.ui.do(t, func() { loaded = f.app.chatByID(f.chatID).modelsLoaded })
		return loaded
	})
	waitFor(t, "the palette to list the host's models", 10*time.Second, func() bool {
		tt.Frame()
		return tt.HasText("Sonnet 4.5") && tt.HasText("Opus 4.5")
	})
}

func TestRemoteChatModelPaletteShowsFailureAndRetries(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Error: "sidecar 启动失败", Revision: 2,
	})

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if err := tt.Click("chat model"); err != nil {
		t.Fatalf("opening the model palette: %v", err)
	}
	waitFor(t, "the palette to report the host's failure", 10*time.Second, func() bool {
		tt.Frame()
		return tt.HasText("sidecar 启动失败")
	})

	if calls := f.backend.commandRefreshCalls(); len(calls) != 0 {
		t.Fatalf("opening the palette refreshed a cached failure: %v", calls)
	}
	f.backend.setChatSettings(remote.ChatSettings{
		ModelsLoaded: true,
		Models:       []remote.ChatSettingsChoice{{Value: "sonnet", Name: "Sonnet 4.5"}},
	})
	f.backend.onCommandsRefresh = func(chatID string) {
		f.backend.setChatCommands(chatID, remote.ChatCommandsResult{
			Commands: []remote.ChatCommand{{Name: "compact", Description: "Compact"}},
			Loaded:   true,
			Revision: 3,
		})
	}
	if err := tt.Click("retry models"); err != nil {
		t.Fatalf("clicking the model retry: %v", err)
	}
	waitFor(t, "the retry to ask the host again", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
	f.server.Publish()
	waitFor(t, "the palette to list models after the retry", 10*time.Second, func() bool {
		tt.Frame()
		return tt.HasText("Sonnet 4.5")
	})
}
