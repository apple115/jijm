package app

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// The personal Shell drawer on a remote chat (spec 11.2). The shell runs on
// the chat's host, so the drawer mirrors the host's status and screen over the
// live link instead of attaching a local hc terminal. The watch is the state
// and the plain-text projection every host serves; a host that streams its
// shell too (ShellBackend, see remote_shell_vt.go) gives the drawer a real
// terminal showing the host's own emulator, colors, cursor, scrollback and
// full-screen programs included. Typing goes out as shell.raw on that stream
// and as shell.input text, Enter as shell.input with enter=true, and the named
// special keys the text projection handles as shell.keys. A remote chat never
// starts a local shell: the remote projection wins while the link is online,
// and a local chat restores the ordinary drawer unchanged.

// shellRemoteState is the Shell drawer's remote projection. It lives on the
// UI thread; requests run through queue and report back through post.
type shellRemoteState struct {
	link   *remoteChatLink
	stop   func()
	chatID string
	status remote.ShellStatusResult
	text   string
	atMS   int64
	// started means a watch was attempted for link, so a failure is not
	// retried every frame; the retry button clears it.
	started  bool
	watching bool
	// watchSent means a watch request was queued for this link, whether or
	// not its reply has arrived. A stop unwatches even while that reply is
	// in flight, or the host keeps pushing the shell until the link closes.
	watchSent bool
	// live is true once the host's projection arrived, so an old screen is
	// never presented as the live one.
	live bool
	err  string
	gen  int
	// pendingText is what the person typed in this frame, waiting for the
	// frame to end so one shell.input carries it.
	pendingText string
	// preedit is the input method's composition, shown while it lasts
	// because the host gets committed text only.
	preedit string

	// vt is the attached terminal showing the host's own screen, and
	// vtRefused means the host would not stream it for this link (an older
	// host, or a screen it cannot mirror), so the text projection is the
	// drawer's screen. vtWantFocus is the attached terminal's own request for
	// the keyboard: it takes it when it first draws, after the text
	// projection the drawer opened on.
	vt          *remoteShellVT
	vtRefused   bool
	vtWantFocus bool

	scroll ui.ScrollState
	queue  *remotePanelQueue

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
// link drops. It flushes a frame's typed text once the projection is live, and
// follows the watch with an attached terminal when the host streams one.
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
		if st.live {
			a.flushRemoteShellText()
		}
		return
	}
	if st.link != nil {
		a.stopRemoteShell()
	}
	a.startRemoteShellWatch(l)
}

// startRemoteShellWatch subscribes to the link and asks the host for the
// shell's projection. The subscription goes in before the request so no
// pushed change can be missed between the reply and the next one.
func (a *App) startRemoteShellWatch(l *remoteChatLink) {
	st := &a.shell.remote
	st.gen++
	gen := st.gen
	st.link, st.chatID = l, l.ChatID()
	st.started, st.watching, st.live = true, false, false
	st.watchSent = true
	st.err = ""
	st.status = remote.ShellStatusResult{}
	st.text, st.atMS = "", 0
	st.pendingText, st.preedit = "", ""
	st.vtRefused = false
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

// stopRemoteShell ends the watch and drops the live claim. The last screen
// may stay in memory, but nothing presents it as current.
func (a *App) stopRemoteShell() {
	st := &a.shell.remote
	a.stopRemoteShellVT(false)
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
	st.err = ""
	st.pendingText, st.preedit = "", ""
}

// retryRemoteShell re-watches the host shell after a failed watch.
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

func (a *App) applyRemoteShell(result remote.ShellTextResult) {
	st := &a.shell.remote
	st.status = result.ShellStatusResult
	st.text = result.Text
	st.atMS = result.AtMS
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

// remoteShellInputEvent routes typing to the host shell. Printable text is
// coalesced per frame into one shell.input, Enter is its own shell.input, and
// named keys go as shell.keys; a key the protocol cannot express is dropped.
func (a *App) remoteShellInputEvent(ev ui.InputEvent) bool {
	st := &a.shell.remote
	if st.link == nil || !st.live {
		return false
	}
	if !st.status.Running {
		// A shell that is not connected takes no input; claim the event so
		// typing cannot fall through to another control.
		return ev.Kind == ui.InputText || ev.Kind == ui.InputCompose || ev.Kind == ui.InputKeyDown
	}
	switch ev.Kind {
	case ui.InputCompose:
		// An element that takes text is offered the input method's
		// composition before its commit, and macOS discards a composition
		// the element refuses, so the screen must take it too.
		st.preedit = ev.Text
		return true
	case ui.InputText:
		// Committed text ends the composition it came from.
		st.preedit = ""
		if ev.Text != "" {
			st.pendingText += ev.Text
		}
		return true
	case ui.InputKeyDown:
		if ev.Key == ui.KeyEnter && ev.Mods == 0 {
			a.flushRemoteShellText()
			a.pushRemoteShellInput("", true)
			return true
		}
		if key, ok := remoteShellKeyName(ev); ok {
			a.pushRemoteShellKeys(key)
		}
		return true
	}
	return false
}

// remoteShellKeyName maps one special key press to an allowlisted name.
func remoteShellKeyName(ev ui.InputEvent) (string, bool) {
	if ev.Mods&ui.Super != 0 {
		return "", false
	}
	if ev.Mods&ui.Ctrl != 0 {
		switch ev.Key {
		case ui.KeyA:
			return "ctrl+a", true
		case ui.KeyC:
			return "ctrl+c", true
		case ui.KeyD:
			return "ctrl+d", true
		case ui.KeyE:
			return "ctrl+e", true
		case ui.KeyK:
			return "ctrl+k", true
		case ui.KeyL:
			return "ctrl+l", true
		case ui.KeyR:
			return "ctrl+r", true
		case ui.KeyU:
			return "ctrl+u", true
		case ui.KeyW:
			return "ctrl+w", true
		case ui.KeyZ:
			return "ctrl+z", true
		}
		return "", false
	}
	switch ev.Key {
	case ui.KeyEscape:
		return "esc", true
	case ui.KeyTab:
		return "tab", true
	case ui.KeyUp:
		return "up", true
	case ui.KeyDown:
		return "down", true
	case ui.KeyLeft:
		return "left", true
	case ui.KeyRight:
		return "right", true
	}
	return "", false
}

// flushRemoteShellText sends the text typed during the last frame as one
// batch, split only at the protocol's input budget.
func (a *App) flushRemoteShellText() {
	st := &a.shell.remote
	if st.pendingText == "" {
		return
	}
	text := st.pendingText
	st.pendingText = ""
	for len(text) > 0 {
		n := len(text)
		if n > remote.MaxShellInputBytes {
			n = remote.MaxShellInputBytes
			for n > 0 && !utf8RuneStart(text[n]) {
				n--
			}
			if n == 0 {
				n = len(text)
			}
		}
		a.pushRemoteShellInput(text[:n], false)
		text = text[n:]
	}
}

// utf8RuneStart reports a UTF-8 rune boundary at b, so a split batch never
// carries half a rune.
func utf8RuneStart(b byte) bool {
	return utf8.RuneStart(b)
}

// pushRemoteShellInput writes one text batch (or Enter) to the host shell.
func (a *App) pushRemoteShellInput(text string, enter bool) {
	st := &a.shell.remote
	l := st.link
	if l == nil {
		return
	}
	caller := a.remoteShellCaller(l)
	a.remoteShellQueue().push(func() {
		_ = caller("shell.input", map[string]any{"text": text, "enter": enter}, nil)
	})
}

// pushRemoteShellKeys types one named special key into the host shell.
func (a *App) pushRemoteShellKeys(key string) {
	st := &a.shell.remote
	l := st.link
	if l == nil {
		return
	}
	caller := a.remoteShellCaller(l)
	a.remoteShellQueue().pushKeys("shell.keys", key, func(keys []string) {
		_ = caller("shell.keys", map[string]any{"keys": keys}, nil)
	})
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
	host := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	status := a.remoteShellStatusText()
	tip := host + "\n" + health.Tip()
	ui.Row(c).Width(a.chatColumnWidth(c)).
		Margin(4, ui.Auto, 10, ui.Auto).Shrink(0).Children(func() {
		b := ui.ButtonBase(c).Label("open shell").Tooltip(tip).
			Padding(4, 6).Radius(6).MaxWidthPercent(100).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
				ui.Text(c, host).FontSize(12).TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).
					Label("shell entry target " + host).Tooltip(tip)
				switch {
				case health.Online():
					ui.Text(c, status).FontSize(12).TextColor(t.Success).SingleLine().Tooltip(tip)
				case health.Connecting():
					ui.Text(c, health.Word()).FontSize(12).TextColor(t.TextMuted).SingleLine().Tooltip(tip)
				default:
					ui.Text(c, health.Word()).FontSize(12).TextColor(t.Warning).SingleLine().Tooltip(tip)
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
// handle, a header naming the host and state, and the plain-text screen.
func (a *App) remoteShellDrawerView(c *ui.Context) {
	a.syncRemoteShell()
	t := c.Theme()
	height := a.shellDrawerHeight(c, a.shell.height)
	panel := ui.Column(c).FillWidth().Height(height).MinHeight(0).Shrink(1).
		Clip().Background(t.Background).Focusable().Label("personal shell drawer")
	if a.shell.wantFocus && !a.shell.remote.status.Running {
		panel.Focus()
	}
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
	host := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	online := health.Online()
	status := a.remoteShellStatusText()
	ui.Row(c).Gap(8).Padding(8, 12).AlignItems(ui.Center).Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(13).TextColor(t.TextMuted)
		ui.Text(c, host).FontSize(12).SingleLine().MinWidth(0).MaxWidthPercent(30).
			Label("shell drawer target " + host).Tooltip(host + "\n" + health.Tip())
		if st.status.Cwd != "" {
			ui.Text(c, st.status.Cwd).Font("monospace").FontSize(12).TextColor(t.TextMuted).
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
		ui.Text(c, status).FontSize(12).TextColor(color).SingleLine().Tooltip(statusTip)
		// Only a watched shell has a state worth starting from; before the
		// reply (or after a failed watch) a 启动 would silently do nothing.
		if online && st.watching && a.remoteShellCanStart() {
			b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("start remote shell").
				Tooltip("在 " + host + " 上启动 Shell")
			b.BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			b.Children(func() {
				ui.Text(c, "启动").FontSize(12).TextColor(t.Accent)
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
			ui.Text(c, a.remoteChatHostLabel(a.active())+" 上运行").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, health.Word()).FontSize(12).TextColor(color).Tooltip(health.Tip())
			if health.Err != "" {
				ui.Text(c, health.Err).FontSize(11).TextColor(t.TextMuted).SingleLine().
					MaxWidth(320).Tooltip(health.Err)
			}
		})
		return
	}
	if st.err != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(12).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.err)
			iconButton(c, iconRefresh, "retry remote shell", "重试", false, a.retryRemoteShell)
		})
		return
	}
	switch st.status.State {
	case "none", "":
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconPrompt).FontSize(26).TextColor(t.TextMuted)
			ui.Text(c, "host 上没有运行 Shell").FontSize(12).TextColor(t.TextMuted)
			a.remoteShellStartButton(c)
		})
	case "exited":
		ui.Column(c).Grow(1).Center().Gap(6).Children(func() {
			ui.Icon(c, iconCheck).FontSize(22).TextColor(t.TextMuted)
			ui.Text(c, st.status.Status).FontSize(12).TextColor(t.TextMuted)
			a.remoteShellStartButton(c)
		})
	case "starting", "reconnecting":
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			a.spinner(c, "remote shell", t.TextMuted)
			ui.Text(c, st.status.Status).FontSize(12).TextColor(t.TextMuted).SingleLine().Grow(1)
		})
	default:
		a.remoteShellScreen(c)
	}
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
		ui.Text(c, "启动").FontSize(12).TextColor(t.Accent)
	})
	if b.Clicked() {
		a.startRemoteShell()
	}
}

// remoteShellScreen draws the host's screen: the attached terminal while the
// host streams one and frames have arrived, else its plain-text projection,
// following the bottom until the person scrolls up. Either way the screen takes
// the keyboard while the shell accepts input.
func (a *App) remoteShellScreen(c *ui.Context) {
	st := &a.shell.remote
	if vt := st.vt; vt != nil && vt.frames > 0 {
		a.remoteShellTerminal(c)
		return
	}
	t := c.Theme()
	if st.scroll.Y >= st.scroll.MaxY {
		st.scroll.Y = math.MaxFloat32
	}
	surface := ui.Box(c).Fill().Focusable().Label("remote shell terminal")
	surface.HandleInput(func(ev ui.InputEvent) bool { return a.remoteShellInputEvent(ev) })
	// The window sends typed text only to a focused element that takes text;
	// without a caret every letter arrives as a key press and never reaches
	// the host. The projection has no caret to place, so the element origin
	// serves for input method candidates.
	surface.TextCaret(ui.Rect{})
	if a.shell.wantFocus {
		surface.Focus()
		a.shell.wantFocus = false
	}
	surface.Children(func() {
		ui.Column(c).FillWidth().FillHeight().Padding(8).Children(func() {
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.scroll).
				Label("remote shell scroll").Children(func() {
				text := st.text
				if text == "" {
					text = "$"
				}
				// The projection ends at the shell's prompt, so the input
				// method's composition appended to it reads as typing there.
				if st.preedit != "" {
					text += st.preedit
				}
				ui.Text(c, text).Font("monospace").FontSize(12).TextColor(t.Text)
			})
		})
	})
}
