package app

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// The Shell tab is the person's own terminal, started through hc on the
// inspector's current target. Unlike a worker's Terminal tab it outlives
// tab switches and selection changes: only its own restart or close ends
// it, and App.Stop ends it with the window so no shell is left behind.
const (
	shellStartTimeout = 60 * time.Second
	shellStopTimeout  = 3 * time.Second
	shellLabel        = "jijm.shell"
)

type shellPhase uint8

const (
	shellIdle shellPhase = iota
	shellStarting
	shellLive
	shellExited
	shellFailed
)

// shellRPC is the part of *hc.Client the Shell panel uses. It is an
// interface so tests can run without a connection.
type shellRPC interface {
	Run(ctx context.Context, spec hc.RunSpec) (hc.RunResult, error)
	Kill(ctx context.Context, address string) (hc.Terminal, error)
	Rm(ctx context.Context, address string) (hc.RemoveResult, error)
}

// shellPanelState is the Shell tab's plain data. It lives on the UI
// thread; the background Run/attach hands results back through post. gen
// invalidates results from a shell the panel has already left.
type shellPanelState struct {
	gen     int
	address string
	name    string
	on      string
	cwd     string
	phase   shellPhase
	err     string
	exitErr error

	conn   terminalConn
	screen terminalScreen
	cancel context.CancelFunc

	// cols and rows are the last size the view actually laid out at, so a
	// restart keeps the screen the size the person sees.
	cols, rows int

	// rpc, attach, newTerm and post are test seams. Production leaves them
	// nil and uses a.hc, its attach, terminal.New and a.submit.
	rpc     shellRPC
	attach  terminalAttachFunc
	newTerm terminalNewFunc
	post    func(func())
}

func (a *App) shellClient() shellRPC {
	if a.shell.rpc != nil {
		return a.shell.rpc
	}
	if a.hc == nil {
		return nil
	}
	return a.hc
}

func (a *App) shellAttachFunc() terminalAttachFunc {
	if a.shell.attach != nil {
		return a.shell.attach
	}
	return func(ctx context.Context, address string, opts hc.AttachOptions) (terminalConn, error) {
		if a.hc == nil {
			return nil, errTerminalNoHC
		}
		return a.hc.Attach(ctx, address, opts)
	}
}

func (a *App) shellNewFunc() terminalNewFunc {
	if a.shell.newTerm != nil {
		return a.shell.newTerm
	}
	return func(conn io.ReadWriteCloser, _ bool) (terminalScreen, error) {
		term, err := terminal.New(terminal.Options{Conn: conn})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
}

// shellPost hands a result back to the UI thread.
func (a *App) shellPost(fn func()) {
	if post := a.shell.post; post != nil {
		post(fn)
		return
	}
	a.submit(fn)
}

// shellArgv is the person's login shell, as $SHELL names it.
func shellArgv() string {
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	return "/bin/zsh"
}

// shellTarget binds the shell to the active project first, because a
// project is itself a working directory; without one it follows the
// selected run, and otherwise starts on this machine in a.cwd.
func (a *App) shellTarget() (on, cwd string) {
	if p, ok := a.selectedProject(); ok && strings.TrimSpace(p.Path) != "" {
		return p.Machine, p.Path
	}
	if r, ok := a.selected(); ok && strings.TrimSpace(r.Cwd) != "" {
		return r.Host, r.Cwd
	}
	return "", a.cwd
}

// openShellPanel opens the inspector on the Shell tab and starts the
// person's shell on first use. It is the composer's entry to the same
// panel the tab row shows; the shell keeps running while the tab or the
// inspector is closed.
func (a *App) openShellPanel() {
	if a.shellClient() == nil {
		return
	}
	a.git.open = true
	a.selectInspectorTab(inspectorShell)
	// The tab may already be Shell while the inspector was closed, in
	// which case selectInspectorTab has nothing to switch.
	a.ensureShell()
}

// ensureShell starts the shell the first time the Shell tab is opened. A
// shell that is already starting, live, exited or failed is kept as it
// is; switching runs or projects never replaces it.
func (a *App) ensureShell() {
	if a.stopping || !a.git.open || a.inspector.tab != inspectorShell {
		return
	}
	if a.shell.phase != shellIdle {
		return
	}
	a.startShell()
}

// startShell runs a shell on the current target and attaches it in the
// background. It never holds a ui.Element.
func (a *App) startShell() {
	if a.stopping || a.shell.phase != shellIdle {
		return
	}
	on, cwd := a.shellTarget()
	s := &a.shell
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.name = "jijm-shell-" + newRunID()[:4]
	s.phase = shellStarting
	s.err, s.exitErr = "", nil

	rpc := a.shellClient()
	if rpc == nil {
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}

	cols, rows := s.cols, s.rows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel

	spec := hc.RunSpec{
		Argv:     []string{shellArgv()},
		Cwd:      cwd,
		On:       on,
		Name:     s.name,
		Labels:   map[string]string{shellLabel: "1"},
		NoParent: true,
	}
	attach := a.shellAttachFunc()
	newTerm := a.shellNewFunc()
	go func() {
		runCtx, runCancel := context.WithTimeout(ctx, shellStartTimeout)
		result, err := rpc.Run(runCtx, spec)
		runCancel()
		if err != nil {
			a.shellPost(func() { a.finishShellStart(gen, "", nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			// The panel already moved on; do not leave the shell behind.
			a.shellKillRmAsync(result.Address)
			return
		}
		conn, err := attach(ctx, result.Address, hc.AttachOptions{
			Cols: uint16(cols),
			Rows: uint16(rows),
		})
		if err != nil {
			a.shellKillRmAsync(result.Address)
			a.shellPost(func() { a.finishShellStart(gen, "", nil, nil, err) })
			return
		}
		screen, err := newTerm(conn, false)
		if err != nil {
			_ = conn.Close()
			a.shellKillRmAsync(result.Address)
			a.shellPost(func() { a.finishShellStart(gen, "", nil, nil, err) })
			return
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			a.shellKillRmAsync(result.Address)
			return
		}
		// The first frames may have arrived before the screen existed;
		// match the size the stream actually has.
		if sizeCols, sizeRows := conn.Size(); sizeCols > 0 && sizeRows > 0 {
			screen.Resize(int(sizeCols), int(sizeRows))
		}
		a.shellPost(func() { a.finishShellStart(gen, result.Address, conn, screen, nil) })
	}()
}

// finishShellStart installs a stream only when the panel still points at
// the same generation; a late reply from a replaced shell is closed.
func (a *App) finishShellStart(gen int, address string, conn terminalConn, screen terminalScreen, err error) {
	s := &a.shell
	if gen != s.gen {
		if screen != nil {
			_ = screen.Close()
		}
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	if err != nil {
		s.phase = shellFailed
		s.err = err.Error()
		return
	}
	s.address, s.conn, s.screen = address, conn, screen
	s.phase = shellLive
	a.watchShellDone(gen)
}

// watchShellDone reports a shell that ended on its own, such as a person
// typing exit. A shell the panel stops is already stale by gen.
func (a *App) watchShellDone(gen int) {
	conn := a.shell.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.shellPost(func() { a.finishShellExit(gen, err) })
	}()
}

func (a *App) finishShellExit(gen int, err error) {
	s := &a.shell
	if gen != s.gen || s.phase != shellLive {
		return
	}
	s.phase = shellExited
	s.exitErr = err
}

// clearShell closes the stream and the emulator, invalidates results in
// flight and forgets the shell, returning the address to end in hc. The
// last layout size is kept for the next start.
func (a *App) clearShell() string {
	s := &a.shell
	address := s.address
	s.gen++
	if s.cancel != nil {
		s.cancel()
	}
	if s.screen != nil {
		_ = s.screen.Close()
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
	s.address, s.name, s.on, s.cwd = "", "", "", ""
	s.conn, s.screen, s.cancel = nil, nil, nil
	s.phase = shellIdle
	s.err, s.exitErr = "", nil
	return address
}

// closeShell ends and removes the shell, leaving the tab empty.
func (a *App) closeShell() {
	address := a.clearShell()
	a.shellKillRmAsync(address)
}

// restartShell ends and removes the shell, then starts a new one on the
// current target. The old address is gone before the new Run begins.
func (a *App) restartShell() {
	if a.stopping {
		return
	}
	old := a.clearShell()
	on, cwd := a.shellTarget()
	s := &a.shell
	s.gen++
	gen := s.gen
	s.on, s.cwd = on, cwd
	s.phase = shellStarting
	s.err, s.exitErr = "", nil

	if a.shellClient() == nil {
		s.phase = shellFailed
		s.err = errTerminalNoHC.Error()
		return
	}
	go func() {
		if old != "" {
			ctx, cancel := context.WithTimeout(context.Background(), shellStopTimeout)
			a.shellKillRm(ctx, old)
			cancel()
		}
		a.shellPost(func() {
			if s.gen != gen || a.stopping {
				return
			}
			s.phase = shellIdle
			a.startShell()
		})
	}()
}

// stopShell ends and removes the shell with the window. It is synchronous
// enough to reach hc before Stop closes the RPC connection.
func (a *App) stopShell() {
	address := a.clearShell()
	if address == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), shellStopTimeout)
	defer cancel()
	a.shellKillRm(ctx, address)
}

// shellKillRm hangs up the shell's program, then removes the finished
// terminal. Failure is ignored: a shell hc already forgot needs no
// further cleanup.
func (a *App) shellKillRm(ctx context.Context, address string) {
	rpc := a.shellClient()
	if rpc == nil || address == "" {
		return
	}
	_, _ = rpc.Kill(ctx, address)
	_, _ = rpc.Rm(ctx, address)
}

// shellKillRmAsync is shellKillRm off the UI thread, for tab actions.
func (a *App) shellKillRmAsync(address string) {
	if address == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), shellStopTimeout)
		defer cancel()
		a.shellKillRm(ctx, address)
	}()
}

// shellPanelView is the Shell tab: one header row, then the live screen
// or the current state.
func (a *App) shellPanelView(c *ui.Context) {
	a.shellHeader(c)
	s := &a.shell
	switch s.phase {
	case shellStarting:
		a.shellLoadingState(c)
	case shellFailed:
		a.shellFailedState(c)
	case shellLive:
		a.shellScreen(c, true)
	case shellExited:
		ui.Column(c).Grow(1).Children(func() {
			a.shellScreen(c, false)
			a.shellExitState(c)
		})
	default:
		a.shellEmptyState(c)
	}
}

func (a *App) shellScreen(c *ui.Context, focus bool) {
	s := &a.shell
	if s.screen == nil {
		return
	}
	ui.Column(c).Grow(1).Children(func() {
		view := s.screen.View(c).Fill()
		if focus {
			view.AutoFocus()
		}
	})
	// The view laid the terminal out in the last frame; keep that size for
	// the next start.
	if cols, rows := s.screen.Size(); cols > 0 && rows > 0 {
		s.cols, s.rows = cols, rows
	}
}

func (a *App) shellHeader(c *ui.Context) {
	t := c.Theme()
	s := &a.shell
	host := s.on
	if host == "" {
		host = "local"
	}
	cwd := s.cwd
	if cwd == "" {
		cwd = a.cwd
	}
	if cwd == "" {
		cwd = "~"
	}
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, host+"  "+cwd).Font("monospace").FontSize(11).
			SingleLine().Grow(1).Tooltip(cwd)
		switch s.phase {
		case shellStarting:
			a.spinner(c, "shell", t.TextMuted)
		case shellLive:
			ui.Icon(c, iconDot).FontSize(6).TextColor(t.Success).Tooltip("已连接")
		case shellExited:
			text, ok := shellExitSummary(s.exitErr)
			color := t.Danger
			if ok {
				color = t.Success
			}
			ui.Icon(c, iconAlert).FontSize(12).TextColor(color).Tooltip(text)
		}
		iconButton(c, iconRefresh, "restart shell", "重启", a.stopping ||
			s.phase == shellStarting, a.restartShell)
		iconButton(c, iconEsc, "close shell", "关闭", a.stopping ||
			s.phase == shellIdle, a.closeShell)
	})
}

// shellExitSummary says how the shell ended. "ok" marks a clean exit.
func shellExitSummary(err error) (text string, ok bool) {
	if err == nil {
		return "退出码 0", true
	}
	var closeErr *hc.AttachCloseError
	if errors.As(err, &closeErr) {
		if closeErr.ExitCode != nil {
			code := *closeErr.ExitCode
			return "退出码 " + strconv.Itoa(int(code)), code == 0
		}
		if closeErr.Signal != nil {
			return "信号 " + strconv.Itoa(int(*closeErr.Signal)), false
		}
	}
	return err.Error(), false
}

func (a *App) shellExitState(c *ui.Context) {
	t := c.Theme()
	s := &a.shell
	text, ok := shellExitSummary(s.exitErr)
	color := t.Danger
	ic := iconAlert
	if ok {
		color, ic = t.Success, iconCheck
	}
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, ic).FontSize(12).TextColor(color)
		ui.Text(c, text).Font("monospace").FontSize(11).TextColor(color).
			SingleLine().Grow(1).Tooltip(text)
		iconButton(c, iconRefresh, "restart shell", "重启", false, a.restartShell)
	})
}

func (a *App) shellLoadingState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		a.spinner(c, "shell", t.TextMuted)
	})
}

func (a *App) shellFailedState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.shell.err).FontSize(11).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.shell.err)
		iconButton(c, iconRefresh, "retry shell", "重试", false, a.restartShell)
	})
}

func (a *App) shellEmptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Children(func() {
		ui.Icon(c, iconPrompt).FontSize(26).TextColor(t.TextMuted).
			Label("no shell").Tooltip("自己的终端")
		iconButton(c, iconRefresh, "start shell", "启动", a.stopping, a.restartShell)
	})
}
