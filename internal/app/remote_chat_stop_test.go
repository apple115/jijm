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

// TestRemoteChatComposerStopWakesWhenItsGateOpens is the guard for a stop
// control that went stale. Coming back to a running chat drops the watch's
// projection while the host list still says the turn runs, so the composer is
// drawn with the control disabled. The projection then lands with nothing
// else in the composer changing, and the control must become clickable on its
// own -- the person should not have to type a character to wake it.
func TestRemoteChatComposerStopWakesWhenItsGateOpens(t *testing.T) {
	a, c, l := remoteStatusFixture(t)
	l.state = remoteChatOnline
	running := true
	l.hostChats = map[string]remote.ChatSummary{
		c.meta.ID: {Status: "running", TurnRunning: &running},
	}

	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()
	if _, ok := tt.Find("stop"); !ok {
		t.Fatalf("a running remote chat has no stop control: %q", tt.Texts())
	}
	if stop, ok := tt.AccessNamed("stop"); !ok || !stop.Disabled {
		t.Fatalf("the stop control offers to interrupt before its projection landed: %+v", stop)
	}

	// The projection lands. Nothing else in the composer changes: no draft,
	// no attachment, no other chat.
	pushRemoteExec(t, l, 1, "running")
	a.publishUI()
	tt.Frame()
	stop, ok := tt.AccessNamed("stop")
	if !ok {
		t.Fatalf("the stop control vanished with its projection: %q", tt.Texts())
	}
	if stop.Disabled {
		t.Fatal("the stop control stayed disabled after its projection landed")
	}
}
