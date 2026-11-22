package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// hostTerminalConnector is internal/host's window onto this app's terminals: it
// names the screen an attachment follows and opens the hc attach stream the
// local terminal panels have always used. It lives here, not in internal/host,
// because only the app knows how a personal terminal is started and how its hc
// client is reached.

// shellAddressPoll is how often an attachment asks the UI thread whether the
// personal terminal has an address yet. It starts in the background, so the
// wait is bounded by the caller's context, not by a fixed timeout.
const shellAddressPoll = 10 * time.Millisecond

type hostTerminalConnector struct {
	app *App
}

// TerminalAddress resolves the screen one attachment follows. An empty RunID
// is the personal terminal on view in the sidebar: it is started when the list
// has none, and the attachment follows that row's address.
func (c hostTerminalConnector) TerminalAddress(ctx context.Context, target host.ProjectRef) (string, error) {
	if c.app == nil {
		return "", host.ErrNotReady
	}
	if addr := strings.TrimSpace(target.TerminalAddress); addr != "" {
		return addr, nil
	}
	if strings.HasPrefix(target.RunID, host.ProjectTerminalAddressPrefix) {
		if addr := strings.TrimSpace(strings.TrimPrefix(target.RunID, host.ProjectTerminalAddressPrefix)); addr != "" {
			return addr, nil
		}
	}
	if target.RunID != "" {
		return c.app.runTerminalAddress(ctx, target.RunID)
	}
	return c.app.shellTerminalAddress(ctx)
}

// AttachTerminal opens one hc attach stream at address. The stream is the same
// one the local terminal panels drive, so a Conn from this host and a Conn from
// a paired host behave alike.
func (c hostTerminalConnector) AttachTerminal(ctx context.Context, _ string, address string, cols, rows int) (host.Conn, error) {
	a := c.app
	if a == nil {
		return nil, host.ErrNotReady
	}
	if address == "" {
		return nil, host.ErrTerminalUnavailable
	}
	attach := a.terminalAttachFunc()
	conn, err := attach(ctx, address, hc.AttachOptions{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, host.ErrTerminalUnavailable
	}
	return conn, nil
}

// runTerminalAddress is one run's hc terminal address, resolved on the UI
// thread because the run list belongs to it.
func (a *App) runTerminalAddress(ctx context.Context, runID string) (string, error) {
	type answer struct{ address string }
	ch := make(chan answer, 1)
	a.submit(func() {
		r, ok := a.runByID(runID)
		if !ok || r.Terminal == "" {
			ch <- answer{}
			return
		}
		ch <- answer{address: r.Terminal}
	})
	select {
	case got := <-ch:
		if got.address == "" {
			return "", fmt.Errorf("%w: run %s has no terminal", host.ErrTerminalUnavailable, runID)
		}
		return got.address, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// shellTerminalAddress starts (or adopts) the personal terminal a phone
// attaches to and waits for its hc address. A terminal that failed or exited
// is reported instead of waited on: the attachment has no screen to follow.
func (a *App) shellTerminalAddress(ctx context.Context) (string, error) {
	ticker := time.NewTicker(shellAddressPoll)
	defer ticker.Stop()
	for {
		type answer struct {
			address string
			reason  string
			ready   bool
		}
		ch := make(chan answer, 1)
		a.submit(func() {
			item := a.terminals.selected
			switch {
			case item == nil:
				// The phone's attachment is the same request as opening a
				// terminal: start the default one and attach to it.
				if a.stopping || a.hcReconnecting || a.shellClient() == nil {
					ch <- answer{reason: errTerminalNoHC.Error(), ready: true}
					return
				}
				on, _ := a.terminalDefaultTarget()
				a.newTerminal(on)
				item = a.terminals.selected
			case item.phase == shellFailed:
				ch <- answer{reason: item.err, ready: true}
				return
			case item.phase == shellExited:
				ch <- answer{reason: a.shellConnectionStatus(), ready: true}
				return
			}
			if item != nil && item.phase == shellLive && item.address != "" {
				ch <- answer{address: item.address, ready: true}
				return
			}
			ch <- answer{}
		})
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case got := <-ch:
			switch {
			case got.address != "":
				return got.address, nil
			case got.ready && got.reason != "":
				return "", fmt.Errorf("%w: %s", host.ErrTerminalUnavailable, got.reason)
			case got.ready:
				return "", host.ErrTerminalUnavailable
			}
		case <-ticker.C:
		}
	}
}

// localTerminalHost is this machine's terminal host: the same hc attach path
// the local panels drive.
func (a *App) localTerminalHost() *host.LocalHost {
	return host.NewLocalHost("local", nil, nil, host.Caps{}).
		WithTerminal(hostTerminalConnector{app: a}).
		WithProjectTerminals(hostProjectTerminalsBackend{app: a})
}

// remoteTerminalHost is one live link's host for terminal attachments: the
// Terminal tab attaches a run's screen through it.
func (a *App) remoteTerminalHost(l *remoteChatLink) host.Host {
	return host.NewRemoteHost(a.remoteChatHostLabel(a.active()), l, l.Caps())
}
