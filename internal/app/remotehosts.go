package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/localstore"
	"jijm/internal/model"
	"jijm/internal/remote"
)

// init wires the concrete sync-store factory into hostcore, whose
// paired-host sync needs localstore-backed stores. The desktop app
// is a composition root for that package.
func init() {
	hostcore.SetSyncStoreFactory(syncStoreFactoryAdapter{})
	hostcore.SetTransportFactory(transportFactoryAdapter{})
	hostcore.SetServerFactory(serverFactoryAdapter{})
}

// syncStoreFactoryAdapter is the production core.SyncStoreFactory
// over the internal/localstore constructors.
type syncStoreFactoryAdapter struct{}

func (syncStoreFactoryAdapter) NewSyncStore(docs core.DocService, boundOnly bool) core.SyncStore {
	return localstore.NewSyncStore(docs.(*localstore.Service), boundOnly)
}

func (syncStoreFactoryAdapter) NewClientSyncStore(docs core.DocService, hostID string, beginApply, endApply func()) core.SyncStore {
	return localstore.NewClientSyncStore(docs.(*localstore.Service), hostID, beginApply, endApply)
}

type remoteHostRecord = hostcore.HostRecord
type RemoteHostState = hostcore.PairedHostState
type remoteHostManagerConfig = hostcore.PairedHostManagerConfig

// remoteHostRegistry is the desktop's compatibility view of the shared
// hosts.json registry. It owns no state: every call reaches the manager's
// registry.
type remoteHostRegistry struct {
	inner *hostcore.HostRegistry
}

func newRemoteHostRegistry(path string) *remoteHostRegistry {
	return &remoteHostRegistry{inner: hostcore.NewHostRegistry(path)}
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
// paired-host manager and the live chat links.
type remoteHostManager struct {
	*hostcore.PairedHostManager
	registry  *remoteHostRegistry
	cfg       remoteHostManagerConfig
	cacheOnly bool

	tunnelMu sync.Mutex
	tunnels  map[string]remote.Transport
}

func newRemoteHostManager(reg *remoteHostRegistry, svc *localstore.Service, cfg remoteHostManagerConfig) *remoteHostManager {
	if reg == nil {
		reg = newRemoteHostRegistry("")
	}
	m := &remoteHostManager{registry: reg, cfg: cfg}
	if svc != nil {
		m.PairedHostManager = hostcore.NewPairedHostManager(reg.inner, svc, cfg)
		return m
	}
	m.cacheOnly = true
	m.tunnels = make(map[string]remote.Transport)
	if m.cfg.Dial == nil {
		m.cfg.Dial = transportFactoryAdapter{}.Dial
	}
	if m.cfg.InitialBackoff <= 0 {
		m.cfg.InitialBackoff = time.Second
	}
	if m.cfg.MaxBackoff <= 0 {
		m.cfg.MaxBackoff = 30 * time.Second
	}
	if m.cfg.ReconcileEvery <= 0 {
		m.cfg.ReconcileEvery = 30 * time.Second
	}
	if m.cfg.TriggerDelay <= 0 {
		m.cfg.TriggerDelay = 250 * time.Millisecond
	}
	if m.cfg.DialTimeout <= 0 {
		m.cfg.DialTimeout = 5 * time.Second
	}
	if m.cfg.Now == nil {
		m.cfg.Now = time.Now
	}
	if m.cfg.Notice == nil {
		m.cfg.Notice = func(string, bool) {}
	}
	return m
}

func (m *remoteHostManager) Config() remoteHostManagerConfig {
	if m.PairedHostManager != nil {
		return m.PairedHostManager.Config()
	}
	return m.cfg
}

func (m *remoteHostManager) start(ctx context.Context) error {
	if m.PairedHostManager != nil {
		return m.Start(ctx)
	}
	if err := m.registry.load(); err != nil {
		m.cfg.Notice("远端 host 列表损坏，已跳过："+err.Error(), true)
		return err
	}
	return nil
}

func (m *remoteHostManager) stop() {
	if m.PairedHostManager != nil {
		m.Stop()
		return
	}
	m.tunnelMu.Lock()
	for id, transport := range m.tunnels {
		_ = transport.Close()
		delete(m.tunnels, id)
	}
	m.tunnelMu.Unlock()
}

func (m *remoteHostManager) states() []RemoteHostState {
	if m.PairedHostManager != nil {
		return m.States()
	}
	records := m.registry.list()
	states := make([]RemoteHostState, 0, len(records))
	for _, rec := range records {
		state := RemoteHostState{
			HostID: rec.HostID, Name: rec.Name, Kind: rec.Kind,
			Addrs: append([]string(nil), rec.Addrs...), WorkspaceID: rec.WorkspaceID,
			Local: rec.Local, Socket: rec.Socket,
		}
		if rec.PairedAtMS > 0 {
			state.PairedAt = time.UnixMilli(rec.PairedAtMS)
		}
		if rec.LastSeenMS > 0 {
			state.LastSeen = time.UnixMilli(rec.LastSeenMS)
		}
		states = append(states, state)
	}
	sort.Slice(states, func(i, j int) bool {
		if states[i].Name != states[j].Name {
			return states[i].Name < states[j].Name
		}
		return states[i].HostID < states[j].HostID
	})
	return states
}

func (m *remoteHostManager) stateFor(hostID string) RemoteHostState {
	for _, state := range m.states() {
		if state.HostID == hostID {
			return state
		}
	}
	return RemoteHostState{HostID: hostID}
}

func (m *remoteHostManager) addHost(uri string) (remoteHostRecord, error) {
	if m.PairedHostManager != nil {
		return m.AddHost(uri)
	}
	rec, err := hostcore.HostRecordFromURI(uri, time.Now())
	if err != nil {
		return remoteHostRecord{}, err
	}
	if current, ok := m.registry.get(rec.HostID); ok && current.Local {
		return remoteHostRecord{}, errors.New("本机 host 已通过本地连接接入")
	}
	if err := m.registry.upsert(rec); err != nil {
		return rec, err
	}
	return rec, nil
}

func (m *remoteHostManager) addLocalHost(rec remoteHostRecord) error {
	if m.PairedHostManager != nil {
		return m.AddLocalHost(rec)
	}
	return m.registry.upsert(rec)
}

func (m *remoteHostManager) removeHost(hostID string) error {
	if m.PairedHostManager != nil {
		return m.RemoveHost(hostID)
	}
	if current, ok := m.registry.get(hostID); ok && current.Local {
		return errors.New("本机 host 由桌面应用自动连接")
	}
	return m.registry.remove(hostID)
}

func (m *remoteHostManager) syncNow(hostID string) error {
	if m.PairedHostManager != nil {
		return m.SyncNow(hostID)
	}
	if _, ok := m.registry.get(hostID); !ok {
		return fmt.Errorf("app: unknown remote host %q", hostID)
	}
	return nil
}

func (m *remoteHostManager) hostTransport(ctx context.Context, hostID string) (remote.Transport, bool, error) {
	if m.PairedHostManager != nil {
		return m.HostTransport(ctx, hostID)
	}
	rec, ok := m.registry.get(hostID)
	if !ok {
		return nil, false, nil
	}
	return m.tunnelTransport(rec), true, nil
}

func (m *remoteHostManager) openTunnel(ctx context.Context, hostID, host string, port int) (remote.StreamConn, error) {
	if m.PairedHostManager != nil {
		return m.OpenTunnel(ctx, hostID, host, port)
	}
	rec, ok := m.registry.get(hostID)
	if !ok {
		return nil, fmt.Errorf("app: unknown remote host %q", hostID)
	}
	cfg, err := remoteDialConfig(rec, m.cfg.DialTimeout)
	if err != nil {
		return nil, err
	}
	transport := m.tunnelTransport(rec)
	if opener, ok := transport.(remote.TunnelOpener); ok {
		stream, err := opener.OpenTunnel(ctx, cfg, host, port)
		if !errors.Is(err, remote.ErrTunnelNeedsDirect) {
			return stream, err
		}
	}
	direct := m.directTunnelTransport(rec.HostID)
	opener, ok := direct.(remote.TunnelOpener)
	if !ok {
		return nil, fmt.Errorf("app: host %q does not support tunnels", hostID)
	}
	return opener.OpenTunnel(ctx, cfg, host, port)
}

func (m *remoteHostManager) tunnelTransport(rec remoteHostRecord) remote.Transport {
	m.tunnelMu.Lock()
	defer m.tunnelMu.Unlock()
	if m.tunnels == nil {
		m.tunnels = make(map[string]remote.Transport)
	}
	if transport := m.tunnels[rec.HostID]; transport != nil {
		return transport
	}
	var transport remote.Transport
	switch {
	case rec.Local:
		transport = remote.NewLocalTransport(rec.Socket)
	case rec.RelayURL != "" && rec.Room != "":
		if relay, ok := remoteRelayConfig(rec, m.cfg.DialTimeout); ok {
			transport = remote.NewRelayTransport(relay, remote.Dial)
		}
	}
	if transport == nil {
		transport = remote.NewDirectTransport()
	}
	m.tunnels[rec.HostID] = transport
	return transport
}

func (m *remoteHostManager) directTunnelTransport(hostID string) remote.Transport {
	m.tunnelMu.Lock()
	defer m.tunnelMu.Unlock()
	if m.tunnels == nil {
		m.tunnels = make(map[string]remote.Transport)
	}
	key := "tunnel:" + hostID
	if transport := m.tunnels[key]; transport != nil {
		return transport
	}
	transport := remote.NewDirectTransport()
	m.tunnels[key] = transport
	return transport
}

// hostTunnelDirect reports whether a host can be reached without the relay.
// A client-side preview mirror only works on such a host.
func (m *remoteHostManager) hostTunnelDirect(hostID string) bool {
	if m.PairedHostManager != nil {
		return m.HostTunnelDirect(hostID)
	}
	rec, ok := m.registry.get(hostID)
	return ok && len(rec.Addrs) > 0
}

func (m *remoteHostManager) transportFor(hostID string) remote.Transport {
	if m.PairedHostManager != nil {
		return m.TransportFor(hostID)
	}
	return nil
}

func (m *remoteHostManager) documentChanged(docID string) {
	if m.PairedHostManager != nil {
		m.DocumentChanged(docID)
	}
}

func (m *remoteHostManager) beginApply() {
	if m.PairedHostManager != nil {
		m.BeginApply()
	}
}

func (m *remoteHostManager) endApply() {
	if m.PairedHostManager != nil {
		m.EndApply()
	}
}

func remoteClientConfig(record remoteHostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return hostcore.ClientConfig(record, dialTimeout)
}
func remoteRelayConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.RelayClientConfig, bool) {
	spec, ok := hostcore.RelayIPCConfig(record, dialTimeout)
	if !ok {
		return remote.RelayClientConfig{}, false
	}
	return pairedHostDial(spec).RelayConfig()
}

func pairedHostDial(spec core.DialSpec) remote.PairedHostDial {
	return remote.PairedHostDial{
		Local:           spec.Local,
		Socket:          spec.Socket,
		Addrs:           spec.Addrs,
		CertFingerprint: spec.CertFingerprint,
		DeviceID:        spec.DeviceID,
		DeviceName:      spec.DeviceName,
		PSK:             spec.PSK,
		Link:            spec.Link,
		RelayURL:        spec.RelayURL,
		Room:            spec.Room,
		DialTimeout:     spec.DialTimeout,
	}
}
func remoteDialConfig(record remoteHostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return hostcore.DialConfig(record, dialTimeout)
}
func nextRemoteHostBackoff(current, max time.Duration) time.Duration {
	return hostcore.NextBackoff(current, max)
}
func isProductionDial(fn func(context.Context, core.ClientConfig) (core.PairedClient, error)) bool {
	return hostcore.IsProductionDial(fn)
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
func remoteHostsPath() string { return hostcore.HostsPath() }

// startRemoteHosts opens the registry and starts the managers after the
// document layer is open. Without local documents there is nothing to sync
// and no manager is created.
func (a *App) startRemoteHosts() {
	if a.localDocs == nil || a.remoteHosts != nil {
		return
	}
	reg := newRemoteHostRegistry(remoteHostsPath())
	if a.localHostEndpoint != nil {
		if err := reg.upsert(localHostRecord(*a.localHostEndpoint, a.localDocs.DeviceID())); err != nil {
			a.notify("登记本机 host 失败："+err.Error(), true)
		}
	}
	// The phone holds its own document library, so in mobile mode the
	// manager gets the real service and every paired host runs a sync
	// session against it (spec 2026-12-24 §7, step 2). The desktop stays
	// cacheOnly with a nil service: its manager manages connections and
	// chat links only, and switching the desktop to its local document
	// channel is a separate step.
	var svc *localstore.Service
	if a.mobileMode {
		svc = a.localStore()
	}
	mgr := newRemoteHostManager(reg, svc, remoteHostManagerConfig{
		Notice: func(text string, isErr bool) {
			a.submit(func() { a.notify(text, isErr) })
		},
	})
	// A corrupt file has already produced its one notice; the manager stays
	// usable so a new pairing can replace it.
	_ = mgr.start(a.runCtx)
	a.remoteHosts = mgr
	a.installRemoteHostsDocHook()
	if !a.mobileMode && a.localHostEndpoint == nil && a.runCtx != nil {
		go a.watchLocalHost(a.runCtx, mgr)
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

// installRemoteHostsDocHook chains the manager after the app's projection
// refresh. The document service holds one callback and both consumers need
// every write: the app to refresh open views, the manager to push local
// changes to remote hosts. The desktop's cacheOnly manager has no document
// session to push to, so its hook stays exactly the view refresh.
func (a *App) installRemoteHostsDocHook() {
	svc := a.localDocs
	if svc == nil || a.remoteHosts == nil {
		return
	}
	if a.remoteHosts.PairedHostManager != nil {
		svc.SetDocumentChangeHook(func(docID string) {
			a.onLocalDocumentChanged(docID)
			a.remoteHosts.documentChanged(docID)
		})
		return
	}
	svc.SetDocumentChangeHook(a.onLocalDocumentChanged)
}

// transportFactoryAdapter is the production hostcore transport
// factory over the internal/remote transports.
type transportFactoryAdapter struct{}

func (transportFactoryAdapter) Dial(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return remote.Dial(ctx, cfg)
}

func (transportFactoryAdapter) ClientConfigFor(spec core.DialSpec) core.ClientConfig {
	return pairedHostDial(spec).ClientConfig()
}

func (transportFactoryAdapter) DialConfigFor(spec core.DialSpec) core.ClientConfig {
	return pairedHostDial(spec).DialConfig()
}

func (transportFactoryAdapter) NewLocalTransport(socket string) core.Transport {
	return remote.NewLocalTransport(socket)
}

func (transportFactoryAdapter) RelayDialer(base core.Dialer, spec core.DialSpec) (core.Dialer, bool) {
	relay, ok := pairedHostDial(spec).RelayConfig()
	if !ok {
		return nil, false
	}
	return remote.RelayFallbackDialer(base, relay), true
}

func (transportFactoryAdapter) NewDirectTransport() core.Transport {
	return remote.NewDirectTransport()
}

func pairedHostDialUnused(spec core.DialSpec) remote.PairedHostDial {
	return remote.PairedHostDial{
		Local:           spec.Local,
		Socket:          spec.Socket,
		Addrs:           spec.Addrs,
		CertFingerprint: spec.CertFingerprint,
		DeviceID:        spec.DeviceID,
		DeviceName:      spec.DeviceName,
		PSK:             spec.PSK,
		Link:            spec.Link,
		RelayURL:        spec.RelayURL,
		Room:            spec.Room,
		DialTimeout:     spec.DialTimeout,
	}
}

// serverFactoryAdapter is the production hostcore server factory
// over the internal/remote servers.
type serverFactoryAdapter struct{}

func (serverFactoryAdapter) NewServer(cfg core.RemoteConfig, backend core.Backend, post func(func()), sshLogs model.SSHLogsPort) hostcore.Server {
	return remote.New(cfg, backend, post).WithSSHLogs(sshLogs)
}

func (serverFactoryAdapter) NewRelay(cfg core.RelayConfig, logf func(string, ...any)) hostcore.Relay {
	return remote.NewRelay(cfg, logf)
}
