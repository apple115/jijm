package app

import (
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func pushRemoteSettings(t *testing.T, l *remoteChatLink, chatID string, settings remote.ChatSettings) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"chat_id": chatID, "settings": settings})
	if err != nil {
		t.Fatalf("marshal chat.settings: %v", err)
	}
	l.handleEvent(l.gen, remote.Event{Name: "chat.settings", Data: data})
}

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
		t.Fatalf("the pushed settings never reached the new chat: %q", texts)
	}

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
	var hasStale bool
	f.ui.do(t, func() {
		tt.Frame()
		texts = tt.Texts()
		hasStale = tt.HasText("Stale")
	})
	if hasStale {
		t.Fatalf("a settings event for another host was applied: %q", texts)
	}
}
