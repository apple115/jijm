package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"jijm/internal/hc"
)

// The Terminal tab is the only interactive inspector: it attaches the
// selected run's terminal over hc's framed attach stream and feeds it to
// mygo's terminal emulator. Keys typed in the view go straight to the
// worker. Locking the panel switches to an observe stream that neither
// types nor resizes (docs/architecture.md 10.2).
const (
	// Sent when the panel has no layout size yet; the view's first frame
	// replaces it with the real one.
	terminalDefaultCols = 100
	terminalDefaultRows = 30
)

var errTerminalNoHC = errors.New("hc 未连接")

type terminalPhase uint8

const (
	terminalIdle terminalPhase = iota
	terminalConnecting
	terminalLive
	terminalExited
	terminalFailed
	terminalRetrying
)

// terminalRetryDelays is the bounded backoff after the transport drops. A
// fresh loss starts at the first step; a manual retry clears the budget.
var terminalRetryDelays = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second}

// terminalConn is the attach stream the panel drives. *hc.AttachStream
// satisfies it.
type terminalConn interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Done() <-chan struct{}
	Err() error
	Size() (cols, rows uint16)
	SetResizeHook(fn func(cols, rows uint16))
}

// terminalAttachFunc opens one attach stream. The default uses a.hc.
type terminalAttachFunc func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error)

type publishWakeConn struct {
	terminalConn
	wake func()
}

func (c publishWakeConn) Read(p []byte) (int, error) {
	n, err := c.terminalConn.Read(p)
	if n > 0 && c.wake != nil {
		c.wake()
	}
	return n, err
}

// terminalNewFunc builds the emulator for one stream.
type terminalNewFunc func(conn io.ReadWriteCloser, observe bool) (terminalScreen, error)

// resizeRelay passes the core's RESIZE frames to an observe screen. A
// frame that arrives while the screen is still being built is kept and
// applied when it exists. The screen is resized under the lock so a frame
// that arrives during the hand-off cannot be overwritten by the older
// attach size.
type resizeRelay struct {
	mu     sync.Mutex
	screen terminalScreen
	latest *[2]uint16
}

func (r *resizeRelay) apply(cols, rows uint16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.screen == nil {
		size := [2]uint16{cols, rows}
		r.latest = &size
		return
	}
	r.screen.Resize(int(cols), int(rows))
}

func (r *resizeRelay) set(screen terminalScreen, cols, rows uint16) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.screen = screen
	size := r.latest
	r.latest = nil
	if size == nil {
		size = &[2]uint16{cols, rows}
	}
	if size[0] > 0 && size[1] > 0 {
		screen.Resize(int(size[0]), int(size[1]))
	}
}

// terminalPanelState is the Terminal tab's plain data. It lives on the UI
// thread; the attach goroutine hands its result back through post. gen
// invalidates results from a run the panel has already left.
type terminalPanelState struct {
	gen     int
	runID   string
	address string
	phase   terminalPhase
	observe bool
	err     string
	exitErr error

	conn   terminalConn
	screen terminalScreen
	font   terminalFontState
	cancel context.CancelFunc

	// cols and rows are the last size the view actually laid out at, so a
	// re-attach keeps the worker's screen the size the person sees.
	cols, rows int

	// retrying and retries belong to one automatic reconnect episode:
	// retrying marks it in flight, retries counts the attempts already
	// made. retryTimer is the pending backoff and is stopped whenever the
	// panel stops the stream or starts a fresh attach.
	retrying   bool
	retries    int
	retryTimer *time.Timer

	// remote is the Terminal tab's projection of a remote chat's run
	// terminal, fed by the live link instead of an hc attach stream.
	remote remoteTerminalState

	// attach, newTerm and post are test seams. Production leaves them nil
	// and uses a.hc, terminal.New and a.submit.
	attach  terminalAttachFunc
	newTerm terminalNewFunc
	post    func(func())
}

func (a *App) terminalAttachFunc() terminalAttachFunc {
	if a.terminal.attach != nil {
		return a.terminal.attach
	}
	return func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		if a.hc == nil {
			return nil, errTerminalNoHC
		}
		return a.hc.Attach(ctx, address, opts)
	}
}

func (a *App) terminalNewFunc() terminalNewFunc {
	if a.terminal.newTerm != nil {
		return a.terminal.newTerm
	}
	return appTerminalScreen
}

// terminalPost hands a result back to the UI thread.
func (a *App) terminalPost(fn func()) {
	if post := a.terminal.post; post != nil {
		post(fn)
		return
	}
	a.submit(fn)
}

// terminalTarget is the run whose terminal the tab follows: the chat's
// selected run when that run is one of the chat's own, otherwise the first
// run the chat has. A global selection left on another chat's run never
// blanks or hijacks the panel.
func (a *App) terminalTarget() (Run, bool) {
	runs := a.terminalWorkspaceRuns()
	if len(runs) == 0 {
		return Run{}, false
	}
	if r, ok := a.selected(); ok {
		for _, candidate := range runs {
			if candidate.ID == r.ID {
				return candidate, true
			}
		}
	}
	return runs[0], true
}

// syncTerminalPanel binds the stream to the selected run while the
// Terminal tab is open, and stops it otherwise. A failed, exited, or
// retrying stream stays as it is until the run changes or retry is pressed,
// so a snapshot every second does not reconnect a terminal that already
// closed or race the panel's own bounded reconnect.
func (a *App) syncTerminalPanel() {
	defer a.syncTerminalWorkspace()
	// A remote chat's terminal lives on its host. Never attach a local
	// worker stream while that chat is active; the live link's watch is the
	// panel's source instead.
	if a.chatIsRemote(a.active()) {
		a.leaveTerminalPanel()
		a.stopTerminal()
		a.syncRemoteTerminal()
		return
	}
	a.stopRemoteTerminal()
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		a.leaveTerminalPanel()
		a.stopTerminal()
		return
	}
	if item := a.terminals.panel; item != nil {
		if !a.terminalInList(item) {
			a.leaveTerminalPanel()
		} else {
			a.stopTerminal()
			return
		}
	}
	r, ok := a.terminalTarget()
	if !ok {
		a.stopTerminalFor(&a.terminal)
		return
	}
	t := &a.terminal
	if t.runID == r.ID && t.address == r.Terminal && t.phase != terminalIdle {
		return
	}
	if a.terminalWorkspace.second.address == r.Terminal {
		a.stopTerminalFor(&a.terminalWorkspace.second)
		a.terminalWorkspace.secondID = ""
	}
	a.startTerminal(r)
}

// startTerminal invalidates the previous stream and attaches the run in
// the background. It never holds a ui.Element. A person-initiated attach
// always starts with a fresh reconnect budget.
func (a *App) startTerminal(r Run) {
	a.startTerminalFor(&a.terminal, r)
}

func (a *App) startTerminalFor(t *terminalPanelState, r Run) {
	t.retrying = false
	t.retries = 0
	a.startTerminalAttemptFor(t, r)
}

// startTerminalAttempt attaches r, stopping the previous stream first so two
// attaches never overlap. An automatic reconnect keeps its budget.
func (a *App) startTerminalAttemptFor(t *terminalPanelState, r Run) {
	// The client is being swapped; an attach started now would race the
	// close. reconnectHC already stopped the old stream.
	if a.hcReconnecting {
		return
	}
	a.stopTerminalFor(t)

	t.gen++
	gen := t.gen
	t.runID, t.address = r.ID, r.Terminal
	t.phase = terminalConnecting
	t.err = ""
	t.exitErr = nil

	cols, rows := t.cols, t.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	observe := t.observe
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel

	attach := a.terminalAttachFunc()
	newTerm := a.terminalNewFunc()
	if a.terminalWorkspace.attachSlots == nil {
		a.terminalWorkspace.attachSlots = make(chan struct{}, 2)
	}
	slots := a.terminalWorkspace.attachSlots
	go func() {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return
		}
		if ctx.Err() != nil {
			return
		}
		conn, err := attach(ctx, r.Terminal, hc.AttachOptions{
			Cols:    uint16(cols),
			Rows:    uint16(rows),
			Observe: observe,
		})
		if err != nil {
			a.terminalPost(func() { a.finishTerminalAttachFor(t, gen, r.ID, r.Terminal, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			// The panel already moved on; do not build a terminal the
			// result could never reach.
			closeTerminalConn(conn)
			return
		}

		// The observe screen follows the size the core reports, not the
		// view: an observer must not claim a size of its own.
		var relay *resizeRelay
		if observe {
			relay = &resizeRelay{}
			conn.SetResizeHook(relay.apply)
		}
		screen, err := newTerm(conn, observe)
		if err != nil {
			closeTerminalConn(conn)
			a.terminalPost(func() { a.finishTerminalAttachFor(t, gen, r.ID, r.Terminal, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			closeTerminalConn(conn)
			return
		}
		sizeCols, sizeRows := conn.Size()
		if relay != nil {
			relay.set(screen, sizeCols, sizeRows)
		} else if sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.terminalPost(func() {
			a.finishTerminalAttachFor(t, gen, r.ID, r.Terminal, conn, screen, nil)
		})
	}()
}

// finishTerminalAttach installs a stream only when the panel still points
// at the same run and generation; a late reply from an abandoned run is
// closed instead of shown.
func (a *App) finishTerminalAttach(gen int, runID, address string, conn terminalConn, screen terminalScreen, err error) {
	a.finishTerminalAttachFor(&a.terminal, gen, runID, address, conn, screen, err)
}

func (a *App) finishTerminalAttachFor(t *terminalPanelState, gen int, runID, address string, conn terminalConn, screen terminalScreen, err error) {
	if gen != t.gen || t.runID != runID || t.address != address {
		if screen != nil {
			_ = screen.Close()
		}
		closeTerminalConn(conn)
		return
	}
	if err != nil {
		t.err = err.Error()
		// A failed automatic attempt spends the remaining budget; the first
		// attach is person-initiated and just shows the retry button.
		if t.retrying {
			a.scheduleTerminalRetryFor(t)
			return
		}
		t.phase = terminalFailed
		return
	}
	t.conn, t.screen = conn, screen
	t.font = terminalFontState{}
	a.applyTerminalFont(screen, &t.font)
	t.phase = terminalLive
	t.retrying = false
	t.retries = 0
	t.err = ""
	if t == &a.terminal && a.terminalWorkspace.focus == nil {
		a.terminalWorkspace.focus = t
	}
	a.watchTerminalDoneFor(t, gen)
}

// watchTerminalDone reports a stream that ends on its own, such as a
// program that exited. A stream the panel stops is already stale by gen.
func (a *App) watchTerminalDoneFor(t *terminalPanelState, gen int) {
	conn := t.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.terminalPost(func() { a.finishTerminalExitFor(t, gen, err) })
	}()
}

func (a *App) finishTerminalExit(gen int, err error) {
	a.finishTerminalExitFor(&a.terminal, gen, err)
}

func (a *App) finishTerminalExitFor(t *terminalPanelState, gen int, err error) {
	if gen != t.gen || t.phase != terminalLive {
		return
	}
	t.exitErr = err
	if !terminalTransportFailure(err) {
		// The program ended: the last screen stays, and reconnecting would
		// only attach to a terminal with nothing running.
		t.phase = terminalExited
		return
	}

	// The transport dropped (hc restarted, the remote went away). Drop the
	// dead stream and reconnect on a bounded backoff instead of waiting for
	// a tab switch.
	t.err = err.Error()
	t.retrying = true
	t.retries = 0
	if t.screen != nil {
		_ = t.screen.Close()
		t.screen = nil
	}
	if t.conn != nil {
		closeTerminalConn(t.conn)
		t.conn = nil
	}
	a.scheduleTerminalRetryFor(t)
}

// terminalTransportFailure reports whether err ended the stream on the wire
// rather than through the core's own CLOSE. Only the wire case is worth
// re-attaching.
func terminalTransportFailure(err error) bool {
	if err == nil {
		return false
	}
	var closeErr *hc.AttachCloseError
	return !errors.As(err, &closeErr)
}

// closeTerminalConn unbinds the resize hook before closing, so a stream that
// ends later cannot still resize a screen the panel already dropped.
func closeTerminalConn(conn terminalConn) {
	if conn == nil {
		return
	}
	conn.SetResizeHook(nil)
	_ = conn.Close()
}

// scheduleTerminalRetry waits one backoff step, or gives up and leaves the
// manual retry button when the budget is spent.
func (a *App) scheduleTerminalRetryFor(t *terminalPanelState) {
	if !t.retrying {
		return
	}
	if t.retries >= len(terminalRetryDelays) {
		t.retrying = false
		t.phase = terminalFailed
		return
	}
	delay := terminalRetryDelays[t.retries]
	t.retries++
	t.phase = terminalRetrying
	gen, runID, address := t.gen, t.runID, t.address
	t.retryTimer = time.AfterFunc(delay, func() {
		a.terminalPost(func() { a.terminalRetryFiredFor(t, gen, runID, address) })
	})
}

// terminalRetryFired runs one scheduled reconnect on the UI thread. A result
// for a stream the panel already left is dropped by the generation check.
func (a *App) terminalRetryFired(gen int, runID, address string) {
	a.terminalRetryFiredFor(&a.terminal, gen, runID, address)
}

func (a *App) terminalRetryFiredFor(t *terminalPanelState, gen int, runID, address string) {
	if gen != t.gen || t.runID != runID || t.address != address || t.phase != terminalRetrying {
		return
	}
	t.retryTimer = nil
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		a.stopTerminalFor(t)
		return
	}
	r, ok := a.terminalTargetFor(t)
	if !ok || r.ID != runID || r.Terminal != address {
		// The selection moved while the backoff ran; the next snapshot
		// sync binds whatever is selected now.
		a.stopTerminalFor(t)
		return
	}
	a.startTerminalAttemptFor(t, r)
}

// stopTerminal closes the stream and the emulator and invalidates every
// result still in flight. The last layout size is kept for the next
// attach. An automatic reconnect calls it between attempts, so the retry
// budget survives until startTerminal or a success clears it.
func (a *App) stopTerminal() {
	a.stopTerminalFor(&a.terminal)
	a.stopTerminalFor(&a.terminalWorkspace.second)
	a.terminalWorkspace.focus = nil
}

func (a *App) stopTerminalFor(t *terminalPanelState) {
	if t.retryTimer != nil {
		t.retryTimer.Stop()
		t.retryTimer = nil
	}
	if t.phase == terminalIdle && t.conn == nil && t.screen == nil && t.cancel == nil {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	if t.screen != nil {
		_ = t.screen.Close()
	}
	closeTerminalConn(t.conn)
	t.gen++
	t.runID, t.address = "", ""
	t.conn, t.screen, t.cancel = nil, nil, nil
	t.phase = terminalIdle
	t.err = ""
	t.exitErr = nil
}

// retryTerminal re-attaches after a failure right away and starts a fresh
// reconnect budget.
func (a *App) retryTerminal() {
	a.retryTerminalFor(&a.terminal)
}

func (a *App) retryTerminalFor(t *terminalPanelState) {
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		return
	}
	r, ok := a.terminalTargetFor(t)
	if !ok {
		return
	}
	a.startTerminalFor(t, r)
}

// toggleTerminalObserve locks or unlocks the stream by re-attaching with
// the other mode. Locked, the panel watches only.
func (a *App) toggleTerminalObserve() {
	a.toggleTerminalObserveFor(&a.terminal)
}

func (a *App) toggleTerminalObserveFor(t *terminalPanelState) {
	t.observe = !t.observe
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		return
	}
	r, ok := a.terminalTargetFor(t)
	if !ok {
		return
	}
	a.startTerminalFor(t, r)
}

func (a *App) refreshPanelTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	if item.jijmHost != "" {
		a.detachTerminal(item)
		a.retryHostShell(item)
		return
	}
	if item.address == "" {
		if item.phase == shellStarting && item.start != nil {
			return
		}
		item.phase = shellIdle
		a.startShell(item)
		return
	}
	a.detachTerminal(item)
	item.retries = 0
	item.phase = shellReconnecting
	item.err = ""
	a.reattachShell(item, item.gen)
}

func (a *App) togglePanelTerminalLock(item *terminalItem) {
	if item == nil || item.jijmHost != "" {
		return
	}
	item.observe = !item.observe
	if item.address == "" || item.phase == shellStarting {
		return
	}
	a.detachTerminal(item)
	item.retries = 0
	item.phase = shellReconnecting
	item.err = ""
	a.reattachShell(item, item.gen)
}

func (a *App) terminalNewButtonState() (available bool, tip string) {
	if a.terminalsAvailable() {
		return true, "在面板中新建终端"
	}
	return false, "hc 未连接，无法新建终端"
}

func terminalRunByID(runs []Run, id string) (Run, bool) {
	for _, r := range runs {
		if r.ID == id {
			return r, true
		}
	}
	return Run{}, false
}

func terminalExitSummary(err error) (clean bool, tip string) {
	if err == nil {
		return true, "连接已结束"
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		if closeErr.ExitCode != nil && *closeErr.ExitCode == 0 {
			return true, closeErr.Error()
		}
		return false, closeErr.Error()
	}
	return false, err.Error()
}

// terminalExitText names why the stream ended, including the exit code the
// header glyph could only keep in its tooltip.
func terminalExitText(err error) string {
	if err == nil {
		return "终端已结束"
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		switch {
		case closeErr.ExitCode != nil:
			return fmt.Sprintf("终端已结束 · 退出码 %d", *closeErr.ExitCode)
		case closeErr.Signal != nil:
			return fmt.Sprintf("终端已结束 · 信号 %d", *closeErr.Signal)
		}
	}
	return "终端已结束"
}
