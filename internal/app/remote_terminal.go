package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// The Terminal tab on a remote chat (spec 11.2). The run executes on the
// chat's host, so the tab attaches that run's terminal through
// host.Terminal().Attach and draws it as a real terminal: the host frames its
// own screen with terminal.Mirror and the client's emulator shows the same
// cells, with the keyboard written back to the run's pty and the size it lays
// out as the attachment's Resize. A chat with no run follows the host's
// personal shell instead, through the same Conn and the same view.
//
// There is no plain-text projection for a run terminal any more. An older host
// shows the one upgrade state; a same-version host without the Terminal domain
// shows one disabled state.
const (
	// remotePanelCallTimeout bounds one panel request on the live link, so
	// a half-open host cannot keep a watch queued forever.
	remotePanelCallTimeout = 5 * time.Second
)

// remotePanelCaller sends one panel request. Production uses the link; a
// test replaces it to record the wire contract without a host.
type remotePanelCaller func(method string, params, result any) error

// remotePanelQueueMax bounds the requests a panel may have waiting, so a
// slow link cannot grow the backlog without bound.
const remotePanelQueueMax = 64

// remotePanelQueueCall is one request waiting for the link.
type remotePanelQueueCall struct {
	method  string
	send    func()
	dropped func()
}

// remotePanelQueue runs panel requests one at a time, in the order they were
// queued, so a watch always precedes the keys it enables and a stop can unwind
// what it started.
type remotePanelQueue struct {
	mu      sync.Mutex
	calls   []*remotePanelQueueCall
	running bool
}

func (q *remotePanelQueue) push(fn func()) bool {
	return q.pushDropping(fn, nil)
}

func (q *remotePanelQueue) pushDropping(fn, dropped func()) bool {
	return q.pushCall(&remotePanelQueueCall{send: fn, dropped: dropped})
}

func (q *remotePanelQueue) pushCall(call *remotePanelQueueCall) bool {
	q.mu.Lock()
	var dropped func()
	start := false
	if len(q.calls) >= remotePanelQueueMax {
		// A full queue drops its newest request and reports it, instead of
		// growing without bound.
		evict := len(q.calls) - 1
		dropped = q.calls[evict].dropped
		q.calls = q.calls[:evict]
	}
	q.calls = append(q.calls, call)
	if !q.running {
		q.running = true
		start = true
	}
	q.mu.Unlock()
	if dropped != nil {
		dropped()
	}
	if start {
		go q.drain()
	}
	return true
}

// pending reports how many requests are waiting (not counting the one being
// sent), so a test can assert the bound.
func (q *remotePanelQueue) pending() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.calls)
}

// idle reports that no request is queued or running.
func (q *remotePanelQueue) idle() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return !q.running && len(q.calls) == 0
}

func (q *remotePanelQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.calls) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		call := q.calls[0]
		q.calls = q.calls[1:]
		q.mu.Unlock()
		call.send()
	}
}

// remoteTerminalState is the Terminal tab's remote attachment. It lives on the
// UI thread; the Conn and the terminal run on their own goroutines.
type remoteTerminalState struct {
	link   *remoteChatLink
	chatID string
	runID  string
	// started means an attach was attempted for link+run, so a failure is not
	// retried every frame; the retry button clears it.
	started bool
	// vt is the attached terminal, vtErr why no terminal arrived, and
	// vtWantFocus its own request for the keyboard. vtCols and vtRows are the
	// last size it drew at.
	vt          *remoteShellVT
	vtErr       string
	vtWantFocus bool
	vtCols      int
	vtRows      int
	// exitErr is how the run's terminal ended, shown over its last screen.
	exitErr error
	gen     int

	// newTerm builds the terminal that shows the frames; nil uses mygo's.
	newTerm func(io.ReadWriteCloser) (terminalScreen, error)
}

// remoteTerminalRunID is the run the Terminal tab follows.
func (a *App) remoteTerminalRunID(l *remoteChatLink) string {
	return a.remoteRunID(l, a.active())
}

// remoteRunID is the run a chat's live connection currently claims: the
// newest run in its pushed projection, else the newest live run row the chat
// already shows. Until the connection delivers its first projection it
// claims nothing, because the old snapshot and the rows it left behind may
// name a run that died with the host.
func (a *App) remoteRunID(l *remoteChatLink, c *chatState) string {
	if l != nil {
		if !l.projected() {
			return ""
		}
		if runID := l.latestRunID(); runID != "" {
			return runID
		}
	}
	if c == nil {
		return ""
	}
	for i := len(c.items) - 1; i >= 0; i-- {
		item := c.items[i]
		if item.Kind == ChatRun && item.RunID != "" {
			return item.RunID
		}
	}
	return ""
}

// syncRemoteLivePanels follows the active chat's live projections for the
// Terminal tab and the Shell drawer. The chat column builds the shell entry
// every frame, so this is where a reconnect, a run change or a closed tab is
// noticed without a timer.
func (a *App) syncRemoteLivePanels() {
	a.syncRemoteTerminal()
	a.syncRemoteShell()
}

// syncRemoteTerminal attaches the newest run of the active remote chat while
// the Terminal tab is open and the link is online, re-attaches when the run or
// the connection changes, and stops when the tab, the chat or the link goes
// away.
func (a *App) syncRemoteTerminal() {
	st := &a.terminal.remote
	if !a.chatIsRemote(a.active()) {
		a.stopRemoteTerminal()
		return
	}
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline || !a.git.open || a.inspector.tab != inspectorTerminal {
		a.stopRemoteTerminal()
		return
	}
	runID := a.remoteTerminalRunID(l)
	if runID == "" {
		a.stopRemoteTerminal()
		return
	}
	if st.link == l && st.runID == runID && st.started {
		return
	}
	if st.link != nil {
		// Another run or a replaced link: the old attachment ends first.
		a.stopRemoteTerminal()
	}
	a.startRemoteTerminalAttach(l, runID)
}

// remoteTerminalNewTermFunc builds the terminal that shows a run's frames.
func (a *App) remoteTerminalNewTermFunc() func(io.ReadWriteCloser) (terminalScreen, error) {
	if newTerm := a.terminal.remote.newTerm; newTerm != nil {
		return newTerm
	}
	return func(conn io.ReadWriteCloser) (terminalScreen, error) {
		// The host's frames carry the size, so the view draws at the size the
		// frames set instead of resizing the run's pty to its own layout.
		term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
		if err != nil {
			return nil, err
		}
		return termScreen{term}, nil
	}
}

// startRemoteTerminalAttach attaches one terminal to a run's screen. The attach
// is a request and the emulator starts a reader, so both run off the UI thread.
func (a *App) startRemoteTerminalAttach(l *remoteChatLink, runID string) {
	st := &a.terminal.remote
	st.gen++
	gen := st.gen
	st.link, st.chatID, st.runID = l, l.ChatID(), runID
	st.started = true
	st.vtErr = ""
	st.exitErr = nil
	// An old host and a host without the Terminal domain are named once by
	// the tab's own state; attaching would only fail per frame.
	if a.hostNeedsUpgrade() || a.hostMissingDomain(host.DomainTerminal) {
		return
	}
	cols, rows := st.vtCols, st.vtRows
	if cols <= 0 || rows <= 0 {
		cols, rows = terminalDefaultCols, terminalDefaultRows
	}
	ctx, cancel := context.WithCancel(context.Background())
	vt := &remoteShellVT{cancel: cancel, pending: true}
	st.vt = vt
	termHost := a.remoteTerminalHost(l)
	newTerm := a.remoteTerminalNewTermFunc()
	target := host.ProjectRef{RunID: runID}
	go func() {
		conn, err := termHost.Terminal().Attach(ctx, target, cols, rows)
		if err != nil {
			cancel()
			a.submit(func() { a.finishRemoteTerminalFailed(vt, gen, err) })
			return
		}
		screen, err := newTerm(conn)
		if err != nil {
			_ = conn.Close()
			cancel()
			a.submit(func() { a.finishRemoteTerminalFailed(vt, gen, err) })
			return
		}
		if sized, ok := conn.(host.FrameResizer); ok {
			sized.BindFrameSize(screen.Resize)
		}
		a.submit(func() { a.finishRemoteTerminalAttach(vt, gen, conn, screen) })
	}()
}

// finishRemoteTerminalAttach installs the attachment only for the run and tab
// that asked for it; a late reply is closed instead of shown.
func (a *App) finishRemoteTerminalAttach(vt *remoteShellVT, gen int, conn host.Conn, screen terminalScreen) {
	st := &a.terminal.remote
	if st.vt != vt || gen != st.gen {
		closeRemoteAttachParts(conn, screen)
		return
	}
	vt.conn, vt.term = conn, screen
	vt.pending = false
	vt.font = terminalFontState{}
	a.applyTerminalFont(screen, &vt.font)
	st.vtWantFocus = true
	// A run's screen ends when the run does: record how, so the tab keeps the
	// last screen with its exit state.
	go func() {
		<-conn.Done()
		err := remoteTerminalExitError(conn)
		a.submit(func() { a.finishRemoteTerminalExit(vt, gen, err) })
	}()
}

// finishRemoteTerminalFailed records why no terminal arrived.
func (a *App) finishRemoteTerminalFailed(vt *remoteShellVT, gen int, err error) {
	st := &a.terminal.remote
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

// finishRemoteTerminalExit keeps the run's last screen and records the exit.
func (a *App) finishRemoteTerminalExit(vt *remoteShellVT, gen int, err error) {
	st := &a.terminal.remote
	if st.vt != vt || gen != st.gen {
		return
	}
	st.exitErr = err
}

// remoteTerminalExitError shapes a host Conn's end facts like hc's own close
// reason, so the panel's exit text works for a local and a remote run alike.
func remoteTerminalExitError(conn host.Conn) error {
	info, ok := conn.(host.ExitInfo)
	if !ok {
		return nil
	}
	code, hasCode, message := info.Exit()
	if hasCode {
		exit := int32(code)
		return &hc.AttachCloseError{ExitCode: &exit, Reason: message}
	}
	if message != "" {
		return errors.New(message)
	}
	return nil
}

// stopRemoteTerminal ends the attachment and drops the tab's claim on the run.
func (a *App) stopRemoteTerminal() {
	st := &a.terminal.remote
	vt := st.vt
	st.gen++
	st.link, st.chatID, st.runID = nil, "", ""
	st.started = false
	st.vtErr = ""
	st.exitErr = nil
	st.vt = nil
	st.vtWantFocus = false
	a.closeRemoteAttach(vt)
}

// closeRemoteAttach ends one attachment: its pending attach, its Conn (which
// frees the host's screen) and its terminal.
func (a *App) closeRemoteAttach(vt *remoteShellVT) {
	if vt == nil {
		return
	}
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

// closeRemoteAttachParts closes an attachment that never reached the UI state.
func closeRemoteAttachParts(conn host.Conn, screen terminalScreen) {
	if screen != nil {
		_ = screen.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// retryRemoteTerminal re-attaches the current run after a failure.
func (a *App) retryRemoteTerminal() {
	a.stopRemoteTerminal()
	a.syncRemoteTerminal()
}

// remoteTerminalPanelView is the Terminal tab for a remote chat: a head that
// names the host and run, then the attached terminal or the state its link is
// in. A chat with no run follows the host's personal shell instead, so the tab
// stays usable rather than claiming there is no terminal.
func (a *App) remoteTerminalPanelView(c *ui.Context) {
	a.syncRemoteTerminal()
	a.syncRemoteShell()
	if a.remoteTerminalHostShell() {
		if !a.shell.remote.live {
			// The tab is the person's way into this shell; take the keyboard
			// once its screen arrives.
			a.shell.remote.vtWantFocus = true
		}
		a.remoteTerminalShellHead(c)
		a.remoteShellBody(c)
		return
	}
	a.remoteTerminalHead(c)
	a.remoteTerminalBody(c)
}

// remoteTerminalHostShell reports whether the Terminal tab falls back to the
// host's personal shell: the link is online and the chat has no run to
// follow. Until the link delivers its first projection no run is claimed, so
// the tab waits rather than switching terminals.
func (a *App) remoteTerminalHostShell() bool {
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline || !l.projected() {
		return false
	}
	return a.remoteTerminalRunID(l) == ""
}

func (a *App) remoteTerminalHead(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	hostName := a.remoteChatHostLabel(a.active())
	ui.Row(c).Label("remote terminal header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, hostName).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(150).
			Label("remote terminal host " + hostName)
		if st.runID != "" {
			terminalChip(c, st.runID)
		}
		a.remoteTerminalStatusGlyph(c)
		ui.Spacer(c)
		iconButton(c, iconRefresh, "retry remote terminal", "重新连接终端", !st.started || st.link == nil,
			a.retryRemoteTerminal)
		iconButton(c, iconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) remoteTerminalStatusGlyph(c *ui.Context) {
	st := &a.terminal.remote
	theme := c.Theme()
	switch {
	case st.vtErr != "":
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger).Tooltip(st.vtErr)
	case st.exitErr != nil:
		ic, color, tip := terminalExitIcon(theme, st.exitErr)
		ui.Icon(c, ic).FontSize(12).TextColor(color).Tooltip(tip)
	case st.started && (st.vt == nil || st.vt.pending):
		a.spinner(c, "remote terminal", theme.TextMuted)
	}
}

// remoteTerminalShellHead heads the host shell the Terminal tab falls back
// to: the host, the shell's own state, and the controls that restart it.
func (a *App) remoteTerminalShellHead(c *ui.Context) {
	t := c.Theme()
	st := &a.shell.remote
	hostName := a.remoteChatHostLabel(a.active())
	status := a.remoteShellStatusText()
	ui.Row(c).Label("remote terminal header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, hostName).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(150).
			Label("remote terminal host " + hostName)
		if st.status.Cwd != "" {
			terminalChip(c, st.status.Cwd)
		}
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Tooltip(status)
		ui.Spacer(c)
		if st.watching && a.remoteShellCanStart() {
			b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("start remote shell").
				Tooltip("在 " + hostName + " 上启动 Shell")
			b.BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			b.Children(func() {
				ui.Text(c, "启动").FontSize(textSize(textInterface, 0)).TextColor(t.Accent)
			})
			if b.Clicked() {
				a.startRemoteShell()
			}
		}
		iconButton(c, iconRefresh, "restart shell", "重启远端 Shell", !st.watching,
			a.restartRemoteShell)
		iconButton(c, iconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) remoteTerminalBody(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	hostName := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	if !health.Online() {
		color := t.Warning
		if health.Connecting() {
			color = t.TextMuted
		}
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Label("remote terminal host status").Children(func() {
			ui.Icon(c, iconTerminal).FontSize(22).TextColor(color)
			ui.Text(c, "此会话在 "+hostName+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
			if health.Err != "" {
				ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
					MaxWidth(320).Tooltip(health.Err)
			}
		})
		return
	}
	if a.hostNeedsUpgrade() {
		// One prompt for the whole tab: an older host is not probed feature by
		// feature and has no text projection to fall back on.
		a.remoteShellState(c, iconTerminal, "host 版本过旧",
			"对方主机的 jijm 版本过旧，升级后才能使用终端")
		return
	}
	if a.hostMissingDomain(host.DomainTerminal) {
		a.remoteShellState(c, iconTerminal, "该主机未提供终端", "对方主机没有提供终端面板")
		return
	}
	if st.runID == "" {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
			a.spinner(c, "remote terminal", t.TextMuted)
			ui.Text(c, "正在读取 "+hostName+" 的终端").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	if st.vtErr != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.vtErr).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.vtErr)
			iconButton(c, iconRefresh, "retry remote terminal", "重试", false, a.retryRemoteTerminal)
		})
		return
	}
	if st.vt == nil || st.vt.pending {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			a.spinner(c, "remote terminal", t.TextMuted)
			ui.Text(c, "正在连接终端…").FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1)
		})
		return
	}
	a.remoteTerminalScreen(c)
}

// remoteTerminalScreen draws the run's attached terminal. An ended run keeps
// its last screen, read-only, with the exit state above it.
func (a *App) remoteTerminalScreen(c *ui.Context) {
	st := &a.terminal.remote
	vt := st.vt
	if vt == nil || vt.term == nil {
		return
	}
	a.applyTerminalFont(vt.term, &vt.font)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if st.exitErr != nil {
			a.remoteTerminalExitBanner(c)
			if st.vt == nil || st.vt.term == nil {
				// The banner's reconnect ran during this build and dropped the
				// old screen; the connecting state is the whole tab now.
				return
			}
			vt = st.vt
		}
		view := vt.term.View(c).Fill()
		switch {
		case st.exitErr != nil:
			// The screen is a record now: it takes no focus and no keys.
			view.IgnoreInput(true)
		case st.vtWantFocus:
			view.Focus()
			st.vtWantFocus = false
		}
	})
	if cols, rows := vt.term.Size(); cols > 0 && rows > 0 {
		st.vtCols, st.vtRows = cols, rows
	}
}

// remoteTerminalExitBanner puts the run's exit visible in the body, where the
// last screen stays readable, with the reconnect a finished run needs before
// typing means anything again.
func (a *App) remoteTerminalExitBanner(c *ui.Context) {
	st := &a.terminal.remote
	theme := c.Theme()
	ic, color, tip := terminalExitIcon(theme, st.exitErr)
	ui.Row(c).Gap(8).Padding(6, 12).FillWidth().Shrink(0).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(theme.Border).Children(func() {
		ui.Icon(c, ic).FontSize(textSize(textInterface, 0)).TextColor(color).Shrink(0)
		ui.Text(c, terminalExitText(st.exitErr)).FontSize(textSize(textInterface, 0)).TextColor(theme.Text).
			SingleLine().Grow(1).MinWidth(0).Tooltip(tip)
		b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("reconnect remote terminal").
			Tooltip("重新连接这个终端").Children(func() {
			ui.Text(c, "重新连接").FontSize(textSize(textInterface, 0)).TextColor(theme.Accent)
		})
		b.BorderWidth(0.5).BorderColor(theme.Border).Shrink(0)
		if b.Hovered() {
			b.Background(theme.SurfaceHover)
		}
		if b.Clicked() {
			a.retryRemoteTerminal()
		}
	})
}

// remoteChatHostLabel names one chat's host for the panel heads and the
// shell entry. The chat's own name wins, then the workspace's host row, then
// the id.
func (a *App) remoteChatHostLabel(c *chatState) string {
	if c == nil {
		return ""
	}
	if name := strings.TrimSpace(c.meta.Host); name != "" {
		return name
	}
	if name := a.hostDisplayName(c.meta.HostID); name != "" {
		return name
	}
	return strings.TrimSpace(c.meta.HostID)
}
