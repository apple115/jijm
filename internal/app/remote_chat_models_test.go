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

	var loaded bool
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		loaded = c.modelsLoaded
	})
	if loaded {
		t.Fatalf("fresh remote chat = modelsLoaded %v, want lazy discovery", loaded)
	}

	var tt *ui.Tester
	var clickErr error
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, float32(1100), float32(720))
		tt.Frame()
		clickErr = tt.Click("chat model")
	})
	if clickErr != nil {
		t.Fatalf("opening the model palette: %v", clickErr)
	}
	waitFor(t, "the host to be asked for its models", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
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
		var ok bool
		f.ui.do(t, func() {
			tt.Frame()
			ok = tt.HasText("Sonnet 4.5") && tt.HasText("Opus 4.5")
		})
		return ok
	})
}

func (b *remoteHostTestBackend) RefreshChatModels(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.chatSettings.Engine == "" {
		return remote.ErrUnsupported
	}
	b.chatSettings.Models = []remote.ChatSettingsChoice{{Value: "fixture/new", Name: "New model"}}
	return nil
}

func TestPaletteRefreshesCachedModelsOnReopen(t *testing.T) {
	for _, id := range []string{"claude", "codex", "agy", "pi"} {
		t.Run(id, func(t *testing.T) { checkModelPaletteRefresh(t, id) })
	}
}

func checkModelPaletteRefresh(t *testing.T, id string) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{Engine: id, ModelsLoaded: true,
		Models: []remote.ChatSettingsChoice{{Value: "fixture/old", Name: "Old model"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "cached models", 3*time.Second, func() bool {
		var ready bool
		f.ui.do(t, func() { ready = f.app.active().modelsLoaded })
		return ready
	})
	var tt *ui.Tester
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, 1100, 720)
		tt.Frame()
	})
	var clickErr error
	f.ui.do(t, func() { clickErr = tt.Click("chat model") })
	if clickErr != nil {
		t.Fatal(clickErr)
	}
	var cached bool
	f.ui.do(t, func() {
		tt.Frame()
		cached = tt.HasText("Old model")
	})
	if !cached {
		t.Fatal("cached choice disappeared while loading")
	}
	waitFor(t, "updated models", 3*time.Second, func() bool {
		f.server.Publish()
		var ok bool
		f.ui.do(t, func() {
			tt.Frame()
			ok = tt.HasText("New model") && !tt.HasText("Old model")
		})
		return ok
	})
}

func TestPiPaletteKeepsHighlightedModelAcrossRefresh(t *testing.T) {
	a := New("")
	c := &chatState{}
	a.applyChatSettingsProjection(c, remote.ChatSettings{Engine: "pi", ModelsLoaded: true,
		Models: []remote.ChatSettingsChoice{{Value: "a"}, {Value: "b"}},
	})
	c.composer.modelOpen = true
	c.composer.modelCursor = 2
	a.applyChatSettingsProjection(c, remote.ChatSettings{Engine: "pi", ModelsLoaded: true,
		Models: []remote.ChatSettingsChoice{{Value: "b"}},
	})
	if c.composer.modelCursor != 1 {
		t.Fatalf("highlight moved off b to row %d", c.composer.modelCursor)
	}
	a.applyChatSettingsProjection(c, remote.ChatSettings{Engine: "pi", ModelsLoaded: true})
	if c.composer.modelCursor != 0 {
		t.Fatal("removing the highlighted model left an invalid row")
	}
}

func TestRemoteChatModelPaletteShowsFailureAndRetries(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Error: "sidecar 启动失败", Revision: 2,
	})

	var tt *ui.Tester
	f.ui.do(t, func() {
		tt = ui.NewTester(f.app.View, float32(1100), float32(720))
		tt.Frame()
	})
	var clickErr error
	f.ui.do(t, func() { clickErr = tt.Click("chat model") })
	if clickErr != nil {
		t.Fatalf("opening the model palette: %v", clickErr)
	}
	waitFor(t, "the palette to report the host's failure", 10*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() {
			tt.Frame()
			ok = tt.HasText("sidecar 启动失败")
		})
		return ok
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
	f.ui.do(t, func() { clickErr = tt.Click("retry models") })
	if clickErr != nil {
		t.Fatalf("clicking the model retry: %v", clickErr)
	}
	waitFor(t, "the retry to ask the host again", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
	f.server.Publish()
	waitFor(t, "the palette to list models after the retry", 10*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() {
			tt.Frame()
			ok = tt.HasText("Sonnet 4.5")
		})
		return ok
	})
}
