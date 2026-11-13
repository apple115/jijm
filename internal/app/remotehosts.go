package app

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("app: encode remote hosts: %w", err)
	}
	const mode = 0o600
	dir := filepath.Dir(r.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("app: create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".hosts-*")
	if err != nil {
		return fmt.Errorf("app: create remote hosts temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("app: write remote hosts: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("app: chmod remote hosts: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("app: fsync remote hosts: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("app: close remote hosts: %w", err)
	}
	if err := os.Rename(tmpName, r.path); err != nil {
		return fmt.Errorf("app: replace remote hosts: %w", err)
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
	if c.now == nil {
		c.now = time.Now
	}
	if c.notice == nil {
		c.notice = func(string, bool) {}
	}
	return c
}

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
}

func (w *remoteHostWorker) wake() {
	select {
	case w.trigger <- struct{}{}:
	default:
	}
}

func (w *remoteHostWorker) stop() { w.cancel() }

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

// remoteClientConfig builds the dial config a paired record describes. The
// sync worker and the live chat link share it so both connect the same way.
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
	// A paired relay is one more candidate, tried only after every direct
	// address fails. validate() refuses a record with just one of the two
	// fields, so both present means relay details exist and both empty means
	// the direct-only config stays exactly as it was.
	if record.RelayURL != "" && record.Room != "" {
		relay := remote.RelayClientConfig{
			URL:  record.RelayURL,
			Room: record.Room,
		}
		if dialTimeout > 0 {
			relay.ConnectTimeout = dialTimeout
		}
		cfg = remote.ClientConfigWithRelay(cfg, relay)
	}
	return cfg, nil
}

// run is the worker state machine: dial with backoff, keep one connection,
// run a session immediately and again every reconcile interval or on a
// document-change trigger. A failed dial or a dead connection starts the
// backoff ladder at 1s and doubles it to 30s.
func (w *remoteHostWorker) run(ctx context.Context) {
	defer close(w.done)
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
		client, err := cfg.dial(ctx, clientCfg)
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
	store := &clientSyncStore{svc: w.mgr.svc, mgr: w.mgr, hostID: w.record.HostID}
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
