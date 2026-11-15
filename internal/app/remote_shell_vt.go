package app

import (
	"context"
	"errors"
	"io"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
)

// The personal Shell drawer on a remote chat draws a real terminal: mygo's
// emulator behind terminal.View, fed the host's screen through a Conn from
// host.Terminal().Attach, with the keyboard written back to the same Conn and
// the size it lays out as that Conn's Resize. The host frames its screen with
// terminal.Mirror, so what arrives is what the host's own emulator shows:
// colors, the cursor, the scrollback and the alternate screen of a full-screen
// program, cell for cell.
//
// There is no plain-text projection left for this drawer. A host that predates
// the Terminal domain is told, once, to upgrade; a host of this version that
// cannot stream its screen shows that reason with a retry; a client whose
// emulator will not start says so instead of pretending to be a terminal. The
// watch (shell.watch) still supplies the shell's state, so the drawer can offer
// start and restart without a screen to draw.

// remoteShellVT is the drawer's live attachment: the Conn, the terminal that
// draws it, and the cancel that ends the attach while it is still on its way.
// It lives on the UI thread; the Conn and the terminal run on their own
// goroutines.
type remoteShellVT struct {
	conn   host.Conn
	term   terminalScreen
	cancel context.CancelFunc
	// pending marks an attachment still waiting for its Conn, so the drawer
	// shows its connecting state rather than an empty screen.
	pending    bool
	fontFamily string
}

// remoteShellNewTermFunc builds the terminal that shows the host's frames.
func (a *App) remoteShellNewTermFunc() func(io.ReadWriteCloser) (terminalScreen, error) {
	if newTerm := a.shell.remote.newTerm; newTerm != nil {
		return newTerm
	}
	return func(conn io.ReadWriteCloser) (terminalScreen, error) {
		// The host's frames carry the size, so the view never lays the
		// screen out itself: it tells Conn the size it fits and draws at the
		// size the frames set.
		term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
}

// syncRemoteShellVT starts the attachment once the host reports a running
// shell, and drops it when the shell stops, the drawer leaves view or the link
// goes. A stopped attachment does not retry by itself: the shell's own state
// change or the retry button starts the next one.
func (a *App) syncRemoteShellVT() {
	st := &a.shell.remote
	if vt := st.vt; vt != nil {
		if vt.term != nil {
			select {
			case <-vt.term.Done():
				// The emulator ended under the stream; the next frame would
				// draw into a terminal nobody sees.
				a.stopRemoteShellVT()
				return
			default:
			}
		}
	}
	if st.vt != nil || st.vtErr != "" || !a.remoteShellWanted() {
		return
	}
	if st.link == nil || !st.live || !st.status.Running {
		return
	}
	// An old host and a host without the Terminal domain are named once by
	// the drawer's own state; attaching would only fail per frame.
	if a.hostNeedsUpgrade() || a.hostMissingDomain(host.DomainTerminal) {
		return
	}
	a.startRemoteShellVT()
}

// startRemoteShellVT attaches one terminal to the host's personal shell. The
// work runs off the UI thread: the attach is a request and the emulator starts
// a reader, neither of which may hold up a frame.
func (a *App) startRemoteShellVT() {
	st := &a.shell.remote
	l := st.link
	if l == nil {
		return
	}
	cols, rows := st.vtCols, st.vtRows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	ctx, cancel := context.WithCancel(context.Background())
	vt := &remoteShellVT{cancel: cancel, pending: true}
	st.vt = vt
	gen := st.gen
	termHost := a.remoteTerminalHost(l)
	newTerm := a.remoteShellNewTermFunc()
	go func() {
		conn, err := termHost.Terminal().Attach(ctx, host.ProjectRef{}, cols, rows)
		if err != nil {
			cancel()
			a.submit(func() { a.finishRemoteShellVTFailed(vt, gen, err) })
			return
		}
		screen, err := newTerm(conn)
		if err != nil {
			_ = conn.Close()
			cancel()
			a.submit(func() { a.finishRemoteShellVTFailed(vt, gen, err) })
			return
		}
		// A frame carries the size the host drew it at, and the terminal
		// lays it out at that size; the binding goes in before the reader
		// takes its first frame.
		if sized, ok := conn.(host.FrameResizer); ok {
			sized.BindFrameSize(screen.Resize)
		}
		a.submit(func() { a.finishRemoteShellVT(vt, gen, conn, screen) })
	}()
}

// finishRemoteShellVT installs the attachment only for the drawer that asked
// for it; a reply for a stopped or replaced attachment is closed instead.
func (a *App) finishRemoteShellVT(vt *remoteShellVT, gen int, conn host.Conn, screen terminalScreen) {
	st := &a.shell.remote
	if st.vt != vt || gen != st.gen {
		_ = screen.Close()
		_ = conn.Close()
		if vt.cancel != nil {
			vt.cancel()
		}
		return
	}
	vt.conn, vt.term = conn, screen
	vt.pending = false
	vt.fontFamily = ""
	a.applyTerminalFont(screen, &vt.fontFamily)
	// The drawer opened on its header; the terminal takes the keyboard when
	// it first draws, so a person can type into it right away.
	st.vtWantFocus = true
}

// finishRemoteShellVTFailed records why no terminal arrived. The drawer keeps
// the reason and a retry instead of falling back to a text screen.
func (a *App) finishRemoteShellVTFailed(vt *remoteShellVT, gen int, err error) {
	st := &a.shell.remote
	if st.vt != vt || gen != st.gen {
		return
	}
	st.vt = nil
	if vt.cancel != nil {
		vt.cancel()
	}
	if err == nil {
		err = errors.New("终端不可用")
	}
	st.vtErr = err.Error()
}

// stopRemoteShellVT ends the attachment: the pending attach, the Conn (which
// frees the host's mirror) and the terminal itself.
func (a *App) stopRemoteShellVT() {
	st := &a.shell.remote
	vt := st.vt
	if vt == nil {
		return
	}
	st.vt = nil
	st.vtWantFocus = false
	if vt.cancel != nil {
		vt.cancel()
	}
	if vt.conn != nil {
		_ = vt.conn.Close()
	}
	if vt.term != nil {
		_ = vt.term.Close()
	}
}

// remoteShellTerminal draws the attached terminal. It takes the keyboard once
// the drawer opens, as every panel's live surface does, and the terminal
// handles the keys from there.
func (a *App) remoteShellTerminal(c *ui.Context) {
	st := &a.shell.remote
	vt := st.vt
	if vt == nil || vt.term == nil {
		return
	}
	a.applyTerminalFont(vt.term, &vt.fontFamily)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		view := vt.term.View(c).Fill()
		if st.vtWantFocus {
			view.Focus()
			st.vtWantFocus = false
		}
	})
	// The next attach starts at the size this screen had, so reopening the
	// drawer does not resize the host's shell back to a default grid.
	if cols, rows := vt.term.Size(); cols > 0 && rows > 0 {
		st.vtCols, st.vtRows = cols, rows
	}
}
