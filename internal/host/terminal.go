package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// The Terminal domain. A panel asks a host for one attachment and drives it as
// an ordinary terminal Conn: the bytes it writes reach the program's pty, the
// bytes it reads are the screen's VT, the size it lays out is the size the host
// draws, and closing it lets the host free its mirror. LocalHost answers with
// the app's hc attach stream; RemoteHost answers with a Conn over the live
// link. A panel cannot tell the two apart.

// Terminal is the Terminal domain. Attach binds one terminal to a host screen:
// the personal shell when target.RunID is empty, otherwise that run's terminal.
// Cols and Rows are the size the view lays out at attach time.
type Terminal interface {
	Attach(ctx context.Context, target ProjectRef, cols, rows int) (Conn, error)
}

// Conn is one attachment to a host screen. It is an io.ReadWriteCloser with
// the two things a terminal view needs beyond a pipe: the size it asks the
// host to take, and the signal that the screen ended.
type Conn interface {
	io.ReadWriteCloser
	// Resize asks the host to draw its screen at this size.
	Resize(cols, rows int) error
	// Done is closed when the attachment ends, on its own or by Close.
	Done() <-chan struct{}
}

// ExitInfo is a Conn that reports why its screen ended, for a panel that keeps
// a run's last screen with its exit state. Code is the program's exit code when
// the host knows one; message is the reason's own text.
type ExitInfo interface {
	Exit() (code int, hasCode bool, message string)
}

// FrameResizer is a Conn that carries the host's screen as framed VT, each
// frame at the size it was drawn. A terminal that draws at the host's size
// (mygo's ResizeByConn) binds its own Resize here before it reads, so every
// frame is laid out at the size the host drew it. Read waits for the binding
// while a sized frame is at the head, so a frame can never land at the wrong
// size.
type FrameResizer interface {
	BindFrameSize(resize func(cols, rows int))
}

// TerminalAttachResult is one attachment's reply: the size the host's screen
// is drawn at. A client takes it before it reads the frames.
type TerminalAttachResult struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// TerminalConnector is how a LocalHost reaches a terminal on this machine. The
// app supplies it: this package names the target and the size, and the app
// knows how the personal shell is started and how hc is attached, so the host
// package never imports the terminal client.
type TerminalConnector interface {
	// TerminalAddress resolves the hc address an attachment follows: this
	// machine's personal shell, which is started or adopted exactly as the
	// local terminal tab does, or one run's terminal.
	TerminalAddress(ctx context.Context, target ProjectRef) (string, error)
	// AttachTerminal opens one hc attach stream at that address.
	AttachTerminal(ctx context.Context, on, address string, cols, rows int) (Conn, error)
}

// Bounds of one attachment, shared with the wire so a request cannot name a
// size or a write the protocol cannot carry. internal/remote reuses them.
const (
	// MaxTerminalCols and MaxTerminalRows bound the size a view may ask for.
	MaxTerminalCols = 1000
	MaxTerminalRows = 500
	// MaxTerminalRawBytes caps one input write. A terminal sends whole key
	// sequences and bracketed pastes; a larger chunk is split.
	MaxTerminalRawBytes = 4 << 10
	// DefaultTerminalCols and DefaultTerminalRows stand in for a view that
	// has not laid out yet.
	DefaultTerminalCols = 100
	DefaultTerminalRows = 30
)

// remoteTermCallTimeout bounds one attach, write or resize over the live link.
// It is the budget the shell panel has always used: a half-open host cannot
// keep a keystroke queued forever.
const remoteTermCallTimeout = 5 * time.Second

// FrameSource is a Link that also delivers the host's pushed screen frames to
// an open attachment. Subscribe runs fn on the connection's reader goroutine,
// so a Conn queues frames without touching UI state; the returned stop is
// idempotent and safe to call from any goroutine.
type FrameSource interface {
	SubscribeFrames(fn func(name string, data []byte)) (stop func())
}

// Errors the Terminal domain reports.
var (
	// ErrTerminalUnavailable means the host has no screen to attach to now:
	// no personal shell is running and one could not start, the run has no
	// terminal, or this host build cannot stream the screen. It travels as
	// not_ready.
	ErrTerminalUnavailable = errors.New("host: terminal unavailable")
)

// clampTerminalSize keeps one attachment inside the bounds the wire and the
// host screens accept. A missing size is the panel's default grid.
func clampTerminalSize(cols, rows int) (int, int) {
	if cols <= 0 || rows <= 0 {
		return DefaultTerminalCols, DefaultTerminalRows
	}
	return min(cols, MaxTerminalCols), min(rows, MaxTerminalRows)
}

// terminalFrame is the payload of one pushed screen frame. RunID is set for a
// run's terminal and empty for the personal shell. Closed ends the screen,
// with ExitCode or Error explaining why; a frame that only names a size
// carries no data and is how the attach reply hands the screen its size.
type terminalFrame struct {
	RunID    string `json:"run_id,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Data     []byte `json:"data,omitempty"`
	Closed   bool   `json:"closed,omitempty"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Error    string `json:"error,omitempty"`
}

// localTerminal is the Terminal domain of this machine.
type localTerminal struct {
	host *LocalHost
}

// Attach opens one hc attach stream to the target's screen. The connector owns
// the hc client, so this method only decides what to attach to and how big it
// starts.
func (t localTerminal) Attach(ctx context.Context, target ProjectRef, cols, rows int) (Conn, error) {
	h := t.host
	if h == nil || h.terminal == nil {
		return nil, ErrNotReady
	}
	cols, rows = clampTerminalSize(cols, rows)
	address, err := h.terminal.TerminalAddress(ctx, target)
	if err != nil {
		return nil, err
	}
	if address == "" {
		return nil, ErrTerminalUnavailable
	}
	conn, err := h.terminal.AttachTerminal(ctx, target.Machine, address, cols, rows)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, ErrTerminalUnavailable
	}
	return conn, nil
}

// remoteTerminal is the Terminal domain of one paired machine.
type remoteTerminal struct {
	host *RemoteHost
}

// Attach opens one attachment over the live link. The personal shell speaks
// shell.attach/shell.raw/shell.resize/shell.detach; one run's terminal speaks
// the terminal.* family, so the personal shell's stream is exactly what it was
// before run attach existed.
func (t remoteTerminal) Attach(ctx context.Context, target ProjectRef, cols, rows int) (Conn, error) {
	h := t.host
	if h == nil || h.link == nil {
		return nil, ErrNotReady
	}
	cols, rows = clampTerminalSize(cols, rows)
	family := "shell"
	runID := target.RunID
	if target.TerminalAddress != "" {
		family = "terminal"
		runID = ProjectTerminalAddressPrefix + target.TerminalAddress
	} else if runID != "" {
		family = "terminal"
	}
	conn := newRemoteTermConn(h.link, family, runID)
	conn.subscribe()
	params := map[string]any{"cols": cols, "rows": rows}
	if runID != "" {
		params["run_id"] = runID
	}
	var result TerminalAttachResult
	if err := h.call(ctx, family+".attach", params, &result); err != nil {
		_ = conn.Close()
		return nil, terminalLinkError(err)
	}
	conn.setReady()
	// The reply's size reaches the screen through the same path as a frame's:
	// a size-only frame resizes before the bytes that follow it.
	conn.push(terminalFrame{Cols: result.Cols, Rows: result.Rows})
	return conn, nil
}

// terminalLinkError maps a link failure onto this package's sentinels. A host
// that cannot stream the screen answers unsupported; every other failure keeps
// its text for the panel's state.
func terminalLinkError(err error) error {
	if err == nil {
		return nil
	}
	if coded, ok := err.(interface{ ErrorCode() string }); ok && coded.ErrorCode() == "unsupported" {
		return fmt.Errorf("%w: %v", ErrTerminalUnavailable, err)
	}
	return err
}

// remoteTermConn is the Conn over the live link: frames pushed by the host's
// publish tick are queued for the terminal's reader, writes and resizes travel
// back as requests, and Close frees the host's mirror. It is fed on the link's
// reader goroutine and read on the terminal's own goroutine; every field is
// under mu.
type remoteTermConn struct {
	link   Link
	family string
	runID  string

	// sendMu orders writes and resizes with each other, so a burst of keys
	// reaches the program in the order the terminal produced it.
	sendMu sync.Mutex

	mu        sync.Mutex
	pending   []terminalFrame
	buf       []byte
	closed    bool
	broke     bool
	ready     bool
	exitErr   error
	frameSize func(cols, rows int)
	bound     chan struct{}
	wake      chan struct{}
	stop      func()
	done      chan struct{}
}

// remoteTermQueueMax bounds the frames waiting for the terminal to read them.
// The terminal reads them in microseconds, so a backlog this deep means it
// stopped; the conn fails so the panel starts the attachment over rather than
// growing without bound.
const remoteTermQueueMax = 256

func newRemoteTermConn(link Link, family, runID string) *remoteTermConn {
	return &remoteTermConn{
		link:   link,
		family: family,
		runID:  runID,
		bound:  make(chan struct{}),
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
}

// subscribe asks the link for the host's pushed frames. The subscription is in
// place before the attach request, so no frame pushed between the reply and
// the first read is lost.
func (c *remoteTermConn) subscribe() {
	src, ok := c.link.(FrameSource)
	if !ok {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	stop := src.SubscribeFrames(func(name string, data []byte) {
		if name != c.family+".frame" {
			return
		}
		var frame terminalFrame
		if err := json.Unmarshal(data, &frame); err != nil {
			return
		}
		if frame.RunID != "" && frame.RunID != c.runID {
			return
		}
		c.push(frame)
	})
	c.stop = stop
	c.mu.Unlock()
}

// setReady lets the conn send requests; before the attach reply they are
// dropped, so a size the view asks for while it is built cannot resize a
// screen no mirror is watching yet.
func (c *remoteTermConn) setReady() {
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
}

// BindFrameSize gives the conn the terminal that draws its frames.
func (c *remoteTermConn) BindFrameSize(resize func(cols, rows int)) {
	c.mu.Lock()
	if c.frameSize == nil {
		c.frameSize = resize
		close(c.bound)
	}
	c.mu.Unlock()
}

// push queues one frame from the host, in arrival order. A frame that closes
// the screen ends the attachment when it arrives, not when the terminal next
// reads: the frames already queued still read out first, and a reader that
// stopped cannot keep the attachment alive.
func (c *remoteTermConn) push(frame terminalFrame) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if frame.Closed {
		c.closed = true
		c.exitErr = terminalExitError(frame)
		stop := c.stop
		c.stop = nil
		c.mu.Unlock()
		if stop != nil {
			stop()
		}
		close(c.done)
		go func() { _ = c.call(c.family+".detach", c.detachParams()) }()
		return
	}
	if len(c.pending) >= remoteTermQueueMax {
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

// Read serves the queued frames, applying each one's size first and ending on
// the host's close.
func (c *remoteTermConn) Read(p []byte) (int, error) {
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
			resize := c.frameSize
			if frame.Cols > 0 && frame.Rows > 0 && resize == nil {
				// A sized frame waits for the terminal that draws it; the
				// panel binds this right after it builds the screen. The
				// frame stays at the head, so nothing is lost while it waits.
				bound := c.bound
				c.mu.Unlock()
				select {
				case <-bound:
				case <-c.done:
				}
				continue
			}
			c.pending = c.pending[1:]
			c.mu.Unlock()
			if frame.Cols > 0 && frame.Rows > 0 {
				resize(frame.Cols, frame.Rows)
			}
			if len(frame.Data) == 0 {
				continue
			}
			c.mu.Lock()
			c.buf = frame.Data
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

// terminalExitError is the error a closed screen reports, shaped like hc's own
// close reason so a panel shows the same exit text either way.
func terminalExitError(frame terminalFrame) error {
	if frame.ExitCode != nil {
		return &terminalCloseError{reason: frame.Error, exitCode: frame.ExitCode}
	}
	if frame.Error != "" {
		return errors.New(frame.Error)
	}
	return nil
}

// terminalCloseError mirrors hc's attach close facts without this package
// importing the client.
type terminalCloseError struct {
	reason   string
	exitCode *int
}

func (e *terminalCloseError) Error() string {
	if e.reason != "" {
		return e.reason
	}
	if e.exitCode != nil {
		return fmt.Sprintf("terminal exited with code %d", *e.exitCode)
	}
	return "terminal closed"
}

// ExitCode is the program's exit code when the host reported one.
func (e *terminalCloseError) ExitCode() (int, bool) {
	if e.exitCode == nil {
		return 0, false
	}
	return *e.exitCode, true
}

// Err is the reason the screen ended, if the host gave one.
func (c *remoteTermConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitErr
}

// Exit reports the end facts of a screen the host closed.
func (c *remoteTermConn) Exit() (int, bool, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.exitErr == nil {
		return 0, false, ""
	}
	var closeErr *terminalCloseError
	if errors.As(c.exitErr, &closeErr) {
		if code, ok := closeErr.ExitCode(); ok {
			return code, true, closeErr.Error()
		}
		return 0, false, closeErr.Error()
	}
	return 0, false, c.exitErr.Error()
}

// Write sends what the terminal produced, split at the protocol's per-request
// budget. The terminal's bytes are copied: it may reuse p as soon as Write
// returns.
func (c *remoteTermConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.mu.Lock()
	closed, ready := c.closed, c.ready
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	data := append([]byte(nil), p...)
	if !ready {
		// The attach is still on its way; the host has no mirror to hear it.
		return len(p), nil
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	for len(data) > 0 {
		n := min(len(data), MaxTerminalRawBytes)
		if err := c.call(c.family+".raw", c.inputParams(data[:n])); err != nil {
			return 0, err
		}
		data = data[n:]
	}
	return len(p), nil
}

// Resize asks the host to draw its screen at the size the view fits. A
// terminal sized by the host's frames (FrameResizer) calls this only with the
// size it laid out.
func (c *remoteTermConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > MaxTerminalCols || rows > MaxTerminalRows {
		return nil
	}
	c.mu.Lock()
	closed, ready := c.closed, c.ready
	c.mu.Unlock()
	if closed || !ready {
		return nil
	}
	params := map[string]any{"cols": cols, "rows": rows}
	if c.runID != "" {
		params["run_id"] = c.runID
	}
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	return c.call(c.family+".resize", params)
}

// inputParams names the bytes one raw write carries, with the run when this is
// a run's terminal.
func (c *remoteTermConn) inputParams(data []byte) map[string]any {
	params := map[string]any{"data": data}
	if c.runID != "" {
		params["run_id"] = c.runID
	}
	return params
}

// call sends one request with the panel's own budget, so a half-open host
// cannot keep a keystroke queued forever.
func (c *remoteTermConn) call(method string, params any) error {
	ctx, cancel := context.WithTimeout(context.Background(), remoteTermCallTimeout)
	defer cancel()
	return c.link.Call(ctx, method, params, nil)
}

// Close ends the read side and frees the host's mirror. The detach is
// best-effort and off this goroutine: Close runs on whatever goroutine owns
// the view, and a half-open host must not stall it.
func (c *remoteTermConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.pending, c.buf = nil, nil
	stop := c.stop
	c.stop = nil
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	close(c.done)
	go func() { _ = c.call(c.family+".detach", c.detachParams()) }()
	return nil
}

// detachParams names the run a detach frees, empty for the personal shell.
func (c *remoteTermConn) detachParams() map[string]any {
	if c.runID == "" {
		return map[string]any{}
	}
	return map[string]any{"run_id": c.runID}
}

// Done is closed when the attachment ended.
func (c *remoteTermConn) Done() <-chan struct{} { return c.done }
