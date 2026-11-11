package app

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// remoteCallRecorder stands in for a live link's Call, recording the panel
// requests a test asserts on.
type remoteCallRecorder struct {
	mu    sync.Mutex
	calls []remoteCallRecord
}

type remoteCallRecord struct {
	method string
	params any
}

func (r *remoteCallRecorder) call(method string, params, _ any) error {
	r.mu.Lock()
	r.calls = append(r.calls, remoteCallRecord{method: method, params: params})
	r.mu.Unlock()
	return nil
}

func (r *remoteCallRecorder) methods() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.calls))
	for _, call := range r.calls {
		out = append(out, call.method)
	}
	return out
}

func (r *remoteCallRecorder) find(method string) (remoteCallRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, call := range r.calls {
		if call.method == method {
			return call, true
		}
	}
	return remoteCallRecord{}, false
}

func terminalEventData(t *testing.T, runID, text string) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{"run_id": runID, "text": text, "complete": true, "at_ms": 1})
	if err != nil {
		t.Fatalf("marshal terminal event: %v", err)
	}
	return data
}

// waitRemoteRun waits until the host's chat projection names runID. The
// link can read online a moment before its snapshot arrives, and the panel's
// next frame is what starts the watch then.
func (f *remotePanelTestFixture) waitRemoteRun(runID string) {
	f.t.Helper()
	waitFor(f.t, "the host's run "+runID, 10*time.Second, func() bool {
		var got string
		f.ui.do(f.t, func() {
			if l := f.app.remoteChatLink(); l != nil {
				got = l.latestRunID()
			}
		})
		return got == runID
	})
}

// remoteTerminalOpen opens the Terminal tab on the fixture's chat.
func (f *remotePanelTestFixture) openRemoteTerminal() {
	f.t.Helper()
	f.ui.do(f.t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorTerminal
		f.app.syncTerminalPanel()
	})
}

// waitRemoteTerminalText waits for the Terminal tab's remote projection.
func (f *remotePanelTestFixture) waitRemoteTerminalText(want string) {
	f.t.Helper()
	waitFor(f.t, "the remote terminal text "+want, 10*time.Second, func() bool {
		var text string
		f.ui.do(f.t, func() { text = f.app.terminal.remote.text })
		return text == want
	})
}

// TestRemoteTerminalWatchesNewestRunAndFollowsPush is the live contract:
// opening the Terminal tab on an online remote chat watches the newest run,
// and the host's pushed plain text replaces the panel's screen.
func TestRemoteTerminalWatchesNewestRunAndFollowsPush(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	link := f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)

	f.openRemoteTerminal()
	waitFor(t, "terminal.watch", 10*time.Second, func() bool {
		return len(f.backend.watchedRuns()) == 1
	})
	if got := f.backend.watchedRuns()[0]; got != runID {
		t.Fatalf("terminal.watch run = %q, want %q", got, runID)
	}

	f.server.Publish()
	f.waitRemoteTerminalText("boot")

	// A push for another run is not this panel's screen. A publish tick may
	// ask the host for the watched run's text, so the count is the baseline.
	watches := len(f.backend.watchedRuns())
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "terminal", Data: terminalEventData(t, "other-run", "wrong screen"),
		})
	})
	for _, got := range f.backend.watchedRuns()[watches:] {
		if got != runID {
			t.Fatalf("an event for another run re-watched %q", got)
		}
	}
	var text string
	f.ui.do(t, func() { text = f.app.terminal.remote.text })
	if text != "boot" {
		t.Fatalf("the panel took another run's screen: %q", text)
	}
}

// TestRemoteTerminalTypingSendsNamedKeys covers the keyboard: the panel only
// sends the protocol's named keys, and raw text never reaches a run.
func TestRemoteTerminalTypingSendsNamedKeys(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	link := f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	recorder := &remoteCallRecorder{}
	f.ui.do(t, func() { f.app.terminal.remote.call = recorder.call })

	f.openRemoteTerminal()
	waitFor(t, "the remote watch reply", 10*time.Second, func() bool {
		var watching bool
		f.ui.do(t, func() { watching = f.app.terminal.remote.watching })
		return watching
	})
	waitFor(t, "the terminal watch call", 10*time.Second, func() bool {
		_, ok := recorder.find("terminal.watch")
		return ok
	})
	// The recorder stands in for the link, so the host's push arrives the way
	// a live one does: through the link's fan-out.
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "terminal", Data: terminalEventData(t, runID, "boot"),
		})
	})
	f.waitRemoteTerminalText("boot")

	tt := ui.NewTester(func(c *ui.Context) { f.app.terminalPanelView(c) }, 900, 600)
	tt.Frame()
	if !tt.Focused("remote terminal") {
		t.Fatal("the remote terminal did not take the keyboard")
	}
	tt.Key(0, ui.KeyEnter)
	waitFor(t, "terminal.keys", 10*time.Second, func() bool {
		_, ok := recorder.find("terminal.keys")
		return ok
	})
	call, _ := recorder.find("terminal.keys")
	params, _ := call.params.(map[string]any)
	keys, _ := params["keys"].([]string)
	if params["run_id"] != runID || len(keys) != 1 || keys[0] != "enter" {
		t.Fatalf("terminal.keys = %+v, want the run and enter", params)
	}
	// Printable text is not expressible on a run terminal.
	tt.Type("ls")
	time.Sleep(100 * time.Millisecond)
	if got := len(recorder.methods()); got != 2 {
		t.Fatalf("raw text produced key calls: %v", recorder.methods())
	}
}

// TestRemoteTerminalUnwatchOnTabCloseAndChatSwitch: leaving the tab sends
// terminal.unwatch and the panel stops applying the old run's events.
func TestRemoteTerminalUnwatchOnTabCloseAndChatSwitch(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	const localID = "abcdef99"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	link := f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	recorder := &remoteCallRecorder{}
	f.ui.do(t, func() { f.app.terminal.remote.call = recorder.call })

	f.openRemoteTerminal()
	waitFor(t, "the remote watch", 10*time.Second, func() bool {
		var watching bool
		f.ui.do(t, func() { watching = f.app.terminal.remote.watching })
		return watching
	})

	// The host pushes while the tab is open.
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "terminal", Data: terminalEventData(t, runID, "live screen"),
		})
	})
	f.waitRemoteTerminalText("live screen")

	// Leaving the Terminal tab unwatches.
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.syncRemoteLivePanels()
	})
	waitFor(t, "terminal.unwatch", 10*time.Second, func() bool {
		_, ok := recorder.find("terminal.unwatch")
		return ok
	})

	// A late event from the old run no longer reaches the panel.
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "terminal", Data: terminalEventData(t, runID, "late screen"),
		})
	})
	var text string
	f.ui.do(t, func() { text = f.app.terminal.remote.text })
	if text != "live screen" {
		t.Fatalf("a late event changed the panel after unwatch: %q", text)
	}

	// A chat switch closes the link as well.
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{ID: localID, Title: "local"}})
		f.app.inspector.tab = inspectorTerminal
		f.app.git.open = true
		f.app.selectChat(localID)
	})
	waitFor(t, "the link to close on a chat switch", 10*time.Second, func() bool {
		var l *remoteChatLink
		f.ui.do(t, func() { l = f.app.remoteChatLink() })
		return l == nil
	})
}

// TestRemoteTerminalOfflineStopsWatching: a lost host stops the watch, no
// new one is issued, and the panel shows the host-unavailable state instead
// of presenting the last screen as live.
func TestRemoteTerminalOfflineStopsWatching(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	f.openRemoteTerminal()
	waitFor(t, "terminal.watch", 10*time.Second, func() bool {
		return len(f.backend.watchedRuns()) == 1
	})
	f.server.Publish()
	f.waitRemoteTerminalText("boot")
	watches := len(f.backend.watchedRuns())

	f.server.Stop()
	waitFor(t, "the link to read offline", 10*time.Second, func() bool {
		var state remoteChatState
		f.ui.do(t, func() {
			if l := f.app.remoteChatLink(); l != nil {
				state = l.State()
			}
		})
		return state == remoteChatOffline
	})
	f.ui.do(t, func() { f.app.syncRemoteLivePanels() })
	if got := len(f.backend.watchedRuns()); got != watches {
		t.Fatalf("offline issued %d more watches", got-watches)
	}
	var live, watching bool
	f.ui.do(t, func() {
		live = f.app.terminal.remote.live
		watching = f.app.terminal.remote.watching
	})
	if live || watching {
		t.Fatalf("offline terminal live=%v watching=%v, want neither", live, watching)
	}

	tt := ui.NewTester(func(c *ui.Context) { f.app.terminalPanelView(c) }, 900, 600)
	if !tt.HasText("studio 离线") && !tt.HasText("host 离线") {
		t.Fatalf("the offline panel does not name the unavailable host: %v", tt.Texts())
	}
	if tt.HasText("boot") {
		t.Fatal("the offline panel presents the last screen as live")
	}
}
