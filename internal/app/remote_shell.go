package app

import (
	"context"
	"encoding/json"
	"io"

	"github.com/egoist/mygo/ui"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// The personal Shell drawer on a remote chat (spec 11.2). The shell runs on
// the chat's host, so the drawer follows the host's state over the live link
// and draws the host's screen through host.Terminal().Attach: one Conn, one
// terminal, the keyboard written back as that Conn's bytes and the size as its
// Resize. shell.watch stays the state projection every host serves, which is
// all the drawer needs to offer start, restart and the reason a shell is not
// there. A remote chat never starts a local shell.
//
// An older host is not projected as text and not probed method by method: the
// drawer shows the one upgrade state, exactly as the Git and Files panels do.

// shellRemoteState is the Shell drawer's remote projection. It lives on the
// UI thread; requests run through queue and report back through post.
type shellRemoteState struct {
	link   *remoteChatLink
	stop   func()
	chatID string
	status remote.ShellStatusResult
	// started means a watch was attempted for link, so a failure is not
	// retried every frame; the retry button clears it.
	started  bool
	watching bool
	// watchSent means a watch request was queued for this link, whether or
	// not its reply has arrived. A stop unwatches even while that reply is
	// in flight, or the host keeps pushing the shell until the link closes.
	watchSent bool
	// live is true once the host's projection arrived, so an old state is
	// never presented as the live one.
	live bool
	err  string
	gen  int

	// vt is the attached terminal showing the host's own screen, vtErr why no
	// terminal arrived (a refused attach, an emulator that would not start),
	// and vtWantFocus the attached terminal's own request for the keyboard.
	// vtCols and vtRows are the last size it drew at, so a new attachment
	// starts where the old one left off.
	vt          *remoteShellVT
	vtErr       string
	vtWantFocus bool
	vtCols      int
	vtRows      int

	queue *remotePanelQueue

	// call is the request seam; nil uses the link.
	call remotePanelCaller
	// newTerm builds the terminal that shows the frames; nil uses mygo's.
	newTerm func(io.ReadWriteCloser) (terminalScreen, error)
}

// remoteShellQueue is the drawer's ordered request queue.
func (a *App) remoteShellQueue() *remotePanelQueue {
	st := &a.shell.remote
	if st.queue == nil {
		st.queue = &remotePanelQueue{}
	}
	return st.queue
}

// remoteShellCaller is the request function for one link.
func (a *App) remoteShellCaller(l *remoteChatLink) remotePanelCaller {
	if call := a.shell.remote.call; call != nil {
		return call
	}
	return func(method string, params, result any) error {
		ctx, cancel := context.WithTimeout(context.Background(), remotePanelCallTimeout)
		defer cancel()
		return l.Call(ctx, method, params, result)
	}
}

// remoteShellWanted reports whether a host shell screen is on view: the
// personal Shell drawer is open, or the Terminal tab of a remote chat with no
// run falls back to the host shell.
func (a *App) remoteShellWanted() bool {
	if !a.chatIsRemote(a.active()) {
		return false
	}
	if a.shell.open {
		return true
	}
	return a.git.open && a.inspector.tab == inspectorTerminal && a.remoteTerminalHostShell()
}

// syncRemoteShell watches the host shell while its screen is on view, re-watches
// after a reconnect, and stops when it leaves view, the chat changes or the
// link drops. It follows the watch with an attached terminal when the host
// streams one.
func (a *App) syncRemoteShell() {
	a.syncRemoteShellVT()
	st := &a.shell.remote
	if !a.remoteShellWanted() {
		a.stopRemoteShell()
		return
	}
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline {
		a.stopRemoteShell()
		return
	}
	if st.link == l && st.started {
		return
	}
	if st.link != nil {
		a.stopRemoteShell()
	}
	a.startRemoteShellWatch(l)
}

// startRemoteShellWatch subscribes to the link and asks the host for the
// shell's state. The subscription goes in before the request so no pushed
// change can be missed between the reply and the next one.
func (a *App) startRemoteShellWatch(l *remoteChatLink) {
	st := &a.shell.remote
	st.gen++
	gen := st.gen
	st.link, st.chatID = l, l.ChatID()
	st.started, st.watching, st.live = true, false, false
	st.watchSent = true
	st.err = ""
	st.vtErr = ""
	st.status = remote.ShellStatusResult{}
	st.stop = l.onEvent(func(ev remote.Event) { a.handleRemoteShellEvent(l, ev) })

	caller := a.remoteShellCaller(l)
	a.remoteShellQueue().push(func() {
		var result remote.ShellTextResult
		err := caller("shell.watch", map[string]any{}, &result)
		a.submit(func() { a.finishRemoteShellWatch(gen, result, err) })
	})
}

// finishRemoteShellWatch installs the watch reply only for the generation
// that asked for it.
func (a *App) finishRemoteShellWatch(gen int, result remote.ShellTextResult, err error) {
	st := &a.shell.remote
	if gen != st.gen {
		return
	}
	if err != nil {
		st.watching, st.live = false, false
		st.err = err.Error()
		return
	}
	st.watching, st.live, st.err = true, true, ""
	a.applyRemoteShell(result)
}

// stopRemoteShell ends the watch and drops the live claim. The last state may
// stay in memory, but nothing presents it as current; the attachment is ended
// with it, which also frees the host's mirror.
func (a *App) stopRemoteShell() {
	st := &a.shell.remote
	a.stopRemoteShellVT()
	if st.stop != nil {
		st.stop()
		st.stop = nil
	}
	if st.link != nil && (st.watching || st.watchSent) {
		l := st.link
		caller := a.remoteShellCaller(l)
		a.remoteShellQueue().push(func() { _ = caller("shell.unwatch", map[string]any{}, nil) })
	}
	st.gen++
	st.link, st.chatID = nil, ""
	st.started, st.watching, st.live, st.watchSent = false, false, false, false
	st.err, st.vtErr = "", ""
}

// retryRemoteShell re-watches the host shell after a failed watch, and starts
// the attachment over after a failed one.
func (a *App) retryRemoteShell() {
	a.stopRemoteShell()
	a.syncRemoteShell()
}

// handleRemoteShellEvent applies one pushed shell projection for this
// drawer's own link.
func (a *App) handleRemoteShellEvent(l *remoteChatLink, ev remote.Event) {
	st := &a.shell.remote
	if st.link != l || ev.Name != "shell" {
		return
	}
	var payload remote.ShellTextResult
	if err := json.Unmarshal(ev.Data, &payload); err != nil {
		return
	}
	st.live = true
	a.applyRemoteShell(payload)
}

// applyRemoteShell takes the shell's state from one projection. The text the
// same result may carry is not a screen here: the attached terminal is.
func (a *App) applyRemoteShell(result remote.ShellTextResult) {
	st := &a.shell.remote
	st.status = result.ShellStatusResult
}

// startRemoteShell asks the host to start (or adopt) the personal shell.
func (a *App) startRemoteShell() {
	a.remoteShellControl("shell.start")
}

// restartRemoteShell asks the host to restart the personal shell.
func (a *App) restartRemoteShell() {
	a.remoteShellControl("shell.restart")
}

func (a *App) remoteShellControl(method string) {
	st := &a.shell.remote
	l := st.link
	if l == nil || !st.watching {
		return
	}
	gen := st.gen
	caller := a.remoteShellCaller(l)
	a.remoteShellQueue().push(func() {
		var result remote.ShellStatusResult
		err := caller(method, map[string]any{}, &result)
		a.submit(func() { a.finishRemoteShellControl(gen, result, err) })
	})
}

func (a *App) finishRemoteShellControl(gen int, result remote.ShellStatusResult, err error) {
	st := &a.shell.remote
	if gen != st.gen {
		return
	}
	if err != nil {
		st.err = err.Error()
		return
	}
	st.err = ""
	st.status = result
}

// remoteShellStatusText is the drawer's one-line state. The chat's own host
// status decides availability; the last projection names the host's phase.
func (a *App) remoteShellStatusText() string {
	st := &a.shell.remote
	health := a.remoteChatHealth()
	if !health.Online() {
		return health.Word()
	}
	if st.status.Status != "" {
		return st.status.Status
	}
	return "已连接"
}

// remoteShellCanStart reports the states whose drawer offers a start, which
// is exactly none, exited and a failed start.
func (a *App) remoteShellCanStart() bool {
	switch a.shell.remote.status.State {
	case "", "none", "exited", "failed":
		return true
	}
	return false
}

// openRemoteShellDrawer opens the drawer without starting a local shell.
func (a *App) openRemoteShellDrawer() {
	a.shell.open = true
	a.shell.expanded = false
	a.shell.restoreComposer = false
	a.shell.wantFocus = true
}

// remoteShellEntry is the composer's shell row for a remote chat. It names
// the host and says whether it is available; the drawer opens on it even
// when the host is offline, where it shows the unavailable state.
func (a *App) remoteShellEntry(c *ui.Context) {
	t := c.Theme()
	hostName := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	status := a.remoteShellStatusText()
	tip := hostName + "\n" + health.Tip()
	ui.Row(c).Width(a.chatColumnWidth(c)).
		Margin(4, ui.Auto, 10, ui.Auto).Shrink(0).Children(func() {
		b := ui.ButtonBase(c).Label("open shell").Tooltip(tip).
			Padding(4, 6).Radius(6).MaxWidthPercent(100).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, hostName).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).
					Label("shell entry target " + hostName).Tooltip(tip)
				switch {
				case health.Online():
					ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(t.Success).SingleLine().Tooltip(tip)
				case health.Connecting():
					ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
				default:
					ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(t.Warning).SingleLine().Tooltip(tip)
				}
			})
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			if a.shell.open {
				a.hideShellPanel()
			} else {
				a.openRemoteShellDrawer()
			}
		}
	})
}

// remoteShellDrawerView mirrors the host shell above the composer: a drag
// handle, a header naming the host and state, and the attached terminal.
func (a *App) remoteShellDrawerView(c *ui.Context) {
	a.syncRemoteShell()
	t := c.Theme()
	height := a.shellDrawerHeight(c, a.shell.height)
	panel := ui.Column(c).FillWidth().Height(height).MinHeight(0).Shrink(1).
		Clip().Background(t.Background).Focusable().Label("personal shell drawer")
	panel.Children(func() {
		d := ui.Box(c).FillWidth().Height(5).Shrink(0).Label("resize shell drawer").
			Cursor(ui.CursorResizeNS).Tooltip("拖动调整终端高度")
		_, dy, held := d.Dragged()
		if held && dy != 0 {
			a.shell.height = a.shellDrawerHeight(c, height-dy)
			panel.Height(a.shell.height)
		}
		color := t.Border
		if held || d.Hovered() {
			color = t.Accent
		}
		d.Background(color)
		a.remoteShellHeader(c)
		a.remoteShellBody(c)
	})
}

func (a *App) remoteShellHeader(c *ui.Context) {
	t := c.Theme()
	st := &a.shell.remote
	hostName := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	online := health.Online()
	status := a.remoteShellStatusText()
	ui.Row(c).Gap(8).Padding(8, 12).AlignItems(ui.Center).Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, hostName).FontSize(textSize(textInterface, 0)).SingleLine().MinWidth(0).MaxWidthPercent(30).
			Label("shell drawer target " + hostName).Tooltip(hostName + "\n" + health.Tip())
		if st.status.Cwd != "" {
			ui.Text(c, st.status.Cwd).Font("monospace").FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Grow(1).Tooltip(st.status.Cwd)
		} else {
			ui.Spacer(c)
		}
		color := t.TextMuted
		switch {
		case health.State == remoteChatOffline:
			color = t.Warning
		case !online:
			// A connecting host is quiet, not a warning.
		case st.status.State == "connected":
			color = t.Success
		case st.status.State == "starting" || st.status.State == "reconnecting":
			color = t.Warning
		case st.status.State == "failed":
			color = t.Danger
		}
		statusTip := status
		if !online {
			statusTip = health.Tip()
		}
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine().Tooltip(statusTip)
		// Only a watched shell has a state worth starting from; before the
		// reply (or after a failed watch) a 启动 would silently do nothing.
		if online && st.watching && a.remoteShellCanStart() {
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
		iconButton(c, iconRefresh, "restart shell", "重启远端 Shell", !online || !st.watching,
			a.restartRemoteShell)
		iconButton(c, iconEsc, "close shell", "收起终端", false, a.hideShellPanel)
	})
}

func (a *App) remoteShellBody(c *ui.Context) {
	t := c.Theme()
	st := &a.shell.remote
	health := a.remoteChatHealth()
	if !health.Online() {
		color := t.Warning
		if health.Connecting() {
			color = t.TextMuted
		}
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Label("remote shell host status").Children(func() {
			ui.Icon(c, iconPrompt).FontSize(22).TextColor(color)
			ui.Text(c, a.remoteChatHostLabel(a.active())+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
			if health.Err != "" {
				ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
					MaxWidth(320).Tooltip(health.Err)
			}
		})
		return
	}
	if a.hostNeedsUpgrade() {
		// One prompt for the whole drawer: an older host is not projected as
		// text and not probed method by method.
		a.remoteShellState(c, iconTerminal, "host 版本过旧",
			"对方主机的 jijm 版本过旧，升级后才能使用终端")
		return
	}
	if a.hostMissingDomain(host.DomainTerminal) {
		// A same-version host that does not serve Terminal disables this
		// drawer as a whole, with the reason.
		a.remoteShellState(c, iconTerminal, "该主机未提供终端", "对方主机没有提供终端面板")
		return
	}
	if st.err != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.err)
			iconButton(c, iconRefresh, "retry remote shell", "重试", false, a.retryRemoteShell)
		})
		return
	}
	switch st.status.State {
	case "none", "":
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconPrompt).FontSize(26).TextColor(t.TextMuted)
			ui.Text(c, "host 上没有运行 Shell").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			a.remoteShellStartButton(c)
		})
	case "exited":
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconCheck).FontSize(22).TextColor(t.TextMuted)
			ui.Text(c, st.status.Status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			a.remoteShellStartButton(c)
		})
	case "starting", "reconnecting":
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			a.spinner(c, "remote shell", t.TextMuted)
			ui.Text(c, st.status.Status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Grow(1)
		})
	default:
		switch {
		case st.vtErr != "":
			// The attach or this client's emulator failed. The reason stays
			// with a retry instead of a text screen that would pretend to be
			// the shell.
			ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
				ui.Text(c, st.vtErr).FontSize(12).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.vtErr)
				iconButton(c, iconRefresh, "retry remote shell terminal", "重试", false, a.retryRemoteShell)
			})
		case st.vt == nil || st.vt.pending:
			ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
				a.spinner(c, "remote shell", t.TextMuted)
				ui.Text(c, "正在连接终端…").FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1)
			})
		default:
			a.remoteShellTerminal(c)
		}
	}
}

// remoteShellState is the drawer's one disabled state: a title, the reason and
// the icon that names it.
func (a *App) remoteShellState(c *ui.Context, icon *ui.SVG, title, reason string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, icon).FontSize(22).TextColor(t.TextMuted).Label("remote shell state").Tooltip(reason)
		ui.Text(c, title).FontSize(13).TextColor(t.Text).Tooltip(reason)
		ui.Text(c, reason).FontSize(12).TextColor(t.TextMuted).SingleLine().MaxWidth(360).Tooltip(reason)
	})
}

func (a *App) remoteShellStartButton(c *ui.Context) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(3, 10).Radius(6).Label("start remote shell").
		Tooltip("在 " + a.remoteChatHostLabel(a.active()) + " 上启动 Shell")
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
