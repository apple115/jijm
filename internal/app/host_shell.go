package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

// A paired jijm host is a target for the sidebar's own terminals. The host
// owns the terminal — it starts and adopts its personal shell exactly as this
// machine does — and this app follows that screen through host.Terminal()'s
// shell.attach. The row, the page and the keyboard are the ones an hc
// terminal uses; only the stream differs (a host.Conn over the live link
// instead of an hc attach stream).
//
// The row holds no hc address. It attaches while it is the selected terminal,
// keeps its last screen while the host is unreachable, and attaches again when
// the link comes back. The host's terminal keeps running either way.

const (
	// hostShellPollInterval is how often the attach waits for the host's
	// personal shell to come up after shell.start.
	hostShellPollInterval = 100 * time.Millisecond
	// hostShellReadyTimeout bounds that wait.
	hostShellReadyTimeout = 15 * time.Second
)

// errHostShellOffline is the row's reason while the paired host's link is
// down. The terminal stays attached in appearance (its last screen is kept)
// and attaches again as soon as the link returns.
var errHostShellOffline = errors.New("host 离线，等待重连")

// errHostUnpaired is the row's reason when the pairing record is gone; no
// reconnect can ever succeed.
var errHostUnpaired = errors.New("host 已取消配对")

// hostShellConn is a host.Conn drawn as a terminalConn. The shell page was
// built around hc's attach stream; the Terminal domain's Conn carries the
// same bytes and size, so this adapter is the whole difference.
type hostShellConn struct {
	host.Conn
	mu   sync.Mutex
	size [2]uint16
	hook func(cols, rows uint16)
}

func newHostShellConn(conn host.Conn, cols, rows int) *hostShellConn {
	return &hostShellConn{
		Conn: conn,
		size: [2]uint16{uint16(cols), uint16(rows)},
	}
}

// Size is the size the host drew its screen at, seeded from the attach's
// request and updated by every frame that carries a size.
func (c *hostShellConn) Size() (uint16, uint16) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size[0], c.size[1]
}

func (c *hostShellConn) noteSize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	c.mu.Lock()
	c.size = [2]uint16{uint16(cols), uint16(rows)}
	c.mu.Unlock()
}

// SetResizeHook is the hc-shaped seam the page shares. A host shell follows
// the size it lays out, so nothing asks for another viewer's resizes.
func (c *hostShellConn) SetResizeHook(fn func(cols, rows uint16)) {
	c.mu.Lock()
	c.hook = fn
	c.mu.Unlock()
}

// Err is the end fact a host Conn reports, in hc's close shape so the page's
// exit text works for both streams.
func (c *hostShellConn) Err() error {
	return remoteTerminalExitError(c.Conn)
}

// newHostTerminal adds one row that follows a paired host's personal shell and
// shows its page. No hc call is made: the host starts the terminal when the
// attach asks for it.
func (a *App) newHostTerminal(option terminalHostOption) {
	item := a.createHostTerminal(option)
	if item == nil {
		return
	}
	a.selectTerminal(item)
}

func (a *App) createHostTerminal(option terminalHostOption) *terminalItem {
	if a.stopping || option.HostID == "" {
		return nil
	}
	name := a.nextTerminalName()
	projectID := ""
	if a.workbenchShell {
		if p, ok := a.selectedProject(); ok {
			projectID = strings.TrimSpace(p.ID)
		}
	}
	item := &terminalItem{name: name, label: name, jijmHost: option.HostID, hostName: option.Label, projectID: projectID}
	a.terminals.items = append(a.terminals.items, item)
	return item
}

// openHostTerminalStream starts the attach for one host-backed row, unless a
// stream is already on its way or the row has a state that waits for a person
// (an exit or a spent retry budget).
func (a *App) openHostTerminalStream(item *terminalItem) {
	if item == nil || a.stopping || item.hostAttaching {
		return
	}
	switch item.phase {
	case shellLive, shellStarting, shellExited, shellFailed:
		return
	}
	a.startHostShell(item, false)
}

// startHostShell attaches one host-backed row's screen. restart forces the
// host to end its current personal terminal and start a fresh one first; the
// attach otherwise adopts a live shell and only starts one when the host has
// none. It runs its work off the UI thread and posts the result back.
func (a *App) startHostShell(item *terminalItem, restart bool) {
	if item == nil || a.stopping || item.hostAttaching {
		return
	}
	link := a.remoteChatLinkForHost(item.jijmHost)
	if link == nil || link.State() != remoteChatOnline {
		a.suspendHostShell(item, errHostShellOffline.Error())
		return
	}
	if link.HelloSeen() {
		// The Terminal tab names the same two host limits before attaching;
		// an old host cannot follow a screen and a build without the
		// Terminal domain never offered one.
		switch caps := link.Caps(); {
		case caps.Outdated():
			item.phase = shellFailed
			item.err = "host 版本过旧，升级后才能使用终端"
			return
		case !caps.Has(host.DomainTerminal):
			item.phase = shellFailed
			item.err = "该主机未提供终端"
			return
		}
	}
	item.gen++
	gen := item.gen
	item.hostAttaching = true
	item.phase = shellStarting
	item.err, item.exitErr = "", nil
	item.hostRetryAt = time.Time{}
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	if item.conn != nil {
		closeTerminalConn(item.conn)
		item.conn = nil
	}
	cols, rows := a.shellSize()
	ctx, cancel := context.WithCancel(context.Background())
	item.cancel = cancel
	newTerm := a.shellNewFunc()
	label := item.hostName
	remoteAddr := item.remoteAddress
	projectID := item.projectID
	go func() {
		if remoteAddr == "" {
			if err := ensureHostShell(ctx, link, restart); err != nil {
				a.shellPost(func() { a.finishHostShellFailed(item, gen, err) })
				return
			}
		}
		rh := host.NewRemoteHost(label, link, link.Caps())
		ref := host.ProjectRef{ProjectID: projectID, TerminalAddress: remoteAddr}
		conn, err := rh.Terminal().Attach(ctx, ref, cols, rows)
		if err != nil {
			a.shellPost(func() {
				if ctx.Err() != nil {
					return
				}
				a.finishHostShellFailed(item, gen, err)
			})
			return
		}
		wrapped := newHostShellConn(conn, cols, rows)
		screen, err := newTerm(wrapped, false)
		if err != nil {
			_ = conn.Close()
			a.shellPost(func() { a.finishHostShellFailed(item, gen, err) })
			return
		}
		// The host draws its screen at its own size; the frames carry it, and
		// the screen takes each one before the bytes that follow.
		if sized, ok := conn.(host.FrameResizer); ok {
			sized.BindFrameSize(func(c, r int) {
				wrapped.noteSize(c, r)
				screen.Resize(c, r)
			})
		}
		if ctx.Err() != nil {
			// The page moved on while the stream was opening: close what was
			// built instead of leaking it.
			_ = screen.Close()
			_ = conn.Close()
			return
		}
		a.shellPost(func() { a.finishHostShell(item, gen, wrapped, screen) })
	}()
}

// ensureHostShell makes the host's personal shell live: it adopts the running
// one, starts a default one on a host that has none, and restarts one that
// ended. restart skips the adoption and always asks for a fresh terminal.
func ensureHostShell(ctx context.Context, link *remoteChatLink, restart bool) error {
	deadline := time.Now().Add(hostShellReadyTimeout)
	var status remote.ShellStatusResult
	if err := link.Call(ctx, "shell.status", map[string]any{}, &status); err != nil {
		return err
	}
	switch {
	case restart, status.State == "exited", status.State == "failed":
		if err := link.Call(ctx, "shell.restart", map[string]any{}, &status); err != nil {
			return err
		}
	case status.State != "connected":
		if err := link.Call(ctx, "shell.start", map[string]any{}, &status); err != nil {
			return err
		}
	}
	for status.State != "connected" {
		if status.State == "exited" || status.State == "failed" {
			return errors.New("host 上的终端已退出")
		}
		if time.Now().After(deadline) {
			return errors.New("等待 host 的终端超时")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(hostShellPollInterval):
		}
		if err := link.Call(ctx, "shell.status", map[string]any{}, &status); err != nil {
			return err
		}
	}
	return nil
}

// finishHostShell installs one attached host screen on its row, or closes it
// when the page moved on.
func (a *App) finishHostShell(item *terminalItem, gen int, conn *hostShellConn, screen terminalScreen) {
	item.hostAttaching = false
	if gen != item.gen || a.stopping {
		_ = screen.Close()
		_ = conn.Close()
		return
	}
	item.retries = 0
	item.hostRetryAt = time.Time{}
	if !a.terminalOnView(item) {
		// The terminal runs on the host whether or not its page is on view.
		// Only the selected row keeps a stream, exactly as hc's rows do.
		_ = screen.Close()
		_ = conn.Close()
		item.phase = shellIdle
		item.err = ""
		return
	}
	a.closeShellMirrors()
	if item.screen != nil {
		_ = item.screen.Close()
	}
	item.conn, item.screen = conn, screen
	a.shell.font = terminalFontState{}
	a.applyTerminalFont(screen, &a.shell.font)
	item.phase = shellLive
	item.err, item.exitErr = "", nil
	item.connectedAt = time.Now()
	a.watchHostShellDone(item, gen)
}

// finishHostShellFailed spends one attach attempt: the next starts after a
// bounded backoff while the host is online, and a spent budget leaves the
// page's retry button.
func (a *App) finishHostShellFailed(item *terminalItem, gen int, err error) {
	if gen != item.gen || a.stopping {
		return
	}
	item.hostAttaching = false
	if err == nil {
		err = errors.New("终端不可用")
	}
	item.err = shellLostMessage(err)
	item.retries++
	if item.retries >= len(shellReconnectDelays) {
		item.phase = shellFailed
		return
	}
	item.phase = shellReconnecting
	item.hostRetryAt = time.Now().Add(hostShellRetryDelay(item.retries))
}

// hostShellRetryDelay is the pause before attempt N+1, from the page's own
// reconnect ladder.
func hostShellRetryDelay(retries int) time.Duration {
	if retries < 1 {
		retries = 1
	}
	if retries >= len(shellReconnectDelays) {
		return shellReconnectDelays[len(shellReconnectDelays)-1]
	}
	return shellReconnectDelays[retries]
}

// watchHostShellDone reports a host screen that ended on its own.
func (a *App) watchHostShellDone(item *terminalItem, gen int) {
	conn := item.conn
	if conn == nil {
		return
	}
	go func() {
		<-conn.Done()
		err := conn.Err()
		a.shellPost(func() { a.finishHostShellExit(item, gen, err) })
	}()
}

// finishHostShellExit records a screen that ended. Its terminal may still be
// alive on the host, so the row keeps the last screen and waits for the link:
// only a failed reconnect proves it gone.
func (a *App) finishHostShellExit(item *terminalItem, gen int, err error) {
	if gen != item.gen || item.phase != shellLive {
		return
	}
	a.suspendHostShell(item, shellLostMessage(err))
}

// suspendHostShell closes one row's stream without touching its host-side
// terminal, keeping the last screen readable while the row waits.
func (a *App) suspendHostShell(item *terminalItem, reason string) {
	if item == nil {
		return
	}
	item.gen++
	item.hostAttaching = false
	item.hostRetryAt = time.Time{}
	item.retries = 0
	if item.cancel != nil {
		item.cancel()
		item.cancel = nil
	}
	if item.conn != nil {
		closeTerminalConn(item.conn)
		item.conn = nil
	}
	item.phase = shellReconnecting
	if strings.TrimSpace(reason) != "" {
		item.err = reason
	}
}

// syncHostTerminals keeps every host-backed row in step with its pairing
// record and live link. It runs on the UI loop from refresh: a lost link
// suspends the stream, a returning one attaches again, and a removed pairing
// is named once.
func (a *App) syncHostTerminals() {
	for _, item := range a.terminals.items {
		if item.jijmHost == "" {
			continue
		}
		var rec remoteHostRecord
		paired := false
		if a.remoteHosts != nil {
			rec, paired = a.remoteHosts.registry.get(item.jijmHost)
		}
		if !paired {
			if item.phase == shellLive || item.phase == shellStarting {
				a.suspendHostShell(item, errHostUnpaired.Error())
			}
			item.phase = shellFailed
			item.err = errHostUnpaired.Error()
			item.hostAttaching = false
			continue
		}
		if item.hostName == "" {
			item.hostName = rec.Name
		}
		link := a.remoteChatLinkForHost(item.jijmHost)
		if link == nil || link.State() != remoteChatOnline {
			if item.phase == shellLive || item.phase == shellStarting {
				a.suspendHostShell(item, errHostShellOffline.Error())
			} else if item.phase == shellReconnecting && item.err == "" {
				item.err = errHostShellOffline.Error()
			}
			continue
		}
		if item.hostAttaching {
			continue
		}
		switch item.phase {
		case shellReconnecting, shellIdle:
			if time.Now().Before(item.hostRetryAt) {
				continue
			}
			if a.terminals.selected == item {
				a.startHostShell(item, false)
			} else if item.phase == shellReconnecting {
				// A row that is not on view has nothing to stream. Its state
				// waits for selection, which attaches it.
				item.phase = shellIdle
				item.err = ""
			}
		case shellFailed:
			// A spent budget waits for the page's retry button.
		}
	}
}

// retryHostShell re-attaches one host row after a failure or a spent budget.
func (a *App) retryHostShell(item *terminalItem) {
	if item == nil || a.stopping || item.hostAttaching {
		return
	}
	item.retries = 0
	item.hostRetryAt = time.Time{}
	item.err = ""
	a.shell.wantFocus = true
	if item.phase == shellLive && item.conn != nil {
		return
	}
	item.phase = shellReconnecting
	a.startHostShell(item, false)
}

// restartHostShell ends the host's personal terminal and starts a fresh one,
// then attaches it, exactly as the page's restart button does for hc.
func (a *App) restartHostShell(item *terminalItem) {
	if item == nil || a.stopping || item.hostAttaching {
		return
	}
	a.selectTerminal(item)
	item.retries = 0
	item.hostRetryAt = time.Time{}
	item.err, item.exitErr = "", nil
	a.startHostShell(item, true)
}

// closeHostTerminal drops one host-backed row. The terminal belongs to the
// host (it keeps running and stays selectable there); only this view ends.
func (a *App) closeHostTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	a.removeTerminalItem(item)
}

// hostShellMachine reports whether one option names a paired host rather than
// an hc machine.
func hostShellMachine(option terminalHostOption) bool { return option.HostID != "" }

// hostOptionLabel names one picker option: this machine, an hc machine, or a
// paired host's name.
func hostOptionLabel(option terminalHostOption) string {
	if option.Label != "" {
		return option.Label
	}
	return option.Name
}
