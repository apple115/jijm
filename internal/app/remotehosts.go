package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type remoteHostRecord = mobilehost.HostRecord
type RemoteHostState = mobilehost.PairedHostState
type remoteHostManagerConfig = mobilehost.PairedHostManagerConfig

// remoteHostRegistry is the desktop's compatibility view of the shared
// hosts.json registry. It owns no state: every call reaches the manager's
// registry.
type remoteHostRegistry struct {
	inner *mobilehost.HostRegistry
}

func newRemoteHostRegistry(path string) *remoteHostRegistry {
	return &remoteHostRegistry{inner: mobilehost.NewHostRegistry(path)}
}

func (r *remoteHostRegistry) load() error                                { return r.inner.Load() }
func (r *remoteHostRegistry) list() []remoteHostRecord                   { return r.inner.List() }
func (r *remoteHostRegistry) get(hostID string) (remoteHostRecord, bool) { return r.inner.Get(hostID) }
func (r *remoteHostRegistry) upsert(rec remoteHostRecord) error          { return r.inner.Upsert(rec) }
func (r *remoteHostRegistry) remove(hostID string) error                 { return r.inner.Remove(hostID) }
func (r *remoteHostRegistry) touch(hostID string, atMS int64) error {
	return r.inner.Touch(hostID, atMS)
}

// remoteHostManager is the App's thin lifecycle facade over the shared
// paired-host manager. The worker, registry and sync state live in
// internal/mobilehost.
type remoteHostManager struct {
	*mobilehost.PairedHostManager
	registry *remoteHostRegistry
}

func newRemoteHostManager(reg *remoteHostRegistry, svc *localDocsService, cfg remoteHostManagerConfig) *remoteHostManager {
	if reg == nil {
		reg = newRemoteHostRegistry("")
	}
	return &remoteHostManager{
		PairedHostManager: mobilehost.NewPairedHostManager(reg.inner, svc, cfg),
		registry:          reg,
	}
}

func (m *remoteHostManager) start(ctx context.Context) error              { return m.Start(ctx) }
func (m *remoteHostManager) stop()                                        { m.Stop() }
func (m *remoteHostManager) states() []RemoteHostState                    { return m.States() }
func (m *remoteHostManager) stateFor(hostID string) RemoteHostState       { return m.StateFor(hostID) }
func (m *remoteHostManager) addHost(uri string) (remoteHostRecord, error) { return m.AddHost(uri) }
func (m *remoteHostManager) removeHost(hostID string) error               { return m.RemoveHost(hostID) }
func (m *remoteHostManager) syncNow(hostID string) error                  { return m.SyncNow(hostID) }
func (m *remoteHostManager) hostTransport(ctx context.Context, hostID string) (remote.Transport, bool, error) {
	return m.HostTransport(ctx, hostID)
}
func (m *remoteHostManager) openTunnel(ctx context.Context, hostID, host string, port int) (remote.StreamConn, error) {
	return m.OpenTunnel(ctx, hostID, host, port)
}
func (m *remoteHostManager) transportFor(hostID string) remote.Transport {
	return m.TransportFor(hostID)
}
func (m *remoteHostManager) documentChanged(docID string) { m.DocumentChanged(docID) }
func (m *remoteHostManager) beginApply()                  { m.BeginApply() }
func (m *remoteHostManager) endApply()                    { m.EndApply() }

func remoteClientConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	return mobilehost.ClientConfig(record, dialTimeout)
}
func remoteRelayConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.RelayClientConfig, bool) {
	return mobilehost.RelayIPCConfig(record, dialTimeout)
}
func remoteDialConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	return mobilehost.DialConfig(record, dialTimeout)
}
func nextRemoteHostBackoff(current, max time.Duration) time.Duration {
	return mobilehost.NextBackoff(current, max)
}
func isProductionDial(fn func(context.Context, remote.ClientConfig) (*remote.Client, error)) bool {
	return mobilehost.IsProductionDial(fn)
}

// The App surface for the settings UI. Each call runs on the app state loop,
// like MobileState, so it sees the manager and the document service at one
// consistent point.

var errRemoteHostsUnavailable = errors.New("远端 host 管理不可用：本地文档没有打开")

// RemoteHosts lists every paired host and its live state.
func (a *App) RemoteHosts() []RemoteHostState {
	var states []RemoteHostState
	a.onStateLoop(func() {
		if a.remoteHosts != nil {
			states = a.remoteHosts.states()
		}
	})
	return states
}

// AddRemoteHost pairs one host from its jijm://pair link.
func (a *App) AddRemoteHost(uri string) (RemoteHostState, error) {
	var state RemoteHostState
	var err error
	a.onStateLoop(func() {
		if a.remoteHosts == nil {
			err = errRemoteHostsUnavailable
			return
		}
		rec, addErr := a.remoteHosts.addHost(uri)
		if addErr != nil {
			err = addErr
			return
		}
		state = a.remoteHosts.stateFor(rec.HostID)
		// Re-pairing replaces the secret, so a link dialed with the old one
		// must not survive. The active chat may already be bound to this
		// host: sync dials the fresh record and watches its chat.
		a.closeRemoteChatLink(rec.HostID)
		a.syncRemoteChatLink()
	})
	return state, err
}

// RemoveRemoteHost forgets one host and closes its session.
func (a *App) RemoveRemoteHost(hostID string) error {
	var err error
	a.onStateLoop(func() {
		if a.remoteHosts == nil {
			err = errRemoteHostsUnavailable
			return
		}
		err = a.remoteHosts.removeHost(hostID)
		if err == nil {
			// A lost record closes and forgets that host's link.
			a.syncRemoteChatLink()
		}
	})
	return err
}

// RemoteHostSyncNow runs a session with one host immediately instead of
// waiting for the 30 s reconcile.
func (a *App) RemoteHostSyncNow(hostID string) error {
	var err error
	a.onStateLoop(func() {
		if a.remoteHosts == nil {
			err = errRemoteHostsUnavailable
			return
		}
		err = a.remoteHosts.syncNow(hostID)
	})
	return err
}

// remoteHostsPath returns hosts.json's location: an explicit JIJM_HOSTS,
// else next to mobile.json in the config directory.
func remoteHostsPath() string { return mobilehost.HostsPath() }

// startRemoteHosts opens the registry and starts the managers after the
// document layer is open. Without local documents there is nothing to sync
// and no manager is created.
func (a *App) startRemoteHosts() {
	if a.localDocs == nil || a.remoteHosts != nil {
		return
	}
	reg := newRemoteHostRegistry(remoteHostsPath())
	if a.guiClient && a.localHostEndpoint != nil {
		if err := reg.upsert(localHostRecord(*a.localHostEndpoint, a.localDocs.DeviceID())); err != nil {
			a.notify("登记本机 host 失败："+err.Error(), true)
		}
	}
	mgr := newRemoteHostManager(reg, a.localDocs, remoteHostManagerConfig{
		Notice: func(text string, isErr bool) {
			a.submit(func() { a.notify(text, isErr) })
		},
		Applied: func() {
			a.submit(func() {
				if a.stopping || !a.guiClient {
					return
				}
				// The replica may have read jijm.projects before the first
				// session imported the host's rows. Reload both projections
				// so the whiteboard opens on a real project without a restart.
				a.reloadProjects()
				a.refreshChats()
				a.refresh()
			})
		},
	})
	// A corrupt file has already produced its one notice; the manager stays
	// usable so a new pairing can replace it.
	_ = mgr.start(a.runCtx)
	a.remoteHosts = mgr
	a.installRemoteHostsDocHook()
	if a.guiClient && a.localHostEndpoint == nil && a.runCtx != nil {
		go a.watchLocalHost(a.runCtx, a.localDocs, mgr)
	}
	// A restored active chat bound to a paired host opens its live link
	// now, without waiting for the person to switch away and back.
	a.syncRemoteChatLink()
}

// stopRemoteHosts ends every client session before the documents close.
func (a *App) stopRemoteHosts() {
	if a.remoteHosts == nil {
		return
	}
	a.remoteHosts.stop()
	a.remoteHosts = nil
}

// installRemoteHostsDocHook chains the manager after the executor's scan
// hook. The document service holds one callback and both consumers need every
// write: the executor to run local chats, the manager to push local changes
// to remote hosts.
func (a *App) installRemoteHostsDocHook() {
	svc, mgr := a.localDocs, a.remoteHosts
	if svc == nil || mgr == nil {
		return
	}
	svc.SetDocumentChangeHook(func(docID string) {
		a.onLocalDocumentChanged(docID)
		mgr.documentChanged(docID)
	})
}
