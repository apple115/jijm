package app

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// The personal Shell drawer on a remote chat with a host that streams its own
// screen: the drawer shows a real terminal fed by the host's VT frames, typing
// and resizing reach the host, closing the drawer detaches, and a host that
// refuses the stream shows that reason instead of a text stand-in.

// waitRemoteShellVT pulses the host's publish tick and the drawer's frame until
// cond holds. shell.frame events only leave the host on a publish tick, and the
// drawer only draws them on a frame.
func (f *remotePanelTestFixture) waitRemoteShellVT(tt *ui.Tester, what string, cond func() bool) {
	f.t.Helper()
	waitFor(f.t, what, 10*time.Second, func() bool {
		f.server.Publish()
		f.shellFrame(tt)
		var ok bool
		f.ui.do(f.t, func() { ok = cond() })
		return ok
	})
}

// remoteShellVTText is the attached terminal's screen text, read on the UI
// loop. An empty string means the drawer has no attachment.
func (f *remotePanelTestFixture) remoteShellVTText() string {
	var text string
	f.ui.do(f.t, func() {
		if vt := f.app.shell.remote.vt; vt != nil && vt.term != nil {
			text = vt.term.Text()
		}
	})
	return text
}

// openRemoteShellVT opens the drawer, writes screen to the host's shell and
// waits until want shows in the drawer's own terminal.
func (f *remotePanelTestFixture) openRemoteShellVT(tt *ui.Tester, screen, want string) {
	f.t.Helper()
	f.openRemoteShell(tt)
	f.backend.vtFeed(screen)
	f.waitRemoteShellVT(tt, "the host's screen as VT frames", func() bool {
		vt := f.app.shell.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), want)
	})
	// The wait's last frame may have been built before the event that ended
	// it arrived; draw once more so the drawer shows the terminal it now has.
	f.shellFrame(tt)
}

// TestRemoteShellDrawerAttachesTheHostTerminal: opening the drawer on a host
// that streams its shell attaches, and the host's screen — its text and the
// styles the plain-text projection strips — shows in the drawer's own terminal.
func TestRemoteShellDrawerAttachesTheHostTerminal(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	const hostScreen = "\x1b[32m$ ls\x1b[0m\r\nREADME.md\r\n$ "
	tt := f.shellTree()
	f.openRemoteShellVT(tt, hostScreen, "README.md")

	if got := f.remoteShellVTText(); !strings.Contains(got, "$ ls") || !strings.Contains(got, "README.md") {
		var hist string
		f.ui.do(t, func() { hist = string(f.app.shell.remote.vt.term.(termScreen).History()) })
		t.Fatalf("the drawer's terminal does not show the host screen: %q history=%q", got, hist)
	}
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatalf("the drawer does not draw a real terminal: %v", tt.Texts())
	}
	if got := f.backend.vtMirrors(); got != 1 {
		t.Fatalf("the host holds %d mirrors for one client, want 1", got)
	}
	// The host's green survived the trip; the text projection never had it.
	var styled string
	f.ui.do(t, func() {
		if screen, ok := f.app.shell.remote.vt.term.(termScreen); ok {
			styled = string(screen.Snapshot())
		}
	})
	if !strings.Contains(styled, "\x1b[38;5;2m") {
		t.Fatalf("the drawer's terminal lost the host's colors: %q", styled)
	}
	// The drawer took the keys: the terminal shows input, not a text box.
	var attachErr string
	f.ui.do(t, func() { attachErr = f.app.shell.remote.vtErr })
	if attachErr != "" {
		t.Fatalf("the drawer reported %q although the host streams its shell", attachErr)
	}
}

// TestRemoteShellVTInputAndResizeReachHost: keys typed in the drawer's terminal
// arrive at the host's pty as shell.raw, and the size the drawer lays out is
// asked for as shell.resize and then drawn by the host.
func TestRemoteShellVTInputAndResizeReachHost(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ echo hi\r\n$ ", "$ echo hi")

	f.shellType(tt, "echo hi")
	f.shellKey(tt, 0, ui.KeyEnter)
	waitFor(t, "the typed text at the host's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.vtRaw(), nil), []byte("echo hi\r"))
	})

	before := f.backend.vtResizes()
	if len(before) == 0 {
		t.Fatal("the drawer never asked the host for the size it fits")
	}
	f.ui.do(t, func() { tt.SetSize(560, 420) })
	f.waitRemoteShellVT(tt, "the host to take the smaller size", func() bool {
		sizes := f.backend.vtResizes()
		last := sizes[len(sizes)-1]
		return last[0] > 0 && last[0] < before[len(before)-1][0]
	})
	// The host's next frame carries the new size, and the drawer's terminal
	// draws at it.
	f.waitRemoteShellVT(tt, "the drawer's terminal to draw at the host's size", func() bool {
		sizes := f.backend.vtResizes()
		last := sizes[len(sizes)-1]
		cols, rows := f.app.shell.remote.vt.term.Size()
		return cols == last[0] && rows == last[1]
	})
}

// TestRemoteShellVTDetachesOnClose: closing the drawer frees the host's mirror
// and drops the client terminal instead of streaming into nothing.
func TestRemoteShellVTDetachesOnClose(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()

	tt := f.shellTree()
	f.openRemoteShellVT(tt, "$ ", "$")

	f.shellClick(tt, "close shell")
	f.shellFrame(tt)
	waitFor(t, "the host to free the drawer's mirror", 10*time.Second, func() bool {
		return len(f.backend.vtDetaches()) == 1 && f.backend.vtMirrors() == 0
	})
	var attached bool
	f.ui.do(t, func() { attached = f.app.shell.remote.vt != nil })
	if attached {
		t.Fatal("the closed drawer kept its terminal attached")
	}
}

// TestRemoteShellRefusedAttachShowsItsReason: a same-version host that cannot
// stream its shell (it answers unsupported) shows that reason with a retry. No
// text projection takes over, and typing is not sent down a path that host
// might not hear.
func TestRemoteShellRefusedAttachShowsItsReason(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.refuseShellVT()
	f.online()

	tt := f.shellTree()
	f.openRemoteShell(tt)
	f.waitRemoteShellVT(tt, "the host to refuse the stream", func() bool {
		return f.app.shell.remote.vtErr != ""
	})

	if !tt.HasText("unsupported") && !tt.HasText("终端") {
		t.Fatalf("the drawer does not say why it has no terminal: %v", tt.Texts())
	}
	if tt.HasText("shell boot") {
		t.Fatalf("the refused stream fell back to the text projection: %v", tt.Texts())
	}
	var attached bool
	f.ui.do(t, func() { attached = f.app.shell.remote.vt != nil })
	if attached {
		t.Fatal("a refused stream left a terminal attached")
	}

	// The refusal is remembered: no frame asks the host again.
	calls := f.backend.vtAttachCalls()
	f.shellFrame(tt)
	if got := f.backend.vtAttachCalls(); got != calls || calls != 1 {
		t.Fatalf("shell.attach was sent %d times (was %d) after a refusal", got, calls)
	}
}

// TestRemoteShellWithoutAnEmulatorShowsItsReason: a client whose terminal
// cannot be built says so with a retry instead of an empty screen or a text
// stand-in.
func TestRemoteShellWithoutAnEmulatorShowsItsReason(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()
	f.ui.do(t, func() {
		f.app.shell.remote.newTerm = func(io.ReadWriteCloser) (terminalScreen, error) {
			return nil, errors.New("libghostty-vt is not loaded")
		}
	})

	tt := f.shellTree()
	f.openRemoteShell(tt)
	f.waitRemoteShellVT(tt, "the drawer to report the emulator", func() bool {
		return f.app.shell.remote.vtErr != ""
	})
	f.shellFrame(tt)
	if !tt.HasText("libghostty-vt is not loaded") {
		t.Fatalf("the drawer hides why it has no terminal: %v", tt.Texts())
	}
	if tt.HasText("shell boot") {
		t.Fatalf("the drawer fell back to the text projection: %v", tt.Texts())
	}
	var attached bool
	f.ui.do(t, func() { attached = f.app.shell.remote.vt != nil })
	if attached {
		t.Fatal("a failed emulator left an attachment open")
	}
}

// TestRemoteTerminalTabShowsTheHostTerminal: the Terminal tab's host-shell
// fallback draws the same real terminal as the drawer, fed by the host's frames
// instead of its plain text.
func TestRemoteTerminalTabShowsTheHostTerminal(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	f.backend.setShell(connectedShell())
	f.backend.startShellVT(t)
	f.online()
	f.openRemoteTerminal()

	tt := f.remoteTerminalTabTree()
	f.ui.do(t, tt.Frame)
	f.waitRemoteShellLive()
	f.backend.vtFeed("\x1b[36m$ whoami\x1b[0m\r\nstudio\r\n")
	f.waitRemoteShellVT(tt, "the host's screen in the Terminal tab", func() bool {
		vt := f.app.shell.remote.vt
		return vt != nil && vt.term != nil && strings.Contains(vt.term.Text(), "whoami")
	})
	f.ui.do(t, tt.Frame)
	if _, ok := tt.Find("Terminal"); !ok {
		t.Fatalf("the Terminal tab does not draw the host's terminal: %v", tt.Texts())
	}
	f.shellType(tt, "ls")
	waitFor(t, "the typed text at the host's pty", 10*time.Second, func() bool {
		return bytes.Contains(bytes.Join(f.backend.vtRaw(), nil), []byte("ls"))
	})
}
