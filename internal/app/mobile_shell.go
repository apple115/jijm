package app

import (
	"time"
	"unicode/utf8"

	"jijm/internal/remote"
)

// The mobile Shell projection mirrors the desktop's "open shell" drawer: its
// phase, its target, and the emulator's plain text. It is deliberately not an
// ANSI/attach terminal; the phone renders text and sends arbitrary command
// input or a few named keys, exactly like typing in the drawer.

// ShellState projects the active scope's personal shell for the phone. It runs
// on the UI thread and only reads in-memory state.
func (a *App) ShellState() remote.ShellStatusResult {
	s := &a.shell
	host, cwd := a.shellDisplayTarget()
	state := "none"
	switch s.phase {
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
		Running: s.phase == shellLive,
	}
}

// ShellText is ShellState plus the emulator's plain-text screen. The text is
// capped at the protocol budget, keeping the tail where the newest output and
// the prompt are. While the drawer reconnects the last screen is still shown,
// so it is still what the phone mirrors.
func (a *App) ShellText() remote.ShellTextResult {
	result := remote.ShellTextResult{ShellStatusResult: a.ShellState()}
	if a.shell.screen != nil {
		result.Text = truncateUTF8Tail(a.shell.screen.Text(), remote.MaxShellTextBytes)
	}
	result.AtMS = time.Now().UnixMilli()
	return result
}

// ShellStart starts or adopts the shell of the desktop's current scope. It is
// idempotent: a shell already starting, live, exited or failed is left as it
// is, exactly like opening the drawer again.
func (a *App) ShellStart() error {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		return remote.ErrNotReady
	}
	a.startShell()
	return nil
}

// ShellRestart ends the active scope's shell and starts a fresh one on the
// current target. The work runs in the background like the drawer's refresh
// button.
func (a *App) ShellRestart() error {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		return remote.ErrNotReady
	}
	a.restartShell()
	return nil
}

// ShellInput writes text to the shell's pty, the same wire a desktop
// keystroke reaches. It is rejected unless the stream is live; a write
// failure means the stream just dropped and the reconnect path will notice.
func (a *App) ShellInput(text string, enter bool) error {
	s := &a.shell
	if s.phase != shellLive || s.conn == nil {
		return remote.ErrNotReady
	}
	data := []byte(text)
	if enter {
		data = append(data, '\r')
	}
	if len(data) == 0 {
		return nil
	}
	if _, err := s.conn.Write(data); err != nil {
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
	s := &a.shell
	if s.phase != shellLive || s.conn == nil {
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
	if _, err := s.conn.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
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
