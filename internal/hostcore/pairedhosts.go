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

const hostsVersion = 1

type hostsFile struct {
	Version int          `json:"version"`
	Hosts   []HostRecord `json:"hosts"`
}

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

	Local  bool   `json:"local,omitempty"`
	Socket string `json:"socket,omitempty"`
}

func (r HostRecord) clone() HostRecord {
	out := r
	out.Addrs = append([]string(nil), r.Addrs...)
	return out
}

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

func (r HostRecord) validate() error {
	if !core.IsHexID(r.HostID, 16) {
		return fmt.Errorf("app: remote host id %q is not 16 lowercase hex", r.HostID)
	}
	switch r.Kind {
	case "macos", "linux", "vps", "windows":
	default:
		return fmt.Errorf("app: remote host kind %q is not macos, linux, vps or windows", r.Kind)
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

type HostRegistry struct {
	path  string
	mu    sync.Mutex
	hosts map[string]HostRecord
	local *HostRecord
}

func NewHostRegistry(path string) *HostRegistry {
	return &HostRegistry{path: path, hosts: make(map[string]HostRecord)}
}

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

func (r *HostRegistry) get(hostID string) (HostRecord, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && r.local.HostID == hostID {
		return r.local.clone(), true
	}
	rec, ok := r.hosts[hostID]
	return rec.clone(), ok
}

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

	if strings.TrimSpace(rec.Name) == "" {
		if current, ok := r.hosts[rec.HostID]; ok && strings.TrimSpace(current.Name) != "" {
			rec.Name = current.Name
		}
	}
	r.hosts[rec.HostID] = rec.clone()
	return r.saveLocked()
}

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

func (r *HostRegistry) remove(hostID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.hosts[hostID]; !ok {
		return fmt.Errorf("app: unknown remote host %q", hostID)
	}
	delete(r.hosts, hostID)
	return r.saveLocked()
}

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

func (r *HostRegistry) setWorkspaceID(hostID, workspaceID string) bool {
	workspaceID = strings.TrimSpace(workspaceID)
	if workspaceID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.local != nil && r.local.HostID == hostID {
		return false
	}
	rec, ok := r.hosts[hostID]
	if !ok || rec.WorkspaceID == workspaceID {
		return false
	}
	rec.WorkspaceID = workspaceID
	r.hosts[hostID] = rec
	_ = r.saveLocked()
	return true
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

type PairedHostState struct {
	HostID      string
	Name        string
	Kind        string
	Version     string
	Addrs       []string
	WorkspaceID string

	Local     bool
	Socket    string
	PairedAt  time.Time
	Connected bool

	LastError string

	LastSync time.Time

	LastSeen time.Time

	DocsExchanged int
}

type ManagerConfig = PairedHostManagerConfig

type PairedHostManagerConfig struct {
	Dial             func(context.Context, core.ClientConfig) (core.PairedClient, error)
	InitialBackoff   time.Duration
	MaxBackoff       time.Duration
	ReconcileEvery   time.Duration
	TriggerDelay     time.Duration
	ReadOnlyRegistry bool

	Transport       func(context.Context, HostRecord) (core.Transport, error)
	DirectTransport func() core.Transport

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

		return c.DirectTransport(), nil
	}
	return dialTransport{open: c.Dial}, nil
}

func isProductionDial(fn func(context.Context, core.ClientConfig) (core.PairedClient, error)) bool {
	if fn == nil {
		return true
	}
	return reflect.ValueOf(fn).Pointer() == reflect.ValueOf(dialPairedHost).Pointer()
}

type dialTransport struct {
	open func(context.Context, core.ClientConfig) (core.PairedClient, error)
}

func (t dialTransport) OpenClient(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return t.open(ctx, cfg)
}

func (t dialTransport) Close() error { return nil }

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

var errRemoteWorkspaceMismatch = errors.New("app: remote host belongs to another workspace")

type PairedHostManager struct {
	cfg      PairedHostManagerConfig
	registry *HostRegistry
	svc      core.DocService

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	workers map[string]*PairedHostWorker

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

func (m *PairedHostManager) transportFor(hostID string) core.Transport {
	m.mu.Lock()
	w := m.workers[hostID]
	m.mu.Unlock()
	if w == nil {
		return nil
	}
	return w.sharedTransport()
}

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

func (m *PairedHostManager) stateFor(hostID string) PairedHostState {
	for _, state := range m.states() {
		if state.HostID == hostID {
			return state
		}
	}
	return PairedHostState{HostID: hostID}
}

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

	transport       core.Transport
	tunnelTransport core.Transport

	stopped bool
}

func (w *PairedHostWorker) sharedTransport() core.Transport {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.transport
}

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

func (w *PairedHostWorker) dropTransport() {
	w.mu.Lock()
	transport := w.transport
	w.transport = nil
	w.mu.Unlock()
	if transport != nil {
		_ = transport.Close()
	}
}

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
	w.mgr.cfg.Notice(fmt.Sprintf("远端 host %q 的工作区与本机不一致（对方非空或已加入其它工作区），已拒绝同步", name), true)
}

func (w *PairedHostWorker) displayName() string {
	if w.record.Name != "" {
		return w.record.Name
	}
	return w.record.HostID
}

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
		// The local workspace is already established, so it cannot adopt
		// the record's workspace id. That alone is not a refusal: the
		// record's id may belong to a brand-new empty host that will
		// adopt this workspace during sync hello, while an established
		// host in another workspace rejects the hello before any
		// document is exchanged. Authentication already happened by
		// the time sync starts, so let the dial proceed and let the
		// sync layer negotiate workspace membership.
		return nil
	}

	if err := w.mgr.svc.AdoptWorkspace(hostWorkspace); err != nil {
		if errors.Is(err, model.ErrWorkspaceNotEmpty) || errors.Is(err, model.ErrWorkspaceJoined) {
			return fmt.Errorf("%w: host %s workspace %s, local %s",
				errRemoteWorkspaceMismatch, w.displayName(), hostWorkspace, local)
		}
		return fmt.Errorf("app: adopt host %s workspace %s: %w", w.displayName(), hostWorkspace, err)
	}
	return nil
}

// rememberSyncedWorkspace records the workspace that a successful sync
// session actually negotiated. A brand-new empty host adopts the local
// workspace id during hello, so the pairing record's original
// (freshly generated) id must be replaced or every later round would
// compare against a workspace nobody belongs to anymore.
func (w *PairedHostWorker) rememberSyncedWorkspace() {
	if w.mgr.svc == nil {
		return
	}
	local := w.mgr.svc.WorkspaceID()
	if local == "" || local == w.record.WorkspaceID {
		return
	}
	w.record.WorkspaceID = local
	if !w.mgr.cfg.ReadOnlyRegistry {
		w.mgr.registry.setWorkspaceID(w.record.HostID, local)
	}
}

func (w *PairedHostWorker) clientConfig() (core.ClientConfig, error) {
	return remoteClientConfig(w.record, w.mgr.cfg.DialTimeout)
}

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

func remoteClientConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	spec, err := withPairingKey(dialSpec(record, dialTimeout), record)
	if err != nil {
		return core.ClientConfig{}, err
	}
	return clientConfigFor(spec)
}

func remoteLinkID(hostID string) string {
	sum := sha256.Sum256([]byte("jijm-relay-link\x00" + strings.TrimSpace(hostID)))
	return hex.EncodeToString(sum[:8])
}

func remoteDialConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	spec, err := withPairingKey(dialSpec(record, dialTimeout), record)
	if err != nil {
		return core.ClientConfig{}, err
	}
	return dialConfigFor(spec)
}

func (w *PairedHostWorker) run(ctx context.Context) {
	defer close(w.done)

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

			if len(dirtyDocs) > 0 {
				blobs.RunPassForDocs(ctx, client, dirtyDocs)
			} else {
				blobs.RunPass(ctx, client)
			}
			w.rememberSyncedWorkspace()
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

	session.BindPeerDevice(w.record.HostID)
	session.SetKnownHostVV(knownHostVV)
	docs, err := session.Run(ctx)
	if hello, ok := client.Hello(); ok {
		w.setVersion(hello.ServerVersion)
	}
	return docs, err
}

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

func StartPairedHosts(ctx context.Context, svc core.DocService, notice func(text string, isErr bool)) *PairedHostManager {
	mgr := NewPairedHostManager(NewHostRegistry(HostsPath()), svc, ManagerConfig{Notice: notice})
	_ = mgr.Start(ctx)
	return mgr
}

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

func (m *PairedHostManager) Stop() { m.stop() }

func (m *PairedHostManager) DocumentChanged(docID string) { m.documentChanged(docID) }

func (m *PairedHostManager) AddHost(uri string) (HostRecord, error) { return m.addHost(uri) }

func (m *PairedHostManager) RemoveHost(hostID string) error { return m.removeHost(hostID) }

func (m *PairedHostManager) SyncNow(hostID string) error { return m.syncNow(hostID) }

func (m *PairedHostManager) FillHostName(hostID, name string) bool {
	return m.registry.fillName(hostID, name)
}

func (m *PairedHostManager) States() []PairedHostState { return m.states() }

func (m *PairedHostManager) StateFor(hostID string) PairedHostState { return m.stateFor(hostID) }

func (m *PairedHostManager) TransportFor(hostID string) core.Transport {
	return m.transportFor(hostID)
}

func (m *PairedHostManager) HostTransport(ctx context.Context, hostID string) (core.Transport, bool, error) {
	return m.hostTransport(ctx, hostID)
}

func (m *PairedHostManager) OpenTunnel(ctx context.Context, hostID, host string, port int) (core.StreamConn, error) {
	return m.openTunnel(ctx, hostID, host, port)
}

func (m *PairedHostManager) HostTunnelDirect(hostID string) bool {
	rec, ok := m.registry.get(hostID)
	if !ok {
		return false
	}
	return rec.Local || len(rec.Addrs) > 0
}

func ParseHostURI(uri string, now time.Time) (HostRecord, error) {
	return HostRecordFromURI(uri, now)
}

func (m *PairedHostManager) HostRecords() []HostRecord { return m.registry.list() }

func (m *PairedHostManager) LoadError() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadErr
}

func (r *HostRegistry) Load() error                           { return r.load() }
func (r *HostRegistry) List() []HostRecord                    { return r.list() }
func (r *HostRegistry) Get(hostID string) (HostRecord, bool)  { return r.get(hostID) }
func (r *HostRegistry) Upsert(rec HostRecord) error           { return r.upsert(rec) }
func (r *HostRegistry) Remove(hostID string) error            { return r.remove(hostID) }
func (r *HostRegistry) Touch(hostID string, atMS int64) error { return r.touch(hostID, atMS) }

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

func (m *PairedHostManager) Config() PairedHostManagerConfig {
	if m == nil {
		return PairedHostManagerConfig{}.withDefaults()
	}
	return m.cfg
}

func (m *PairedHostManager) Record(hostID string) (HostRecord, bool) {
	if m == nil {
		return HostRecord{}, false
	}
	return m.registry.get(hostID)
}

func (m *PairedHostManager) Records() []HostRecord {
	if m == nil {
		return nil
	}
	return m.registry.list()
}

func (m *PairedHostManager) BeginApply() { m.beginApply() }
func (m *PairedHostManager) EndApply()   { m.endApply() }

func ClientConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return remoteClientConfig(record, dialTimeout)
}

func RelayIPCConfig(record HostRecord, dialTimeout time.Duration) (core.DialSpec, bool) {
	if record.Local || record.RelayURL == "" || record.Room == "" {
		return core.DialSpec{}, false
	}
	return dialSpec(record, dialTimeout), true
}

func DialConfig(record HostRecord, dialTimeout time.Duration) (core.ClientConfig, error) {
	return remoteDialConfig(record, dialTimeout)
}

func NextBackoff(current, max time.Duration) time.Duration {
	return nextRemoteHostBackoff(current, max)
}

func IsProductionDial(fn func(context.Context, core.ClientConfig) (core.PairedClient, error)) bool {
	return isProductionDial(fn)
}
