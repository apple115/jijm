package app

import (
	"context"
	"errors"
	"io"

	"jijm/internal/host"
)

// remoteShellVT is one remote terminal attachment: the Conn, the terminal
// that draws it, and the cancel that ends the attach while it is still on its
// way. It lives on the UI thread; the Conn and the terminal run on their own
// goroutines. A remote chat's Terminal tab is its one user today.
type remoteShellVT struct {
	conn   host.Conn
	term   terminalScreen
	cancel context.CancelFunc
	// pending marks an attachment still waiting for its Conn, so the tab shows
	// its connecting state rather than an empty screen.
	pending bool
	font    terminalFontState
}

// remoteVTAttach is one attach attempt for a remote terminal surface. It turns
// a host Conn into a drawn terminal; the hooks are what the surface does when
// the attachment installs, fails or ends.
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
	// exit, when set, reports how the attached Conn ended.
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
	a.publishUI()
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
				a.publishUI()
			})
		}()
	}
	if att.install != nil {
		att.install(att.vt, conn, screen)
	}
	a.publishUI()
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
	a.publishUI()
}
