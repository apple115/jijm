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
	pending bool
	font    terminalFontState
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

// remoteVTAttach is one attach attempt for a remote terminal surface. The
// personal shell's drawer and a run's Terminal tab turn a host Conn into a
// drawn terminal the same way; they differ only in the target they attach to
// and in what they do when the attachment installs, fails or ends.
//
// Every hook runs on the UI loop. vt and gen identify the attempt, so a reply
// that lands after the surface moved on is dropped instead of shown.
type remoteVTAttach struct {
	vt  *remoteShellVT
	gen int
	// store publishes the pending attachment before the attach leaves, so the
	// surface can replace or stop it while the request is in flight.
	store func(vt *remoteShellVT)
	// stale reports whether this attempt is still the one the surface waits
	// for.
	stale func(vt *remoteShellVT, gen int) bool
	// install receives the attached Conn and terminal.
	install func(vt *remoteShellVT, conn host.Conn, screen terminalScreen)
	// fail records why no terminal arrived.
	fail func(err error)
	// exit, when set, reports how the attached Conn ended. A run's screen has
	// an exit; the personal shell's screen does not.
	exit func(err error)
}

// startRemoteVTAttachment runs one attach off the UI thread and reports it back
// there. The ctx it creates is cancelled when the attachment is closed while
// still pending, which frees the host's half of a request that never landed.
func (a *App) startRemoteVTAttachment(link *remoteChatLink, target host.ProjectRef, cols, rows int,
	att remoteVTAttach, newTerm func(io.ReadWriteCloser) (terminalScreen, error)) {
	ctx, cancel := context.WithCancel(context.Background())
	vt := &remoteShellVT{cancel: cancel, pending: true}
	att.vt = vt
	if att.store != nil {
		att.store(vt)
	}
	termHost := a.remoteTerminalHost(link)
	go func() {
		conn, err := termHost.Terminal().Attach(ctx, target, cols, rows)
		if err != nil {
			cancel()
			a.submit(func() { a.failRemoteVTAttachment(att, err) })
			return
		}
		screen, err := newTerm(conn)
		if err != nil {
			_ = conn.Close()
			cancel()
			a.submit(func() { a.failRemoteVTAttachment(att, err) })
			return
		}
		// A frame carries the size the host drew it at, and the terminal lays
		// it out at that size; the binding goes in before the reader takes its
		// first frame.
		bindFrameSize(conn, screen)
		a.submit(func() { a.installRemoteVTAttachment(att, conn, screen) })
	}()
}

// bindFrameSize makes a Conn that carries framed VT resize the terminal it
// feeds, so a client draws at the host's size instead of a layout of its own.
func bindFrameSize(conn host.Conn, screen terminalScreen) {
	if sized, ok := conn.(host.FrameResizer); ok {
		sized.BindFrameSize(screen.Resize)
	}
}

// installRemoteVTAttachment hands a live attachment to its surface, or closes
// it when the surface already moved on.
func (a *App) installRemoteVTAttachment(att remoteVTAttach, conn host.Conn, screen terminalScreen) {
	if att.stale(att.vt, att.gen) {
		closeRemoteAttachParts(conn, screen)
		return
	}
	att.vt.conn, att.vt.term = conn, screen
	att.vt.pending = false
	att.vt.font = terminalFontState{}
	a.applyTerminalFont(screen, &att.vt.font)
	if att.exit != nil {
		go func() {
			<-conn.Done()
			err := remoteTerminalExitError(conn)
			a.submit(func() {
				if att.stale(att.vt, att.gen) {
					return
				}
				att.exit(err)
			})
		}()
	}
	if att.install != nil {
		att.install(att.vt, conn, screen)
	}
}

// failRemoteVTAttachment reports an attach that never produced a terminal.
func (a *App) failRemoteVTAttachment(att remoteVTAttach, err error) {
	if att.stale(att.vt, att.gen) {
		return
	}
	if att.vt.cancel != nil {
		att.vt.cancel()
	}
	if err == nil {
		err = errors.New("终端不可用")
	}
	if att.fail != nil {
		att.fail(err)
	}
}

// startRemoteShellVT attaches one terminal to the host's personal shell. The
// attachment mirrors the host's screen: it never opens a second shell there.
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
	gen := st.gen
	a.startRemoteVTAttachment(l, host.ProjectRef{}, cols, rows, remoteVTAttach{
		gen:   gen,
		store: func(vt *remoteShellVT) { st.vt = vt },
		stale: func(vt *remoteShellVT, gen int) bool { return st.vt != vt || gen != st.gen },
		install: func(_ *remoteShellVT, _ host.Conn, _ terminalScreen) {
			// The drawer opened on its header; the terminal takes the keyboard
			// when it first draws, so a person can type into it right away.
			st.vtWantFocus = true
		},
		fail: func(err error) {
			st.vt = nil
			st.vtErr = err.Error()
		},
	}, a.remoteShellNewTermFunc())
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
	a.closeRemoteAttach(vt)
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
	a.applyTerminalFont(vt.term, &vt.font)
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
