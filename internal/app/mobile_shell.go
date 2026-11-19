package app

import (
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"

	"jijm/internal/remote"
)

// The mobile Shell projection mirrors the desktop's selected terminal: its
// phase, its target, and the emulator's plain text for the phone. The desktop
// client attaches to the same screen instead (ShellAttach and the methods after
// it), so it sees colors, the cursor, the scrollback and full-screen programs
// rather than a projection. Both travel over the same link: shell.watch stays
// the state (and the phone's text) projection every host serves.

// ShellState projects the selected personal terminal for the phone. It runs on
// the UI thread and only reads in-memory state.
func (a *App) ShellState() remote.ShellStatusResult {
	host, cwd := a.shellDisplayTarget()
	phase := shellIdle
	if item := a.terminals.selected; item != nil {
		phase = item.phase
	}
	state := "none"
	switch phase {
	case shellStarting:
		state = "starting"
	case shellLive:
		state = "connected"
	case shellReconnecting:
		state = "reconnecting"
	case shellExited:
		state = "exited"
	case shellFailed:
		state = "failed"
	}
	return remote.ShellStatusResult{
		State:   state,
		Status:  a.shellConnectionStatus(),
		Host:    host,
		Cwd:     cwd,
		Running: phase == shellLive,
	}
}

// ShellText is ShellState plus the emulator's plain-text screen. The text is
// capped at the protocol budget, keeping the tail where the newest output and
// the prompt are. While the terminal reconnects the last screen is still
// shown, so it is still what the phone mirrors.
func (a *App) ShellText() remote.ShellTextResult {
	result := remote.ShellTextResult{ShellStatusResult: a.ShellState()}
	if item := a.terminals.selected; item != nil && item.screen != nil {
		result.Text = truncateUTF8Tail(item.screen.Text(), remote.MaxShellTextBytes)
	}
	result.AtMS = time.Now().UnixMilli()
	return result
}

// ShellStart starts or adopts the desktop's selected terminal, opening a
// default one when the list has no choice yet. It is idempotent: a terminal
// already starting, live, exited or failed is left as it is, exactly like
// selecting its row again.
func (a *App) ShellStart() error {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		return remote.ErrNotReady
	}
	if item := a.terminals.selected; item != nil {
		if item.phase == shellLive && item.conn != nil {
			// Already live on view: a phone's Start never tears down a healthy
			// stream to replace it with an identical one.
			a.shell.wantFocus = true
			return nil
		}
		a.openTerminalStream(item)
		return nil
	}
	if item := a.reusableTerminal(); item != nil {
		// No selection: attach an existing row instead of leaving another
		// terminal behind on the desktop.
		a.selectTerminal(item)
		return nil
	}
	on, _ := a.terminalDefaultTarget()
	a.newTerminal(on)
	return nil
}

// ShellRestart ends the selected terminal and starts a fresh one with the same
// name, machine and directory. The work runs in the background like the page's
// restart button.
func (a *App) ShellRestart() error {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		return remote.ErrNotReady
	}
	item := a.terminals.selected
	if item == nil {
		// Restart means the terminal the phone is watching, or the one the
		// desktop has: never a fresh row while one already exists.
		item = a.reusableTerminal()
	}
	if item != nil {
		a.restartShell(item)
		return nil
	}
	on, _ := a.terminalDefaultTarget()
	a.newTerminal(on)
	return nil
}

// ShellInput writes text to the shell's pty, the same wire a desktop
// keystroke reaches. It is rejected unless the stream is live; a write
// failure means the stream just dropped and the reconnect path will notice.
func (a *App) ShellInput(text string, enter bool) error {
	item := a.terminals.selected
	if item == nil || item.phase != shellLive || item.conn == nil {
		return remote.ErrNotReady
	}
	data := []byte(text)
	if enter {
		data = append(data, '\r')
	}
	if len(data) == 0 {
		return nil
	}
	if _, err := item.conn.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

// shellKeyBytes maps the protocol's named keys to the bytes a terminal sends
// for them. Names are tokens, so the desktop alone decides what each types.
var shellKeyBytes = map[string]string{
	"enter":  "\r",
	"esc":    "\x1b",
	"tab":    "\t",
	"up":     "\x1b[A",
	"down":   "\x1b[B",
	"right":  "\x1b[C",
	"left":   "\x1b[D",
	"ctrl+a": "\x01",
	"ctrl+c": "\x03",
	"ctrl+d": "\x04",
	"ctrl+e": "\x05",
	"ctrl+k": "\x0b",
	"ctrl+l": "\x0c",
	"ctrl+r": "\x12",
	"ctrl+u": "\x15",
	"ctrl+w": "\x17",
	"ctrl+z": "\x1a",
}

// ShellKeys types named keys into the live shell in one write, so a sequence
// like ctrl+c then enter reaches the program as the same burst a person's
// keyboard produces.
func (a *App) ShellKeys(keys []string) error {
	item := a.terminals.selected
	if item == nil || item.phase != shellLive || item.conn == nil {
		return remote.ErrNotReady
	}
	var data []byte
	for _, key := range keys {
		seq, ok := shellKeyBytes[key]
		if !ok {
			return remote.ErrUnsupported
		}
		data = append(data, seq...)
	}
	if len(data) == 0 {
		return remote.ErrUnsupported
	}
	if _, err := item.conn.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

// shellMirrors holds one attached client's mirror of the host's shell
// screen, keyed by the connection id the server names. It lives on the UI
// thread, as the emulator it mirrors does.
func (a *App) shellMirrors() map[string]*terminal.Mirror {
	if a.shell.mirrors == nil {
		a.shell.mirrors = make(map[string]*terminal.Mirror)
	}
	return a.shell.mirrors
}

// closeShellMirrors frees every attached client's mirror. It runs when the
// screen they mirror is replaced or closed: a mirror of a freed terminal has
// nothing left to frame, and the next attach starts over on the new screen.
// A client keeps its terminal; it stops hearing frames until it attaches
// again, which the shell's own state change makes it do.
func (a *App) closeShellMirrors() {
	for id, m := range a.shell.mirrors {
		m.Close()
		delete(a.shell.mirrors, id)
	}
}

// ShellAttach starts (or starts over) one client's mirror of the host's own
// shell screen and reports the size it is drawn at. The mirror frames the
// desktop's emulator as the desktop's own terminal does, so the client sees
// the same cells. While the desktop page is open its view owns the size, so a
// phone's resize is taken here and the desktop's next layout puts it back;
// with the page closed the phone's size is the screen's.
func (a *App) ShellAttach(id string, cols, rows int) (remote.ShellAttachResult, error) {
	item := a.terminals.selected
	if item == nil {
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	screen := item.screen
	if screen == nil || item.phase != shellLive {
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	mirrorer, ok := screen.(terminalMirrorer)
	if !ok {
		// A screen that cannot be mirrored (a test fake, an emulator without
		// libghostty-vt) leaves the client one disabled state with the reason.
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	mirrors := a.shellMirrors()
	m := mirrors[id]
	if m != nil {
		// A client that attaches again restarts its terminal, so its next
		// frame has to be a whole screen rather than a delta.
		m.Reset()
	} else {
		fresh, err := mirrorer.NewMirror()
		if err != nil {
			return remote.ShellAttachResult{}, remote.ErrUnsupported
		}
		m = fresh
		mirrors[id] = m
	}
	if cols > 0 && rows > 0 {
		screen.Resize(cols, rows)
	}
	c, r := screen.Size()
	return remote.ShellAttachResult{Cols: c, Rows: r}, nil
}

// ShellFrame returns what brings one attached client's terminal to what the
// host's shell shows now, with the size it was drawn at. ok is false when
// nothing changed, so an idle shell pushes nothing.
func (a *App) ShellFrame(id string) (remote.ShellFrame, bool) {
	m := a.shell.mirrors[id]
	if m == nil {
		return remote.ShellFrame{}, false
	}
	data, _ := m.Frame()
	if len(data) == 0 {
		return remote.ShellFrame{}, false
	}
	frame := remote.ShellFrame{Data: data, AtMS: time.Now().UnixMilli()}
	if item := a.terminals.selected; item != nil && item.screen != nil {
		frame.Cols, frame.Rows = item.screen.Size()
	}
	return frame, true
}

// ShellRaw writes input bytes a client's terminal produced to the shell's
// pty, the same wire a desktop keystroke reaches. A terminal sends whole key
// sequences and bracketed pastes this way, which the named-key vocabulary
// cannot express.
func (a *App) ShellRaw(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	return a.ShellInput(string(data), false)
}

// ShellResize resizes the host's shell screen to what an attached client laid
// out. A size outside the protocol's bounds is refused rather than resizing
// the desktop's screen to something absurd.
func (a *App) ShellResize(cols, rows int) error {
	item := a.terminals.selected
	if item == nil {
		return remote.ErrNotReady
	}
	screen := item.screen
	if screen == nil || item.phase != shellLive {
		return remote.ErrNotReady
	}
	if cols <= 0 || rows <= 0 || cols > remote.MaxShellCols || rows > remote.MaxShellRows {
		return remote.ErrUnsupported
	}
	screen.Resize(cols, rows)
	return nil
}

// ShellDetach frees the mirror of a connection that stopped watching.
func (a *App) ShellDetach(id string) {
	if m := a.shell.mirrors[id]; m != nil {
		m.Close()
		delete(a.shell.mirrors, id)
	}
}

// truncateUTF8Tail cuts s to its last limit bytes without splitting a rune.
func truncateUTF8Tail(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := len(s) - limit
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}
