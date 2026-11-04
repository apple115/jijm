package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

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
)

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

// terminalScreen is the emulator the panel shows. *terminal.Terminal
// satisfies it; a test injects a fake so the lifecycle needs no native
// library.
type terminalScreen interface {
	Resize(cols, rows int)
	Size() (cols, rows int)
	Done() <-chan struct{}
	Close() error
	View(c *ui.Context) ui.Element
}

// termScreen adapts mygo's terminal to terminalScreen, adding the view
// builder the panel draws.
type termScreen struct{ *terminal.Terminal }

func (s termScreen) View(c *ui.Context) ui.Element { return terminal.View(c, s.Terminal) }

// terminalAttachFunc opens one attach stream. The default uses a.hc.
type terminalAttachFunc func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error)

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
	cancel context.CancelFunc

	// cols and rows are the last size the view actually laid out at, so a
	// re-attach keeps the worker's screen the size the person sees.
	cols, rows int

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
	return func(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: observe})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
}

// terminalPost hands a result back to the UI thread.
func (a *App) terminalPost(fn func()) {
	if post := a.terminal.post; post != nil {
		post(fn)
		return
	}
	a.submit(fn)
}

// terminalTarget is the run whose terminal the tab follows.
func (a *App) terminalTarget() (Run, bool) {
	r, ok := a.selected()
	if !ok || strings.TrimSpace(r.Terminal) == "" {
		return Run{}, false
	}
	return r, true
}

// syncTerminalPanel binds the stream to the selected run while the
// Terminal tab is open, and stops it otherwise. A failed or exited stream
// stays as it is until the run changes or retry is pressed, so a snapshot
// every second does not reconnect a terminal that already closed.
func (a *App) syncTerminalPanel() {
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		a.stopTerminal()
		return
	}
	r, ok := a.terminalTarget()
	if !ok {
		a.stopTerminal()
		return
	}
	t := &a.terminal
	if t.runID == r.ID && t.address == r.Terminal && t.phase != terminalIdle {
		return
	}
	a.startTerminal(r)
}

// startTerminal invalidates the previous stream and attaches the run in
// the background. It never holds a ui.Element.
func (a *App) startTerminal(r Run) {
	a.stopTerminal()

	t := &a.terminal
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
	go func() {
		conn, err := attach(ctx, r.Terminal, hc.AttachOptions{
			Cols:    uint16(cols),
			Rows:    uint16(rows),
			Observe: observe,
		})
		if err != nil {
			a.terminalPost(func() { a.finishTerminalAttach(gen, r.ID, r.Terminal, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			// The panel already moved on; do not build a terminal the
			// result could never reach.
			_ = conn.Close()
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
			_ = conn.Close()
			a.terminalPost(func() { a.finishTerminalAttach(gen, r.ID, r.Terminal, nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			return
		}
		sizeCols, sizeRows := conn.Size()
		if relay != nil {
			relay.set(screen, sizeCols, sizeRows)
		} else if sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.terminalPost(func() {
			a.finishTerminalAttach(gen, r.ID, r.Terminal, conn, screen, nil)
		})
	}()
}

// finishTerminalAttach installs a stream only when the panel still points
// at the same run and generation; a late reply from an abandoned run is
// closed instead of shown.
func (a *App) finishTerminalAttach(gen int, runID, address string, conn terminalConn, screen terminalScreen, err error) {
	t := &a.terminal
	if gen != t.gen || t.runID != runID || t.address != address {
		if screen != nil {
			_ = screen.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	if err != nil {
		t.err = err.Error()
		t.phase = terminalFailed
		return
	}
	t.conn, t.screen = conn, screen
	t.phase = terminalLive
	a.watchTerminalDone(gen)
}

// watchTerminalDone reports a stream that ends on its own, such as a
// program that exited. A stream the panel stops is already stale by gen.
func (a *App) watchTerminalDone(gen int) {
	conn := a.terminal.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.terminalPost(func() { a.finishTerminalExit(gen, err) })
	}()
}

func (a *App) finishTerminalExit(gen int, err error) {
	t := &a.terminal
	if gen != t.gen || t.phase != terminalLive {
		return
	}
	t.phase = terminalExited
	t.exitErr = err
}

// stopTerminal closes the stream and the emulator and invalidates every
// result still in flight. The last layout size is kept for the next
// attach.
func (a *App) stopTerminal() {
	t := &a.terminal
	if t.phase == terminalIdle && t.conn == nil && t.screen == nil && t.cancel == nil {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	if t.screen != nil {
		_ = t.screen.Close()
	}
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.gen++
	t.runID, t.address = "", ""
	t.conn, t.screen, t.cancel = nil, nil, nil
	t.phase = terminalIdle
	t.err = ""
	t.exitErr = nil
}

// retryTerminal re-attaches after a failure.
func (a *App) retryTerminal() {
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		return
	}
	r, ok := a.terminalTarget()
	if !ok {
		return
	}
	a.startTerminal(r)
}

// toggleTerminalObserve locks or unlocks the stream by re-attaching with
// the other mode. Locked, the panel watches only.
func (a *App) toggleTerminalObserve() {
	a.terminal.observe = !a.terminal.observe
	if !a.git.open || a.inspector.tab != inspectorTerminal {
		return
	}
	r, ok := a.terminalTarget()
	if !ok {
		return
	}
	a.startTerminal(r)
}

// terminalPanelView is the Terminal tab: one header row, then the live
// screen or the current state.
func (a *App) terminalPanelView(c *ui.Context) {
	a.terminalHeader(c)
	t := &a.terminal
	switch t.phase {
	case terminalConnecting:
		a.terminalLoadingState(c)
	case terminalFailed:
		a.terminalFailedState(c)
	case terminalLive, terminalExited:
		if t.screen == nil {
			a.terminalEmptyState(c)
			return
		}
		ui.Column(c).Grow(1).Children(func() {
			t.screen.View(c).Fill().AutoFocus()
		})
		if !t.observe {
			// The view laid the terminal out in the last frame; keep that
			// size for the next attach.
			if cols, rows := t.screen.Size(); cols > 0 && rows > 0 {
				t.cols, t.rows = cols, rows
			}
		}
	default:
		a.terminalEmptyState(c)
	}
}

func (a *App) terminalHeader(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(13).TextColor(t.TextMuted)
		address := st.address
		if address == "" {
			address = "terminal"
		}
		ui.Text(c, address).Font("monospace").FontSize(11).SingleLine().Grow(1)
		switch st.phase {
		case terminalConnecting:
			a.spinner(c, "terminal", t.TextMuted)
		case terminalLive:
			ui.Icon(c, iconDot).FontSize(6).TextColor(t.Success).Tooltip("已连接")
		case terminalExited:
			ic, color, tip := terminalExitIcon(t, st.exitErr)
			ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
		}
		color, tip := t.TextMuted, "锁定：只读观察，不发送按键和尺寸"
		if st.observe {
			color, tip = t.Warning, "已锁定：只读观察；解开后可输入"
		}
		iconButtonTinted(c, iconLock, "lock terminal", tip, color, false, a.toggleTerminalObserve)
		iconButton(c, iconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

// terminalExitIcon names why the stream ended; the reason's own text is
// the tooltip, not a sentence in the panel.
func terminalExitIcon(t *ui.Theme, err error) (*ui.SVG, ui.Color, string) {
	if err == nil {
		return iconCheck, t.Success, "连接已结束"
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		if closeErr.ExitCode != nil && *closeErr.ExitCode == 0 {
			return iconCheck, t.Success, closeErr.Error()
		}
		return iconAlert, t.Danger, closeErr.Error()
	}
	return iconAlert, t.Danger, err.Error()
}

func (a *App) terminalLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "terminal", t.TextMuted)
	})
}

func (a *App) terminalFailedState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.terminal.err).FontSize(11).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.terminal.err)
		iconButton(c, iconRefresh, "retry terminal", "重试", false, a.retryTerminal)
	})
}

func (a *App) terminalEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Children(func() {
		ui.Icon(c, iconTerminal).FontSize(26).TextColor(t.TextMuted).
			Label("no terminal target").Tooltip("没有选中的 run")
	})
}
