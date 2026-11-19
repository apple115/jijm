package app

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func mobileShellHarness(t *testing.T) *shellHarness {
	t.Helper()
	h := newShellHarness(t)
	h.app.cwd = "/w"
	return h
}

func TestMobileShellStateBeforeStart(t *testing.T) {
	a := mobileShellHarness(t).app

	status := a.ShellState()
	if status.State != "none" || status.Status != "未连接" || status.Running {
		t.Fatalf("idle status = %+v", status)
	}
	if status.Host != "local" || status.Cwd != a.terminalHomeDir() {
		t.Fatalf("idle target = %q:%q, want local:%q", status.Host, status.Cwd, a.terminalHomeDir())
	}
	text := a.ShellText()
	if text.Text != "" || text.AtMS == 0 || text.State != "none" {
		t.Fatalf("idle text = %+v", text)
	}
}

func TestMobileShellProjectsLiveScreen(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })

	status := a.ShellState()
	if status.State != "connected" || status.Status != "运行中" || !status.Running {
		t.Fatalf("live status = %+v", status)
	}
	if status.Host != "local" || status.Cwd != a.terminalHomeDir() {
		t.Fatalf("live target = %q:%q, want local:%q", status.Host, status.Cwd, a.terminalHomeDir())
	}

	conn := h.connFor("t41")
	screen := h.screenFor(conn)
	if screen == nil {
		t.Fatal("no screen was built")
	}
	screen.setText("$ ls\nREADME.md\n$ ")
	text := a.ShellText()
	if text.Text != "$ ls\nREADME.md\n$ " || text.AtMS == 0 {
		t.Fatalf("live text = %+v", text)
	}
}

func TestMobileShellTextKeepsTailUnderCap(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	screen := h.screenFor(h.connFor("t41"))

	screen.setText("HEAD" + strings.Repeat("字", remote.MaxShellTextBytes) + "TAIL")
	text := a.ShellText()
	if len(text.Text) > remote.MaxShellTextBytes {
		t.Fatalf("text is %d bytes, cap %d", len(text.Text), remote.MaxShellTextBytes)
	}
	if !strings.HasSuffix(text.Text, "TAIL") {
		t.Fatalf("text does not keep the tail: %q", tail(text.Text, 16))
	}
	if strings.HasPrefix(text.Text, "HEAD") {
		t.Fatal("text kept the head instead of the tail")
	}
	if !utf8.ValidString(text.Text) {
		t.Fatal("text cut through a rune")
	}
}

// tail returns the last n bytes, for failure messages.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func TestMobileShellInputAndKeysWriteToStream(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	conn := h.connFor("t41")

	if err := a.ShellInput("ls -la", true); err != nil {
		t.Fatalf("ShellInput: %v", err)
	}
	if got := string(conn.written); got != "ls -la\r" {
		t.Fatalf("written = %q, want %q", got, "ls -la\r")
	}

	mark := len(conn.written)
	if err := a.ShellInput("", false); err != nil {
		t.Fatalf("empty ShellInput: %v", err)
	}
	if got := string(conn.written[mark:]); got != "" {
		t.Fatalf("empty input wrote %q", got)
	}

	mark = len(conn.written)
	if err := a.ShellKeys([]string{"ctrl+c", "up", "enter"}); err != nil {
		t.Fatalf("ShellKeys: %v", err)
	}
	if got, want := string(conn.written[mark:]), "\x03\x1b[A\r"; got != want {
		t.Fatalf("keys wrote %q, want %q", got, want)
	}

	if err := a.ShellKeys([]string{"rm -rf /"}); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("unknown key error = %v, want unsupported", err)
	}
	if err := a.ShellKeys(nil); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("empty keys error = %v, want unsupported", err)
	}
}

func TestMobileShellInputKeysRequireLiveShell(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app

	if err := a.ShellInput("ls", true); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("idle ShellInput = %v, want not_ready", err)
	}
	if err := a.ShellKeys([]string{"enter"}); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("idle ShellKeys = %v, want not_ready", err)
	}

	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	// A reconnect keeps the last screen but no stream, so input must not look
	// as if it reached the program.
	if item := a.terminals.selected; item != nil {
		a.detachTerminal(item)
		item.phase = shellReconnecting
	}
	if err := a.ShellInput("ls", true); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("reconnecting ShellInput = %v, want not_ready", err)
	}
	if err := a.ShellKeys([]string{"enter"}); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("reconnecting ShellKeys = %v, want not_ready", err)
	}
}

func TestMobileShellStartIsIdempotentAndRestartStartsFresh(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app

	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("run specs = %d, want 1", len(specs))
	}

	if err := a.ShellStart(); err != nil {
		t.Fatalf("second ShellStart: %v", err)
	}
	if _, _, _, specs := h.runner.snapshot(); len(specs) != 1 {
		t.Fatalf("a live shell was started again: %d run specs", len(specs))
	}

	if err := a.ShellRestart(); err != nil {
		t.Fatalf("ShellRestart: %v", err)
	}
	h.waitFor("restarted shell live", func() bool {
		_, _, _, specs := h.runner.snapshot()
		return selectedPhase(a) == shellLive && len(specs) == 2
	})
	_, kills, _, specs := h.runner.snapshot()
	if len(kills) == 0 || kills[0] != "t41" {
		t.Fatalf("kills = %v, want the old t41", kills)
	}
	if specs[1].Cwd != specs[0].Cwd || specs[1].On != specs[0].On {
		t.Fatalf("restarted spec = %+v, want the same target as %+v", specs[1], specs[0])
	}
}

func TestMobileShellStartRequiresHC(t *testing.T) {
	a := New("")
	a.cwd = "/w"
	if err := a.ShellStart(); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("ShellStart = %v, want not_ready", err)
	}
	if err := a.ShellRestart(); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("ShellRestart = %v, want not_ready", err)
	}
}

// TestMobileShellAttachFramesTheLiveScreen: a client that attaches to the host
// shell gets its own VT frames of the live screen, which another terminal shows
// with the styles the plain-text projection strips, and detaching frees the
// mirror.
func TestMobileShellAttachFramesTheLiveScreen(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	a.shell.newTerm = nil // the production emulator, so a mirror can frame it
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })

	conn := h.connFor("t41")
	conn.feed("\x1b[32m$ ls\x1b[0m\r\nREADME.md\r\n$ ")
	waitShellText(t, a, "README.md")

	attach, err := a.ShellAttach("c1", 90, 30)
	if err != nil {
		t.Fatalf("ShellAttach: %v", err)
	}
	if attach.Cols != 90 || attach.Rows != 30 {
		t.Fatalf("attach size = %dx%d, want 90x30", attach.Cols, attach.Rows)
	}
	frame, ok := a.ShellFrame("c1")
	if !ok || len(frame.Data) == 0 {
		t.Fatal("the first frame of an attachment is empty")
	}
	if frame.Cols != 90 || frame.Rows != 30 {
		t.Fatalf("frame size = %dx%d, want 90x30", frame.Cols, frame.Rows)
	}

	// A real terminal fed the frame shows the host's screen, styles and all.
	dst, err := terminal.New(terminal.Options{Command: []string{"/bin/cat"}})
	if err != nil {
		t.Fatalf("destination terminal: %v", err)
	}
	defer dst.Close()
	dst.Resize(frame.Cols, frame.Rows)
	dst.Feed(frame.Data)
	if got := dst.Text(); !strings.Contains(got, "README.md") || !strings.Contains(got, "$ ls") {
		t.Fatalf("the frame does not carry the host screen: %q", got)
	}
	if styled := string(dst.Snapshot()); !strings.Contains(styled, "\x1b[38;5;2m") {
		t.Fatalf("the frame does not carry the host's green: %q", styled)
	}

	// Two writes between frames coalesce into one frame carrying both: a frame
	// shows what the screen shows now, not each write.
	conn.feed("one\r\ntwo\r\n")
	waitShellText(t, a, "two")
	frame, ok = a.ShellFrame("c1")
	if !ok {
		t.Fatal("no frame after two writes")
	}
	dst.Feed(frame.Data)
	if got := dst.Text(); !strings.Contains(got, "one") || !strings.Contains(got, "two") {
		t.Fatalf("the coalesced frame misses a write: %q", got)
	}

	// Input and size reach the same pty the desktop types into.
	mark := len(conn.written)
	if err := a.ShellRaw([]byte("\x1b[A")); err != nil {
		t.Fatalf("ShellRaw: %v", err)
	}
	if got := string(conn.written[mark:]); got != "\x1b[A" {
		t.Fatalf("raw write = %q, want the arrow key", got)
	}
	if err := a.ShellResize(100, 40); err != nil {
		t.Fatalf("ShellResize: %v", err)
	}
	if cols, rows := a.terminals.selected.screen.Size(); cols != 100 || rows != 40 {
		t.Fatalf("host screen is %dx%d after resize, want 100x40", cols, rows)
	}
	if err := a.ShellResize(0, 0); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("zero resize error = %v, want unsupported", err)
	}

	// Detaching frees the mirror: nothing frames that client any more.
	a.ShellDetach("c1")
	if _, ok := a.ShellFrame("c1"); ok {
		t.Fatal("a detached client still gets frames")
	}
	if len(a.shell.mirrors) != 0 {
		t.Fatalf("detach left %d mirrors", len(a.shell.mirrors))
	}
}

// TestMobileShellAttachNeedsALiveMirrorableScreen: a shell that is not live, or
// a screen that cannot be mirrored, refuses the stream instead of framing
// nothing.
func TestMobileShellAttachNeedsALiveMirrorableScreen(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	if _, err := a.ShellAttach("c1", 80, 24); !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("idle ShellAttach = %v, want not_ready", err)
	}

	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	// The harness's screens are fakes: no mirror, so the client keeps the
	// text projection.
	if _, err := a.ShellAttach("c1", 80, 24); !errors.Is(err, remote.ErrUnsupported) {
		t.Fatalf("fake screen ShellAttach = %v, want unsupported", err)
	}
	if _, ok := a.ShellFrame("c1"); ok {
		t.Fatal("an unsupported screen produced a frame")
	}
}

// TestMobileShellAttachMirrorsAScreenItsViewAlsoDraws: the host's shell screen
// is the one the desktop's own drawer draws, while terminal.Mirror documents
// itself for a terminal no view shows. The frames stay correct anyway — a
// mirror reads the terminal whole rather than taking its record of what
// changed — and the desktop's view keeps drawing the same screen, so streaming
// to a remote client costs the desktop nothing.
func TestMobileShellAttachMirrorsAScreenItsViewAlsoDraws(t *testing.T) {
	h := mobileShellHarness(t)
	a := h.app
	a.shell.newTerm = nil // the production emulator, the one a view draws
	if err := a.ShellStart(); err != nil {
		t.Fatalf("ShellStart: %v", err)
	}
	h.waitFor("shell live", func() bool { return selectedPhase(a) == shellLive })
	conn := h.connFor("t41")
	screen := a.terminals.selected.screen.(termScreen)

	// The desktop's own view draws the very terminal the stream mirrors.
	tt := ui.NewTester(func(c *ui.Context) { terminal.View(c, screen.Terminal).Fill() }, 600, 300)
	tt.Frame()
	conn.feed("\x1b[31m$ ls\x1b[0m\r\nREADME.md\r\n")
	waitShellText(t, a, "README.md")
	tt.Frame()

	if _, err := a.ShellAttach("c1", 60, 20); err != nil {
		t.Fatalf("ShellAttach: %v", err)
	}
	frame, ok := a.ShellFrame("c1")
	if !ok {
		t.Fatal("no frame for the attached client")
	}
	dst, err := terminal.New(terminal.Options{Command: []string{"/bin/cat"}})
	if err != nil {
		t.Fatalf("destination terminal: %v", err)
	}
	defer dst.Close()
	dst.Resize(frame.Cols, frame.Rows)
	dst.Feed(frame.Data)
	if got := dst.Text(); !strings.Contains(got, "README.md") {
		t.Fatalf("the frame of a drawn screen misses it: %q", got)
	}

	// The view drawing in between does not take the change the mirror needs.
	conn.feed("second\r\n")
	waitShellText(t, a, "second")
	tt.Frame()
	frame, ok = a.ShellFrame("c1")
	if !ok {
		t.Fatal("the view's draw consumed the change the mirror had to frame")
	}
	dst.Feed(frame.Data)
	if got := dst.Text(); !strings.Contains(got, "second") {
		t.Fatalf("the frame after a view draw misses the change: %q", got)
	}
	if got := screen.Text(); !strings.Contains(got, "second") {
		t.Fatalf("the desktop's own view lost the screen: %q", got)
	}
}
