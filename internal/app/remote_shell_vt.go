package app

import (
	"encoding/json"
	"io"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// The personal Shell drawer's live terminal on a remote chat. shell.watch
// brings the host's state and plain text, which every host serves; when the
// host also streams its own shell screen, the drawer shows a real terminal
// instead: mygo's emulator behind terminal.View, fed the host's VT frames
// through a Conn, with the keyboard written back as shell.raw and the size as
// shell.resize. The text projection stays as the screen for hosts that refuse
// shell.attach (an older host, or a screen it cannot mirror) and for a client
// whose emulator will not start, so the drawer never shows less than it did
// before this stream existed.
//
// The host frames its screen with terminal.Mirror, so what arrives is what
// the desktop's own emulator shows: colors, the cursor, the scrollback and
// the alternate screen of a full-screen program, cell for cell.

// remoteShellVT is one attachment of the host shell: the client terminal that
// shows the frames and the conn that carries them. It lives on the UI thread;
// only the conn is touched by the terminal's reader goroutine.
type remoteShellVT struct {
	link       *remoteChatLink
	conn       *remoteShellConn
	term       terminalScreen
	fontFamily string
	// frames counts the frame events applied, so the drawer keeps the text
	// projection until the real terminal has something to show.
	frames int
	stop   func()
}

// remoteShellFrame is one queued frame: the bytes the host framed and the
// size they were drawn at (0 when the frame continues the one before, which
// the host only splits for size).
type remoteShellFrame struct {
	cols, rows int
	data       []byte
}

// remoteShellConn is the terminal's Conn for a remote shell. Read serves the
// frames the link pushed, Write sends what the terminal produced as
// shell.raw, and Resize asks the host's shell screen to take the size the view
// lays out. It is fed on the UI thread and read on the terminal's own
// goroutine; every field is under mu.
type remoteShellConn struct {
	mu      sync.Mutex
	pending []remoteShellFrame
	buf     []byte
	closed  bool
	broke   bool
	// enabled gates Write and Resize until shell.attach is on its way, so a
	// size the terminal asks for while it is built cannot overtake the
	// attach or resize a screen no mirror is watching yet.
	enabled bool
	// resize applies a frame's size before its bytes, so the terminal lays
	// the frame out at the size the host drew it.
	resize func(cols, rows int)
	// send queues one request on the drawer's ordered queue.
	send func(method string, params any)
	wake chan struct{}
	done chan struct{}
}

// remoteShellQueueMax bounds the frames waiting for the terminal to read
// them. The terminal reads them in microseconds, so a backlog this deep means
// it stopped; the conn fails and the drawer starts the attachment over rather
// than growing without bound.
const remoteShellQueueMax = 256

func newRemoteShellConn(send func(method string, params any)) *remoteShellConn {
	return &remoteShellConn{
		send: send,
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

// enable lets the conn send its own requests, once the attach is queued.
func (c *remoteShellConn) enable() {
	c.mu.Lock()
	c.enabled = true
	c.mu.Unlock()
}

// bind gives the conn the terminal its frames are drawn in. It runs before
// the attach that can deliver a frame.
func (c *remoteShellConn) bindSize(resize func(cols, rows int)) {
	c.mu.Lock()
	c.resize = resize
	c.mu.Unlock()
}

// push queues one frame from the host, in arrival order.
func (c *remoteShellConn) push(frame remoteShellFrame) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if len(c.pending) >= remoteShellQueueMax {
		c.broke = true
		c.mu.Unlock()
		_ = c.Close()
		return
	}
	c.pending = append(c.pending, frame)
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// failed reports a conn that stopped reading its frames, so the drawer can
// start the attachment over instead of queueing frames it will never show.
func (c *remoteShellConn) failed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.broke
}

// Read serves the queued frames, applying each one's size first.
func (c *remoteShellConn) Read(p []byte) (int, error) {
	for {
		c.mu.Lock()
		if len(c.buf) > 0 {
			n := copy(p, c.buf)
			c.buf = c.buf[n:]
			c.mu.Unlock()
			return n, nil
		}
		if len(c.pending) > 0 {
			frame := c.pending[0]
			c.pending = c.pending[1:]
			resize := c.resize
			c.mu.Unlock()
			if frame.cols > 0 && frame.rows > 0 && resize != nil {
				resize(frame.cols, frame.rows)
			}
			c.mu.Lock()
			c.buf = frame.data
			c.mu.Unlock()
			continue
		}
		if c.closed {
			c.mu.Unlock()
			return 0, io.EOF
		}
		c.mu.Unlock()
		select {
		case <-c.wake:
		case <-c.done:
		}
	}
}

// Write sends what the terminal produced, split at the protocol's per-request
// budget. The terminal's bytes are copied: it may reuse p as soon as Write
// returns, while the request waits in the queue.
func (c *remoteShellConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed, enabled, send := c.closed, c.enabled, c.send
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	data := append([]byte(nil), p...)
	if !enabled {
		return len(p), nil
	}
	for len(data) > 0 {
		n := min(len(data), remote.MaxShellRawBytes)
		chunk := data[:n]
		data = data[n:]
		if send != nil {
			send("shell.raw", map[string]any{"data": chunk})
		}
	}
	return len(p), nil
}

// Resize asks the host's shell screen to take the size the view fits. A
// terminal screen sized by the host's frames (ResizeByConn) calls this only
// with the size it laid out.
func (c *remoteShellConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > remote.MaxShellCols || rows > remote.MaxShellRows {
		return nil
	}
	c.mu.Lock()
	closed, enabled, send := c.closed, c.enabled, c.send
	c.mu.Unlock()
	if closed || !enabled || send == nil {
		return nil
	}
	send("shell.resize", map[string]any{"cols": cols, "rows": rows})
	return nil
}

// Close ends the read side, so the terminal's reader sees EOF.
func (c *remoteShellConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.pending, c.buf = nil, nil
	c.mu.Unlock()
	close(c.done)
	return nil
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

// syncRemoteShellVT follows the watch with an attached terminal: it starts one
// once the host reports a running shell, drops it when the shell stops, the
// drawer leaves view or the link goes, and never retries a host that refused.
func (a *App) syncRemoteShellVT() {
	st := &a.shell.remote
	if vt := st.vt; vt != nil {
		if vt.conn.failed() {
			// The terminal stopped reading its frames, and a frame is a delta
			// of the one before: starting the attachment over is what gives
			// it a whole screen again, which the next frame does.
			a.stopRemoteShellVT(false)
			return
		}
		select {
		case <-vt.term.Done():
			// The emulator ended under the stream. The text projection takes
			// over, and the watch is read again because no text was pushed
			// while the frames carried the screen.
			a.stopRemoteShellVT(true)
			a.refreshRemoteShellText()
			return
		default:
		}
	}
	if st.vtRefused || st.vt != nil || !a.remoteShellWanted() {
		return
	}
	if st.link == nil || !st.live || !st.status.Running {
		return
	}
	a.startRemoteShellVT()
}

// refreshRemoteShellText reads the watch's text projection again, for the
// drawer that fell back from frames to text.
func (a *App) refreshRemoteShellText() {
	st := &a.shell.remote
	l := st.link
	if l == nil || !st.watching {
		return
	}
	gen := st.gen
	caller := a.remoteShellCaller(l)
	a.remoteShellQueue().push(func() {
		var result remote.ShellTextResult
		err := caller("shell.watch", map[string]any{}, &result)
		a.submit(func() { a.finishRemoteShellWatch(gen, result, err) })
	})
}

// startRemoteShellVT attaches one terminal to the host's shell. The event
// subscription goes in before the request, so no frame pushed between the
// reply and the first change is missed.
func (a *App) startRemoteShellVT() {
	st := &a.shell.remote
	l := st.link
	if l == nil {
		return
	}
	caller := a.remoteShellCaller(l)
	conn := newRemoteShellConn(func(method string, params any) {
		a.remoteShellQueue().push(func() { _ = caller(method, params, nil) })
	})
	screen, err := a.remoteShellNewTermFunc()(conn)
	if err != nil {
		// No emulator on this client: the text projection is the screen.
		_ = conn.Close()
		st.vtRefused = true
		return
	}
	vt := &remoteShellVT{link: l, conn: conn, term: screen}
	// The drawer opened on the projection; the terminal takes the keyboard
	// when it first draws, so a person can type into it right away.
	st.vtWantFocus = true
	conn.bindSize(screen.Resize)
	a.applyTerminalFont(screen, &vt.fontFamily)
	vt.stop = l.onEvent(func(ev remote.Event) { a.handleRemoteShellFrame(vt, ev) })
	st.vt = vt
	// The attach carries the size the terminal has now, so the host's screen
	// is the size this drawer draws before the view lays it out and asks for
	// its own.
	cols, rows := screen.Size()
	a.remoteShellQueue().push(func() {
		var result remote.ShellAttachResult
		err := caller("shell.attach", map[string]any{"cols": cols, "rows": rows}, &result)
		a.submit(func() { a.finishRemoteShellAttach(vt, result, err) })
	})
	conn.enable()
}

// finishRemoteShellAttach takes the size the host's screen is drawn at. A host
// that refuses the stream (unsupported: an older build, or a screen that
// cannot be mirrored) leaves the drawer on the text projection for this link.
func (a *App) finishRemoteShellAttach(vt *remoteShellVT, result remote.ShellAttachResult, err error) {
	st := &a.shell.remote
	if st.vt != vt {
		return
	}
	if err != nil {
		a.stopRemoteShellVT(true)
		return
	}
	if result.Cols > 0 && result.Rows > 0 {
		vt.term.Resize(result.Cols, result.Rows)
	}
}

// handleRemoteShellFrame queues one pushed frame for this attachment. Frames
// of a replaced attachment are dropped: their terminal is gone.
func (a *App) handleRemoteShellFrame(vt *remoteShellVT, ev remote.Event) {
	st := &a.shell.remote
	if st.vt != vt || vt.link != st.link || ev.Name != "shell.frame" {
		return
	}
	var frame remote.ShellFrame
	if err := json.Unmarshal(ev.Data, &frame); err != nil || len(frame.Data) == 0 {
		return
	}
	vt.frames++
	vt.conn.push(remoteShellFrame{cols: frame.Cols, rows: frame.Rows, data: frame.Data})
}

// stopRemoteShellVT closes the attachment: the conn, so the terminal's reader
// ends, the terminal itself, and the host's mirror. refuse records that the
// host would not stream, which keeps the drawer on the text projection for
// this link instead of asking again every frame.
func (a *App) stopRemoteShellVT(refuse bool) {
	st := &a.shell.remote
	vt := st.vt
	if vt == nil {
		return
	}
	st.vt = nil
	if refuse {
		st.vtRefused = true
	}
	if vt.stop != nil {
		vt.stop()
		vt.stop = nil
	}
	_ = vt.conn.Close()
	_ = vt.term.Close()
	if l := vt.link; l != nil && l == st.link && l.State() == remoteChatOnline {
		caller := a.remoteShellCaller(l)
		a.remoteShellQueue().push(func() { _ = caller("shell.detach", map[string]any{}, nil) })
	}
}

// remoteShellTerminal draws the attached terminal. It takes the keyboard once
// the drawer opens, as the text projection does, and the terminal handles the
// keys from there.
func (a *App) remoteShellTerminal(c *ui.Context) {
	vt := a.shell.remote.vt
	if vt == nil {
		return
	}
	a.applyTerminalFont(vt.term, &vt.fontFamily)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		view := vt.term.View(c).Fill()
		if a.shell.remote.vtWantFocus {
			view.Focus()
			a.shell.remote.vtWantFocus = false
		}
	})
}
