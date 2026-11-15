package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// connectedShell is a host shell that is live, so a drawer can type into it.
func connectedShell() remote.ShellTextResult {
	return remote.ShellTextResult{
		ShellStatusResult: remote.ShellStatusResult{
			State: "connected", Status: "已连接", Host: "studio", Cwd: "/work", Running: true,
		},
		Text: "shell boot", AtMS: 1,
	}
}

// shellTree frames the composer's shell row and the drawer together, as the
// chat column builds them. The tester builds its first frame in the
// constructor, so that frame runs on the fixture's UI loop too.
func (f *remotePanelTestFixture) shellTree() *ui.Tester {
	var tt *ui.Tester
	f.ui.do(f.t, func() {
		tt = ui.NewTester(func(c *ui.Context) {
			f.app.syncShellSurface()
			f.app.shellEntry(c)
			f.app.shellDrawerView(c)
		}, 900, 800)
	})
	return tt
}

// Every tester interaction runs on the fixture's UI loop: a live link can
// post a pushed event at any moment, and a frame touches the same drawer
// state the event applies.
func (f *remotePanelTestFixture) shellFrame(tt *ui.Tester) { f.ui.do(f.t, tt.Frame) }

func (f *remotePanelTestFixture) shellClick(tt *ui.Tester, label string) {
	f.t.Helper()
	var err error
	f.ui.do(f.t, func() { err = tt.Click(label) })
	if err != nil {
		f.t.Fatalf("click %q: %v", label, err)
	}
}

func (f *remotePanelTestFixture) shellKey(tt *ui.Tester, mods ui.Modifiers, key ui.Key) {
	f.ui.do(f.t, func() { tt.Key(mods, key) })
}

// shellFind reports whether a labelled element is drawn in the shell tree.
func (f *remotePanelTestFixture) shellFind(tt *ui.Tester, label string) bool {
	f.t.Helper()
	var ok bool
	f.ui.do(f.t, func() { _, ok = tt.Find(label) })
	return ok
}

func (f *remotePanelTestFixture) shellType(tt *ui.Tester, text string) {
	f.ui.do(f.t, func() { tt.Type(text) })
}

// waitRemoteHello waits for the host's hello, which carries the interface
// version and domains. A test that overrides them must not race it.
func (f *remotePanelTestFixture) waitRemoteHello() {
	f.t.Helper()
	waitFor(f.t, "the host's hello", 10*time.Second, func() bool {
		var seen bool
		f.ui.do(f.t, func() {
			if l := f.app.remoteChatLink(); l != nil {
				seen = l.HelloSeen()
			}
		})
		return seen
	})
}

// waitRemoteShellLive waits for the drawer's watch reply.
func (f *remotePanelTestFixture) waitRemoteShellLive() {
	f.t.Helper()
	waitFor(f.t, "the remote shell watch reply", 10*time.Second, func() bool {
		var live bool
		f.ui.do(f.t, func() { live = f.app.shell.remote.live })
		return live
	})
}

// openRemoteShell asks the entry to open the drawer, as a person does.
func (f *remotePanelTestFixture) openRemoteShell(tt *ui.Tester) {
	f.t.Helper()
	f.shellFrame(tt)
	f.shellClick(tt, "open shell")
	f.shellFrame(tt)
	f.waitRemoteShellLive()
	f.shellFrame(tt)
}

// TestRemoteShellDrawerDrawsTheHostTerminal: opening the drawer on an online
// remote chat watches the host shell and draws the screen it streams. The
// pushed text projection is not a screen any more: the drawer has exactly one,
// the attached terminal.
func TestRemoteShellDrawerDrawsTheHostTerminal(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ ls\r\nREADME.md\r\n$ ", "README.md")

	if !tt.HasText("studio") || !tt.HasText("/work") {
		t.Fatalf("the drawer does not name its host and cwd: %v", tt.Texts())
	}
	var bound bool
	var phase shellPhase
	f.ui.do(t, func() {
		bound = f.app.shell.remote.link != nil
		phase = f.app.shell.phase
	})
	if !bound {
		t.Fatal("the drawer is not bound to the remote link")
	}
	if phase != shellIdle {
		t.Fatalf("a remote chat started a local shell: phase %v", phase)
	}
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatalf("the drawer does not draw a real terminal: %v", tt.Texts())
	}

	// A shell event still carries a text projection, and the drawer ignores
	// it: there is no second screen behind the terminal.
	f.backend.setShellText("not a screen")
	f.server.Publish()
	f.shellFrame(tt)
	if tt.HasText("not a screen") {
		t.Fatalf("the drawer still projects the shell text: %v", tt.Texts())
	}
}

// TestRemoteShellTypingSendsRawBytes: the attached terminal writes what the
// keyboard produced to the host's pty as shell.raw. The named-key and text
// input paths of the old projection are gone, so a letter reaches the program
// that a run terminal's allowlist could never express.
func TestRemoteShellTypingSendsRawBytes(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ ", "$")

	f.shellType(tt, "ls")
	f.shellKey(tt, 0, ui.KeyEnter)
	waitFor(t, "the typed text at the host's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.vtRaw(), nil), []byte("ls\r"))
	})
	if got := f.backend.shellInputs(); len(got) != 0 {
		t.Fatalf("typing fell back to shell.input: %+v", got)
	}
	if got := f.backend.shellKeyCalls(); len(got) != 0 {
		t.Fatalf("typing fell back to shell.keys: %+v", got)
	}
}

// TestRemoteShellPersonalShellHasNoTextProjection is the guard for the
// lockstep rule: the drawer draws the host's terminal and nothing else. The old
// plain-text surface, its label and the input method it needed are gone.
func TestRemoteShellPersonalShellHasNoTextProjection(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ ready\r\n$ ", "ready")
	if f.shellFind(tt, "remote shell terminal") {
		t.Fatalf("the drawer still draws the text projection: %v", tt.Texts())
	}
	if got := f.remoteShellVTText(); !strings.Contains(got, "ready") {
		t.Fatalf("the drawer does not show the host's screen: %q", got)
	}
}

// TestRemoteShellCompositionIsTakenAndCommitted is the guard for the fix, kept
// in the merged design: an input method composes before it commits, and the
// window's surface discards a composition the focused element refuses. The
// drawer's attached terminal holds the keyboard, so it takes the composition
// and the commit; the committed text reaches the host's pty as raw bytes with
// no app-level preedit buffer in between.
func TestRemoteShellCompositionIsTakenAndCommitted(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ ready\r\n$ ", "ready")
	if !tt.Focused("Terminal") {
		t.Fatalf("the remote shell did not take the keyboard: %v", tt.Texts())
	}

	// The composition stays in the terminal until the commit: none of it
	// reaches the host as bytes, and none of it falls back to the retired
	// shell.input / shell.keys projection.
	f.ui.do(t, func() { tt.Compose("ni", 2) })
	f.shellFrame(tt)
	if got := f.backend.vtRaw(); len(got) != 0 {
		t.Fatalf("the composition reached the host early: %q", got)
	}
	if got := f.backend.shellInputs(); len(got) != 0 {
		t.Fatalf("the composition fell back to shell.input: %+v", got)
	}

	// The commit is typing, and typing is the pty's own bytes.
	f.shellType(tt, "你")
	waitFor(t, "the committed composition at the host's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.vtRaw(), nil), []byte("你"))
	})
	if got := f.backend.shellInputs(); len(got) != 0 {
		t.Fatalf("the commit fell back to shell.input: %+v", got)
	}
	if got := f.backend.shellKeyCalls(); len(got) != 0 {
		t.Fatalf("the commit fell back to shell.keys: %+v", got)
	}
}

// TestRemoteShellStartButtonStartsHostShell: with no shell on the host the
// drawer offers start, and pressing it asks the host to start one.
func TestRemoteShellStartButtonStartsHostShell(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(remote.ShellTextResult{ShellStatusResult: remote.ShellStatusResult{
		State: "none", Status: "未运行", Host: "studio", Cwd: "/work",
	}})
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)
	if !tt.HasText("host 上没有运行 Shell") {
		t.Fatalf("the drawer does not say the host has no shell: %v", tt.Texts())
	}
	f.shellClick(tt, "start remote shell")
	waitFor(t, "shell.start", 10*time.Second, func() bool {
		starts, _ := f.backend.shellStartCount()
		return starts == 1
	})
	waitFor(t, "the started state", 10*time.Second, func() bool {
		var state string
		f.ui.do(t, func() { state = f.app.shell.remote.status.State })
		return state == "starting"
	})
}

// TestRemoteShellUnwatchesWatchInFlight: closing the drawer before the watch
// reply arrives still tells the host to unwatch, and the late reply cannot
// re-arm the projection or let a pushed screen through.
func TestRemoteShellUnwatchesWatchInFlight(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	link := f.online()

	caller := newRemotePanelBlockingCaller("shell.watch")
	f.ui.do(t, func() { f.app.shell.remote.call = caller.call })
	tt := f.shellTree()
	f.ui.do(t, func() { f.app.openRemoteShellDrawer() })
	f.shellFrame(tt)
	caller.waitStarted(t, "shell.watch")

	// Close the drawer while the host has not answered the watch yet.
	f.ui.do(t, func() {
		f.app.hideShellPanel()
		f.app.syncRemoteShell()
	})
	close(caller.release)
	waitFor(t, "shell.unwatch for the in-flight watch", 10*time.Second, func() bool {
		return caller.sent("shell.unwatch")
	})

	// The late reply belongs to a stopped generation.
	waitFor(t, "the stopped shell projection", 10*time.Second, func() bool {
		var started, watching, live bool
		f.ui.do(t, func() {
			started = f.app.shell.remote.started
			watching = f.app.shell.remote.watching
			live = f.app.shell.remote.live
		})
		return !started && !watching && !live
	})
	data, err := json.Marshal(remote.ShellTextResult{
		ShellStatusResult: remote.ShellStatusResult{State: "connected", Running: true},
		Text:              "late screen",
	})
	if err != nil {
		t.Fatalf("marshal shell event: %v", err)
	}
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{Name: "shell", Data: data})
	})
	time.Sleep(50 * time.Millisecond)
	var live bool
	f.ui.do(t, func() { live = f.app.shell.remote.live })
	if live {
		t.Fatal("a stopped shell claimed a live projection after a late push")
	}
}

// TestRemoteShellFailedWatchOffersNoStart: when the watch fails there is no
// known shell state and no watch behind a start, so the header must not show
// an enabled 启动 that would silently do nothing.
func TestRemoteShellFailedWatchOffersNoStart(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.online()
	f.ui.do(t, func() {
		f.app.shell.remote.call = func(method string, params, result any) error {
			if method == "shell.watch" {
				return errors.New("host 拒绝了 Shell 请求")
			}
			return nil
		}
	})
	tt := f.shellTree()
	f.ui.do(t, func() { f.app.openRemoteShellDrawer() })
	f.shellFrame(tt)
	waitFor(t, "the failed shell watch", 10*time.Second, func() bool {
		var errText string
		f.ui.do(t, func() { errText = f.app.shell.remote.err })
		return errText != ""
	})
	f.shellFrame(tt)
	if f.shellFind(tt, "start remote shell") {
		t.Fatalf("a failed watch still offers an enabled 启动: %v", tt.Texts())
	}
	if !tt.HasText("host 拒绝了 Shell 请求") {
		t.Fatalf("the failed watch does not show its reason: %v", tt.Texts())
	}
}

// TestRemoteShellExitedStateOffersWorkingStart is the guard for the fix: a
// watched shell in a state that can start keeps its working 启动.
func TestRemoteShellExitedStateOffersWorkingStart(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(remote.ShellTextResult{ShellStatusResult: remote.ShellStatusResult{
		State: "exited", Status: "已退出", Host: "studio", Cwd: "/work",
	}})
	f.online()
	tt := f.shellTree()
	f.openRemoteShell(tt)
	f.shellFrame(tt)
	if !f.shellFind(tt, "start remote shell") {
		t.Fatalf("an exited shell offers no 启动: %v", tt.Texts())
	}
	f.shellClick(tt, "start remote shell")
	waitFor(t, "shell.start for the exited shell", 10*time.Second, func() bool {
		starts, _ := f.backend.shellStartCount()
		return starts == 1
	})
}

// TestRemoteShellOldHostShowsOneUpgradeState is the lockstep rule: a host that
// predates the Terminal domain is told once to upgrade. The drawer neither
// asks it for a screen nor falls back to a text projection.
func TestRemoteShellOldHostShowsOneUpgradeState(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()
	f.waitRemoteHello()
	f.ui.do(t, func() { f.app.remoteChatLink().hostAPI.Store(-1) })

	tt := f.shellTree()
	f.openRemoteShell(tt)
	f.shellFrame(tt)
	if !tt.HasText("host 版本过旧") {
		t.Fatalf("an old host shows no upgrade state: %v", tt.Texts())
	}
	if tt.HasText("shell boot") {
		t.Fatalf("an old host still projects text: %v", tt.Texts())
	}
	var attached bool
	f.ui.do(t, func() { attached = f.app.shell.remote.vt != nil })
	if attached {
		t.Fatal("the drawer attached to an old host")
	}
	if got := f.backend.vtAttachCalls(); got != 0 {
		t.Fatalf("an old host was asked for its screen %d times", got)
	}
}

// TestRemoteShellMissingDomainDisablesTheDrawer: a same-version host without
// the Terminal domain disables the drawer as a whole with one reason.
func TestRemoteShellMissingDomainDisablesTheDrawer(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()
	f.waitRemoteHello()
	f.ui.do(t, func() { f.app.remoteChatLink().hostDomains.Store(host.DomainGit) })

	tt := f.shellTree()
	f.openRemoteShell(tt)
	f.shellFrame(tt)
	if !tt.HasText("该主机未提供终端") {
		t.Fatalf("a host without the Terminal domain shows no reason: %v", tt.Texts())
	}
	if got := f.backend.vtAttachCalls(); got != 0 {
		t.Fatalf("a host without the domain was asked for its screen %d times", got)
	}
}

// TestRemoteShellLocalChatUsesLocalDrawer is the guard: a local chat has no
// remote drawer (its shell is the header tab), and the remote projection is
// stopped.
func TestRemoteShellLocalChatUsesLocalDrawer(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.online()
	f.ui.do(t, func() { f.app.openRemoteShellDrawer() })
	tt := f.shellTree()
	f.shellFrame(tt)
	f.waitRemoteShellLive()

	const localID = "abcdef99"
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{ID: localID, Title: "local"}})
		f.app.selectChat(localID)
	})
	// The next frame notices the local chat and stops the remote projection.
	f.shellFrame(tt)
	waitFor(t, "the remote shell to stop", 10*time.Second, func() bool {
		var link *remoteChatLink
		f.ui.do(t, func() { link = f.app.shell.remote.link })
		return link == nil
	})
	if f.shellFind(tt, "personal shell drawer") || f.shellFind(tt, "open shell") {
		t.Fatalf("a local chat still draws the remote shell: %v", tt.Texts())
	}
	var open bool
	f.ui.do(t, func() { open = f.app.shell.open })
	if open {
		t.Fatal("the remote drawer stayed open on a local chat")
	}
	var live bool
	f.ui.do(t, func() { live = f.app.shell.remote.live })
	if live {
		t.Fatal("the remote shell still claims a live projection on a local chat")
	}
}

// TestRemoteShellConnectingEntryAndNoWatch: before the chat's link opens the
// entry names the host as connecting (its sync connection is up), the drawer
// says the same, and no watch is attempted.
func TestRemoteShellConnectingEntryAndNoWatch(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	// A reachable host with no chat link yet is connecting, not offline.
	waitFor(t, "the host's sync connection", 10*time.Second, func() bool {
		var connected bool
		f.ui.do(t, func() {
			state, ok := f.app.remoteHostStateFor(f.hostID)
			connected = ok && state.Connected
		})
		return connected
	})

	tt := f.shellTree()
	f.shellFrame(tt)
	if !tt.HasText("studio") || !tt.HasText("正在连接 host") {
		t.Fatalf("the entry does not name the host and its state: %v", tt.Texts())
	}
	if tt.HasText("host 离线") {
		t.Fatalf("a connecting host reads offline: %v", tt.Texts())
	}
	f.shellClick(tt, "open shell")
	f.shellFrame(tt)
	if !tt.HasText("正在连接 host") {
		t.Fatalf("the drawer does not say it is connecting: %v", tt.Texts())
	}
	var started, live bool
	var phase shellPhase
	f.ui.do(t, func() {
		started = f.app.shell.remote.started
		live = f.app.shell.remote.live
		phase = f.app.shell.phase
	})
	if started || live {
		t.Fatalf("an offline link started a watch: started=%v live=%v", started, live)
	}
	if phase != shellIdle {
		t.Fatalf("an offline remote chat started a local shell: phase %v", phase)
	}
}
