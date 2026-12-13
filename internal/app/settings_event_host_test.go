package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// pushRemoteSettings delivers one host settings projection through the link's
// event path, the way the host pushes it after it settled a catalog.
func pushRemoteSettings(t *testing.T, l *remoteChatLink, chatID string, settings remote.ChatSettings) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"chat_id": chatID, "settings": settings})
	if err != nil {
		t.Fatalf("marshal chat.settings: %v", err)
	}
	l.handleEvent(l.gen, remote.Event{Name: "chat.settings", Data: data})
}

// TestSettingsEventReachesAChatWithoutAHostID pins the host check that decides
// which pushed settings belong to the watched chat. A chat opened in this
// window carries no host id on its row while it belongs to the local host, and
// comparing that raw field dropped exactly the event that names the model a
// new chat runs: the chip stayed on "Default" until the next send materialized
// the row.
func TestSettingsEventReachesAChatWithoutAHostID(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{Engine: "pi", ModelsLoaded: false})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	var l *remoteChatLink
	var c *chatState
	f.ui.do(t, func() {
		c = f.app.chatByID(f.chatID)
		l = f.app.remoteChatLinkForHost(f.app.chatHostID(c))
		// A new local chat has no host id yet; the local host endpoint is what
		// resolves it.
		f.app.localHostEndpoint = &remote.LocalEndpoint{HostID: l.record.HostID}
		c.meta.HostID, c.meta.Host = "", ""
	})
	if l == nil {
		t.Fatal("the chat has no link to watch it")
	}

	f.ui.do(t, func() {
		pushRemoteSettings(t, l, f.chatID, remote.ChatSettings{
			Engine:         "pi",
			ModelsLoaded:   true,
			Models:         []remote.ChatSettingsChoice{{Value: "fixture/run", Name: "Run Model"}},
			EffectiveModel: "fixture/run",
			ModelName:      "Run Model",
		})
	})

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Run Model") {
		t.Fatalf("the pushed settings never reached the new chat: %q", tt.Texts())
	}

	// A projection for another host must still be refused.
	f.ui.do(t, func() {
		pushRemoteSettings(t, l, f.chatID, remote.ChatSettings{
			Engine:         "pi",
			ModelsLoaded:   true,
			Models:         []remote.ChatSettingsChoice{{Value: "fixture/other", Name: "Other Host"}},
			EffectiveModel: "fixture/other",
			ModelName:      "Other Host",
		})
		c.meta.HostID = "some-other-host"
		pushRemoteSettings(t, l, f.chatID, remote.ChatSettings{
			Engine:         "pi",
			ModelsLoaded:   true,
			Models:         []remote.ChatSettingsChoice{{Value: "fixture/stale", Name: "Stale"}},
			EffectiveModel: "fixture/stale",
			ModelName:      "Stale",
		})
	})
	tt.Frame()
	if tt.HasText("Stale") {
		t.Fatalf("a settings event for another host was applied: %q", tt.Texts())
	}
}
