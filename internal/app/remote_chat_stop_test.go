package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func TestRemoteChatComposerStopsAHostTurnWithoutRowExec(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{{
			ID: "5555555555555555", Kind: "user", Text: "run it",
		}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	f.backend.setSnapshot(remote.Snapshot{
		Chats: []remote.ChatSummary{{ID: f.chatID, Status: "running"}},
	})
	f.server.Publish()
	waitFor(t, "the host chat list to report the running chat", 10*time.Second, func() bool {
		var working bool
		f.ui.do(t, func() {
			l := f.app.remoteChatLink()
			if l == nil || !l.projected() {
				return
			}
			working = f.app.remoteChatWorking(f.app.chatByID(f.chatID))
		})
		return working
	})

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("stop"); !ok {
		t.Fatalf("a host turn without a row exec state has no stop control: %q", tt.Texts())
	}
	if err := tt.Click("stop"); err != nil {
		t.Fatalf("clicking the stop control: %v", err)
	}
	waitFor(t, "the host to receive chat.interrupt", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
}
