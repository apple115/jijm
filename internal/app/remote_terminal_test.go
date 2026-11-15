package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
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

// TestRemoteTerminalDropsOldRunOnSameHostChatSwitch covers a switch between
// two chats on one host: the previous run's watch ends before the new chat
// has a projection, and the panel follows the new run once it arrives.
func TestRemoteTerminalDropsOldRunOnSameHostChatSwitch(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runA = "0123456789abcdef"
	const runB = "fedcba9876543210"
	const chatB = "abcdef55"
	f.backend.setRun(remote.RunSummary{ID: runA, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot a"})
	f.online(runChatSnapshot(runA, "run it"))
	f.waitRemoteRun(runA)
	f.openRemoteTerminal()
	waitFor(t, "the first run's watch", 10*time.Second, func() bool {
		return len(f.backend.watchedRuns()) == 1 && f.backend.watchedRuns()[0] == runA
	})

	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: chatB, Title: "second", ProjectID: remotePanelProjectID,
			HostID: f.hostID, Host: "studio",
		}, panel: chatPanelState{open: true, tab: inspectorTerminal, remembered: true}})
		f.backend.setChatSnapshotFor(chatB, remote.ChatSnapshot{
			Version: 1,
			Items: []remote.ChatItem{
				{ID: "1111111111111111", Kind: "user", Text: "second"},
				{ID: "run:" + runB, Kind: "run", RunID: runB},
			},
		})
		f.backend.setRun(remote.RunSummary{ID: runB, Terminal: "studio/t8", State: "live"},
			remote.TerminalText{Address: "studio/t8", Text: "boot b"})

		f.app.selectChat(chatB)
		if st := &f.app.terminal.remote; st.started || st.runID != "" {
			t.Fatalf("the previous run stayed watched across the switch: started=%v run=%q",
				st.started, st.runID)
		}
	})

	f.waitRemoteRun(runB)
	f.ui.do(t, func() { f.app.syncRemoteLivePanels() })
	waitFor(t, "the second run's watch", 10*time.Second, func() bool {
		runs := f.backend.watchedRuns()
		return len(runs) == 2 && runs[1] == runB
	})
}

// remotePanelQueueGate blocks every queued request until it is released, so a
// test can inspect what the queue holds while one request is in flight.
type remotePanelQueueGate struct {
	mu      sync.Mutex
	started chan string
	release chan struct{}
	order   []string
}

func newRemotePanelQueueGate() *remotePanelQueueGate {
	return &remotePanelQueueGate{started: make(chan string, 64), release: make(chan struct{})}
}

func (g *remotePanelQueueGate) enter(method string) {
	g.mu.Lock()
	g.order = append(g.order, method)
	g.mu.Unlock()
	select {
	case g.started <- method:
	default:
	}
	<-g.release
}

func (g *remotePanelQueueGate) waitStarted(t *testing.T, method string) {
	t.Helper()
	select {
	case got := <-g.started:
		if got != method {
			t.Fatalf("the queue started %q, want %q", got, method)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the queue never started %q", method)
	}
}

func (g *remotePanelQueueGate) calls() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.order...)
}

// TestRemotePanelQueueCoalescesHeldKeys is the hold contract: while one
// request is in flight, held arrow keys join one queued batch instead of one
// request per repeat, the batch keeps press order, and it never exceeds the
// host's per-request key bound.
func TestRemotePanelQueueCoalescesHeldKeys(t *testing.T) {
	q := &remotePanelQueue{}
	gate := newRemotePanelQueueGate()
	q.push(func() { gate.enter("terminal.watch") })
	gate.waitStarted(t, "terminal.watch")

	var mu sync.Mutex
	var batches [][]string
	pushKey := func(key string) {
		q.pushKeys("terminal.keys", key, func(keys []string) {
			mu.Lock()
			batches = append(batches, append([]string(nil), keys...))
			mu.Unlock()
			gate.enter("terminal.keys")
		})
	}
	for i := 0; i < remotePanelKeysMax+12; i++ {
		pushKey(fmt.Sprintf("k%d", i))
	}
	if got := q.pending(); got > 1 {
		t.Fatalf("%d held presses left %d queued requests, want one coalesced batch", remotePanelKeysMax+12, got)
	}
	// A long hold keeps coalescing: depth must not grow with the repeats.
	for i := 0; i < 500; i++ {
		pushKey("up")
	}
	if got := q.pending(); got > 1 {
		t.Fatalf("a long hold left %d queued requests, want one coalesced batch", got)
	}

	close(gate.release)
	waitFor(t, "the coalesced batch to drain", 5*time.Second, func() bool { return q.idle() })
	mu.Lock()
	got := append([][]string(nil), batches...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("held keys produced %d terminal.keys calls, want one: %v", len(got), got)
	}
	if len(got[0]) != remotePanelKeysMax {
		t.Fatalf("the coalesced batch has %d keys, want %d", len(got[0]), remotePanelKeysMax)
	}
	for i, key := range got[0] {
		if want := fmt.Sprintf("k%d", i); key != want {
			t.Fatalf("batch key %d = %q, want %q (press order)", i, key, want)
		}
	}
}

// TestRemotePanelQueueKeepsKeyBatchesInOrder: coalescing never moves a key
// batch past a request queued before it. One batch is already queued, a
// non-key request follows, then another batch: the two batches stay apart and
// the non-key request stays between them.
func TestRemotePanelQueueKeepsKeyBatchesInOrder(t *testing.T) {
	q := &remotePanelQueue{}
	gate := newRemotePanelQueueGate()
	q.push(func() { gate.enter("terminal.watch") })
	gate.waitStarted(t, "terminal.watch")

	sendKeys := func(keys []string) { gate.enter("terminal.keys:" + strings.Join(keys, ",")) }
	q.pushKeys("terminal.keys", "a", sendKeys)
	q.pushKeys("terminal.keys", "b", sendKeys)
	q.push(func() { gate.enter("shell.input") })
	q.pushKeys("terminal.keys", "c", sendKeys)
	q.pushKeys("terminal.keys", "d", sendKeys)

	close(gate.release)
	waitFor(t, "the ordered requests to drain", 5*time.Second, func() bool { return q.idle() })
	want := []string{"terminal.watch", "terminal.keys:a,b", "shell.input", "terminal.keys:c,d"}
	got := gate.calls()
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("queue order = %v, want %v", got, want)
	}
}

// TestRemotePanelQueueBoundsPendingRequests bounds the backlog: a slow link
// and a flood of non-key requests must not grow the queue without limit, and
// a dropped request is reported to its caller.
func TestRemotePanelQueueBoundsPendingRequests(t *testing.T) {
	q := &remotePanelQueue{}
	gate := newRemotePanelQueueGate()
	q.push(func() { gate.enter("terminal.watch") })
	gate.waitStarted(t, "terminal.watch")

	var drops atomic.Int64
	const flood = remotePanelQueueMax * 3
	for i := 0; i < flood; i++ {
		q.pushDropping(func() { gate.enter("opaque") }, func() { drops.Add(1) })
	}
	if got := q.pending(); got > remotePanelQueueMax {
		t.Fatalf("the queue holds %d requests, want at most %d", got, remotePanelQueueMax)
	}
	if drops.Load() == 0 {
		t.Fatal("a full queue dropped requests without reporting the drop")
	}

	close(gate.release)
	waitFor(t, "the bounded queue to drain", 5*time.Second, func() bool { return q.idle() })
	if got, want := int64(len(gate.calls()))+drops.Load(), int64(flood+1); got != want {
		t.Fatalf("sent %d + dropped %d = %d, want every request accounted (%d)",
			len(gate.calls()), drops.Load(), got, want)
	}
}

// TestRemoteTerminalUnwatchesWatchInFlight: leaving the tab before the watch
// reply arrives still tells the host to unwatch, and the late reply cannot
// re-arm the watch or let a pushed screen through.
func TestRemoteTerminalUnwatchesWatchInFlight(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	link := f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)

	caller := newRemotePanelBlockingCaller("terminal.watch")
	f.ui.do(t, func() { f.app.terminal.remote.call = caller.call })
	f.openRemoteTerminal()
	caller.waitStarted(t, "terminal.watch")

	// Leave the tab while the host has not answered the watch yet.
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.syncRemoteLivePanels()
	})
	close(caller.release)
	waitFor(t, "terminal.unwatch for the in-flight watch", 10*time.Second, func() bool {
		return caller.sent("terminal.unwatch")
	})

	// The late reply belongs to a stopped generation: it must not re-arm it.
	waitFor(t, "the stopped terminal projection", 10*time.Second, func() bool {
		var started, watching bool
		f.ui.do(t, func() {
			started = f.app.terminal.remote.started
			watching = f.app.terminal.remote.watching
		})
		return !started && !watching
	})
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "terminal", Data: terminalEventData(t, runID, "late screen"),
		})
	})
	time.Sleep(50 * time.Millisecond)
	var text string
	f.ui.do(t, func() { text = f.app.terminal.remote.text })
	if text != "" {
		t.Fatalf("a stopped terminal applied a late push: %q", text)
	}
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

// remoteTerminalTabTree draws the Terminal tab alone on the fixture's UI
// loop, as the inspector column builds it.
func (f *remotePanelTestFixture) remoteTerminalTabTree() *ui.Tester {
	f.t.Helper()
	var tt *ui.Tester
	f.ui.do(f.t, func() {
		tt = ui.NewTester(func(c *ui.Context) { f.app.remoteTerminalPanelView(c) }, 900, 700)
	})
	return tt
}

// TestRemoteTerminalTabFallsBackToTheHostShell: a remote chat with no run
// still gets a usable Terminal tab. It attaches the host's personal shell,
// draws it as a real terminal, takes the keyboard and writes the typed bytes
// to the host's pty, with no local shell and no run watch.
func TestRemoteTerminalTabFallsBackToTheHostShell(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()
	f.openRemoteTerminal()

	tt := f.remoteTerminalTabTree()
	f.ui.do(t, tt.Frame)
	f.waitRemoteShellLive()
	f.backend.vtFeed("$ ")
	f.waitRemoteShellVT(tt, "the host shell's terminal in the tab", func() bool {
		vt := f.app.shell.remote.vt
		return vt != nil && vt.term != nil
	})
	f.ui.do(t, tt.Frame)
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatalf("the terminal tab does not draw the host shell: %v", tt.Texts())
	}
	if got := len(f.backend.watchedRuns()); got != 0 {
		t.Fatalf("the chat has no run but the tab watched %d", got)
	}

	f.shellType(tt, "ls")
	waitFor(t, "the typed text at the host's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.vtRaw(), nil), []byte("ls"))
	})
	var phase shellPhase
	f.ui.do(t, func() { phase = f.app.shell.phase })
	if phase != shellIdle {
		t.Fatalf("the terminal tab started a local shell: %v", phase)
	}
}

// TestRemoteTerminalTabShowsTheChatHostStatus: with the link down the tab
// says connecting while it retries and offline with the error only after a
// real failure; it never flips the two.
func TestRemoteTerminalTabShowsTheChatHostStatus(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.online()
	f.openRemoteTerminal()
	tt := f.remoteTerminalTabTree()
	f.ui.do(t, tt.Frame)

	f.ui.do(t, func() {
		l := f.app.remoteChatLink()
		l.state = remoteChatConnecting
		l.lastErr = ""
	})
	f.ui.do(t, tt.Frame)
	if !tt.HasText("正在连接 host") || tt.HasText("host 离线") {
		t.Fatalf("connecting terminal = %v", tt.Texts())
	}

	f.ui.do(t, func() {
		l := f.app.remoteChatLink()
		l.state = remoteChatOffline
		l.lastErr = "dial: connection refused"
	})
	f.ui.do(t, tt.Frame)
	if !tt.HasText("host 离线") || !tt.HasText("connection refused") || tt.HasText("正在连接 host") {
		t.Fatalf("offline terminal = %v", tt.Texts())
	}
}
