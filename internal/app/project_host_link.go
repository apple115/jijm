package app

import (
	"context"
	"strings"
	"sync"

	"jijm/internal/core"
	"jijm/internal/remote"

	"jijm/internal/i18n"
)

type projectHostLinkState int

const (
	projectHostLinkIdle projectHostLinkState = iota
	projectHostLinkDialing
	projectHostLinkOnline
	projectHostLinkOffline
)

type projectHostCaller interface {
	Call(ctx context.Context, method string, params, result any) error
}

type projectHostLink struct {
	hostID   string
	state    projectHostLinkState
	err      string
	gen      int
	cancel   context.CancelFunc
	clientMu sync.Mutex
	client   core.PairedClient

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
		return i18n.T("Connecting…", "连接中…")
	}
	if l.hostID == hostID && l.state == projectHostLinkOffline {
		if err := strings.TrimSpace(l.err); err != "" {
			return i18n.T("Host offline: ", "主机离线：") + err
		}
	}
	return i18n.T("Host offline", "主机离线")
}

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

func (a *App) projectHostBecameOnline(hostID string) {
	p := &a.pathPicker
	if p.open && p.hostID == hostID && (p.loading || p.err != "") {
		a.retryPathPicker()
	}
}

func validateProjectPathOnHost(ctx context.Context, caller projectHostCaller, env, path string) error {
	var res remote.DirListResult
	params := map[string]any{"path": path}
	if env = strings.TrimSpace(env); env != "" {
		params["env"] = env
	}
	if err := caller.Call(ctx, "dir.list", params, &res); err != nil {
		return err
	}
	return nil
}
