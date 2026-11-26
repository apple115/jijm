package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// The host side of a run-terminal attachment (terminal.attach/raw/resize/
// detach). A paired client draws a run's screen itself, so this Mac opens the
// same hc attach stream the local Terminal tab would and mirrors its own
// emulator of that stream (terminal.Mirror), exactly as ShellAttach mirrors the
// personal shell. Input bytes go to the same hc attach; a resize reaches hc as
// the run's pty size; detach closes the screen. The mirror lives as long as the
// client's connection does.
//
// All of it lives on the UI thread except the hc attach itself: the server
// calls the attach from a connection goroutine and the frame reader from
// Publish.

// runTerminalAttachTimeout bounds the hc attach one client's run screen needs
// before the request fails instead of hanging.
const runTerminalAttachTimeout = 10 * time.Second

// runTerminalHost is one attached client's screen for one run: the host's own
// emulator of the run's pty and the mirror that turns it into the client's
// frames.
type runTerminalHost struct {
	runID  string
	conn   terminalConn
	term   terminalScreen
	mirror terminalMirror
	// cancel ends the attach's context, and with it the hc stream: the
	// context is the stream's lifetime, not just the request's.
	cancel context.CancelFunc
	// closed means the run's stream ended; endSent means the client was told.
	closed   bool
	endSent  atomic.Bool
	exitCode *int
	errText  string
}

// runTerminalKey names one client's attachment to one run.
func runTerminalKey(id, runID string) string { return id + "\x00" + runID }

// runTerminalScreens is the live attachments, keyed by connection and run.
func (a *App) runTerminalScreens() map[string]*runTerminalHost {
	if a.runTerminals == nil {
		a.runTerminals = make(map[string]*runTerminalHost)
	}
	return a.runTerminals
}

// RunTerminalAttach starts (or starts over) one client's screen for a run. It
// runs on the connection's goroutine: the hc attach is a network round trip and
// must not hold the read loop.
func (a *App) RunTerminalAttach(id, runID string, cols, rows int) (remote.ShellAttachResult, error) {
	if a.stopping {
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	address, err := a.runTerminalAddressForAttach(runID)
	if err != nil {
		return remote.ShellAttachResult{}, err
	}
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	// The attach's context is the stream's lifetime: hc ends an attach when
	// its context does. The request is bounded on its own, so a handshake that
	// never answers fails without cancelling a stream that did.
	ctx, cancel := context.WithCancel(context.Background())
	type attached struct {
		conn terminalConn
		err  error
	}
	done := make(chan attached, 1)
	go func() {
		conn, err := a.terminalAttachFunc()(ctx, address, hc.AttachOptions{
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		done <- attached{conn: conn, err: err}
	}()
	var got attached
	select {
	case got = <-done:
	case <-time.After(runTerminalAttachTimeout):
		cancel()
		// A stream that lands after the deadline is closed, so the host does
		// not keep one no client reads.
		go func() {
			if late := <-done; late.conn != nil {
				_ = late.conn.Close()
			}
		}()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	if got.err != nil {
		cancel()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	conn := got.conn
	screen, screenErr := a.newRunTerminalScreen(publishWakeConn{terminalConn: conn, wake: a.mobileWakePublish})
	if screenErr != nil {
		_ = conn.Close()
		cancel()
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	mirrorer, ok := screen.(terminalMirrorer)
	if !ok {
		// A screen that cannot be mirrored (a test fake, an emulator without
		// libghostty-vt) leaves the client one disabled state.
		_ = screen.Close()
		_ = conn.Close()
		cancel()
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	// The client's view is the only one drawing this run here, so its size is
	// the run's size; the screen tells hc, exactly as a local attach does.
	screen.Resize(cols, rows)
	mirror, mirrorErr := mirrorer.NewMirror()
	if mirrorErr != nil {
		_ = screen.Close()
		_ = conn.Close()
		cancel()
		return remote.ShellAttachResult{}, remote.ErrUnsupported
	}
	host := &runTerminalHost{runID: runID, conn: conn, term: screen, mirror: mirror, cancel: cancel}
	if !a.installRunTerminal(id, host) {
		mirror.Close()
		_ = screen.Close()
		_ = conn.Close()
		cancel()
		return remote.ShellAttachResult{}, remote.ErrNotReady
	}
	// A run that ends closes its stream; the tab keeps the last screen and the
	// exit state the frame carries next.
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.submit(func() { a.finishRunTerminal(id, host, err) })
	}()
	c, r := screen.Size()
	return remote.ShellAttachResult{Cols: c, Rows: r}, nil
}

// runTerminalAddressForAttach resolves one run's or project terminal's hc
// address on the UI thread, which owns the run and terminal lists.
func (a *App) runTerminalAddressForAttach(runID string) (string, error) {
	if strings.HasPrefix(runID, host.ProjectTerminalAddressPrefix) {
		addr := strings.TrimSpace(strings.TrimPrefix(runID, host.ProjectTerminalAddressPrefix))
		if addr == "" {
			return "", remote.ErrUnknownRun
		}
		type answer struct{ ok bool }
		ch := make(chan answer, 1)
		a.submit(func() {
			if _, ok := a.state.Terminals[addr]; ok {
				ch <- answer{ok: true}
				return
			}
			for _, it := range a.terminals.items {
				if it != nil && it.jijmHost == "" && it.address == addr {
					ch <- answer{ok: true}
					return
				}
			}
			ch <- answer{}
		})
		select {
		case got := <-ch:
			if !got.ok {
				return "", remote.ErrUnknownRun
			}
			return addr, nil
		case <-time.After(runTerminalAttachTimeout):
			return "", remote.ErrNotReady
		}
	}
	type answer struct{ address string }
	ch := make(chan answer, 1)
	a.submit(func() {
		r, ok := a.runByID(runID)
		if !ok || r.Terminal == "" {
			ch <- answer{}
			return
		}
		ch <- answer{address: r.Terminal}
	})
	select {
	case got := <-ch:
		if got.address == "" {
			return "", remote.ErrUnknownRun
		}
		return got.address, nil
	case <-time.After(runTerminalAttachTimeout):
		return "", remote.ErrNotReady
	}
}

// newRunTerminalScreen builds the host's own emulator of a run's stream. It is
// a real terminal in production; a test installs its own through the terminal
// tab's seam.
func (a *App) newRunTerminalScreen(conn io.ReadWriteCloser) (terminalScreen, error) {
	if newTerm := a.terminal.newTerm; newTerm != nil {
		return newTerm(conn, false)
	}
	return newRunTerminalEmulator(conn)
}

// installRunTerminal swaps the client's screen in on the UI thread. It reports
// false when the app is going away.
func (a *App) installRunTerminal(id string, host *runTerminalHost) bool {
	done := make(chan struct{})
	a.submit(func() {
		defer close(done)
		screens := a.runTerminalScreens()
		key := runTerminalKey(id, host.runID)
		if old := screens[key]; old != nil {
			// An attach that starts over replaces the screen it had. The
			// previous mirror's frames are deltas of a screen the client just
			// restarted, so it must not be reused.
			closeRunTerminalHost(old)
		}
		screens[key] = host
	})
	return waitClosed(done, runTerminalAttachTimeout)
}

// finishRunTerminal records how a run's stream ended, so the next frame closes
// the client's screen with the exit facts.
func (a *App) finishRunTerminal(id string, host *runTerminalHost, err error) {
	screens := a.runTerminalScreens()
	if screens[runTerminalKey(id, host.runID)] != host || host.closed {
		return
	}
	host.closed = true
	// The stream ended on its own; the context that governed its lifetime has
	// nothing left to govern.
	if host.cancel != nil {
		host.cancel()
		host.cancel = nil
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		if closeErr.ExitCode != nil {
			code := int(*closeErr.ExitCode)
			host.exitCode = &code
		}
		if closeErr.Reason != "" {
			host.errText = closeErr.Reason
		}
	} else if err != nil {
		host.errText = err.Error()
	}
	a.mobileStateChanged()
}

// RunTerminalFrame returns what brings one client's terminal to what the run's
// screen shows now, with the size it was drawn at. ok is false when nothing
// changed. A closed screen reports the end once, after its last frame.
func (a *App) RunTerminalFrame(id, runID string) (remote.ShellFrame, bool) {
	host := a.runTerminalScreens()[runTerminalKey(id, runID)]
	if host == nil {
		return remote.ShellFrame{}, false
	}
	return host.publishFrame().frame(runID)
}

type publishedTerminalFrame struct {
	screen      terminalScreen
	mirrorFrame func() ([]byte, bool)
	endSent     *atomic.Bool
	exitCode    *int
	errText     string
}

func (h *runTerminalHost) publishFrame() publishedTerminalFrame {
	frame := publishedTerminalFrame{screen: h.term}
	if h.mirror != nil {
		frame.mirrorFrame = h.mirror.Frame
	}
	if h.closed {
		frame.endSent, frame.exitCode, frame.errText = &h.endSent, h.exitCode, h.errText
	}
	return frame
}

func (t publishedTerminalFrame) frame(runID string) (remote.ShellFrame, bool) {
	var frame remote.ShellFrame
	if t.mirrorFrame != nil {
		frame.Data, _ = t.mirrorFrame()
	}
	if len(frame.Data) == 0 {
		if t.endSent == nil || t.endSent.Swap(true) {
			return frame, false
		}
		frame.Closed, frame.ExitCode, frame.Error = true, t.exitCode, t.errText
	}
	if t.screen != nil {
		frame.Cols, frame.Rows = t.screen.Size()
	}
	frame.RunID, frame.AtMS = runID, time.Now().UnixMilli()
	return frame, true
}

// RunTerminalRaw writes input bytes a client's terminal produced to the run's
// pty, the same wire the local Terminal tab's keys reach.
func (a *App) RunTerminalRaw(id, runID string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	host := a.runTerminalScreens()[runTerminalKey(id, runID)]
	if host == nil || host.conn == nil {
		return remote.ErrNotReady
	}
	if _, err := host.conn.Write(data); err != nil {
		return remote.ErrNotReady
	}
	return nil
}

// RunTerminalResize asks the run's screen to take the size a client laid out.
// A size outside the protocol's bounds is refused rather than resizing the
// run's pty to something absurd.
func (a *App) RunTerminalResize(id, runID string, cols, rows int) error {
	host := a.runTerminalScreens()[runTerminalKey(id, runID)]
	if host == nil || host.term == nil {
		return remote.ErrNotReady
	}
	if cols <= 0 || rows <= 0 || cols > remote.MaxShellCols || rows > remote.MaxShellRows {
		return remote.ErrUnsupported
	}
	host.term.Resize(cols, rows)
	return nil
}

// RunTerminalDetach frees one client's screen for a run, and with it the hc
// attach the client was reading.
func (a *App) RunTerminalDetach(id, runID string) {
	screens := a.runTerminalScreens()
	key := runTerminalKey(id, runID)
	host := screens[key]
	if host == nil {
		return
	}
	delete(screens, key)
	closeRunTerminalHost(host)
}

// closeRunTerminalHost closes one screen's mirror, terminal and hc stream.
func closeRunTerminalHost(host *runTerminalHost) {
	if host == nil {
		return
	}
	// Cancelling ends the attach's stream; the closes below then free what
	// read and drew it.
	if host.cancel != nil {
		host.cancel()
		host.cancel = nil
	}
	if host.mirror != nil {
		host.mirror.Close()
		host.mirror = nil
	}
	if host.term != nil {
		_ = host.term.Close()
		host.term = nil
	}
	if host.conn != nil {
		_ = host.conn.Close()
		host.conn = nil
	}
}

// closeRunTerminals frees every client's run screen (shutdown).
func (a *App) closeRunTerminals() {
	for key, host := range a.runTerminals {
		delete(a.runTerminals, key)
		closeRunTerminalHost(host)
	}
}

// waitClosed waits for a UI-thread install to finish, reporting false if the
// app is going away.
func waitClosed(done <-chan struct{}, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}
