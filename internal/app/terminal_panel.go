package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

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

	// The secondary stream keeps a fixed slice of the wide inspector, below
	// a thin divider and its own quiet header.
	terminalSecondaryHeight     float32 = 160
	terminalSecondaryHeadHeight float32 = 30
	terminalDividerHeight       float32 = 6
)

// terminalPanelTheme makes the emulator's surface follow the app's own
// light or dark appearance instead of mygo's default white page.
func terminalPanelTheme(base *ui.Theme) *terminal.Theme {
	th := terminal.LightTheme()
	if base.Dark {
		th = terminal.DarkTheme()
	}
	th.Foreground = base.Text
	th.Background = base.Background
	th.Cursor = base.Accent
	return th
}

var (
	terminalLightTheme = terminalPanelTheme(lightAppearance)
	terminalDarkTheme  = terminalPanelTheme(darkAppearance)

	// An open shackle reads as "typing is live"; the closed lock of
	// iconLock marks a read-only observe stream.
	iconTerminalUnlock = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="11" x="3" y="11" rx="2"/><path d="M7 11V7a5 5 0 0 1 9.9-1"/></svg>`)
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

// terminalScreen is the emulator the panel shows. *terminal.Terminal
// satisfies it; a test injects a fake so the lifecycle needs no native
// library.
type terminalScreen interface {
	Resize(cols, rows int)
	Size() (cols, rows int)
	// Text is the screen's plain text, used only by the mobile Shell
	// projection; the desktop view keeps using View.
	Text() string
	Done() <-chan struct{}
	Close() error
	View(c *ui.Context) ui.Element
}

// termScreen adapts mygo's terminal to terminalScreen, adding the view
// builder the panel draws.
type termScreen struct{ *terminal.Terminal }

func (s termScreen) View(c *ui.Context) ui.Element { return terminal.View(c, s.Terminal) }

// terminalMirrorer is a terminalScreen whose terminal can be mirrored to
// another terminal: the remote host's shell or run stream (terminal.Mirror).
// The real emulator implements it by embedding *terminal.Terminal; a fake
// screen does not, and a host with only fakes answers attach with unsupported.
type terminalMirrorer interface {
	NewMirror() (*terminal.Mirror, error)
}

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

// terminalOptions is the one emulator configuration this app builds: the
// inspector's Terminal tab and the person's own terminal page share the
// scrollback and the light/dark theme pair, so the two surfaces never draw the
// same screen in different colours.
func terminalOptions(conn io.ReadWriteCloser, observe bool) terminal.Options {
	return terminal.Options{
		Conn:         conn,
		ResizeByConn: observe,
		Scrollback:   2 << 20,
		Theme:        terminalLightTheme,
		DarkTheme:    terminalDarkTheme,
	}
}

// appTerminalScreen builds one emulator with terminalOptions.
func appTerminalScreen(conn io.ReadWriteCloser, observe bool) (terminalScreen, error) {
	term, err := terminal.New(terminalOptions(conn, observe))
	if err != nil {
		return nil, err
	}
	return termScreen{term}, nil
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

// terminalPanelView is the Terminal tab: one head that names and switches
// the run, then the live surface and, when wide, a fixed companion.
func (a *App) terminalPanelView(c *ui.Context) {
	if a.chatIsRemote(a.active()) {
		a.remoteTerminalPanelView(c)
		return
	}
	// The floating card is always 252 DIP wide, so a companion stream stacks
	// below the primary one there instead of being a wide-pane-only action.
	// The docked column keeps the old rule: pairing appears when it is wide.
	a.setTerminalWorkspaceWide(!a.inspector.docked || a.inspectorWide(c))
	a.syncTerminalPanel()
	a.terminalPanelHead(c)
	if item := a.terminals.panel; item != nil {
		a.terminalBody(c, item)
		return
	}
	if a.terminalWorkspace.wide {
		a.terminalWorkspaceView(c)
		return
	}
	a.terminalPaneView(c, &a.terminal)
}

// terminalPanelHead is the one page header: the run picker with its
// terminal address, then the stream's controls.
func (a *App) terminalPanelHead(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal
	item := a.terminals.panel
	ui.Row(c).Label("terminal panel header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		if item != nil {
			a.terminalPersonalPicker(c, item)
			a.terminalPersonalStatusGlyph(c, item)
		} else {
			a.terminalRunPicker(c, st)
			if st.address != "" {
				terminalChip(c, st.address)
			}
			a.terminalStatusGlyph(c, st)
		}
		ui.Spacer(c)
		if item != nil {
			a.terminalPersonalLockButton(c, item)
		} else {
			a.terminalLockButton(c, st)
		}
		a.terminalNewButton(c)
		if item != nil {
			iconButton(c, iconRefresh, "refresh terminal", "重新连接终端", item.phase == shellStarting,
				func() { a.refreshPanelTerminal(item) })
		} else {
			iconButton(c, iconRefresh, "refresh terminal", "重新连接终端", st.address == "",
				func() { a.retryTerminalFor(st) })
		}
		iconButton(c, iconEsc, "close terminal", "收起检查器", false,
			func() { a.closeTerminalPane(st) })
	})
}

func (a *App) terminalPersonalPicker(c *ui.Context, item *terminalItem) {
	t := c.Theme()
	runs := a.terminalWorkspaceRuns()
	if len(runs) == 0 {
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MaxWidth(180).Tooltip("个人终端：" + item.name)
		return
	}
	choice := ""
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Padding(3, 7).Radius(6).Border(0.5, t.Border).Background(raisedSurface(t)).
		Label("terminal personal picker").Tooltip("个人终端：" + item.name + "；可切换回 run").
		Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).MaxWidth(180).SingleLine()
		ui.Icon(c, iconDown).FontSize(10).TextColor(t.TextMuted)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(8).Border(0.5, t.Border).Background(raisedSurface(t)).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		ui.Scroll(c).Height(280).Children(func() {
			for _, run := range runs {
				r := run
				ui.Row(c).Gap(2).Radius(4).Children(func() {
					sel.Item(r.ID).Padding(4, 6).Radius(4).Grow(1).
						Label("select terminal " + r.ID).Children(func() {
						ui.Column(c).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, r.Title()).FontSize(textSize(textInterface, 0)).SingleLine()
						})
					})
					terminalChip(c, r.Terminal)
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		a.leaveTerminalPanel()
		a.selectRun(choice)
		a.terminalWorkspace.focus = &a.terminal
	}
}

func (a *App) terminalPersonalStatusGlyph(c *ui.Context, item *terminalItem) {
	theme := c.Theme()
	switch item.phase {
	case shellStarting, shellReconnecting:
		a.spinner(c, "terminal", theme.TextMuted)
	case shellFailed:
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger).Tooltip(item.err)
	case shellExited:
		ic, color, tip := terminalExitIcon(theme, item.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	}
}

func (a *App) terminalPersonalLockButton(c *ui.Context, item *terminalItem) {
	theme := c.Theme()
	ic := iconTerminalUnlock
	color, tip := theme.TextMuted, "锁定终端：停止发送按键和尺寸"
	if item.observe {
		ic = iconLock
		color, tip = theme.Warning, "已锁定：只读观察；解开后可输入"
	}
	disabled := item.jijmHost != "" || item.phase == shellStarting
	iconButtonTinted(c, ic, "lock terminal", tip, color, disabled,
		func() { a.togglePanelTerminalLock(item) })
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

func (a *App) terminalNewButton(c *ui.Context) {
	t := c.Theme()
	available, tip := a.terminalNewButtonState()
	b := ui.ButtonBase(c).Padding(4).Radius(6).Label("new terminal inspector").Tooltip(tip).
		Disabled(!available).Children(func() {
		ui.Icon(c, iconPlus).FontSize(12).TextColor(t.TextMuted)
	})
	if !available {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && available {
		a.newTerminalInPanel()
	}
}

func (a *App) terminalNewButtonState() (available bool, tip string) {
	if a.terminalsAvailable() {
		return true, "在面板中新建终端"
	}
	return false, "hc 未连接，无法新建终端"
}

// terminalRunPicker names the primary run. Its popup switches the run and,
// in the wide inspector, opens a second stream below.
func (a *App) terminalRunPicker(c *ui.Context, st *terminalPanelState) {
	t := c.Theme()
	runs := a.terminalWorkspaceRuns()
	if len(runs) == 0 {
		ui.Text(c, "选择 run").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
		return
	}
	choice := st.runID
	if choice == "" {
		// The placeholder must name a run that is actually in this list, not
		// a global selection that may belong to another chat.
		if target, ok := a.terminalTarget(); ok {
			choice = target.ID
		}
	}
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Padding(3, 7).Radius(6).Border(0.5, t.Border).Background(raisedSurface(t)).
		Label("terminal run picker").Tooltip("切换主终端").
		Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted)
		title := choice
		if r, ok := terminalRunByID(runs, choice); ok {
			title = r.Title()
		}
		ui.Text(c, title).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(180)
		ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted)
	})
	if sel.Trigger.Hovered() {
		sel.Trigger.Background(t.SurfaceHover)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Radius(6).Background(t.Surface).Border(0.5, t.Border)
		ui.Scroll(c).MaxHeight(280).Children(func() {
			for _, r := range runs {
				run := r
				ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
					item := sel.Item(run.ID).Padding(4, 6).Radius(4).
						Label("select terminal " + run.ID).Grow(1)
					if item.Highlighted() {
						item.Background(t.SurfaceHover)
					}
					item.Children(func() {
						ui.Text(c, run.Title()).FontSize(textSize(textInterface, 0)).SingleLine().Grow(1)
						terminalChip(c, run.Terminal)
					})
					if a.terminalWorkspace.wide {
						paired := a.terminalWorkspace.secondID == run.ID
						self := run.Terminal == a.terminal.address
						tip := "在下方打开；最多两个连接"
						switch {
						case self:
							tip = "主终端已在此视图中"
						case paired:
							tip = "已在此视图中"
						}
						iconButton(c, iconPlus, "pair terminal "+run.ID, tip, self || paired,
							func() { a.chooseTerminalCompanion(run) })
					}
				})
			}
		})
	})
	if sel.Trigger.Changed() {
		a.selectRun(choice)
		a.terminalWorkspace.focus = &a.terminal
	}
}

func terminalRunByID(runs []Run, id string) (Run, bool) {
	for _, r := range runs {
		if r.ID == id {
			return r, true
		}
	}
	return Run{}, false
}

// terminalPaneView is one pane's body: the live screen or its current
// state. The head above the pane names the run, not this.
func (a *App) terminalPaneView(c *ui.Context, t *terminalPanelState) {
	switch t.phase {
	case terminalConnecting:
		// The head's spinner is the whole state; a second one here would
		// only repeat it.
	case terminalRetrying:
		a.terminalRetryingStateFor(t, c)
	case terminalFailed:
		a.terminalFailedStateFor(t, c)
	case terminalLive, terminalExited:
		if t.screen == nil {
			a.terminalEmptyStateFor(t, c)
			return
		}
		a.applyTerminalFont(t.screen, &t.font)
		theme := c.Theme()
		screen := t.screen
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			if t.phase == terminalExited {
				a.terminalExitedBanner(c, t)
				if t.screen == nil {
					// The banner's reconnect ran during this build and dropped
					// the old screen; the connecting head is the whole state now.
					return
				}
				screen = t.screen
			}
			ui.Column(c).Grow(1).MinHeight(0).Children(func() {
				view := screen.View(c).Fill()
				if t.phase == terminalExited {
					// The screen is a record now: it takes no focus and no keys.
					view.IgnoreInput(true)
				} else if a.terminalWorkspace.focus == t {
					view.Focus()
					a.terminalWorkspace.focus = nil
				}
				// The board's quiet status line: the address and the grid the
				// stream is actually laid out at.
				if cols, rows := screen.Size(); cols > 0 && rows > 0 && t.address != "" {
					ui.Text(c, fmt.Sprintf("%s · %d×%d", t.address, cols, rows)).
						Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(theme.TextMuted).
						SingleLine().Absolute().Top(10).Right(12).Shrink(0)
				}
			})
		})
		if !t.observe && t.screen == screen {
			// The view laid the terminal out in the last frame; keep that
			// size for the next attach.
			if cols, rows := screen.Size(); cols > 0 && rows > 0 {
				t.cols, t.rows = cols, rows
			}
		}
	default:
		a.terminalEmptyStateFor(t, c)
	}
}

func (a *App) terminalStatusGlyph(c *ui.Context, st *terminalPanelState) {
	theme := c.Theme()
	switch st.phase {
	case terminalConnecting:
		a.spinner(c, "terminal", theme.TextMuted)
	case terminalRetrying:
		a.spinner(c, "terminal", theme.Warning)
	case terminalLive:
		// The live surface is the state; the board keeps the head quiet.
	case terminalExited:
		ic, color, tip := terminalExitIcon(theme, st.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	}
}

func (a *App) terminalLockButton(c *ui.Context, st *terminalPanelState) {
	theme := c.Theme()
	ic := iconTerminalUnlock
	color, tip := theme.TextMuted, "锁定终端：停止发送按键和尺寸"
	if st.observe {
		ic = iconLock
		color, tip = theme.Warning, "已锁定：只读观察；解开后可输入"
	}
	iconButtonTinted(c, ic, "lock terminal", tip, color, false,
		func() { a.toggleTerminalObserveFor(st) })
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

// terminalExitedBanner puts the exit visible in the body, where the last
// screen stays readable, and offers the reconnect that a finished stream
// needs before typing means anything again.
func (a *App) terminalExitedBanner(c *ui.Context, t *terminalPanelState) {
	theme := c.Theme()
	ic, color, tip := terminalExitIcon(theme, t.exitErr)
	ui.Row(c).Gap(8).Padding(6, 12).FillWidth().Shrink(0).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(theme.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color).Shrink(0)
		ui.Text(c, terminalExitText(t.exitErr)).FontSize(textSize(textInterface, 0)).TextColor(theme.Text).
			SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
		b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("reconnect terminal").
			Tooltip("重新连接这个终端").Children(func() {
			ui.Text(c, "重新连接").FontSize(textSize(textInterface, 0)).TextColor(theme.Accent)
		})
		b.BorderWidth(0.5).BorderColor(theme.Border).Shrink(0)
		if b.Hovered() {
			b.Background(theme.SurfaceHover)
		}
		if b.Clicked() {
			a.retryTerminalFor(t)
		}
	})
}

// terminalRetryingState shows the automatic reconnect without losing the
// reason it is needed; the tooltip carries the transport error.
func (a *App) terminalRetryingStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "terminal", theme.Warning)
		ui.Text(c, "重连中…").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted).
			SingleLine().Grow(1).Tooltip(t.err)
	})
}

func (a *App) terminalFailedStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger)
		ui.Text(c, t.err).FontSize(textSize(textInterface, 0)).TextColor(theme.Danger).
			SingleLine().Grow(1).Tooltip(t.err)
		iconButton(c, iconRefresh, "retry terminal", "重试", false, func() { a.retryTerminalFor(t) })
	})
}

func (a *App) terminalEmptyStateFor(t *terminalPanelState, c *ui.Context) {
	theme := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(26).TextColor(theme.TextMuted).
			Label("no terminal target").Tooltip("选择一个运行")
		ui.Text(c, "终端").FontSize(textSize(textInterface, 1)).TextColor(theme.Text).Tooltip("选择一个运行")
		ui.Text(c, "选择一个运行").FontSize(textSize(textInterface, 0)).TextColor(theme.TextMuted)
	})
}
