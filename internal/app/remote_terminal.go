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

// remotePanelQueue runs panel requests one at a time, in the order they
// were queued. A terminal needs that: ctrl-c then enter must reach the
// worker as one burst, and a watch must precede the keys it enables.
type remotePanelQueue struct {
	mu      sync.Mutex
	calls   []func()
	running bool
}

func (q *remotePanelQueue) push(fn func()) {
	q.mu.Lock()
	q.calls = append(q.calls, fn)
	if !q.running {
		q.running = true
		go q.drain()
	}
	q.mu.Unlock()
}

func (q *remotePanelQueue) drain() {
	for {
		q.mu.Lock()
		if len(q.calls) == 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		fn := q.calls[0]
		q.calls = q.calls[1:]
		q.mu.Unlock()
		fn()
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

// remoteTerminalRunID is the run the Terminal tab follows: the newest run in
// the host's chat projection, else the newest live run row the chat already
// shows, so a not-yet-pushed snapshot does not blank the panel.
func (a *App) remoteTerminalRunID(l *remoteChatLink) string {
	if l != nil {
		if runID := l.latestRunID(); runID != "" {
			return runID
		}
	}
	c := a.active()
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
	if st.link != nil && st.watching {
		l := st.link
		caller := a.remoteTerminalCaller(l)
		a.remoteTerminalQueue().push(func() { _ = caller("terminal.unwatch", map[string]any{}, nil) })
	}
	st.gen++
	st.link, st.chatID, st.runID, st.address = nil, "", "", ""
	st.started, st.watching, st.live = false, false, false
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
	a.remoteTerminalQueue().push(func() {
		_ = caller("terminal.keys", map[string]any{
			"run_id": runID,
			"keys":   []string{key},
		}, nil)
	})
}

// remoteTerminalPanelView is the Terminal tab for a remote chat: a head that
// names the host and run, then the host's plain-text screen or the state its
// link is in.
func (a *App) remoteTerminalPanelView(c *ui.Context) {
	a.syncRemoteTerminal()
	a.remoteTerminalHead(c)
	a.remoteTerminalBody(c)
}

func (a *App) remoteTerminalHead(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	host := a.remoteChatHostLabel(a.active())
	ui.Row(c).Label("remote terminal header").Gap(7).Height(inspectorHeaderHeight).Padding(0, 14).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, host).FontSize(12).TextColor(t.Text).SingleLine().MaxWidth(150).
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

func (a *App) remoteTerminalBody(c *ui.Context) {
	t := c.Theme()
	st := &a.terminal.remote
	host := a.remoteChatHostLabel(a.active())
	l := a.remoteChatLink()
	if l == nil || l.State() != remoteChatOnline {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Label("remote terminal offline").Children(func() {
			ui.Icon(c, iconTerminal).FontSize(22).TextColor(t.TextMuted)
			ui.Text(c, "此会话在 "+host+" 上运行").FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, "host 离线").FontSize(12).TextColor(t.Warning)
		})
		return
	}
	if st.runID == "" {
		ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
			ui.Icon(c, iconTerminal).FontSize(26).TextColor(t.TextMuted)
			ui.Text(c, "此会话还没有运行终端").FontSize(12).TextColor(t.TextMuted)
		})
		return
	}
	if st.err != "" {
		ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
			ui.Text(c, st.err).FontSize(12).TextColor(t.Danger).SingleLine().Grow(1).Tooltip(st.err)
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
					ui.Text(c, text).Font("monospace").FontSize(11.5).TextColor(t.Text)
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
