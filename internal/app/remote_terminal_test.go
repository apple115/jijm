package app

import (
	"bytes"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// The Terminal tab on a remote chat draws the run's screen as a real terminal,
// fed by terminal.attach/terminal.frame. Typing goes back to the run's pty as
// terminal.raw, a resize as terminal.resize, and leaving the tab detaches. The
// old terminal.watch text projection is not a screen any more.

// waitRemoteRun waits until the host's chat projection names runID. The
// link can read online a moment before its snapshot arrives, and the panel's
// next frame is what starts the attach then.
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

// remoteTerminalAttached reports whether the tab has a live run attachment.
func (f *remotePanelTestFixture) remoteTerminalAttached() bool {
	var attached bool
	f.ui.do(f.t, func() {
		vt := f.app.terminal.remote.vt
		attached = vt != nil && vt.term != nil
	})
	return attached
}

// remoteTerminalText is the run terminal's screen text, read on the UI loop.
func (f *remotePanelTestFixture) remoteTerminalText() string {
	var text string
	f.ui.do(f.t, func() {
		if vt := f.app.terminal.remote.vt; vt != nil && vt.term != nil {
			text = vt.term.Text()
		}
	})
	return text
}

// openRemoteRunTerminal starts the fixture's run VT screen and opens the tab on
// it, returning the tester its frames are drawn by.
func (f *remotePanelTestFixture) openRemoteRunTerminal(runID string) *ui.Tester {
	f.t.Helper()
	f.backend.startRunVT(f.t, runID)
	f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	f.openRemoteTerminal()
	tt := f.remoteTerminalTabTree()
	f.ui.do(f.t, tt.Frame)
	f.waitRemoteShellVT(tt, "the run's terminal attachment", func() bool {
		vt := f.app.terminal.remote.vt
		return vt != nil && vt.term != nil
	})
	return tt
}

// TestRemoteTerminalAttachesTheRunScreen: opening the Terminal tab on an online
// remote chat attaches the newest run's terminal and draws the host's screen in
// the tab's own terminal, instead of projecting its text.
func TestRemoteTerminalAttachesTheRunScreen(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7", Text: "boot"})
	tt := f.openRemoteRunTerminal(runID)

	f.backend.runVTFeed(runID, "\x1b[32m$ go test ./internal/app\x1b[0m\r\nok  \tjijm/internal/app\t0.42s\r\n")
	f.waitRemoteShellVT(tt, "the run's screen in the Terminal tab", func() bool {
		vt := f.app.terminal.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "go test ./internal/app")
	})
	f.ui.do(t, tt.Frame)
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatalf("the Terminal tab draws no real terminal: %v", tt.Texts())
	}
	if got := f.backend.runVTAttachCalls(runID); got != 1 {
		t.Fatalf("the tab attached the run %d times, want once", got)
	}
	// The text projection is gone: nothing watches the run's text any more.
	if got := len(f.backend.watchedRuns()); got != 0 {
		t.Fatalf("the tab still watched the run's text %d times", got)
	}
	if tt.HasText("boot") {
		t.Fatal("the tab still projects the run's text")
	}
}

// TestRemoteTerminalTypingReachesTheRunPty: what the keyboard produces in the
// tab's terminal arrives at the run's pty as terminal.raw, including letters
// the named-key vocabulary never had.
func TestRemoteTerminalTypingReachesTheRunPty(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	tt := f.openRemoteRunTerminal(runID)
	f.backend.runVTFeed(runID, "$ ")
	f.waitRemoteShellVT(tt, "a prompt on the run screen", func() bool {
		vt := f.app.terminal.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "$")
	})

	f.shellType(tt, "ls")
	f.shellKey(tt, 0, ui.KeyEnter)
	waitFor(t, "the typed text at the run's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.runVTRaw(runID), nil), []byte("ls\r"))
	})
	if got := len(f.backend.keyCalls()); got != 0 {
		t.Fatalf("typing fell back to terminal.keys: %+v", f.backend.keyCalls())
	}
}

// TestRemoteTerminalResizeReachesTheRunPty: the size the tab lays out reaches
// the run's screen as terminal.resize, and the host's next frame carries it.
func TestRemoteTerminalResizeReachesTheRunPty(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	tt := f.openRemoteRunTerminal(runID)
	f.waitRemoteShellVT(tt, "the tab's first size at the run's screen", func() bool {
		return len(f.backend.runVTResizes(runID)) > 0
	})
	before := f.backend.runVTResizes(runID)
	f.ui.do(t, func() { tt.SetSize(560, 420) })
	f.waitRemoteShellVT(tt, "the run's screen to take the smaller size", func() bool {
		sizes := f.backend.runVTResizes(runID)
		last := sizes[len(sizes)-1]
		return last[0] > 0 && last[0] < before[len(before)-1][0]
	})
}

// TestRemoteTerminalDetachesOnTabClose: leaving the tab frees the host's mirror
// of the run instead of streaming into nothing.
func TestRemoteTerminalDetachesOnTabClose(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	f.openRemoteRunTerminal(runID)

	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGit
		f.app.syncRemoteLivePanels()
	})
	waitFor(t, "the host to free the run's mirror", 10*time.Second, func() bool {
		return len(f.backend.runVTDetaches(runID)) == 1 && f.backend.runVTMirrors(runID) == 0
	})
	if f.remoteTerminalAttached() {
		t.Fatal("the closed tab kept its run terminal attached")
	}
}

// TestRemoteTerminalRunEndShowsExitState: a run that ends leaves its last
// screen readable with the exit state above it, and offers a reconnect.
func TestRemoteTerminalRunEndShowsExitState(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	tt := f.openRemoteRunTerminal(runID)
	f.backend.runVTFeed(runID, "$ exit\r\n")
	f.waitRemoteShellVT(tt, "the run's output before it ends", func() bool {
		vt := f.app.terminal.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "exit")
	})

	zero := 0
	f.backend.endRunVT(runID, &zero)
	f.waitRemoteShellVT(tt, "the tab to take the run's exit", func() bool {
		return f.app.terminal.remote.exitErr != nil
	})
	f.shellFrame(tt)
	if !tt.HasText("退出码 0") {
		t.Fatalf("the tab does not show the run's exit state: %v", tt.Texts())
	}
	if got := f.remoteTerminalText(); !strings.Contains(got, "exit") {
		t.Fatalf("the tab lost the run's last screen: %q", got)
	}
	if !f.shellFind(tt, "reconnect remote terminal") {
		t.Fatalf("an ended run offers no reconnect: %v", tt.Texts())
	}
}

// TestRemoteTerminalOfflineStopsTheAttachment: a lost host ends the attachment,
// and the tab shows the host-unavailable state instead of its last screen.
func TestRemoteTerminalOfflineStopsTheAttachment(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	tt := f.openRemoteRunTerminal(runID)
	f.backend.runVTFeed(runID, "still here\r\n")
	f.waitRemoteShellVT(tt, "the run's screen", func() bool {
		vt := f.app.terminal.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "still here")
	})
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
	if f.remoteTerminalAttached() {
		t.Fatal("an offline host left the run terminal attached")
	}
	if got := f.backend.runVTMirrors(runID); got != 0 {
		t.Fatalf("the lost connection left %d mirrors of the run's screen", got)
	}

	f.ui.do(t, tt.Frame)
	if !tt.HasText("studio 离线") && !tt.HasText("host 离线") {
		t.Fatalf("the offline tab does not name the unavailable host: %v", tt.Texts())
	}
	if tt.HasText("still here") {
		t.Fatal("the offline tab presents the last screen as live")
	}
}

// TestRemoteTerminalChatSwitchAttachesTheNewRun covers a switch between two
// chats on one host: the previous run's attachment ends before the new chat has
// a projection, and the tab follows the new run once it arrives.
func TestRemoteTerminalChatSwitchAttachesTheNewRun(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runA = "0123456789abcdef"
	const runB = "fedcba9876543210"
	const chatB = "abcdef55"
	f.backend.setRun(remote.RunSummary{ID: runA, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	f.openRemoteRunTerminal(runA)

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
		f.backend.startRunVT(t, runB)
		f.backend.setRun(remote.RunSummary{ID: runB, Terminal: "studio/t8", State: "live"},
			remote.TerminalText{Address: "studio/t8"})

		f.app.selectChat(chatB)
		if st := &f.app.terminal.remote; st.started || st.runID != "" || st.vt != nil {
			t.Fatalf("the previous run stayed attached across the switch: started=%v run=%q",
				st.started, st.runID)
		}
	})
	waitFor(t, "the old run's mirror to be freed", 10*time.Second, func() bool {
		return len(f.backend.runVTDetaches(runA)) == 1
	})

	f.waitRemoteRun(runB)
	f.ui.do(t, func() { f.app.syncRemoteLivePanels() })
	waitFor(t, "the second run's attachment", 10*time.Second, func() bool {
		var runID string
		f.ui.do(t, func() { runID = f.app.terminal.remote.runID })
		return runID == runB
	})
}

// TestRemoteTerminalOldHostShowsOneUpgradeState is the lockstep rule for the
// run tab: an old host is told once to upgrade and is never asked for a screen.
func TestRemoteTerminalOldHostShowsOneUpgradeState(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	f.backend.startRunVT(t, runID)
	f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	f.ui.do(t, func() { f.app.remoteChatLink().hostAPI.Store(-1) })
	f.openRemoteTerminal()

	tt := f.remoteTerminalTabTree()
	f.ui.do(t, tt.Frame)
	f.ui.do(t, tt.Frame)
	if !tt.HasText("host 版本过旧") {
		t.Fatalf("an old host shows no upgrade state: %v", tt.Texts())
	}
	if got := f.backend.runVTAttachCalls(runID); got != 0 {
		t.Fatalf("an old host was asked for the run's screen %d times", got)
	}
}

// TestRemoteTerminalMissingDomainDisablesTheTab: a same-version host without the
// Terminal domain disables the tab as a whole with one reason.
func TestRemoteTerminalMissingDomainDisablesTheTab(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const runID = "0123456789abcdef"
	f.backend.setRun(remote.RunSummary{ID: runID, Terminal: "studio/t7", State: "live"},
		remote.TerminalText{Address: "studio/t7"})
	f.backend.startRunVT(t, runID)
	f.online(runChatSnapshot(runID, "run it"))
	f.waitRemoteRun(runID)
	f.ui.do(t, func() { f.app.remoteChatLink().hostDomains.Store(host.DomainGit) })
	f.openRemoteTerminal()

	tt := f.remoteTerminalTabTree()
	f.ui.do(t, tt.Frame)
	if !tt.HasText("该主机未提供终端") {
		t.Fatalf("a host without the Terminal domain shows no reason: %v", tt.Texts())
	}
	if got := f.backend.runVTAttachCalls(runID); got != 0 {
		t.Fatalf("a host without the domain was asked for the run's screen %d times", got)
	}
}

// TestRemoteTerminalTabFallsBackToTheHostShell: a remote chat with no run
// still gets a usable Terminal tab. It attaches the host's personal shell,
// draws it as a real terminal, takes the keyboard and writes the typed bytes
// to the host's pty, with no local shell and no run attachment.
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

// TestRemotePanelQueueBoundsPendingRequests bounds the backlog: a slow link
// and a flood of requests must not grow the panel's queue without limit, and a
// dropped request is reported to its caller.
func TestRemotePanelQueueBoundsPendingRequests(t *testing.T) {
	q := &remotePanelQueue{}
	gate := newRemotePanelQueueGate()
	q.push(func() { gate.enter("shell.watch") })
	gate.waitStarted(t, "shell.watch")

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
