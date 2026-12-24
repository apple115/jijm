package app

import (
	"context"
	"strings"
	"sync"

	"jijm/internal/core"
	"jijm/internal/remote"

	"jijm/internal/i18n"
)

// The project page's host link. Project management needs the host's own
// filesystem — the path picker's dir.list and the form's path check — but it
// is not a chat: no chat.open is sent, and the connection lasts only while
// the page uses it. A project may also be created before any chat exists,
// which is why the chat-scoped remoteChatLink cannot serve this path.

// projectHostLinkState is one link's visible state on the UI thread.
type projectHostLinkState int

const (
	projectHostLinkIdle projectHostLinkState = iota
	projectHostLinkDialing
	projectHostLinkOnline
	projectHostLinkOffline
)

// projectHostCaller is the one method project management needs from a host
// connection, so a picker test can answer dir.list without a network.
type projectHostCaller interface {
	Call(ctx context.Context, method string, params, result any) error
}

// projectHostLink is the project page's connection to one paired host.
// Dialing runs off the UI thread; the client is stored for background calls
// and closed when the modal, editor or target no longer needs it.
type projectHostLink struct {
	hostID   string
	state    projectHostLinkState
	err      string
	gen      int
	cancel   context.CancelFunc
	clientMu sync.Mutex
	client   core.PairedClient

	// rpc is a test seam. Production leaves it nil and uses the dialed
	// client.
	rpc projectHostCaller
}

func (l *projectHostLink) storedClient() core.PairedClient {
	l.clientMu.Lock()
	defer l.clientMu.Unlock()
	return l.client
}

func (l *projectHostLink) swapClient(c core.PairedClient) core.PairedClient {
	l.clientMu.Lock()
	defer l.clientMu.Unlock()
	old := l.client
	l.client = c
	return old
}

func (l *projectHostLink) storeClient(c core.PairedClient) {
	l.clientMu.Lock()
	l.client = c
	l.clientMu.Unlock()
}

// ensureProjectHostLink connects to hostID unless the link is already that
// host's and has been tried. A failed dial is not retried on every frame;
// retryProjectHostLink is the explicit retry.
func (a *App) ensureProjectHostLink(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		a.closeProjectHostLink()
		return
	}
	l := &a.projectHost
	if l.hostID == hostID && l.state != projectHostLinkIdle {
		return
	}
	a.startProjectHostLink(hostID)
}

// retryProjectHostLink dials hostID again, replacing a failed link.
func (a *App) retryProjectHostLink(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return
	}
	if a.projectHost.hostID == hostID && a.projectHost.state == projectHostLinkOnline {
		return
	}
	a.startProjectHostLink(hostID)
}

// startProjectHostLink closes the previous link and dials hostID through the
// host manager's configured dial, so project management connects exactly the
// way the sync worker and the chat link do.
func (a *App) startProjectHostLink(hostID string) {
	a.closeProjectHostLink()
	l := &a.projectHost
	l.hostID = hostID
	l.state = projectHostLinkDialing
	l.gen++

	mgr := a.remoteHosts
	if mgr == nil {
		l.state, l.err = projectHostLinkOffline, "host 未配对"
		return
	}
	record, ok := mgr.registry.get(hostID)
	if !ok {
		l.state, l.err = projectHostLinkOffline, "host 未配对"
		return
	}
	clientCfg, err := remoteClientConfig(record, mgr.Config().DialTimeout)
	if err != nil {
		l.state, l.err = projectHostLinkOffline, err.Error()
		return
	}

	parent := a.runCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	l.cancel = cancel
	gen := l.gen
	dial := mgr.Config().Dial
	go func() {
		client, dialErr := dial(ctx, clientCfg)
		a.submit(func() {
			cur := &a.projectHost
			if cur.gen != gen || cur.hostID != hostID {
				// Another host took the link while this dial ran.
				if client != nil {
					_ = client.Close()
				}
				return
			}
			cur.cancel = nil
			if dialErr != nil {
				cur.state, cur.err = projectHostLinkOffline, dialErr.Error()
				return
			}
			cur.storeClient(client)
			cur.state, cur.err = projectHostLinkOnline, ""
			a.projectHostBecameOnline(hostID)
		})
	}()
}

// closeProjectHostLink drops the connection. The client closes off the UI
// thread; a dial still running is canceled and closes what it got.
func (a *App) closeProjectHostLink() {
	l := &a.projectHost
	cancel := l.cancel
	client := l.swapClient(nil)
	*l = projectHostLink{}
	if cancel != nil {
		cancel()
	}
	if client != nil {
		go func() { _ = client.Close() }()
	}
}

// releaseProjectHostLinkIfUnused closes the link once no open project
// surface still names its host.
func (a *App) releaseProjectHostLinkIfUnused() {
	l := &a.projectHost
	if l.hostID == "" {
		return
	}
	if a.projectPathEdit.open &&
		a.remoteProjectHostID(a.projectPathEdit.machine, a.projectPathEdit.hostID) == l.hostID {
		return
	}
	if a.pathPicker.open && a.pathPicker.hostID == l.hostID {
		return
	}
	if a.projectSettingsOpen() && a.projectCreating &&
		a.remoteProjectHostID(a.projectForm.Machine, a.projectForm.HostID) == l.hostID {
		return
	}
	a.closeProjectHostLink()
}

// projectHostCallerFor returns the host connection project management may
// use for hostID, or nil when the link is not that host's or not online.
func (a *App) projectHostCallerFor(hostID string) projectHostCaller {
	l := &a.projectHost
	if l.hostID != strings.TrimSpace(hostID) {
		return nil
	}
	if l.rpc != nil {
		return l.rpc
	}
	if l.state != projectHostLinkOnline {
		return nil
	}
	if client := l.storedClient(); client != nil {
		return client
	}
	return nil
}

// projectHostActionReason says why project management cannot use hostID
// right now, or "" when it can. The copy is the modal's own, never a
// fallback to hc.
func (a *App) projectHostActionReason(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return ""
	}
	if _, ok := a.remoteHostStateFor(hostID); !ok {
		return "host 未配对"
	}
	l := &a.projectHost
	if l.hostID == hostID && l.state == projectHostLinkOnline && a.projectHostCallerFor(hostID) != nil {
		return ""
	}
	if l.hostID == hostID && l.state == projectHostLinkDialing {
		return i18n.T("Connecting to host", "正在连接 host")
	}
	if l.hostID == hostID && l.state == projectHostLinkOffline {
		if err := strings.TrimSpace(l.err); err != "" {
			return i18n.T("Host offline: ", "host 离线：") + err
		}
	}
	return i18n.T("Host offline", "host 离线")
}

// remoteHostStateFor is one paired host's state, if hosts.json has it.
func (a *App) remoteHostStateFor(hostID string) (RemoteHostState, bool) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return RemoteHostState{}, false
	}
	for _, state := range a.remoteHostStates() {
		if state.HostID == hostID {
			return state, true
		}
	}
	return RemoteHostState{}, false
}

// projectHostBecameOnline reloads whatever was waiting on the new
// connection: an open picker with no listing yet, or a failed one.
func (a *App) projectHostBecameOnline(hostID string) {
	p := &a.pathPicker
	if p.open && p.hostID == hostID && (p.loading || p.err != "") {
		a.retryPathPicker()
	}
}

// validateProjectPathOnHost proves path is a readable directory on the host.
// dir.list is the check: it only succeeds when the directory can be opened,
// and it answers the host's own error otherwise.
func validateProjectPathOnHost(ctx context.Context, caller projectHostCaller, path string) error {
	var res remote.DirListResult
	if err := caller.Call(ctx, "dir.list", map[string]any{"path": path}, &res); err != nil {
		return err
	}
	return nil
}
