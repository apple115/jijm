package app

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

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

// TestRemoteShellDrawerWatchesAndShowsPushedText: opening the drawer on an
// online remote chat watches the host shell, the watch reply and later pushes
// fill the drawer, and no local shell is started.
func TestRemoteShellDrawerWatchesAndShowsPushedText(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)

	if !tt.HasText("shell boot") {
		t.Fatalf("the drawer does not show the host screen: %v", tt.Texts())
	}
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

	// A pushed change replaces the drawer's screen.
	f.backend.setShellText("ls output")
	f.server.Publish()
	waitFor(t, "the pushed shell text", 10*time.Second, func() bool {
		var text string
		f.ui.do(t, func() { text = f.app.shell.remote.text })
		return text == "ls output"
	})
	f.shellFrame(tt)
	if !tt.HasText("ls output") || tt.HasText("shell boot") {
		t.Fatalf("the drawer did not take the pushed screen: %v", tt.Texts())
	}
}

// TestRemoteShellTypingSendsInputAndKeys: printable text is coalesced into
// shell.input, Enter is its own shell.input, and a named special key goes as
// shell.keys.
func TestRemoteShellTypingSendsInputAndKeys(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)
	if !tt.Focused("remote shell terminal") {
		t.Fatal("the remote shell did not take the keyboard")
	}

	f.shellType(tt, "ls")
	f.shellFrame(tt)
	waitFor(t, "one coalesced shell.input", 10*time.Second, func() bool {
		return len(f.backend.shellInputs()) == 1
	})
	input := f.backend.shellInputs()[0]
	if input.Text != "ls" || input.Enter {
		t.Fatalf("typed text sent %+v, want one text batch", input)
	}

	f.shellKey(tt, 0, ui.KeyEnter)
	waitFor(t, "the Enter shell.input", 10*time.Second, func() bool {
		return len(f.backend.shellInputs()) == 2
	})
	enter := f.backend.shellInputs()[1]
	if enter.Text != "" || !enter.Enter {
		t.Fatalf("Enter sent %+v, want enter-only input", enter)
	}

	f.shellKey(tt, 0, ui.KeyUp)
	waitFor(t, "the named special key", 10*time.Second, func() bool {
		return len(f.backend.shellKeyCalls()) == 1
	})
	if keys := f.backend.shellKeyCalls()[0]; len(keys) != 1 || keys[0] != "up" {
		t.Fatalf("shell.keys = %v, want up", keys)
	}
}

// TestRemoteShellScreenTakesTypedTextFromTheWindow is the guard for the fix:
// the window only sends typed characters to a focused element that takes
// text, so the screen must claim text or letters arrive as key presses only
// and never reach the host.
func TestRemoteShellScreenTakesTypedTextFromTheWindow(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)
	if !tt.Focused("remote shell terminal") {
		t.Fatal("the remote shell did not take the keyboard")
	}
	var active bool
	f.ui.do(t, func() { active, _ = tt.TextInputActive() })
	if !active {
		t.Fatal("the remote shell screen does not take text: typed characters never reach the host")
	}
}

// TestRemoteShellCompositionIsTakenAndCommitted is the guard for the fix: an
// input method composes before it commits, and the window's surface discards a
// composition the focused element refuses, so the screen must take the
// composition for the text to reach the host.
func TestRemoteShellCompositionIsTakenAndCommitted(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)
	if !tt.Focused("remote shell terminal") {
		t.Fatal("the remote shell did not take the keyboard")
	}

	f.ui.do(t, func() { tt.Compose("ni", 2) })
	var preedit string
	f.ui.do(t, func() { preedit = f.app.shell.remote.preedit })
	if preedit != "ni" {
		t.Fatalf("the composition is %q, want the input method's preedit shown", preedit)
	}
	f.shellFrame(tt)
	if !tt.HasText("shell bootni") {
		t.Fatalf("the drawer does not show the composition at the prompt: %v", tt.Texts())
	}

	f.shellType(tt, "你")
	f.shellFrame(tt)
	waitFor(t, "the committed composition as one shell.input", 10*time.Second, func() bool {
		return len(f.backend.shellInputs()) == 1
	})
	input := f.backend.shellInputs()[0]
	if input.Text != "你" || input.Enter {
		t.Fatalf("the committed composition sent %+v, want one text batch", input)
	}
	f.ui.do(t, func() { preedit = f.app.shell.remote.preedit })
	if preedit != "" {
		t.Fatalf("the committed composition left preedit %q", preedit)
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
	var text string
	f.ui.do(t, func() { text = f.app.shell.remote.text })
	if text != "" {
		t.Fatalf("a stopped shell applied a late push: %q", text)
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
