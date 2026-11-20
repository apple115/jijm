package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/fsutil"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

// remoteHostsVersion is the hosts.json schema version. A file with another
// version is refused rather than guessed at.
const remoteHostsVersion = 1

// remoteHostsFile is the on-disk shape: a version and the paired hosts.
// hosts.json sits beside mobile.json in the config directory and is 0600
// because every record carries a pairing secret.
type remoteHostsFile struct {
	Version int                `json:"version"`
	Hosts   []remoteHostRecord `json:"hosts"`
}

// remoteHostRecord is one remote jijm host this desktop holds as a client.
//
// HostID is the host's stable document id; DeviceID is the identity the host
// assigned this client at pairing time, and it is required to dial: the host
// authenticates the PSK against that device record. PSK is raw base64url,
// matching the pairing link and remote.Device. RelayURL and Room name the
// relay fallback: direct addresses are always tried first, and only then does
// the client dial the relay's device socket.
type remoteHostRecord struct {
	HostID          string   `json:"host_id"`
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	Addrs           []string `json:"addrs"`
	CertFingerprint string   `json:"cert_fingerprint"`
	PSK             string   `json:"psk"`
	RelayURL        string   `json:"relay_url,omitempty"`
	Room            string   `json:"room,omitempty"`
	WorkspaceID     string   `json:"workspace_id"`
	DeviceID        string   `json:"device_id"`
	PairedAtMS      int64    `json:"paired_at_ms"`
	LastSeenMS      int64    `json:"last_seen_ms,omitempty"`
}

func (r remoteHostRecord) clone() remoteHostRecord {
	out := r
	out.Addrs = append([]string(nil), r.Addrs...)
	return out
}

// pairingPSK decodes the stored secret. A malformed value is an error, never
// an empty key.
func (r remoteHostRecord) pairingPSK() ([]byte, error) {
	if strings.TrimSpace(r.PSK) == "" {
		return nil, errors.New("app: remote host has no psk")
	}
	psk, err := base64.RawURLEncoding.DecodeString(r.PSK)
	if err != nil {
		return nil, fmt.Errorf("app: decode remote host psk: %w", err)
	}
	return psk, nil
}

// validate checks everything the session needs before a record is persisted
// or dialed. A host with neither a direct address nor relay details can never
// be reached and is refused.
func (r remoteHostRecord) validate() error {
	if !isLocalHexID(r.HostID) {
		return fmt.Errorf("app: remote host id %q is not 16 lowercase hex", r.HostID)
	}
	switch r.Kind {
	case "macos", "linux", "vps":
	default:
		return fmt.Errorf("app: remote host kind %q is not macos, linux or vps", r.Kind)
	}
	if fp, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(r.CertFingerprint))); err != nil || len(fp) != 32 {
		return errors.New("app: remote host fingerprint is not a sha-256 hex digest")
	}
	psk, err := r.pairingPSK()
	if err != nil {
		return err
	}
	if len(psk) != remote.PSKSize {
		return fmt.Errorf("app: remote host psk is %d bytes, want %d", len(psk), remote.PSKSize)
	}
	if r.WorkspaceID == "" {
		return errors.New("app: remote host has no workspace id")
	}
	if strings.TrimSpace(r.DeviceID) == "" {
		return errors.New("app: remote host has no paired device id")
	}
	if len(r.Addrs) == 0 && (r.RelayURL == "" || r.Room == "") {
		return errors.New("app: remote host has neither a direct address nor relay details")
	}
	for _, addr := range r.Addrs {
		if strings.TrimSpace(addr) == "" {
			return errors.New("app: remote host has an empty address")
		}
	}
	if (r.RelayURL == "") != (r.Room == "") {
		return errors.New("app: remote host relay needs both a url and a room")
	}
	if r.Room != "" && !remote.ValidRelayRoom(r.Room) {
		return errors.New("app: remote host relay room must be 32 lowercase hex")
	}
	return nil
}

// remoteHostRecordFromURI turns a jijm://pair link into a persistable host.
// Only links carrying the M5 workspace identity are accepted: an old link
// names a transport but no workspace or host document, so joining it would
// guess. The person must generate a new link on the host.
func remoteHostRecordFromURI(uri string, now time.Time) (remoteHostRecord, error) {
	p, err := remote.ParsePairingURI(uri)
	if err != nil {
		return remoteHostRecord{}, err
	}
	if p.WorkspaceID == "" || p.HostID == "" || p.HostKind == "" {
		return remoteHostRecord{}, errors.New("app: 这个配对链接来自旧版本，缺少工作区身份；请在 host 上重新生成配对链接后再添加")
	}
	rec := remoteHostRecord{
		HostID:          p.HostID,
		Kind:            p.HostKind,
		Addrs:           remoteHostEndpoints(p.Hosts, p.Port),
		CertFingerprint: p.CertFingerprint,
		PSK:             base64.RawURLEncoding.EncodeToString(p.PSK),
		RelayURL:        p.Relay,
		Room:            p.Room,
		WorkspaceID:     p.WorkspaceID,
		DeviceID:        p.DeviceID,
		PairedAtMS:      now.UnixMilli(),
	}
	if err := rec.validate(); err != nil {
		return remoteHostRecord{}, err
	}
	return rec, nil
}

// remoteHostEndpoints turns a pairing's host list into dialable host:port
// endpoints. The link carries bare host names and one port; a value that
// already has a port is kept as-is.
func remoteHostEndpoints(hosts []string, port int) []string {
	out := make([]string, 0, len(hosts))
	seen := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		endpoint := host
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = strings.TrimPrefix(host, "[")
			host = strings.TrimSuffix(host, "]")
			endpoint = net.JoinHostPort(host, strconv.Itoa(port))
		}
		if seen[endpoint] {
			continue
		}
		seen[endpoint] = true
		out = append(out, endpoint)
	}
	return out
}

// remoteHostRegistry owns hosts.json. Every method is safe for concurrent
// use: the manager's workers touch last-seen while the settings UI lists,
// adds and removes hosts.
type remoteHostRegistry struct {
	path  string
	mu    sync.Mutex
	hosts map[string]remoteHostRecord
}

func newRemoteHostRegistry(path string) *remoteHostRegistry {
	return &remoteHostRegistry{path: path, hosts: make(map[string]remoteHostRecord)}
}

// load reads the file. A missing file is an empty registry; a corrupt file is
// an error and leaves the in-memory registry empty without rewriting what the
// person may still want to recover.
func (r *remoteHostRegistry) load() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hosts = make(map[string]remoteHostRecord)
	if r.path == "" {
		return nil
	}
	raw, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app: read remote hosts %s: %w", r.path, err)
	}
	var file remoteHostsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("app: parse remote hosts %s: %w", r.path, err)
	}
	if file.Version != remoteHostsVersion {
		return fmt.Errorf("app: remote hosts %s version %d, want %d", r.path, file.Version, remoteHostsVersion)
	}
	hosts := make(map[string]remoteHostRecord, len(file.Hosts))
	for i, rec := range file.Hosts {
		if err := rec.validate(); err != nil {
			return fmt.Errorf("app: remote hosts %s host %d: %w", r.path, i, err)
		}
		hosts[rec.HostID] = rec
	}
	r.hosts = hosts
	return nil
}

// list returns copies sorted by display name, then host id.
func (r *remoteHostRegistry) list() []remoteHostRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listLocked()
}

func (r *remoteHostRegistry) listLocked() []remoteHostRecord {
	out := make([]remoteHostRecord, 0, len(r.hosts))
	for _, rec := range r.hosts {
		out = append(out, rec.clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].HostID < out[j].HostID
	})
	return out
}

// get returns one record.
func (r *remoteHostRegistry) get(hostID string) (remoteHostRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.hosts[hostID]
	return rec.clone(), ok
}

// upsert stores one host by id, replacing the previous record wholesale. A
// re-pairing overwrites the PSK as well: a stale secret must never outlive
// the link the person just used.
func (r *remoteHostRegistry) upsert(rec remoteHostRecord) error {
	if err := rec.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.hosts == nil {
		r.hosts = make(map[string]remoteHostRecord)
	}
	r.hosts[rec.HostID] = rec.clone()
	return r.saveLocked()
}

// remove forgets one host. An unknown id is an error so the UI can say the
// row is already gone instead of pretending it removed something.
func (r *remoteHostRegistry) remove(hostID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.hosts[hostID]; !ok {
		return fmt.Errorf("app: unknown remote host %q", hostID)
	}
	delete(r.hosts, hostID)
	return r.saveLocked()
}

// touch records a successful contact. It only moves last-seen forward and is
// best-effort: a read-only config directory must not break syncing.
func (r *remoteHostRegistry) touch(hostID string, atMS int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, ok := r.hosts[hostID]
	if !ok || atMS <= rec.LastSeenMS {
		return nil
	}
	rec.LastSeenMS = atMS
	r.hosts[hostID] = rec
	return r.saveLocked()
}

func (r *remoteHostRegistry) saveLocked() error {
	if r.path == "" {
		return errors.New("app: no config directory for hosts.json")
	}
	file := remoteHostsFile{Version: remoteHostsVersion, Hosts: r.listLocked()}
	if err := fsutil.WriteJSONAtomicWithOptions(r.path, file, fsutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o755,
	}); err != nil {
		return fmt.Errorf("app: save remote hosts: %w", err)
	}
	return nil
}

// RemoteHostState is one remote host as the settings UI shows it.
type RemoteHostState struct {
	HostID      string
	Name        string
	Kind        string
	Addrs       []string
	WorkspaceID string
	PairedAt    time.Time
	Connected   bool
	// LastError is the most recent dial or session failure, cleared by the
	// next successful session.
	LastError string
	// LastSync is when the last complete session finished.
	LastSync time.Time
	// LastSeen is when the host last accepted a connection.
	LastSeen time.Time
	// DocsExchanged is the document count of the last complete session.
	DocsExchanged int
}

// remoteHostManagerConfig holds the dial seam and the timings. Tests shorten
// the durations through it; production leaves them zero.
type remoteHostManagerConfig struct {
	dial           func(context.Context, remote.ClientConfig) (*remote.Client, error)
	initialBackoff time.Duration
	maxBackoff     time.Duration
	reconcileEvery time.Duration
	triggerDelay   time.Duration
	// transport opens one host's shared transport. Nil builds it from the
	// record: a relay link group when the record has a relay (so the sync
	// connection and the live chat connection hold one relay slot), otherwise
	// the built-in QUIC transport (one QUIC connection carrying both streams
	// when the host supports it).
	transport func(context.Context, remoteHostRecord) (remote.Transport, error)
	// directTransport builds the separate direct-only transport a relay-paired
	// host uses for preview tunnels. Nil uses remote.NewDirectTransport; a test
	// injects a fake so no socket is dialed.
	directTransport func() remote.Transport
	// dialTimeout bounds one candidate's QUIC connect and PSK handshake.
	// Zero keeps remote.ClientConfig's 5s defaults; tests shorten it so a
	// closed port does not wait the full handshake idle timeout.
	dialTimeout time.Duration
	now         func() time.Time
	notice      func(text string, isErr bool)
}

func (c remoteHostManagerConfig) withDefaults() remoteHostManagerConfig {
	if c.dial == nil {
		c.dial = remote.Dial
	}
	if c.initialBackoff <= 0 {
		c.initialBackoff = time.Second
	}
	if c.maxBackoff <= 0 {
		c.maxBackoff = 30 * time.Second
	}
	if c.maxBackoff < c.initialBackoff {
		c.maxBackoff = c.initialBackoff
	}
	if c.reconcileEvery <= 0 {
		c.reconcileEvery = 30 * time.Second
	}
	if c.triggerDelay <= 0 {
		c.triggerDelay = 200 * time.Millisecond
	}
	if c.directTransport == nil {
		c.directTransport = remote.NewDirectTransport
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.notice == nil {
		c.notice = func(string, bool) {}
	}
	return c
}

// openTransport builds one host's shared transport. A record with a relay gets
// a link group: every logical connection opens its own device socket under one
// link id, which the relay counts as one device slot. A direct record gets the
// built-in QUIC transport when the manager dials for real, and one connection
// per client through the injected seam otherwise.
func (c remoteHostManagerConfig) openTransport(ctx context.Context, record remoteHostRecord) (remote.Transport, error) {
	if c.transport != nil {
		return c.transport(ctx, record)
	}
	if relay, ok := remoteRelayConfig(record, c.dialTimeout); ok {
		return remote.NewRelayTransport(relay, c.dial), nil
	}
	if isProductionDial(c.dial) {
		// One QUIC connection carries both logical connections when the host
		// agrees to it; an older host gets one connection each, exactly as
		// before.
		return remote.NewDirectTransport(), nil
	}
	return dialTransport{open: c.dial}, nil
}

// isProductionDial reports whether fn is remote.Dial itself rather than a seam
// a test or fixture installed. Only the built-in dialer hands out a QUIC
// connection the shared transport can open a second stream on; an injected
// dial names a transport this package cannot multiplex, so it keeps one
// connection per client.
//
// The comparison is by code pointer because function values are not
// comparable. A fixture that replaces managerConfig.dial after the manager was
// built (the usual test pattern) is therefore still recognized as a seam.
func isProductionDial(fn func(context.Context, remote.ClientConfig) (*remote.Client, error)) bool {
	if fn == nil {
		return true
	}
	return reflect.ValueOf(fn).Pointer() == reflect.ValueOf(remote.Dial).Pointer()
}

// dialTransport opens one connection per client through the manager's dial
// seam. It is the direct-address transport: the seam stays injectable, so a
// test or a fixture keeps deciding how a connection is made.
type dialTransport struct {
	open func(context.Context, remote.ClientConfig) (*remote.Client, error)
}

func (t dialTransport) OpenClient(ctx context.Context, cfg remote.ClientConfig) (*remote.Client, error) {
	return t.open(ctx, cfg)
}

func (t dialTransport) Close() error { return nil }

// nextRemoteHostBackoff doubles the delay and caps it at max.
func nextRemoteHostBackoff(current, max time.Duration) time.Duration {
	if current <= 0 {
		current = time.Second
	}
	if max <= 0 {
		max = 30 * time.Second
	}
	next := current * 2
	if next > max {
		next = max
	}
	return next
}

// errRemoteWorkspaceMismatch marks a host whose workspace is not this
// machine's. It is never retried with backoff spam: the person must re-pair.
var errRemoteWorkspaceMismatch = errors.New("app: remote host belongs to another workspace")

// remoteHostManager runs one client session worker per paired host. It owns
// the registry and the live connection state; the App exposes it to the
// settings UI.
type remoteHostManager struct {
	cfg      remoteHostManagerConfig
	registry *remoteHostRegistry
	svc      *localDocsService

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	workers map[string]*remoteHostWorker

	// applying counts document writes this manager is importing right now.
	// Their docChanged callbacks must not schedule another session: a sync
	// applying its own remote ops is not new local work.
	applying atomic.Int32

	dirtyMu      sync.Mutex
	dirtyPending bool
	dirtyTimer   *time.Timer
}

func newRemoteHostManager(reg *remoteHostRegistry, svc *localDocsService, cfg remoteHostManagerConfig) *remoteHostManager {
	if reg == nil {
		reg = newRemoteHostRegistry("")
	}
	return &remoteHostManager{
		cfg:      cfg.withDefaults(),
		registry: reg,
		svc:      svc,
		workers:  make(map[string]*remoteHostWorker),
	}
}

// start loads the registry and starts one worker per persisted host. A
// corrupt file reports one notice and leaves a usable, empty manager. With no
// hosts it opens no socket and starts no goroutine beyond the caller's wait.
func (m *remoteHostManager) start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return nil
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.workers = make(map[string]*remoteHostWorker)
	m.mu.Unlock()

	loadErr := m.registry.load()
	if loadErr != nil {
		m.cfg.notice("远端 host 列表损坏，已跳过："+loadErr.Error(), true)
	}
	for _, rec := range m.registry.list() {
		m.startWorker(rec)
	}
	return loadErr
}

// stop cancels every worker and waits for their sessions to end.
func (m *remoteHostManager) stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	workers := make([]*remoteHostWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.workers = make(map[string]*remoteHostWorker)
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, w := range workers {
		w.stop()
	}
	for _, w := range workers {
		<-w.done
	}
	m.dirtyMu.Lock()
	if m.dirtyTimer != nil {
		m.dirtyTimer.Stop()
		m.dirtyTimer = nil
	}
	m.dirtyPending = false
	m.dirtyMu.Unlock()
}

func (m *remoteHostManager) startWorker(rec remoteHostRecord) {
	m.mu.Lock()
	if m.cancel == nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	w := &remoteHostWorker{
		mgr:     m,
		record:  rec,
		trigger: make(chan struct{}, 1),
		done:    make(chan struct{}),
		cancel:  cancel,
	}
	m.workers[rec.HostID] = w
	m.mu.Unlock()
	go w.run(ctx)
}

// addHost parses a pairing link, persists the record and starts (or
// replaces) its worker. Re-pairing the same host id replaces the old record
// and secret before the new worker dials.
func (m *remoteHostManager) addHost(uri string) (remoteHostRecord, error) {
	rec, err := remoteHostRecordFromURI(uri, m.cfg.now())
	if err != nil {
		return remoteHostRecord{}, err
	}
	m.stopWorker(rec.HostID)
	if err := m.registry.upsert(rec); err != nil {
		return rec, err
	}
	m.startWorker(rec)
	return rec, nil
}

// removeHost stops the worker and forgets the record.
func (m *remoteHostManager) removeHost(hostID string) error {
	m.stopWorker(hostID)
	return m.registry.remove(hostID)
}

// stopWorker stops one worker and removes it from the live map.
func (m *remoteHostManager) stopWorker(hostID string) {
	m.mu.Lock()
	w := m.workers[hostID]
	delete(m.workers, hostID)
	m.mu.Unlock()
	if w == nil {
		return
	}
	w.stop()
	<-w.done
}

// transportFor returns one host's live shared transport, or nil when the host
// has no worker or the worker has not built one yet. The live chat link opens
// its logical connection on it, so both connections of one host share a relay
// slot.
func (m *remoteHostManager) transportFor(hostID string) remote.Transport {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		return nil
	}
	return w.sharedTransport()
}

// hostTransport returns one host's shared transport, building it through that
// host's worker when this is its first use. ok is false when the host has no
// running worker, and the caller dials a connection of its own then.
func (m *remoteHostManager) hostTransport(ctx context.Context, hostID string) (remote.Transport, bool, error) {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		return nil, false, nil
	}
	transport, err := w.acquireTransport(ctx)
	if err != nil {
		return nil, true, err
	}
	return transport, true, nil
}

// OpenTunnel opens one raw preview tunnel stream to a paired host's loopback
// target. A relay-only host falls back to a direct connection; when no direct
// route exists the caller receives remote.ErrTunnelNeedsDirect and shows why.
func (m *remoteHostManager) OpenTunnel(ctx context.Context, hostID, host string, port int) (remote.StreamConn, error) {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		return nil, fmt.Errorf("app: unknown remote host %q", hostID)
	}
	return w.openTunnel(ctx, host, port)
}

// syncNow schedules an immediate session for one host.
func (m *remoteHostManager) syncNow(hostID string) error {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		if _, ok := m.registry.get(hostID); !ok {
			return fmt.Errorf("app: unknown remote host %q", hostID)
		}
		return fmt.Errorf("app: remote host %q is not running", hostID)
	}
	w.wake()
	return nil
}

// states lists persisted hosts with their live state, sorted by name.
func (m *remoteHostManager) states() []RemoteHostState {
	records := m.registry.list()
	m.mu.Lock()
	workers := make(map[string]*remoteHostWorker, len(m.workers))
	for id, w := range m.workers {
		workers[id] = w
	}
	m.mu.Unlock()

	states := make([]RemoteHostState, 0, len(records))
	for _, rec := range records {
		state := RemoteHostState{
			HostID:      rec.HostID,
			Name:        rec.Name,
			Kind:        rec.Kind,
			Addrs:       append([]string(nil), rec.Addrs...),
			WorkspaceID: rec.WorkspaceID,
		}
		if rec.PairedAtMS > 0 {
			state.PairedAt = time.UnixMilli(rec.PairedAtMS)
		}
		if rec.LastSeenMS > 0 {
			state.LastSeen = time.UnixMilli(rec.LastSeenMS)
		}
		if w := workers[rec.HostID]; w != nil {
			state.Connected, state.LastError, state.LastSync, state.LastSeen, state.DocsExchanged = w.snapshot(state.LastSeen)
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

// stateFor returns one host's state without building the whole list.
func (m *remoteHostManager) stateFor(hostID string) RemoteHostState {
	for _, state := range m.states() {
		if state.HostID == hostID {
			return state
		}
	}
	return RemoteHostState{HostID: hostID}
}

// documentChanged debounces local document writes into one session trigger.
// Writes this manager is itself importing are ignored: they are remote state
// arriving, not local work to push.
func (m *remoteHostManager) documentChanged(docID string) {
	if m.applying.Load() > 0 {
		return
	}
	m.mu.Lock()
	running := m.cancel != nil
	m.mu.Unlock()
	if !running {
		return
	}
	m.dirtyMu.Lock()
	if m.dirtyPending {
		m.dirtyMu.Unlock()
		return
	}
	m.dirtyPending = true
	m.dirtyTimer = time.AfterFunc(m.cfg.triggerDelay, m.flushDirty)
	m.dirtyMu.Unlock()
}

func (m *remoteHostManager) flushDirty() {
	m.dirtyMu.Lock()
	m.dirtyPending = false
	m.dirtyTimer = nil
	m.dirtyMu.Unlock()
	m.mu.Lock()
	workers := make([]*remoteHostWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.Unlock()
	for _, w := range workers {
		w.wake()
	}
}

func (m *remoteHostManager) beginApply() { m.applying.Add(1) }
func (m *remoteHostManager) endApply()   { m.applying.Add(-1) }

// remoteHostWorker owns one host's connection and session loop.
type remoteHostWorker struct {
	mgr    *remoteHostManager
	record remoteHostRecord

	trigger chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc

	mu              sync.Mutex
	connected       bool
	lastErr         string
	lastSync        time.Time
	lastSeen        time.Time
	docs            int
	mismatchNoticed bool
	// transport is the shared transport this host's logical connections ride.
	// The worker builds it on first need and keeps it across session errors,
	// so the live chat link's stream survives a failed sync session. It is
	// closed when the worker's run exits, or when this transport's own
	// OpenClient failed.
	transport remote.Transport
	// tunnelTransport is the separate direct-only transport preview tunnels
	// use when the shared transport is relay-only. It is built on first need
	// and closed with the worker, so its QUIC connection serves every browser
	// connection of every preview page for this host.
	tunnelTransport remote.Transport
	// stopped is set when the worker is shutting down (or has shut down), so
	// acquireTransport never builds a transport no one will close.
	stopped bool
}

// sharedTransport returns the live transport, or nil before it is first
// published and after it was dropped.
func (w *remoteHostWorker) sharedTransport() remote.Transport {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.transport
}

// acquireTransport returns this host's one transport, building and publishing
// it on first use. Publishing before the first handshake finishes is the
// point: the live chat link can then open its stream on the same transport
// during the launch race instead of dialing a connection that would never
// merge with the worker's.
func (w *remoteHostWorker) acquireTransport(ctx context.Context) (remote.Transport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil, remote.ErrClientClosed
	}
	if w.transport != nil {
		return w.transport, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	transport, err := w.mgr.cfg.openTransport(ctx, w.record)
	if err != nil {
		return nil, err
	}
	w.transport = transport
	return transport, nil
}

// dropTransport closes and unpublishes the current transport because its own
// OpenClient failed. It is the only path that retires a transport early: a
// failed session keeps it, since the connection is healthy and the chat link
// still rides it.
func (w *remoteHostWorker) dropTransport() {
	w.mu.Lock()
	transport := w.transport
	w.transport = nil
	w.mu.Unlock()
	if transport != nil {
		_ = transport.Close()
	}
}

// closeTransport is the run's final release: it closes whatever transport is
// still published, exactly once, and marks the worker stopped so a late
// acquire cannot build a replacement no run will close.
func (w *remoteHostWorker) closeTransport() {
	w.mu.Lock()
	transport := w.transport
	tunnelTransport := w.tunnelTransport
	w.transport, w.tunnelTransport = nil, nil
	w.stopped = true
	w.mu.Unlock()
	if transport != nil {
		_ = transport.Close()
	}
	if tunnelTransport != nil {
		_ = tunnelTransport.Close()
	}
}

// openTunnel opens one raw preview tunnel stream for this host. The shared
// transport carries it when it is direct; a relay-paired host gets the
// separate direct transport instead, because relay bytes are not private.
func (w *remoteHostWorker) openTunnel(ctx context.Context, host string, port int) (remote.StreamConn, error) {
	cfg, err := w.clientConfig()
	if err != nil {
		return nil, err
	}
	transport, err := w.acquireTransport(ctx)
	if err != nil {
		return nil, err
	}
	if opener, ok := transport.(remote.TunnelOpener); ok {
		stream, err := opener.OpenTunnel(ctx, cfg, host, port)
		if !errors.Is(err, remote.ErrTunnelNeedsDirect) {
			return stream, err
		}
	}
	direct, err := w.directTunnelTransport()
	if err != nil {
		return nil, err
	}
	opener, ok := direct.(remote.TunnelOpener)
	if !ok {
		return nil, remote.ErrTunnelNeedsDirect
	}
	return opener.OpenTunnel(ctx, cfg, host, port)
}

// directTunnelTransport returns the worker's direct-only tunnel transport,
// building and publishing it on first use.
func (w *remoteHostWorker) directTunnelTransport() (remote.Transport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil, remote.ErrClientClosed
	}
	if w.tunnelTransport != nil {
		return w.tunnelTransport, nil
	}
	transport := w.mgr.cfg.directTransport()
	w.tunnelTransport = transport
	return transport, nil
}

func (w *remoteHostWorker) wake() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

func (w *remoteHostWorker) stop() {
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
	w.cancel()
}

// snapshot overlays the live state on a record-derived state.
func (w *remoteHostWorker) snapshot(lastSeen time.Time) (bool, string, time.Time, time.Time, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastSeen.After(lastSeen) {
		lastSeen = w.lastSeen
	}
	return w.connected, w.lastErr, w.lastSync, lastSeen, w.docs
}

func (w *remoteHostWorker) setConnected(connected bool) {
	w.mu.Lock()
	w.connected = connected
	w.mu.Unlock()
}

func (w *remoteHostWorker) setError(err error) {
	w.mu.Lock()
	if err == nil {
		w.lastErr = ""
	} else {
		w.lastErr = truncateUTF8(err.Error(), 2048)
	}
	w.mu.Unlock()
}

func (w *remoteHostWorker) setSynced(docs int) {
	now := w.mgr.cfg.now()
	w.mu.Lock()
	w.lastErr = ""
	w.lastSync = now
	w.lastSeen = now
	w.docs = docs
	w.mu.Unlock()
}

func (w *remoteHostWorker) setLastSeen(at time.Time) {
	w.mu.Lock()
	w.lastSeen = at
	w.mu.Unlock()
}

// noticeMismatch says once per manager run that this host cannot sync. Later
// retries stay quiet; the settings row keeps the last error.
func (w *remoteHostWorker) noticeMismatch() {
	w.mu.Lock()
	if w.mismatchNoticed {
		w.mu.Unlock()
		return
	}
	w.mismatchNoticed = true
	w.mu.Unlock()
	name := w.record.Name
	if name == "" {
		name = w.record.HostID
	}
	w.mgr.cfg.notice(fmt.Sprintf("远端 host %q 属于另一个工作区，本机工作区无法加入（只有空工作区可以加入），已跳过同步", name), true)
}

func (w *remoteHostWorker) displayName() string {
	if w.record.Name != "" {
		return w.record.Name
	}
	return w.record.HostID
}

// workspaceReady is the local half of the workspace rule. A host that serves a
// different workspace is joined by an empty client: the first session is what
// adopts the host's id (spec 7.2), and the session engine is built from
// WorkspaceID at session start, so the next session speaks the adopted id. A
// client that already holds a project or chat, or already joined a workspace,
// refuses and never merges; an unusable id in the record is refused the same
// way and nothing is dialed.
func (w *remoteHostWorker) workspaceReady() error {
	if w.mgr.svc == nil {
		return errLocalDocumentsUnavailable
	}
	local := w.mgr.svc.WorkspaceID()
	if local == "" {
		return errLocalDocumentsUnavailable
	}
	hostWorkspace := w.record.WorkspaceID
	if hostWorkspace == "" || local == hostWorkspace {
		return nil
	}
	can, err := w.mgr.svc.CanAdoptWorkspace(hostWorkspace)
	if err != nil {
		return fmt.Errorf("%w: host %s workspace id %q is unusable: %v",
			errRemoteWorkspaceMismatch, w.displayName(), hostWorkspace, err)
	}
	if !can {
		return fmt.Errorf("%w: host %s workspace %s, local %s",
			errRemoteWorkspaceMismatch, w.displayName(), hostWorkspace, local)
	}
	// The service re-checks the empty and joined rules under its own lock, so
	// a write that landed between the two calls still refuses instead of
	// merging. A persistent failure leaves the old id in place (AdoptWorkspace
	// rolls back) and is retried with backoff rather than reported as a
	// permanent mismatch.
	if err := w.mgr.svc.AdoptWorkspace(hostWorkspace); err != nil {
		if errors.Is(err, errWorkspaceNotEmpty) || errors.Is(err, errWorkspaceJoined) {
			return fmt.Errorf("%w: host %s workspace %s, local %s",
				errRemoteWorkspaceMismatch, w.displayName(), hostWorkspace, local)
		}
		return fmt.Errorf("app: adopt host %s workspace %s: %w", w.displayName(), hostWorkspace, err)
	}
	return nil
}

func (w *remoteHostWorker) clientConfig() (remote.ClientConfig, error) {
	return remoteClientConfig(w.record, w.mgr.cfg.dialTimeout)
}

// remoteClientConfig builds the handshake and budget half of a paired record's
// dial config: its direct addresses plus the identity a handshake needs. The
// relay is not part of it — remoteRelayConfig carries it and the transport (or
// remoteDialConfig, for a single-connection dial) decides when to try it.
func remoteClientConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	psk, err := record.pairingPSK()
	if err != nil {
		return remote.ClientConfig{}, err
	}
	cfg := remote.ClientConfig{
		Addrs:           append([]string(nil), record.Addrs...),
		CertFingerprint: record.CertFingerprint,
		DeviceID:        record.DeviceID,
		DeviceName:      localHostname(),
		PSK:             psk,
	}
	if dialTimeout > 0 {
		cfg.ConnectTimeout = dialTimeout
		cfg.HandshakeTimeout = dialTimeout
	}
	return cfg, nil
}

// remoteRelayConfig is the relay candidate of one paired record, including the
// link group its sockets share. ok is false for a record with no relay; the
// caller then dials its direct addresses only. A record with just one of URL
// and Room is refused earlier by validate, so both-or-neither is the shape
// here.
func remoteRelayConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.RelayClientConfig, bool) {
	if record.RelayURL == "" || record.Room == "" {
		return remote.RelayClientConfig{}, false
	}
	relay := remote.RelayClientConfig{
		URL:  record.RelayURL,
		Room: record.Room,
		// One stable group id per paired host: the sync connection and the
		// live chat connection join one relay slot even when they were opened
		// by different code paths.
		Link: remoteLinkID(record.HostID),
	}
	if dialTimeout > 0 {
		relay.ConnectTimeout = dialTimeout
	}
	return relay, true
}

// remoteLinkID derives the relay link id of one paired host. It is stable
// across restarts and does not carry the host id or any other record field to
// the relay.
func remoteLinkID(hostID string) string {
	sum := sha256.Sum256([]byte("jijm-relay-link\x00" + strings.TrimSpace(hostID)))
	return hex.EncodeToString(sum[:8])
}

// remoteDialConfig is the whole single-connection config for one record: the
// direct addresses, then the relay as the last candidate, all under the
// record's link group. It is what a caller that dials without a shared
// transport uses.
func remoteDialConfig(record remoteHostRecord, dialTimeout time.Duration) (remote.ClientConfig, error) {
	cfg, err := remoteClientConfig(record, dialTimeout)
	if err != nil {
		return cfg, err
	}
	if relay, ok := remoteRelayConfig(record, dialTimeout); ok {
		cfg = remote.ClientConfigWithRelay(cfg, relay)
	}
	return cfg, nil
}

// run is the worker state machine: connect the host's one transport, then run
// a session immediately and again every reconcile interval or on a
// document-change trigger. A failed session reopens a sync Client on the same
// transport; only the transport's own OpenClient failure retires it. A failed
// dial starts the backoff ladder at 1s and doubles it to 30s.
func (w *remoteHostWorker) run(ctx context.Context) {
	defer close(w.done)
	// One transport per run, shared with this host's live chat link. It is
	// what makes two logical connections cost one relay slot (and, direct,
	// one QUIC connection); each Client on it still runs its own handshake,
	// budget and event channel. It outlives every session error and is closed
	// exactly once here.
	defer w.closeTransport()
	cfg := w.mgr.cfg
	backoff := cfg.initialBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		if err := w.workspaceReady(); err != nil {
			w.setError(err)
			w.noticeMismatch()
			if !w.waitFor(ctx, cfg.reconcileEvery) {
				return
			}
			continue
		}
		clientCfg, err := w.clientConfig()
		if err != nil {
			w.setError(err)
			if !w.waitFor(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		// The host's one transport, built on first need and published at once
		// so the live chat link rides it even before this handshake finishes.
		transport, err := w.acquireTransport(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.setError(err)
			if !w.waitFor(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		client, err := transport.OpenClient(ctx, clientCfg)
		if err != nil {
			// The transport itself could not open a connection: retire it and
			// let the next attempt build a fresh one. A failed *session* never
			// comes here; it keeps the healthy transport and reopens a Client.
			w.dropTransport()
			if ctx.Err() != nil {
				return
			}
			w.setError(err)
			if !w.waitFor(ctx, backoff) {
				return
			}
			backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
			continue
		}
		w.setConnected(true)
		w.setError(nil)
		now := cfg.now()
		w.setLastSeen(now)
		// The registry write is best-effort; a read-only config directory
		// must not stop a session.
		_ = w.mgr.registry.touch(w.record.HostID, now.UnixMilli())

		// Attachment work follows this connection, never the next host: the
		// pump and the pass share one transfer object, so their chunks are
		// serialized per host. The pump stops whenever this client is closed.
		blobs := newRemoteBlobTransfer(w.mgr.svc, w.record.HostID)
		pumpCtx, stopPump := context.WithCancel(ctx)
		pumpDone := make(chan struct{})
		go func() {
			defer close(pumpDone)
			blobs.runEventPump(pumpCtx, client)
		}()
		stopBlobPump := func() {
			stopPump()
			<-pumpDone
		}

		for {
			docs, sessErr := w.runSession(ctx, client)
			if ctx.Err() != nil {
				stopBlobPump()
				_ = client.Close()
				w.setConnected(false)
				return
			}
			if sessErr != nil {
				w.setError(sessErr)
				mismatch := isRemoteWorkspaceMismatch(sessErr)
				if mismatch {
					w.noticeMismatch()
				}
				// Only this logical connection failed. The transport stays
				// published and the next attempt opens another sync Client on
				// it, so the chat link's stream on the same transport survives.
				stopBlobPump()
				_ = client.Close()
				w.setConnected(false)
				wait := backoff
				if mismatch {
					wait = cfg.reconcileEvery
				}
				if !w.waitFor(ctx, wait) {
					return
				}
				if !mismatch {
					backoff = nextRemoteHostBackoff(backoff, cfg.maxBackoff)
				}
				break
			}
			backoff = cfg.initialBackoff
			// One sequential attachment pass after a successful session. It
			// records its own failures and returns without failing the sync;
			// LastSync is stamped after it so a reader that sees the session
			// complete also knows the pass finished.
			blobs.runPass(ctx, client)
			w.setSynced(docs)
			if !w.waitFor(ctx, cfg.reconcileEvery) {
				stopBlobPump()
				_ = client.Close()
				w.setConnected(false)
				return
			}
		}
	}
}

// waitFor sleeps for d, wakes early on a trigger, and reports false when the
// worker is stopping.
func (w *remoteHostWorker) waitFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-w.trigger:
		return true
	case <-timer.C:
		return true
	}
}

// runSession performs one hello/plan/pull/push exchange over an established
// client. It returns the number of plan documents processed.
func (w *remoteHostWorker) runSession(ctx context.Context, client *remote.Client) (int, error) {
	if w.mgr.svc == nil {
		return 0, errLocalDocumentsUnavailable
	}
	store := newClientSyncStore(w.mgr.svc, w.mgr, w.record.HostID)
	engine := localsync.New(store, w.mgr.svc.WorkspaceID(), w.mgr.svc.DeviceID())
	return newRemoteSyncSession(w.mgr, client, engine, store).run(ctx)
}

// isRemoteWorkspaceMismatch reports a workspace refusal from either side.
func isRemoteWorkspaceMismatch(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRemoteWorkspaceMismatch) {
		return true
	}
	var protocolErr *remote.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == "workspace_mismatch" {
		return true
	}
	var workspaceErr *localsync.WorkspaceError
	return errors.As(err, &workspaceErr)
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
func remoteHostsPath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_HOSTS")); p != "" {
		return p
	}
	settings := settingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "hosts.json")
}

// startRemoteHosts opens the registry and starts the managers after the
// document layer is open. Without local documents there is nothing to sync
// and no manager is created.
func (a *App) startRemoteHosts() {
	if a.localDocs == nil || a.remoteHosts != nil {
		return
	}
	mgr := newRemoteHostManager(newRemoteHostRegistry(remoteHostsPath()), a.localDocs, remoteHostManagerConfig{
		notice: func(text string, isErr bool) {
			a.submit(func() { a.notify(text, isErr) })
		},
	})
	// A corrupt file has already produced its one notice; the manager stays
	// usable so a new pairing can replace it.
	_ = mgr.start(a.runCtx)
	a.remoteHosts = mgr
	a.installRemoteHostsDocHook()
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
	svc.setDocumentChangeHook(func(docID string) {
		a.onLocalDocumentChanged(docID)
		mgr.documentChanged(docID)
	})
}
