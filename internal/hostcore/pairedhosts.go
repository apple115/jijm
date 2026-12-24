package hostcore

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

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/fileutil"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

// hostsVersion is the hosts.json schema version. A file with another
// version is refused rather than guessed at.
const hostsVersion = 1

// hostsFile is the on-disk shape: a version and the paired hosts.
// hosts.json sits beside mobile.json in the config directory and is 0600
// because every record carries a pairing secret.
type hostsFile struct {
	Version int          `json:"version"`
	Hosts   []HostRecord `json:"hosts"`
}

// HostRecord is one remote jijm host this desktop holds as a client.
//
// HostID is the host's stable document id; DeviceID is the identity the host
// assigned this client at pairing time, and it is required to dial: the host
// authenticates the PSK against that device record. PSK is raw base64url,
// matching the pairing link and model.Device. RelayURL and Room name the
// relay fallback: direct addresses are always tried first, and only then does
// the client dial the relay's device socket.
type HostRecord struct {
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
	// Local marks this machine's own host, reached over a same-user Unix
	// socket instead of a pairing. A local record has no certificate and no
	// PSK; Socket is the path its host published.
	Local  bool   `json:"local,omitempty"`
	Socket string `json:"socket,omitempty"`
}

func (r HostRecord) clone() HostRecord {
	out := r
	out.Addrs = append([]string(nil), r.Addrs...)
	return out
}

// pairingPSK decodes the stored secret. A malformed value is an error, never
// an empty key.
func (r HostRecord) pairingPSK() ([]byte, error) {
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
func (r HostRecord) validate() error {
	if !core.IsHexID(r.HostID, 16) {
		return fmt.Errorf("app: remote host id %q is not 16 lowercase hex", r.HostID)
	}
	switch r.Kind {
	case "macos", "linux", "vps":
	default:
		return fmt.Errorf("app: remote host kind %q is not macos, linux or vps", r.Kind)
	}
	if r.Local {
		if strings.TrimSpace(r.Socket) == "" {
			return errors.New("app: local host has no socket")
		}
		if r.WorkspaceID == "" {
			return errors.New("app: local host has no workspace id")
		}
		if strings.TrimSpace(r.DeviceID) == "" {
			return errors.New("app: local host has no device id")
		}
		if len(r.Addrs) != 0 || r.CertFingerprint != "" || r.PSK != "" || r.RelayURL != "" || r.Room != "" {
			return errors.New("app: local host carries network pairing fields")
		}
		return nil
	}
	if fp, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(r.CertFingerprint))); err != nil || len(fp) != 32 {
		return errors.New("app: remote host fingerprint is not a sha-256 hex digest")
	}
	psk, err := r.pairingPSK()
	if err != nil {
		return err
	}
	if len(psk) != model.PSKSize {
		return fmt.Errorf("app: remote host psk is %d bytes, want %d", len(psk), model.PSKSize)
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
	if r.Room != "" && !model.ValidRelayRoom(r.Room) {
		return errors.New("app: remote host relay room must be 32 lowercase hex")
	}
	return nil
}

// HostRecordFromURI turns a jijm://pair link into a persistable host.
// Only links carrying the M5 workspace identity are accepted: an old link
// names a transport but no workspace or host document, so joining it would
// guess. The person must generate a new link on the host.
func HostRecordFromURI(uri string, now time.Time) (HostRecord, error) {
	p, err := model.ParsePairingURI(uri)
	if err != nil {
		return HostRecord{}, err
	}
	if p.WorkspaceID == "" || p.HostID == "" || p.HostKind == "" {
		return HostRecord{}, errors.New("app: 这个配对链接来自旧版本，缺少工作区身份；请在 host 上重新生成配对链接后再添加")
	}
	rec := HostRecord{
		HostID:          p.HostID,
		Name:            strings.TrimSpace(p.HostName),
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
		return HostRecord{}, err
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

// HostRegistry owns hosts.json. Every method is safe for concurrent
// use: the manager's workers touch last-seen while the settings UI lists,
// adds and removes hosts.
type HostRegistry struct {
	path  string
	mu    sync.Mutex
	hosts map[string]HostRecord
	local *HostRecord
}

func NewHostRegistry(path string) *HostRegistry {
	return &HostRegistry{path: path, hosts: make(map[string]HostRecord)}
}

// load reads the file. A missing file is an empty registry; a corrupt file is
// an error and leaves the in-memory registry empty without rewriting what the
// person may still want to recover.
func (r *HostRegistry) load() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hosts = make(map[string]HostRecord)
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
	var file hostsFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("app: parse remote hosts %s: %w", r.path, err)
	}
	if file.Version != hostsVersion {
		return fmt.Errorf("app: remote hosts %s version %d, want %d", r.path, file.Version, hostsVersion)
	}
	hosts := make(map[string]HostRecord, len(file.Hosts))
	for i, rec := range file.Hosts {
		if rec.Local {
			continue
		}
		if err := rec.validate(); err != nil {
			return fmt.Errorf("app: remote hosts %s host %d: %w", r.path, i, err)
		}
		hosts[rec.HostID] = rec
	}
	r.hosts = hosts
	return nil
}

// list returns copies sorted by display name, then host id.
func (r *HostRegistry) list() []HostRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listLocked(true)
}

func (r *HostRegistry) listLocked(includeLocal bool) []HostRecord {
	out := make([]HostRecord, 0, len(r.hosts))
	for _, rec := range r.hosts {
		if includeLocal && r.local != nil && rec.HostID == r.local.HostID {
			continue
		}
		out = append(out, rec.clone())
	}
	if includeLocal && r.local != nil {
		out = append(out, r.local.clone())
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
func (r *HostRegistry) get(hostID string) (HostRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && r.local.HostID == hostID {
		return r.local.clone(), true
	}
	rec, ok := r.hosts[hostID]
	return rec.clone(), ok
}

// upsert stores one host by id, replacing the previous record wholesale. A
// re-pairing overwrites the PSK as well: a stale secret must never outlive
// the link the person just used.
func (r *HostRegistry) upsert(rec HostRecord) error {
	if err := rec.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if rec.Local {
		local := rec.clone()
		r.local = &local
		return nil
	}
	if r.local != nil && r.local.HostID == rec.HostID {
		return errors.New("本机 host 已通过本地连接接入")
	}
	if r.hosts == nil {
		r.hosts = make(map[string]HostRecord)
	}
	// A re-pairing from an older link carries no host name; it must not
	// erase the name this record already learned.
	if strings.TrimSpace(rec.Name) == "" {
		if current, ok := r.hosts[rec.HostID]; ok && strings.TrimSpace(current.Name) != "" {
			rec.Name = current.Name
		}
	}
	r.hosts[rec.HostID] = rec.clone()
	return r.saveLocked()
}

// fillName backfills a display name for a record that has none (paired
// before links carried one) once sync has taught us the host's name. It
// reports whether the name was filled; an existing name is never replaced.
func (r *HostRegistry) fillName(hostID, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && r.local.HostID == hostID {
		return false
	}
	rec, ok := r.hosts[hostID]
	if !ok || strings.TrimSpace(rec.Name) != "" {
		return false
	}
	rec.Name = name
	r.hosts[hostID] = rec
	_ = r.saveLocked()
	return true
}

// remove forgets one host. An unknown id is an error so the UI can say the
// row is already gone instead of pretending it removed something.
func (r *HostRegistry) remove(hostID string) error {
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
func (r *HostRegistry) touch(hostID string, atMS int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && r.local.HostID == hostID {
		return nil
	}
	rec, ok := r.hosts[hostID]
	if !ok || atMS <= rec.LastSeenMS {
		return nil
	}
	rec.LastSeenMS = atMS
	r.hosts[hostID] = rec
	return r.saveLocked()
}

func (r *HostRegistry) saveLocked() error {
	if r.path == "" {
		return errors.New("app: no config directory for hosts.json")
	}
	file := hostsFile{Version: hostsVersion, Hosts: r.listLocked(false)}
	if err := fileutil.WriteJSONAtomicWithOptions(r.path, file, fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o755,
	}); err != nil {
		return fmt.Errorf("app: save remote hosts: %w", err)
	}
	return nil
}

// PairedHostState is one remote host as the settings UI shows it.
type PairedHostState struct {
	HostID      string
	Name        string
	Kind        string
	Version     string
	Addrs       []string
	WorkspaceID string
	// Local marks this machine's own host record. Socket is its Unix path.
	Local     bool
	Socket    string
	PairedAt  time.Time
	Connected bool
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

// PairedHostManagerConfig holds the dial seam and the timings. Tests shorten
// the durations through it; production leaves them zero.
type ManagerConfig = PairedHostManagerConfig

type PairedHostManagerConfig struct {
	Dial             func(context.Context, core.ClientConfig) (core.PairedClient, error)
	InitialBackoff   time.Duration
	MaxBackoff       time.Duration
	ReconcileEvery   time.Duration
	TriggerDelay     time.Duration
	ReadOnlyRegistry bool
	// transport opens one host's shared transport. Nil builds it from the
	// record: a relay link group when the record has a relay (so the sync
	// connection and the live chat connection hold one relay slot), otherwise
	// the built-in QUIC transport (one QUIC connection carrying both streams
	// when the host supports it).
	Transport       func(context.Context, HostRecord) (core.Transport, error)
	DirectTransport func() core.Transport
	// dialTimeout bounds one candidate's QUIC connect and PSK handshake.
	// Zero keeps core.ClientConfig's 5s defaults; tests shorten it so a
	// closed port does not wait the full handshake idle timeout.
	DialTimeout time.Duration
	Now         func() time.Time
	Notice      func(text string, isErr bool)
}

func (c PairedHostManagerConfig) withDefaults() PairedHostManagerConfig {
	if c.Dial == nil {
		c.Dial = dialPairedHost
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = time.Second
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 30 * time.Second
	}
	if c.MaxBackoff < c.InitialBackoff {
		c.MaxBackoff = c.InitialBackoff
	}
	if c.ReconcileEvery <= 0 {
		c.ReconcileEvery = 30 * time.Second
	}
	if c.TriggerDelay <= 0 {
		c.TriggerDelay = 200 * time.Millisecond
	}
	if c.DirectTransport == nil {
		c.DirectTransport = newDirectTransport
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Notice == nil {
		c.Notice = func(string, bool) {}
	}
	return c
}

// openTransport builds one host's shared transport. A record with a relay gets
// a link group: every logical connection opens its own device socket under one
// link id, which the relay counts as one device slot. A direct record gets the
// built-in QUIC transport when the manager dials for real, and one connection
// per client through the injected seam otherwise.
func (c PairedHostManagerConfig) openTransport(ctx context.Context, record HostRecord) (core.Transport, error) {
	if c.Transport != nil {
		return c.Transport(ctx, record)
	}
	if record.Local {
		t := newLocalTransport(record.Socket)
		if t == nil {
			return nil, ErrLocalDocumentsUnavailable
		}
		return t, nil
	}
	if record.RelayURL != "" && record.Room != "" {
		spec, err := withPairingKey(dialSpec(record, c.DialTimeout), record)
		if err != nil {
			return nil, err
		}
		cfg, err := clientConfigFor(spec)
		if err != nil {
			return nil, err
		}
		if dialer, ok := relayDialer(cfg.Dialer, spec); ok {
			cfg.Dialer = dialer
			cfg.Addrs = append(append([]string(nil), cfg.Addrs...), model.RelayCandidateAddr)
			return relayClientTransport{cfg: cfg, dial: c.Dial}, nil
		}
	}
	if isProductionDial(c.Dial) {
		// One QUIC connection carries both logical connections when the host
		// agrees to it; an older host gets one connection each, exactly as
		// before.
		return c.DirectTransport(), nil
	}
	return dialTransport{open: c.Dial}, nil
}

// isProductionDial reports whether fn is the production dialPairedHost rather than a seam
// a test or fixture installed. Only the built-in dialer hands out a QUIC
// connection the shared transport can open a second stream on; an injected
// dial names a transport this package cannot multiplex, so it keeps one
// connection per client.
//
// The comparison is by code pointer because function values are not
// comparable. A fixture that replaces managerConfig.dial after the manager was
// built (the usual test pattern) is therefore still recognized as a seam.
func isProductionDial(fn func(context.Context, core.ClientConfig) (core.PairedClient, error)) bool {
	if fn == nil {
		return true
	}
	return reflect.ValueOf(fn).Pointer() == reflect.ValueOf(dialPairedHost).Pointer()
}

// dialTransport opens one connection per client through the manager's dial
// seam. It is the direct-address transport: the seam stays injectable, so a
// test or a fixture keeps deciding how a connection is made.
type dialTransport struct {
	open func(context.Context, core.ClientConfig) (core.PairedClient, error)
}

func (t dialTransport) OpenClient(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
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

// PairedHostManager runs one client session worker per paired host. It owns
// the registry and the live connection state; the App exposes it to the
// settings UI.
type PairedHostManager struct {
	cfg      PairedHostManagerConfig
	registry *HostRegistry
	svc      core.DocService

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	workers map[string]*PairedHostWorker

	// applying counts document writes this manager is importing right now.
	// Their docChanged callbacks must not schedule another session: a sync
	// applying its own remote ops is not new local work.
	applying atomic.Int32

	dirtyMu        sync.Mutex
	dirtyPending   bool
	dirtyTimer     *time.Timer
	dirtyDocs      map[string]struct{}
	dirtyFull      bool
	lastFlushByDoc map[string]time.Time
	loadErr        error
}

func NewPairedHostManager(reg *HostRegistry, svc core.DocService, cfg PairedHostManagerConfig) *PairedHostManager {
	if reg == nil {
		reg = NewHostRegistry("")
	}
	return &PairedHostManager{
		cfg:      cfg.withDefaults(),
		registry: reg,
		svc:      svc,
		workers:  make(map[string]*PairedHostWorker),
	}
}

// start loads the registry and starts one worker per persisted host. A
// corrupt file reports one notice and leaves a usable, empty manager. With no
// hosts it opens no socket and starts no goroutine beyond the caller's wait.
func (m *PairedHostManager) start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return nil
	}
	m.ctx, m.cancel = context.WithCancel(ctx)
	m.workers = make(map[string]*PairedHostWorker)
	m.mu.Unlock()

	loadErr := m.registry.load()
	m.mu.Lock()
	m.loadErr = loadErr
	m.mu.Unlock()
	if loadErr != nil {
		m.cfg.Notice("远端 host 列表损坏，已跳过："+loadErr.Error(), true)
	}
	for _, rec := range m.registry.list() {
		m.startWorker(rec)
	}
	return loadErr
}

// stop cancels every worker and waits for their sessions to end.
func (m *PairedHostManager) stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	workers := make([]*PairedHostWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.workers = make(map[string]*PairedHostWorker)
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
	m.dirtyDocs = nil
	m.dirtyFull = false
	m.lastFlushByDoc = nil
	m.dirtyMu.Unlock()
}

func (m *PairedHostManager) startWorker(rec HostRecord) {
	m.mu.Lock()
	if m.cancel == nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	w := &PairedHostWorker{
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
func (m *PairedHostManager) addHost(uri string) (HostRecord, error) {
	if m.cfg.ReadOnlyRegistry {
		return HostRecord{}, errors.New("app: the peer registry is read-only")
	}
	rec, err := HostRecordFromURI(uri, m.cfg.Now())
	if err != nil {
		return HostRecord{}, err
	}
	if current, ok := m.registry.get(rec.HostID); ok && current.Local {
		return HostRecord{}, errors.New("本机 host 已通过本地连接接入")
	}
	m.stopWorker(rec.HostID)
	if err := m.registry.upsert(rec); err != nil {
		return rec, err
	}
	m.startWorker(rec)
	return rec, nil
}

func (m *PairedHostManager) AddLocalHost(rec HostRecord) error {
	if !rec.Local {
		return errors.New("app: expected a local host record")
	}
	if err := m.registry.upsert(rec); err != nil {
		return err
	}
	m.stopWorker(rec.HostID)
	m.startWorker(rec)
	return nil
}

// removeHost stops the worker and forgets the record.
func (m *PairedHostManager) removeHost(hostID string) error {
	if m.cfg.ReadOnlyRegistry {
		return errors.New("app: the peer registry is read-only")
	}
	if current, ok := m.registry.get(hostID); ok && current.Local {
		return errors.New("本机 host 由桌面应用自动连接")
	}
	m.stopWorker(hostID)
	return m.registry.remove(hostID)
}

// stopWorker stops one worker and removes it from the live map.
func (m *PairedHostManager) stopWorker(hostID string) {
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
func (m *PairedHostManager) transportFor(hostID string) core.Transport {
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
func (m *PairedHostManager) hostTransport(ctx context.Context, hostID string) (core.Transport, bool, error) {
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

func (m *PairedHostManager) openTunnel(ctx context.Context, hostID, host string, port int) (core.StreamConn, error) {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		if _, ok := m.registry.get(hostID); !ok {
			return nil, fmt.Errorf("app: unknown remote host %q", hostID)
		}
		return nil, fmt.Errorf("app: remote host %q is not running", hostID)
	}
	return w.openTunnel(ctx, host, port)
}

// syncNow schedules an immediate session for one host.
func (m *PairedHostManager) syncNow(hostID string) error {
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
func (m *PairedHostManager) states() []PairedHostState {
	records := m.registry.list()
	m.mu.Lock()
	workers := make(map[string]*PairedHostWorker, len(m.workers))
	for id, w := range m.workers {
		workers[id] = w
	}
	m.mu.Unlock()

	states := make([]PairedHostState, 0, len(records))
	for _, rec := range records {
		state := PairedHostState{
			HostID:      rec.HostID,
			Name:        rec.Name,
			Kind:        rec.Kind,
			Addrs:       append([]string(nil), rec.Addrs...),
			WorkspaceID: rec.WorkspaceID,
			Local:       rec.Local,
			Socket:      rec.Socket,
		}
		if rec.PairedAtMS > 0 {
			state.PairedAt = time.UnixMilli(rec.PairedAtMS)
		}
		if rec.LastSeenMS > 0 {
			state.LastSeen = time.UnixMilli(rec.LastSeenMS)
		}
		if w := workers[rec.HostID]; w != nil {
			state.Connected, state.LastError, state.LastSync, state.LastSeen, state.DocsExchanged = w.snapshot(state.LastSeen)
			state.Version = w.hostVersion()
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
func (m *PairedHostManager) stateFor(hostID string) PairedHostState {
	for _, state := range m.states() {
		if state.HostID == hostID {
			return state
		}
	}
	return PairedHostState{HostID: hostID}
}

// documentChanged routes local document writes into a leading-edge immediate
// sync trigger followed by a trailing throttle window for bursts. Writes this
// manager is itself importing are ignored: they are remote state arriving, not
// local work to push.
func (m *PairedHostManager) documentChanged(docID string) {
	if m.applying.Load() > 0 {
		return
	}
	m.mu.Lock()
	running := m.cancel != nil
	m.mu.Unlock()
	if !running {
		return
	}
	now := m.cfg.Now()
	m.dirtyMu.Lock()
	key := docID
	if docID == "" {
		m.dirtyFull = true
		key = "*"
	} else {
		if m.dirtyDocs == nil {
			m.dirtyDocs = make(map[string]struct{})
		}
		m.dirtyDocs[docID] = struct{}{}
	}
	last := m.lastFlushByDoc[key]
	elapsed := now.Sub(last)
	if last.IsZero() || elapsed >= m.cfg.TriggerDelay {
		if m.dirtyTimer != nil {
			m.dirtyTimer.Stop()
			m.dirtyTimer = nil
		}
		m.dirtyPending = false
		if m.lastFlushByDoc == nil {
			m.lastFlushByDoc = make(map[string]time.Time)
		}
		docs, full := m.drainDirtyLocked()
		for _, id := range docs {
			m.lastFlushByDoc[id] = now
		}
		if full {
			m.lastFlushByDoc["*"] = now
		}
		m.dirtyMu.Unlock()
		m.notifyWorkers(docs, full)
		return
	}
	if m.dirtyPending {
		m.dirtyMu.Unlock()
		return
	}
	m.dirtyPending = true
	wait := m.cfg.TriggerDelay - elapsed
	m.dirtyTimer = time.AfterFunc(wait, m.flushDirty)
	m.dirtyMu.Unlock()
}

func (m *PairedHostManager) drainDirtyLocked() ([]string, bool) {
	full := m.dirtyFull
	m.dirtyFull = false
	var docs []string
	if len(m.dirtyDocs) > 0 {
		docs = make([]string, 0, len(m.dirtyDocs))
		for id := range m.dirtyDocs {
			docs = append(docs, id)
		}
		m.dirtyDocs = nil
	}
	return docs, full
}

func (m *PairedHostManager) flushDirty() {
	now := m.cfg.Now()
	m.dirtyMu.Lock()
	m.dirtyPending = false
	m.dirtyTimer = nil
	docs, full := m.drainDirtyLocked()
	if m.lastFlushByDoc == nil {
		m.lastFlushByDoc = make(map[string]time.Time)
	}
	for _, id := range docs {
		m.lastFlushByDoc[id] = now
	}
	if full {
		m.lastFlushByDoc["*"] = now
	}
	m.dirtyMu.Unlock()
	m.notifyWorkers(docs, full)
}

func (m *PairedHostManager) notifyWorkers(docs []string, full bool) {
	m.mu.Lock()
	workers := make([]*PairedHostWorker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}
	m.mu.Unlock()
	for _, w := range workers {
		w.wakeDirty(docs, full)
	}
}

func (m *PairedHostManager) beginApply() { m.applying.Add(1) }
func (m *PairedHostManager) endApply()   { m.applying.Add(-1) }

// PairedHostWorker owns one host's connection and session loop.
type PairedHostWorker struct {
	mgr    *PairedHostManager
	record HostRecord

	trigger chan struct{}
	done    chan struct{}
	cancel  context.CancelFunc

	dirtyMu   sync.Mutex
	dirtyDocs map[string]struct{}
	forceFull bool

	mu              sync.Mutex
	connected       bool
	lastErr         string
	lastSync        time.Time
	lastSeen        time.Time
	docs            int
	version         string
	mismatchNoticed bool
	// transport is the shared transport this host's logical connections ride.
	// The worker builds it on first need and keeps it across session errors,
	// so the live chat link's stream survives a failed sync session. It is
	// closed when the worker's run exits, or when this transport's own
	// OpenClient failed.
	transport       core.Transport
	tunnelTransport core.Transport
	// stopped is set when the worker is shutting down (or has shut down), so
	// acquireTransport never builds a transport no one will close.
	stopped bool
}

// sharedTransport returns the live transport, or nil before it is first
// published and after it was dropped.
func (w *PairedHostWorker) sharedTransport() core.Transport {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.transport
}

// acquireTransport returns this host's one transport, building and publishing
// it on first use. Publishing before the first handshake finishes is the
// point: the live chat link can then open its stream on the same transport
// during the launch race instead of dialing a connection that would never
// merge with the worker's.
func (w *PairedHostWorker) acquireTransport(ctx context.Context) (core.Transport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil, model.ErrClientClosed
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
func (w *PairedHostWorker) dropTransport() {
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
func (w *PairedHostWorker) closeTransport() {
	w.mu.Lock()
	transport := w.transport
	tunnel := w.tunnelTransport
	w.transport = nil
	w.tunnelTransport = nil
	w.stopped = true
	w.mu.Unlock()
	if transport != nil {
		_ = transport.Close()
	}
	if tunnel != nil {
		_ = tunnel.Close()
	}
}

func (w *PairedHostWorker) openTunnel(ctx context.Context, host string, port int) (core.StreamConn, error) {
	cfg, err := w.clientConfig()
	if err != nil {
		return nil, err
	}
	transport, err := w.acquireTransport(ctx)
	if err != nil {
		return nil, err
	}
	if opener, ok := transport.(core.TunnelOpener); ok {
		stream, err := opener.OpenTunnel(ctx, cfg, host, port)
		if !errors.Is(err, model.ErrTunnelNeedsDirect) {
			return stream, err
		}
	}
	direct, err := w.directTunnelTransport()
	if err != nil {
		return nil, err
	}
	opener, ok := direct.(core.TunnelOpener)
	if !ok {
		return nil, model.ErrTunnelNeedsDirect
	}
	return opener.OpenTunnel(ctx, cfg, host, port)
}

func (w *PairedHostWorker) directTunnelTransport() (core.Transport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return nil, model.ErrClientClosed
	}
	if w.tunnelTransport != nil {
		return w.tunnelTransport, nil
	}
	transport := w.mgr.cfg.DirectTransport()
	w.tunnelTransport = transport
	return transport, nil
}

func (w *PairedHostWorker) wake() {
	w.dirtyMu.Lock()
	w.forceFull = true
	w.dirtyMu.Unlock()
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

func (w *PairedHostWorker) wakeDirty(docs []string, full bool) {
	w.dirtyMu.Lock()
	if full || len(docs) == 0 {
		w.forceFull = true
	} else {
		if w.dirtyDocs == nil {
			w.dirtyDocs = make(map[string]struct{}, len(docs))
		}
		for _, id := range docs {
			w.dirtyDocs[id] = struct{}{}
		}
	}
	w.dirtyMu.Unlock()
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

func (w *PairedHostWorker) takeDirty() ([]string, bool) {
	w.dirtyMu.Lock()
	defer w.dirtyMu.Unlock()
	full := w.forceFull
	w.forceFull = false
	var docs []string
	if len(w.dirtyDocs) > 0 {
		docs = make([]string, 0, len(w.dirtyDocs))
		for id := range w.dirtyDocs {
			docs = append(docs, id)
		}
		w.dirtyDocs = nil
	}
	return docs, full
}

func (w *PairedHostWorker) stop() {
	w.mu.Lock()
	w.stopped = true
	w.mu.Unlock()
	w.cancel()
}

// snapshot overlays the live state on a record-derived state.
func (w *PairedHostWorker) snapshot(lastSeen time.Time) (bool, string, time.Time, time.Time, int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastSeen.After(lastSeen) {
		lastSeen = w.lastSeen
	}
	return w.connected, w.lastErr, w.lastSync, lastSeen, w.docs
}

func (w *PairedHostWorker) setConnected(connected bool) {
	w.mu.Lock()
	w.connected = connected
	w.mu.Unlock()
}

func (w *PairedHostWorker) setError(err error) {
	w.mu.Lock()
	if err == nil {
		w.lastErr = ""
	} else {
		w.lastErr = TruncateUTF8(err.Error(), 2048)
	}
	w.mu.Unlock()
}

func (w *PairedHostWorker) setSynced(docs int) {
	now := w.mgr.cfg.Now()
	w.mu.Lock()
	w.lastErr = ""
	w.lastSync = now
	w.lastSeen = now
	w.docs = docs
	w.mu.Unlock()
}

func (w *PairedHostWorker) setLastSeen(at time.Time) {
	w.mu.Lock()
	w.lastSeen = at
	w.mu.Unlock()
}

func (w *PairedHostWorker) setVersion(version string) {
	version = strings.TrimSpace(version)
	w.mu.Lock()
	w.version = version
	w.mu.Unlock()
}

func (w *PairedHostWorker) hostVersion() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.version
}

// noticeMismatch says once per manager run that this host cannot sync. Later
// retries stay quiet; the settings row keeps the last error.
func (w *PairedHostWorker) noticeMismatch() {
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
	w.mgr.cfg.Notice(fmt.Sprintf("远端 host %q 属于另一个工作区，本机工作区无法加入（只有空工作区可以加入），已跳过同步", name), true)
}

func (w *PairedHostWorker) displayName() string {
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
func (w *PairedHostWorker) workspaceReady() error {
	if w.mgr.svc == nil {
		return ErrLocalDocumentsUnavailable
	}
	local := w.mgr.svc.WorkspaceID()
	if local == "" {
		return ErrLocalDocumentsUnavailable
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
		if errors.Is(err, model.ErrWorkspaceNotEmpty) || errors.Is(err, model.ErrWorkspaceJoined) {
			return fmt.Errorf("%w: host %s workspace %s, local %s",
				errRemoteWorkspaceMismatch, w.displayName(), hostWorkspace, local)
		}
		return fmt.Errorf("app: adopt host %s workspace %s: %w", w.displayName(), hostWorkspace, err)
	}
	return nil
}

func (w *PairedHostWorker) clientConfig() (core.ClientConfig, error) {
	return remoteClientConfig(w.record, w.mgr.cfg.DialTimeout)
}

// dialSpec is one record as the primitives remote builds a dial config from.
// The link is one stable group id per paired host: the sync connection and the
// live chat connection join one relay slot even when they were opened by
// different code paths.
func dialSpec(record HostRecord, dialTimeout time.Duration) core.DialSpec {
	return core.DialSpec{
		Local:           record.Local,
		Socket:          record.Socket,
		Addrs:           record.Addrs,
		CertFingerprint: record.CertFingerprint,
		DeviceID:        record.DeviceID,
		DeviceName:      core.LocalHostname(),
		Link:            remoteLinkID(record.HostID),
		RelayURL:        record.RelayURL,
		Room:            record.Room,
		DialTimeout:     dialTimeout,
	}
}

// withPairingKey fills in the record's pairing secret, which only a dial that
// handshakes needs: a record whose secret is unusable is refused here instead
// of dialed with none. A local record has no key.
func withPairingKey(spec core.DialSpec, record HostRecord) (core.DialSpec, error) {
	if spec.Local {
		return spec, nil
	}
	psk, err := record.pairingPSK()
	if err != nil {
		return core.DialSpec{}, err
	}
	spec.PSK = psk
	return spec, nil
}

// remoteClientConfig is the handshake and budget half of a paired record's dial
// config. The relay is not part of it — remoteRelayConfig carries it and the
// transport (or remoteDialConfig, for a single-connection dial) decides when to
// try it.
func remoteClientConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	spec, err := withPairingKey(dialSpec(record, dialTimeout), record)
	if err != nil {
		return core.ClientConfig{}, err
	}
	return clientConfigFor(spec)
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
func remoteDialConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	spec, err := withPairingKey(dialSpec(record, dialTimeout), record)
	if err != nil {
		return core.ClientConfig{}, err
	}
	return dialConfigFor(spec)
}

// run is the worker state machine: connect the host's one transport, then run
// a session immediately and again every reconcile interval or on a
// document-change trigger. A failed session reopens a sync Client on the same
// transport; only the transport's own OpenClient failure retires it. A failed
// dial starts the backoff ladder at 1s and doubles it to 30s.
func (w *PairedHostWorker) run(ctx context.Context) {
	defer close(w.done)
	// One transport per run, shared with this host's live chat link. It is
	// what makes two logical connections cost one relay slot (and, direct,
	// one QUIC connection); each Client on it still runs its own handshake,
	// budget and event channel. It outlives every session error and is closed
	// exactly once here.
	defer w.closeTransport()
	cfg := w.mgr.cfg
	backoff := cfg.InitialBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		if err := w.workspaceReady(); err != nil {
			w.setError(err)
			w.noticeMismatch()
			if !w.waitFor(ctx, cfg.ReconcileEvery) {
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
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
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
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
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
			backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
			continue
		}
		w.setConnected(true)
		w.setError(nil)
		now := cfg.Now()
		w.setLastSeen(now)
		if !cfg.ReadOnlyRegistry {
			_ = w.mgr.registry.touch(w.record.HostID, now.UnixMilli())
		}

		// Attachment work follows this connection, never the next host: the
		// pump and the pass share one transfer object, so their chunks are
		// serialized per host. The pump stops whenever this client is closed.
		blobs := NewBlobTransfer(w.mgr.svc, w.record.HostID)
		pumpCtx, stopPump := context.WithCancel(ctx)
		pumpDone := make(chan struct{})
		go func() {
			defer close(pumpDone)
			blobs.RunEventPump(pumpCtx, client)
		}()
		stopBlobPump := func() {
			stopPump()
			<-pumpDone
		}

		var knownHostVV map[string]doc.VV
		for {
			dirtyDocs, forceFull := w.takeDirty()
			var (
				docs    int
				sessErr error
			)
			if knownHostVV != nil && !forceFull && len(dirtyDocs) > 0 {
				docs, sessErr = w.runDirtySession(ctx, client, dirtyDocs, knownHostVV)
			} else {
				dirtyDocs = nil
				knownHostVV = make(map[string]doc.VV)
				docs, sessErr = w.runFullSession(ctx, client, knownHostVV)
				if sessErr != nil {
					knownHostVV = nil
				}
			}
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
					wait = cfg.ReconcileEvery
				}
				if !w.waitFor(ctx, wait) {
					return
				}
				if !mismatch {
					backoff = nextRemoteHostBackoff(backoff, cfg.MaxBackoff)
				}
				break
			}
			backoff = cfg.InitialBackoff
			// One sequential attachment pass after a successful session. For a
			// dirty-doc fast push, scope the pass to only those dirty docs.
			if len(dirtyDocs) > 0 {
				blobs.RunPassForDocs(ctx, client, dirtyDocs)
			} else {
				blobs.RunPass(ctx, client)
			}
			w.setSynced(docs)
			ok, periodic := w.waitForReconcile(ctx, cfg.ReconcileEvery)
			if !ok {
				stopBlobPump()
				_ = client.Close()
				w.setConnected(false)
				return
			}
			if periodic {
				w.dirtyMu.Lock()
				w.forceFull = true
				w.dirtyMu.Unlock()
			}
		}
	}
}

// waitFor sleeps for d, wakes early on a trigger, and reports false when the
// worker is stopping.
func (w *PairedHostWorker) waitFor(ctx context.Context, d time.Duration) bool {
	ok, _ := w.waitForReconcile(ctx, d)
	return ok
}

func (w *PairedHostWorker) waitForReconcile(ctx context.Context, d time.Duration) (ok bool, periodic bool) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, false
	case <-w.trigger:
		return true, false
	case <-timer.C:
		return true, true
	}
}

// runFullSession performs one hello/plan/pull/push exchange over an established
// client and records the host's version vectors in knownHostVV.
func (w *PairedHostWorker) runFullSession(ctx context.Context, client core.PairedClient, knownHostVV map[string]doc.VV) (int, error) {
	if w.mgr.svc == nil {
		return 0, ErrLocalDocumentsUnavailable
	}
	store := newClientSyncStore(w.mgr.svc, w.record.HostID, w.mgr.beginApply, w.mgr.endApply)
	if store == nil {
		return 0, ErrLocalDocumentsUnavailable
	}
	engine := localsync.New(store, w.mgr.svc.WorkspaceID(), w.mgr.svc.DeviceID())
	session := NewSyncSession(client, engine, store)
	// The pairing link named the host's document device; a snapshot or hello
	// naming another device is a different host and is refused.
	session.BindPeerDevice(w.record.HostID)
	session.SetKnownHostVV(knownHostVV)
	docs, err := session.Run(ctx)
	if hello, ok := client.Hello(); ok {
		w.setVersion(hello.ServerVersion)
	}
	return docs, err
}

// runDirtySession pushes only the locally changed documents over an established
// client using the connection's knownHostVV map.
func (w *PairedHostWorker) runDirtySession(ctx context.Context, client core.PairedClient, docIDs []string, knownHostVV map[string]doc.VV) (int, error) {
	if w.mgr.svc == nil {
		return 0, ErrLocalDocumentsUnavailable
	}
	store := newClientSyncStore(w.mgr.svc, w.record.HostID, w.mgr.beginApply, w.mgr.endApply)
	if store == nil {
		return 0, ErrLocalDocumentsUnavailable
	}
	engine := localsync.New(store, w.mgr.svc.WorkspaceID(), w.mgr.svc.DeviceID())
	session := NewSyncSession(client, engine, store)
	session.BindPeerDevice(w.record.HostID)
	session.SetKnownHostVV(knownHostVV)
	return session.PushDirty(ctx, docIDs)
}

// isRemoteWorkspaceMismatch reports a workspace refusal from either side.
func isRemoteWorkspaceMismatch(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRemoteWorkspaceMismatch) {
		return true
	}
	var protocolErr *model.ProtocolError
	if errors.As(err, &protocolErr) && protocolErr.Code == "workspace_mismatch" {
		return true
	}
	var workspaceErr *localsync.WorkspaceError
	return errors.As(err, &workspaceErr)
}

// HostsPath returns hosts.json's location: an explicit JIJM_HOSTS, else next
// to mobile.json in the config directory. It matches the desktop's path so a
// headless host and the app read the same pairing records.
func HostsPath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_HOSTS")); p != "" {
		return p
	}
	settings := core.SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "hosts.json")
}

// StartPairedHosts opens the default hosts.json registry and starts one
// client worker per persisted host. A missing registry is empty; a corrupt
// one is reported once through notice and leaves the manager usable so a new
// pairing can replace it. The returned manager owns background workers until
// Stop is called.
func StartPairedHosts(ctx context.Context, svc core.DocService, notice func(text string, isErr bool)) *PairedHostManager {
	mgr := NewPairedHostManager(NewHostRegistry(HostsPath()), svc, ManagerConfig{Notice: notice})
	_ = mgr.Start(ctx)
	return mgr
}

// Start is the exported lifecycle entry. It loads hosts.json and starts one
// worker per record. Calling Start twice is a no-op.
func (m *PairedHostManager) Start(ctx context.Context) error { return m.start(ctx) }

func (m *PairedHostManager) ReloadRegistry() error {
	if !m.cfg.ReadOnlyRegistry {
		return errors.New("app: reload requires a read-only peer registry")
	}
	next := NewHostRegistry(m.registry.path)
	if err := next.load(); err != nil {
		return err
	}
	m.registry.mu.Lock()
	previous := m.registry.hosts
	m.registry.hosts = next.hosts
	m.registry.mu.Unlock()
	for id, old := range previous {
		record := next.hosts[id]
		old.LastSeenMS = record.LastSeenMS
		if !reflect.DeepEqual(old, record) {
			m.stopWorker(id)
			if record.HostID != "" {
				m.startWorker(record)
			}
		}
	}
	for id, record := range next.hosts {
		if _, existed := previous[id]; !existed {
			m.startWorker(record)
		}
	}
	return nil
}

// Stop cancels every worker, waits for its session to end, and stops the
// document-change debounce. It is safe to call more than once.
func (m *PairedHostManager) Stop() { m.stop() }

// DocumentChanged debounces one local document write into a sync trigger. A
// write this manager is itself importing is ignored.
func (m *PairedHostManager) DocumentChanged(docID string) { m.documentChanged(docID) }

// AddHost parses one jijm://pair link, persists it, and starts or replaces
// that host's worker.
func (m *PairedHostManager) AddHost(uri string) (HostRecord, error) { return m.addHost(uri) }

// RemoveHost stops one host's worker and forgets its record.
func (m *PairedHostManager) RemoveHost(hostID string) error { return m.removeHost(hostID) }

// SyncNow schedules an immediate session for one host.
func (m *PairedHostManager) SyncNow(hostID string) error { return m.syncNow(hostID) }

// FillHostName backfills a pairing record's display name from the synced
// workspace (see HostRegistry.fillName). False when the record already has
// a name, is the local host, or is unknown.
func (m *PairedHostManager) FillHostName(hostID, name string) bool {
	return m.registry.fillName(hostID, name)
}

// States lists every persisted host with its live state, sorted by name.
func (m *PairedHostManager) States() []PairedHostState { return m.states() }

// StateFor returns one host's state without building the whole list.
func (m *PairedHostManager) StateFor(hostID string) PairedHostState { return m.stateFor(hostID) }

// TransportFor returns one host's live shared transport, or nil before it is
// built. A live chat link opens its logical connection on it.
func (m *PairedHostManager) TransportFor(hostID string) core.Transport {
	return m.transportFor(hostID)
}

// HostTransport returns one host's shared transport, building it through that
// host's worker on first use. ok is false when the host has no running worker.
func (m *PairedHostManager) HostTransport(ctx context.Context, hostID string) (core.Transport, bool, error) {
	return m.hostTransport(ctx, hostID)
}

func (m *PairedHostManager) OpenTunnel(ctx context.Context, hostID, host string, port int) (core.StreamConn, error) {
	return m.openTunnel(ctx, hostID, host, port)
}

// HostTunnelDirect reports whether hostID can be reached without the relay, so
// a client can mirror the host's loopback apps on its own.
func (m *PairedHostManager) HostTunnelDirect(hostID string) bool {
	rec, ok := m.registry.get(hostID)
	if !ok {
		return false
	}
	return rec.Local || len(rec.Addrs) > 0
}

// ParseHostURI turns a pairing link into a persistable record without adding
// it. It is exposed for callers that want to show a pairing before saving it.
func ParseHostURI(uri string, now time.Time) (HostRecord, error) {
	return HostRecordFromURI(uri, now)
}

// HostRecords returns every persisted record, sorted by name then id.
func (m *PairedHostManager) HostRecords() []HostRecord { return m.registry.list() }

// LoadError reports the last registry load failure. A manager with an error
// is still usable and can add a new host.
func (m *PairedHostManager) LoadError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadErr
}

// Registry wrappers keep the on-disk format usable from outside the package.
func (r *HostRegistry) Load() error                           { return r.load() }
func (r *HostRegistry) List() []HostRecord                    { return r.list() }
func (r *HostRegistry) Get(hostID string) (HostRecord, bool)  { return r.get(hostID) }
func (r *HostRegistry) Upsert(rec HostRecord) error           { return r.upsert(rec) }
func (r *HostRegistry) Remove(hostID string) error            { return r.remove(hostID) }
func (r *HostRegistry) Touch(hostID string, atMS int64) error { return r.touch(hostID, atMS) }

// InstallDocumentHook routes local document writes to DocumentChanged,
// optionally after another consumer's callback. A headless host that also
// runs a chat executor passes its own callback as chain; the manager debounce
// still runs after it.
func (m *PairedHostManager) InstallDocumentHook(svc core.DocService, chain func(docID string)) {
	if svc == nil {
		return
	}
	svc.SetDocumentChangeHook(func(docID string) {
		if chain != nil {
			chain(docID)
		}
		m.DocumentChanged(docID)
	})
}

// Config returns the manager's effective dial and timing configuration.
func (m *PairedHostManager) Config() PairedHostManagerConfig {
	if m == nil {
		return PairedHostManagerConfig{}.withDefaults()
	}
	return m.cfg
}

// Record returns one persisted host record.
func (m *PairedHostManager) Record(hostID string) (HostRecord, bool) {
	if m == nil {
		return HostRecord{}, false
	}
	return m.registry.get(hostID)
}

// Records returns every persisted host record, sorted by name then id.
func (m *PairedHostManager) Records() []HostRecord {
	if m == nil {
		return nil
	}
	return m.registry.list()
}

// BeginApply and EndApply bracket document writes the manager is importing,
// suppressing its own document-change trigger while the sync applies remote
// state.
func (m *PairedHostManager) BeginApply() { m.beginApply() }
func (m *PairedHostManager) EndApply()   { m.endApply() }

// ClientConfig is the handshake half of one record's dial config without the
// relay candidate.
func ClientConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return remoteClientConfig(record, dialTimeout)
}

// RelayIPCConfig is one record's dial spec when it has a relay
// candidate (both URL and room), if it has one.
func RelayIPCConfig(record HostRecord, dialTimeout time.Duration) (core.DialSpec, bool) {
	if record.Local || record.RelayURL == "" || record.Room == "" {
		return core.DialSpec{}, false
	}
	return dialSpec(record, dialTimeout), true
}

// DialConfig is the whole single-connection pairing config: direct addresses,
// then the relay candidate.
func DialConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return remoteDialConfig(record, dialTimeout)
}

// NextBackoff doubles one dial-backoff delay and caps it at max.
func NextBackoff(current, max time.Duration) time.Duration {
	return nextRemoteHostBackoff(current, max)
}

// IsProductionDial reports whether fn is the production dial itself rather than an
// injected test or fixture seam.
func IsProductionDial(fn func(context.Context, core.ClientConfig) (core.PairedClient, error)) bool {
	return isProductionDial(fn)
}
