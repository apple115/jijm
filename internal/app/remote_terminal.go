package app

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// The Terminal tab on a remote chat (spec 11.2). The run executes on the
// chat's host, so the tab watches the newest run over the live link and
// renders the host's plain-text screen. A run terminal takes named keys
// only: raw text has no protocol representation here, so typing letters
// never reaches the worker; Enter, Escape, Tab, the arrows and the Ctrl
// shortcuts map onto the allowlist the host validates.
const (
	// remotePanelCallTimeout bounds one panel request on the live link, so
	// a half-open host cannot keep a watch or a key queued forever.
	remotePanelCallTimeout = 5 * time.Second

	remoteTerminalWaitingText = "等待终端输出…"
)

// remotePanelCaller sends one panel request. Production uses the link; a
// test replaces it to record the wire contract without a host.
type remotePanelCaller func(method string, params, result any) error

// remotePanelQueueMax bounds the requests a panel may have waiting, so a
// slow link cannot grow the backlog without bound.
const remotePanelQueueMax = 64

// remotePanelKeysMax mirrors the host's per-request terminal.keys bound
// (maxRunKeys in internal/remote).
const remotePanelKeysMax = 8

// remotePanelQueueCall is one request waiting for the link. A named-key
// batch keeps its method and keys so a later batch of the same method can
// merge into it instead of paying another round trip.
type remotePanelQueueCall struct {
	method  string
	keys    []string
	send    func(keys []string)
	dropped func()
}

// remotePanelQueue runs panel requests one at a time, in the order they
// were queued. A terminal needs that: ctrl-c then enter must reach the
// worker as one burst, and a watch must precede the keys it enables.
type remotePanelQueue struct {
	mu      sync.Mutex
	calls   []*remotePanelQueueCall
	running bool
}

func (q *remotePanelQueue) push(fn func()) bool {
	return q.pushDropping(fn, nil)
}

func (q *remotePanelQueue) pushDropping(fn, dropped func()) bool {
	return q.pushCall(&remotePanelQueueCall{send: func([]string) { fn() }, dropped: dropped})
}

func (q *remotePanelQueue) pushKeys(method, key string, send func(keys []string)) bool {
	return q.pushCall(&remotePanelQueueCall{method: method, keys: []string{key}, send: send})
}

func (q *remotePanelQueue) pushCall(call *remotePanelQueueCall) bool {
	q.mu.Lock()
	// A held key joins the batch already at the tail, in press order, up to
	// the host's per-request bound. Excess repeats are dropped: a repeat has
	// no distinct meaning once its neighbour is in the same batch. Only the
	// tail may merge, so a batch never overtakes a request queued before it.
	if n := len(q.calls); n > 0 && call.method != "" && q.calls[n-1].method == call.method {
		last := q.calls[n-1]
		if room := remotePanelKeysMax - len(last.keys); room > 0 {
			keys := call.keys
			if len(keys) > room {
				keys = keys[:room]
			}
			last.keys = append(last.keys, keys...)
		}
		q.mu.Unlock()
		return true
	}
	var dropped func()
	start := false
	if len(q.calls) >= remotePanelQueueMax {
		// A full queue drops its newest non-key request and reports it,
		// instead of growing without bound. A key batch is never evicted:
		// its order relative to the watch and input requests is the point.
		evict := -1
		for i := len(q.calls) - 1; i >= 0; i-- {
			if q.calls[i].method == "" {
				evict = i
				break
			}
		}
		if evict < 0 {
			q.mu.Unlock()
			if call.dropped != nil {
				call.dropped()
			}
			return false
		}
		dropped = q.calls[evict].dropped
		copy(q.calls[evict:], q.calls[evict+1:])
		q.calls = q.calls[:len(q.calls)-1]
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
		call.send(call.keys)
	}
}

// remoteTerminalState is the Terminal tab's remote projection. It lives on
// the UI thread; requests run through queue and report back through post.
type remoteTerminalState struct {
	link   *remoteChatLink
	stop   func()
	chatID string
	runID  string
	// address is the host's hc address for the run, as terminal.watch
	// reported it.
	address  string
	text     string
	complete bool
	atMS     int64
	// started means a watch was attempted for link+run, so a failed reply
	// is not retried every frame; the retry button clears it.
	started  bool
	watching bool
	// watchSent means a watch request was queued for this link+run, whether
	// or not its reply has arrived. A stop unwatches even while that reply
	// is in flight, or the host keeps requesting this run until the link
	// closes.
	watchSent bool
	// live is true once the current run's text arrived, so an old screen is
	// never presented as the live one.
	live      bool
	err       string
	gen       int
	wantFocus bool

	scroll ui.ScrollState
	// queue orders this panel's requests; it is a pointer so the state
	// stays copyable for the test helpers that print it.
	queue *remotePanelQueue

	// call is the request seam; nil uses the link.
	call remotePanelCaller
}

// remoteTerminalQueue is the panel's ordered request queue.
func (a *App) remoteTerminalQueue() *remotePanelQueue {
	st := &a.terminal.remote
	if st.queue == nil {
		st.queue = &remotePanelQueue{}
	}
	return st.queue
}

// remoteTerminalCaller is the request function for one link.
func (a *App) remoteTerminalCaller(l *remoteChatLink) remotePanelCaller {
	if call := a.terminal.remote.call; call != nil {
		return call
	}
	return func(method string, params, result any) error {
		ctx, cancel := context.WithTimeout(context.Background(), remotePanelCallTimeout)
		defer cancel()
		return l.Call(ctx, method, params, result)
	}
}

// syncRemoteLivePanels follows the active chat's live projections for the
// Terminal tab and the Shell drawer. The chat column builds the shell entry
// every frame, so this is where a reconnect, a run change or a closed tab is
// noticed without a timer. Git and Files have their own sync in the remote
// panel adapter.
func (a *App) syncRemoteLivePanels() {
	a.syncRemoteTerminal()
	a.syncRemoteShell()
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

// syncRemoteTerminal watches the newest run of the active remote chat while
// the Terminal tab is open and the link is online, re-watches when the run
// or the connection changes, and stops when the tab, the chat or the link
// goes away.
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
		// Another run or a replaced link: the old watch ends first.
		a.stopRemoteTerminal()
	}
	a.startRemoteTerminalWatch(l, runID)
}

// startRemoteTerminalWatch subscribes to the link and asks the host to
// watch one run. The event subscription is installed before the request so
// no push can be missed between the reply and the first change.
func (a *App) startRemoteTerminalWatch(l *remoteChatLink, runID string) {
	st := &a.terminal.remote
	st.gen++
	gen := st.gen
	st.link, st.chatID, st.runID = l, l.ChatID(), runID
	st.address = ""
	st.text, st.complete, st.atMS = "", false, 0
	st.started, st.watching, st.live = true, false, false
	st.watchSent = true
	st.err = ""
	st.wantFocus = true
	st.stop = l.onEvent(func(ev remote.Event) { a.handleRemoteTerminalEvent(l, ev) })

	caller := a.remoteTerminalCaller(l)
	a.remoteTerminalQueue().push(func() {
		var result struct {
			Address string `json:"address"`
		}
		err := caller("terminal.watch", map[string]any{"run_id": runID}, &result)
		a.submit(func() { a.finishRemoteTerminalWatch(gen, runID, result.Address, err) })
	})
}

// finishRemoteTerminalWatch installs a watch reply only for the run and
// generation that asked for it.
func (a *App) finishRemoteTerminalWatch(gen int, runID, address string, err error) {
	st := &a.terminal.remote
	if gen != st.gen || st.runID != runID {
		return
	}
	if err != nil {
		st.watching, st.live = false, false
		st.err = err.Error()
		return
	}
	st.watching, st.address, st.err = true, address, ""
}

// stopRemoteTerminal ends the watch and drops the projection's live claim.
// The last text may stay in memory, but nothing presents it as current.
func (a *App) stopRemoteTerminal() {
	st := &a.terminal.remote
	if st.stop != nil {
		st.stop()
		st.stop = nil
	}
	if st.link != nil && (st.watching || st.watchSent) {
		l := st.link
		caller := a.remoteTerminalCaller(l)
		a.remoteTerminalQueue().push(func() { _ = caller("terminal.unwatch", map[string]any{}, nil) })
	}
	st.gen++
	st.link, st.chatID, st.runID, st.address = nil, "", "", ""
	st.started, st.watching, st.live, st.watchSent = false, false, false, false
	st.err = ""
}

// retryRemoteTerminal re-watches the current run after a failed watch.
func (a *App) retryRemoteTerminal() {
	a.stopRemoteTerminal()
	a.syncRemoteTerminal()
}

// handleRemoteTerminalEvent applies one pushed terminal screen for the run
// this panel watches. Another run's event is not this tab's screen.
func (a *App) handleRemoteTerminalEvent(l *remoteChatLink, ev remote.Event) {
	st := &a.terminal.remote
	if st.link != l || ev.Name != "terminal" {
		return
	}
	var payload struct {
		RunID    string `json:"run_id"`
		Text     string `json:"text"`
		Complete bool   `json:"complete"`
		AtMS     int64  `json:"at_ms"`
	}
	if err := json.Unmarshal(ev.Data, &payload); err != nil {
		return
	}
	if payload.RunID != st.runID {
		return
	}
	st.text, st.complete, st.atMS = payload.Text, payload.Complete, payload.AtMS
	st.live = true
}

// remoteTerminalInput maps keys typed in the panel onto the protocol's named
// keys. It never sends raw text: a run terminal in this protocol takes only
// the allowlist's names, and a key it cannot express is dropped.
func (a *App) remoteTerminalInput(ev ui.InputEvent) bool {
	st := &a.terminal.remote
	switch ev.Kind {
	case ui.InputText:
		// Printable text has no representation on a run terminal. Claim it
		// so it cannot fall through to another control.
		return st.live
	case ui.InputKeyDown:
		if !st.live {
			return false
		}
		if key, ok := remoteRunKeyName(ev); ok {
			a.pushRemoteTerminalKeys(key)
		}
		return true
	}
	return false
}

// remoteRunKeyName maps one key press to an allowlisted name. A modifier the
// protocol cannot carry, or a key the allowlist does not name, is refused.
func remoteRunKeyName(ev ui.InputEvent) (string, bool) {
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
	case ui.KeyEnter:
		return "enter", true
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

// pushRemoteTerminalKeys sends one named key through the ordered queue.
func (a *App) pushRemoteTerminalKeys(key string) {
	st := &a.terminal.remote
	l, runID := st.link, st.runID
	if l == nil || runID == "" {
		return
	}
	caller := a.remoteTerminalCaller(l)
	a.remoteTerminalQueue().pushKeys("terminal.keys", key, func(keys []string) {
		_ = caller("terminal.keys", map[string]any{
			"run_id": runID,
			"keys":   keys,
		}, nil)
	})
}

// remoteTerminalPanelView is the Terminal tab for a remote chat: a head that
// names the host and run, then the host's plain-text screen or the state its
// link is in. A chat with no run follows the host's personal shell instead,
// so the tab stays usable rather than claiming there is no terminal.
func (a *App) remoteTerminalPanelView(c *ui.Context) {
	a.syncRemoteTerminal()
	a.syncRemoteShell()
	if a.remoteTerminalHostShell() {
		if !a.shell.remote.live {
			// The tab is the person's way into this shell; take the keyboard
			// once its screen arrives.
			a.shell.wantFocus = true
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
	host := a.remoteChatHostLabel(a.active())
	ui.Row(c).Label("remote terminal header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, host).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(150).
			Label("remote terminal host " + host)
		if st.runID != "" {
			terminalChip(c, st.runID)
		}
		if st.address != "" {
			terminalChip(c, st.address)
		}
		a.remoteTerminalStatusGlyph(c)
		ui.Spacer(c)
		iconButton(c, iconRefresh, "retry remote terminal", "重新连接终端", st.started && !st.watching,
			a.retryRemoteTerminal)
		iconButton(c, iconEsc, "close terminal", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) remoteTerminalStatusGlyph(c *ui.Context) {
	st := &a.terminal.remote
	theme := c.Theme()
	switch {
	case st.err != "":
		ui.Icon(c, iconAlert).FontSize(12).TextColor(theme.Danger).Tooltip(st.err)
	case st.started && !st.watching:
		a.spinner(c, "remote terminal", theme.TextMuted)
	case st.live:
		// The live screen is the state; the head stays quiet.
	}
}

// remoteTerminalShellHead heads the host shell the Terminal tab falls back
// to: the host, the shell's own state, and the controls that restart it.
func (a *App) remoteTerminalShellHead(c *ui.Context) {
	t := c.Theme()
	st := &a.shell.remote
	host := a.remoteChatHostLabel(a.active())
	status := a.remoteShellStatusText()
	ui.Row(c).Label("remote terminal header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconPrompt).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, host).FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().MaxWidth(150).
			Label("remote terminal host " + host)
		if st.status.Cwd != "" {
			terminalChip(c, st.status.Cwd)
		}
		ui.Text(c, status).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine().Tooltip(status)
		ui.Spacer(c)
		if st.watching && a.remoteShellCanStart() {
			b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("start remote shell").
				Tooltip("在 " + host + " 上启动 Shell")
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
	host := a.remoteChatHostLabel(a.active())
	health := a.remoteChatHealth()
	if !health.Online() {
		color := t.Warning
		if health.Connecting() {
			color = t.TextMuted
		}
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Label("remote terminal host status").Children(func() {
			ui.Icon(c, iconTerminal).FontSize(22).TextColor(color)
			ui.Text(c, "此会话在 "+host+" 上运行").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			ui.Text(c, health.Word()).FontSize(textSize(textInterface, 0)).TextColor(color).Tooltip(health.Tip())
			if health.Err != "" {
				ui.Text(c, health.Err).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
					MaxWidth(320).Tooltip(health.Err)
			}
		})
		return
	}
	if st.runID == "" {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
			a.spinner(c, "remote terminal", t.TextMuted)
			ui.Text(c, "正在读取 "+host+" 的终端").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	if st.err != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.err)
			iconButton(c, iconRefresh, "retry remote terminal", "重试", false, a.retryRemoteTerminal)
		})
		return
	}
	a.remoteTerminalScreen(c)
}

// remoteTerminalScreen draws the host's screen as monospace text, following
// the bottom until the person scrolls up.
func (a *App) remoteTerminalScreen(c *ui.Context) {
	st := &a.terminal.remote
	t := c.Theme()
	if st.scroll.Y >= st.scroll.MaxY {
		st.scroll.Y = math.MaxFloat32
	}
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
		surface := ui.Box(c).Fill().Focusable().Label("remote terminal")
		surface.HandleInput(func(ev ui.InputEvent) bool { return a.remoteTerminalInput(ev) })
		if st.wantFocus {
			surface.Focus()
			st.wantFocus = false
		}
		surface.Children(func() {
			ui.Column(c).FillWidth().FillHeight().Padding(8).Children(func() {
				ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().TrackScroll(&st.scroll).
					Label("remote terminal scroll").Children(func() {
					text := st.text
					if text == "" {
						text = remoteTerminalWaitingText
					}
					ui.Text(c, text).Font("monospace").FontSize(textSize(textTerminal, -1.5)).TextColor(t.Text)
				})
			})
		})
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
