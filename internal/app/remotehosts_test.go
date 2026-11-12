package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

// testRemoteHostPSK is a deterministic 32-byte pairing secret.
func testRemoteHostPSK(seed byte) []byte {
	psk := make([]byte, remote.PSKSize)
	for i := range psk {
		psk[i] = seed + byte(i)
	}
	return psk
}

// testRemoteHostRecord builds a valid persisted host. Host ids are 16
// lowercase hex, like every document id.
func testRemoteHostRecord(hostID, name string) remoteHostRecord {
	return remoteHostRecord{
		HostID:          hostID,
		Name:            name,
		Kind:            "linux",
		Addrs:           []string{"192.0.2.10:47800"},
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(testRemoteHostPSK(1)),
		WorkspaceID:     "8f3a1c2d4e5f6071",
		DeviceID:        "0d1e2f3a-4455-4678-9abc-def012345678",
		PairedAtMS:      1762764000000,
	}
}

func TestRemoteHostRegistryRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := newRemoteHostRegistry(path)
	if err := reg.load(); err != nil {
		t.Fatalf("load a missing file: %v", err)
	}
	if got := reg.list(); len(got) != 0 {
		t.Fatalf("a missing file has hosts %+v, want none", got)
	}

	want := testRemoteHostRecord("0123456789abcdef", "VPS")
	want.LastSeenMS = 1762764999000
	if err := reg.upsert(want); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	// A fresh registry reads the file back, including the secret.
	reloaded := newRemoteHostRegistry(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	got := reloaded.list()
	if len(got) != 1 {
		t.Fatalf("reloaded hosts = %+v, want one", got)
	}
	if got[0].HostID != want.HostID || got[0].Name != want.Name || got[0].Kind != want.Kind {
		t.Fatalf("reloaded host = %+v, want %+v", got[0], want)
	}
	if len(got[0].Addrs) != 1 || got[0].Addrs[0] != want.Addrs[0] {
		t.Fatalf("reloaded addrs = %v, want %v", got[0].Addrs, want.Addrs)
	}
	if got[0].CertFingerprint != want.CertFingerprint || got[0].WorkspaceID != want.WorkspaceID ||
		got[0].DeviceID != want.DeviceID || got[0].PairedAtMS != want.PairedAtMS ||
		got[0].LastSeenMS != want.LastSeenMS {
		t.Fatalf("reloaded host fields = %+v, want %+v", got[0], want)
	}
	psk, err := got[0].pairingPSK()
	if err != nil {
		t.Fatalf("decode reloaded psk: %v", err)
	}
	if string(psk) != string(testRemoteHostPSK(1)) {
		t.Fatalf("reloaded psk = %x, want %x", psk, testRemoteHostPSK(1))
	}

	// The file declares its version and holds exactly the shape the docs
	// promise: a top-level version and a hosts array.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	var file struct {
		Version int               `json:"version"`
		Hosts   []json.RawMessage `json:"hosts"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode saved file %s: %v", raw, err)
	}
	if file.Version != remoteHostsVersion || len(file.Hosts) != 1 {
		t.Fatalf("saved file = %+v, want version %d and one host", file, remoteHostsVersion)
	}
}

func TestRemoteHostRegistryFileMode0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts.json")
	reg := newRemoteHostRegistry(path)
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := reg.upsert(testRemoteHostRecord("0123456789abcdef", "VPS")); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("hosts.json mode = %04o, want 0600", mode)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".hosts-") {
			t.Fatalf("temporary file %q was left behind", entry.Name())
		}
	}
}

func TestRemoteHostRegistryCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	const broken = "{not json"
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	reg := newRemoteHostRegistry(path)
	if err := reg.load(); err == nil {
		t.Fatal("load accepted a corrupt hosts.json")
	}
	if got := reg.list(); len(got) != 0 {
		t.Fatalf("corrupt file yielded hosts %+v, want none", got)
	}
	// Loading must not silently rewrite the file a person may want to recover.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(raw) != broken {
		t.Fatalf("corrupt file was replaced with %q", raw)
	}
}

func TestRemoteHostRegistryUpsertAndRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := newRemoteHostRegistry(path)
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	first := testRemoteHostRecord("0123456789abcdef", "first")
	if err := reg.upsert(first); err != nil {
		t.Fatalf("upsert first: %v", err)
	}
	// Re-pairing the same host replaces the record, including the PSK. A
	// stale secret must never survive a new pairing link.
	repaired := testRemoteHostRecord("0123456789abcdef", "repaired")
	repaired.PSK = base64.RawURLEncoding.EncodeToString(testRemoteHostPSK(9))
	repaired.Addrs = []string{"198.51.100.7:47800"}
	if err := reg.upsert(repaired); err != nil {
		t.Fatalf("upsert repaired: %v", err)
	}
	second := testRemoteHostRecord("fedcba9876543210", "second")
	if err := reg.upsert(second); err != nil {
		t.Fatalf("upsert second: %v", err)
	}

	all := reg.list()
	if len(all) != 2 {
		t.Fatalf("hosts after upserts = %+v, want two", all)
	}
	byID := make(map[string]remoteHostRecord, len(all))
	for _, rec := range all {
		byID[rec.HostID] = rec
	}
	got := byID["0123456789abcdef"]
	if got.Name != "repaired" || len(got.Addrs) != 1 || got.Addrs[0] != "198.51.100.7:47800" {
		t.Fatalf("re-paired record = %+v", got)
	}
	psk, err := got.pairingPSK()
	if err != nil {
		t.Fatalf("decode psk: %v", err)
	}
	if string(psk) != string(testRemoteHostPSK(9)) {
		t.Fatalf("re-paired psk = %x, want the new secret", psk)
	}

	if err := reg.remove("0123456789abcdef"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if got := reg.list(); len(got) != 1 || got[0].HostID != "fedcba9876543210" {
		t.Fatalf("hosts after remove = %+v", got)
	}
	if err := reg.remove("0123456789abcdef"); err == nil {
		t.Fatal("removing an unknown host succeeded")
	}

	// Removal is persisted, not only held in memory.
	reloaded := newRemoteHostRegistry(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.list(); len(got) != 1 || got[0].HostID != "fedcba9876543210" {
		t.Fatalf("reloaded hosts after remove = %+v", got)
	}
}

func TestRemoteHostRecordNeedsEndpoint(t *testing.T) {
	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	rec := testRemoteHostRecord("0123456789abcdef", "nowhere")
	rec.Addrs = nil
	if err := reg.upsert(rec); err == nil {
		t.Fatal("a record with neither addresses nor relay details was accepted")
	}
	// Relay details alone are a valid record even though the direct dialer
	// cannot use it yet.
	rec.RelayURL = "wss://relay.example/sync"
	rec.Room = strings.Repeat("ab", 16)
	if err := reg.upsert(rec); err != nil {
		t.Fatalf("relay-only record: %v", err)
	}
	// A relay without a room is incomplete.
	rec.Room = ""
	if err := reg.upsert(rec); err == nil {
		t.Fatal("a relay without a room was accepted")
	}
}

// testPairingURI builds a modern pairing link for one loopback host.
func testPairingURI(t *testing.T, host string, port int, workspaceID, hostID string, device remote.Device) string {
	t.Helper()
	uri, err := remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        device.ID,
		DeviceName:      "Mac client",
		CertFingerprint: strings.Repeat("cd", 32),
		PSK:             device.PSK,
		Port:            port,
		Hosts:           []string{host},
		WorkspaceID:     workspaceID,
		HostID:          hostID,
		HostKind:        "linux",
	})
	if err != nil {
		t.Fatalf("PairingURI: %v", err)
	}
	return uri
}

func TestRemoteHostAddRefusesOldLink(t *testing.T) {
	device, err := remote.NewDevice("old phone")
	if err != nil {
		t.Fatal(err)
	}
	oldURI, err := remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        device.ID,
		DeviceName:      "old phone",
		CertFingerprint: strings.Repeat("cd", 32),
		PSK:             device.PSK,
		Port:            remote.DefaultPort,
		Hosts:           []string{"192.0.2.10"},
	})
	if err != nil {
		t.Fatalf("build old link: %v", err)
	}

	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	mgr := newRemoteHostManager(reg, nil, remoteHostManagerConfig{})
	if _, err := mgr.addHost(oldURI); err == nil {
		t.Fatal("an old pairing link without workspace identity was accepted")
	} else if !strings.Contains(err.Error(), "配对链接") || !strings.Contains(err.Error(), "旧") {
		t.Fatalf("old-link error = %q, want a clear re-pair message", err)
	}
	if got := reg.list(); len(got) != 0 {
		t.Fatalf("refused link persisted hosts %+v", got)
	}
}

func TestRemoteHostAddUsesPairingLink(t *testing.T) {
	device, err := remote.NewDevice("mac")
	if err != nil {
		t.Fatal(err)
	}
	const workspaceID = "8f3a1c2d4e5f6071"
	const hostID = "0123456789abcdef"
	uri := testPairingURI(t, "192.0.2.10", 47800, workspaceID, hostID, device)

	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	mgr := newRemoteHostManager(reg, nil, remoteHostManagerConfig{})
	state, err := mgr.addHost(uri)
	if err != nil {
		t.Fatalf("addHost: %v", err)
	}
	if state.HostID != hostID || state.WorkspaceID != workspaceID || state.Kind != "linux" {
		t.Fatalf("state = %+v", state)
	}
	records := reg.list()
	if len(records) != 1 {
		t.Fatalf("records = %+v, want one", records)
	}
	rec := records[0]
	if rec.DeviceID != device.ID {
		t.Fatalf("device id = %q, want the pairing's %q", rec.DeviceID, device.ID)
	}
	if len(rec.Addrs) != 1 || rec.Addrs[0] != "192.0.2.10:47800" {
		t.Fatalf("endpoints = %v, want hosts + port", rec.Addrs)
	}
	psk, err := rec.pairingPSK()
	if err != nil {
		t.Fatalf("decode psk: %v", err)
	}
	if string(psk) != string(device.PSK) {
		t.Fatalf("psk = %x, want the pairing's", psk)
	}
	if rec.PairedAtMS == 0 {
		t.Fatal("paired_at_ms was not recorded")
	}
}

// noticeCollector records manager notices from several goroutines.
type noticeCollector struct {
	mu    sync.Mutex
	texts []string
}

func (c *noticeCollector) add(text string, isErr bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts = append(c.texts, text)
}

func (c *noticeCollector) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.texts...)
}

func TestRemoteHostsAggregateStates(t *testing.T) {
	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	first := testRemoteHostRecord("0123456789abcdef", "alpha")
	second := testRemoteHostRecord("fedcba9876543210", "beta")
	for _, rec := range []remoteHostRecord{first, second} {
		if err := reg.upsert(rec); err != nil {
			t.Fatalf("upsert %s: %v", rec.HostID, err)
		}
	}
	mgr := newRemoteHostManager(reg, nil, remoteHostManagerConfig{})

	a := New("")
	a.localDocs = nil
	a.remoteHosts = mgr

	states := a.RemoteHosts()
	if len(states) != 2 {
		t.Fatalf("RemoteHosts = %+v, want two persisted hosts", states)
	}
	if states[0].Name != "alpha" || states[1].Name != "beta" {
		t.Fatalf("RemoteHosts order = %q, %q; want alpha, beta", states[0].Name, states[1].Name)
	}
	for _, state := range states {
		if state.Connected {
			t.Fatalf("%s reports connected before the manager starts", state.Name)
		}
	}

	device, err := remote.NewDevice("cloud")
	if err != nil {
		t.Fatal(err)
	}
	added, err := a.AddRemoteHost(testPairingURI(t, "198.51.100.9", 47800, "8f3a1c2d4e5f6071", "0011223344556677", device))
	if err != nil {
		t.Fatalf("AddRemoteHost: %v", err)
	}
	if added.HostID != "0011223344556677" {
		t.Fatalf("added = %+v", added)
	}
	if got := a.RemoteHosts(); len(got) != 3 {
		t.Fatalf("RemoteHosts after add = %d, want three", len(got))
	}
	if err := a.RemoveRemoteHost("fedcba9876543210"); err != nil {
		t.Fatalf("RemoveRemoteHost: %v", err)
	}
	if got := a.RemoteHosts(); len(got) != 2 {
		t.Fatalf("RemoteHosts after remove = %d, want two", len(got))
	}
	if err := a.RemoteHostSyncNow("fedcba9876543210"); err == nil {
		t.Fatal("SyncNow accepted an unknown host")
	}
	if err := a.RemoveRemoteHost("fedcba9876543210"); err == nil {
		t.Fatal("RemoveRemoteHost accepted an unknown host")
	}
}

func TestRemoteHostSyncNowTriggersASession(t *testing.T) {
	// A manager with a live worker but no server: SyncNow must reach the
	// worker (the dial fails, so the last error changes) instead of silently
	// returning.
	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	// Reserve a loopback UDP port and close it so nothing answers.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	rec := testRemoteHostRecord("0123456789abcdef", "offline")
	rec.Addrs = []string{net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	if err := reg.upsert(rec); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	svc := mustOpenLocalDocs(t, t.TempDir())
	mgr := newRemoteHostManager(reg, svc, remoteHostManagerConfig{
		initialBackoff: 10 * time.Millisecond,
		maxBackoff:     40 * time.Millisecond,
		reconcileEvery: time.Second,
		triggerDelay:   time.Millisecond,
		dialTimeout:    100 * time.Millisecond,
	})
	if err := mgr.start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(mgr.stop)

	deadline := time.Now().Add(5 * time.Second)
	for mgr.states()[0].LastError == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if mgr.states()[0].LastError == "" {
		t.Fatal("the first dial failure was not recorded")
	}
	if err := mgr.syncNow("0123456789abcdef"); err != nil {
		t.Fatalf("syncNow: %v", err)
	}
	if err := mgr.syncNow("0000000000000000"); err == nil {
		t.Fatal("syncNow accepted an unknown host")
	}
}

// testOtherWorkspaceID returns a valid workspace id that differs from local.
func testOtherWorkspaceID(local string) string {
	if local == "8f3a1c2d4e5f6071" {
		return "7f3a1c2d4e5f6071"
	}
	return "8f3a1c2d4e5f6071"
}

// testRemoteHostWorker builds a worker for direct calls outside the manager
// run loop.
func testRemoteHostWorker(mgr *remoteHostManager, rec remoteHostRecord) *remoteHostWorker {
	return &remoteHostWorker{
		mgr:     mgr,
		record:  rec,
		trigger: make(chan struct{}, 1),
		done:    make(chan struct{}),
		cancel:  func() {},
	}
}

// startTestRemoteHostWorker runs one worker until the returned stop function
// is called; cleanup stops it too.
func startTestRemoteHostWorker(t *testing.T, w *remoteHostWorker) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-w.done
		})
	}
	t.Cleanup(stop)
	go w.run(ctx)
	return stop
}

// TestRemoteHostWorkerAdoptsHostWorkspaceWhenEmpty covers spec 7.2 on the
// client side: an empty desktop joins the host's workspace instead of
// refusing every session over a local id it can never change.
func TestRemoteHostWorkerAdoptsHostWorkspaceWhenEmpty(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	hostWorkspace := testOtherWorkspaceID(svc.WorkspaceID())
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = hostWorkspace

	notices := &noticeCollector{}
	dialed := make(chan remote.ClientConfig, 8)
	mgr := newRemoteHostManager(nil, svc, remoteHostManagerConfig{
		dial: func(_ context.Context, cfg remote.ClientConfig) (*remote.Client, error) {
			select {
			case dialed <- cfg:
			default:
			}
			return nil, errors.New("test: host unreachable")
		},
		initialBackoff: 10 * time.Millisecond,
		maxBackoff:     20 * time.Millisecond,
		reconcileEvery: 10 * time.Millisecond,
		triggerDelay:   time.Millisecond,
		notice:         notices.add,
	})
	startTestRemoteHostWorker(t, testRemoteHostWorker(mgr, rec))

	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("the worker never dialed; it refused instead of adopting the host workspace")
	}
	if got := svc.WorkspaceID(); got != hostWorkspace {
		t.Fatalf("workspace id after the first session = %q, want the host's %q", got, hostWorkspace)
	}
	raw, err := os.ReadFile(svc.joinMarkerPath())
	if err != nil {
		t.Fatalf("join marker: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != hostWorkspace {
		t.Fatalf("join marker = %q, want %q", got, hostWorkspace)
	}
	if got := notices.snapshot(); len(got) != 0 {
		t.Fatalf("a successful adoption produced notices %q, want none", got)
	}
}

// TestRemoteHostWorkerRefusesNonEmptyWorkspace pins the other outcome: a client
// that already holds a chat never merges, even though every link from the host
// names the same workspace id.
func TestRemoteHostWorkerRefusesNonEmptyWorkspace(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	localID := svc.WorkspaceID()
	writeLocalChats(t, svc, []Chat{{ID: "c1c1c1c1", Title: "local chat", Created: 1, Updated: 1}})
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = testOtherWorkspaceID(localID)

	notices := &noticeCollector{}
	dialed := make(chan remote.ClientConfig, 8)
	mgr := newRemoteHostManager(nil, svc, remoteHostManagerConfig{
		dial: func(_ context.Context, cfg remote.ClientConfig) (*remote.Client, error) {
			select {
			case dialed <- cfg:
			default:
			}
			return nil, errors.New("test: host unreachable")
		},
		initialBackoff: 10 * time.Millisecond,
		maxBackoff:     20 * time.Millisecond,
		reconcileEvery: 10 * time.Millisecond,
		triggerDelay:   time.Millisecond,
		notice:         notices.add,
	})
	w := testRemoteHostWorker(mgr, rec)
	startTestRemoteHostWorker(t, w)

	deadline := time.Now().Add(5 * time.Second)
	var lastErr string
	for time.Now().Before(deadline) {
		w.mu.Lock()
		lastErr = w.lastErr
		w.mu.Unlock()
		if lastErr != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if lastErr == "" {
		t.Fatal("the refusal was not recorded")
	}
	if !strings.Contains(lastErr, "another workspace") {
		t.Fatalf("last error = %q, want the workspace refusal", lastErr)
	}
	if len(dialed) != 0 {
		t.Fatal("a client holding a chat dialed a host in another workspace")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("a non-empty workspace changed id: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.joinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refusal left a join marker: %v", err)
	}
	texts := notices.snapshot()
	if len(texts) != 1 || !strings.Contains(texts[0], "另一个工作区") {
		t.Fatalf("notices = %q, want one workspace refusal", texts)
	}
}

// TestRemoteHostWorkerAdoptionIsIdempotent covers a worker that checks the same
// adopted id again: no error, no id change, no marker rewrite.
func TestRemoteHostWorkerAdoptionIsIdempotent(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = testOtherWorkspaceID(svc.WorkspaceID())
	w := testRemoteHostWorker(newRemoteHostManager(nil, svc, remoteHostManagerConfig{}), rec)

	if err := w.workspaceReady(); err != nil {
		t.Fatalf("first workspace check: %v", err)
	}
	first, err := os.ReadFile(svc.joinMarkerPath())
	if err != nil {
		t.Fatalf("join marker after adoption: %v", err)
	}
	if err := w.workspaceReady(); err != nil {
		t.Fatalf("second workspace check: %v", err)
	}
	if got := svc.WorkspaceID(); got != rec.WorkspaceID {
		t.Fatalf("workspace id after the second check = %q, want %q", got, rec.WorkspaceID)
	}
	second, err := os.ReadFile(svc.joinMarkerPath())
	if err != nil {
		t.Fatalf("join marker after the second check: %v", err)
	}
	if string(second) != string(first) {
		t.Fatalf("join marker was rewritten: %q -> %q", first, second)
	}
}

// TestRemoteHostWorkerFailedAdoptionLeavesNoPartialState blocks the snapshot
// write so the join fails after writing its marker: the id must stay local, the
// marker must be gone, and the same client must still be able to join once the
// disk problem clears.
func TestRemoteHostWorkerFailedAdoptionLeavesNoPartialState(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	localID := svc.WorkspaceID()
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = testOtherWorkspaceID(localID)
	blocker := filepath.Join(dir, "workspace.snapshot.json.tmp")
	if err := os.Mkdir(blocker, 0o755); err != nil {
		t.Fatalf("block the snapshot write: %v", err)
	}
	w := testRemoteHostWorker(newRemoteHostManager(nil, svc, remoteHostManagerConfig{}), rec)

	if err := w.workspaceReady(); err == nil {
		t.Fatal("adoption succeeded despite the blocked snapshot write")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("a failed adoption changed the id: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.joinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failed adoption left a join marker: %v", err)
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatalf("unblock the snapshot write: %v", err)
	}
	if err := w.workspaceReady(); err != nil {
		t.Fatalf("retry after the disk problem cleared: %v", err)
	}
	if got := svc.WorkspaceID(); got != rec.WorkspaceID {
		t.Fatalf("workspace id after the retry = %q, want %q", got, rec.WorkspaceID)
	}
}

// TestRemoteHostWorkerDoesNotAdoptInvalidHostWorkspace keeps a corrupt record
// from rewriting the local workspace: the host id is read from the record and
// must be a valid document id before anything is adopted.
func TestRemoteHostWorkerDoesNotAdoptInvalidHostWorkspace(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	localID := svc.WorkspaceID()
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = "not-a-workspace"
	w := testRemoteHostWorker(newRemoteHostManager(nil, svc, remoteHostManagerConfig{}), rec)

	if err := w.workspaceReady(); err == nil {
		t.Fatal("workspaceReady accepted a record with an invalid workspace id")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("an invalid host id changed the local workspace: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.joinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an invalid host id left a join marker: %v", err)
	}
}

// TestRemoteHostClientConfigRelayFallback pins the config the worker hands to
// the dial seam: direct addresses first, the relay candidate last, and a
// fallback Dialer only when the record carries relay details. No relay is
// dialed here; the seam captures the config before it reaches the network.
func TestRemoteHostClientConfigRelayFallback(t *testing.T) {
	relayURL := "wss://relay.example/sync"
	room := strings.Repeat("ab", 16)
	cases := []struct {
		name       string
		mutate     func(*remoteHostRecord)
		wantAddrs  []string
		wantDialer bool
	}{
		{
			name: "relay appended after every direct address",
			mutate: func(rec *remoteHostRecord) {
				rec.Addrs = []string{"192.0.2.10:47800", "198.51.100.7:47800"}
				rec.RelayURL = relayURL
				rec.Room = room
			},
			wantAddrs:  []string{"192.0.2.10:47800", "198.51.100.7:47800", remote.RelayCandidateAddr},
			wantDialer: true,
		},
		{
			name: "relay-only record dials the relay candidate",
			mutate: func(rec *remoteHostRecord) {
				rec.Addrs = nil
				rec.RelayURL = relayURL
				rec.Room = room
			},
			wantAddrs:  []string{remote.RelayCandidateAddr},
			wantDialer: true,
		},
		{
			name:       "no relay details keeps the direct config",
			mutate:     func(*remoteHostRecord) {},
			wantAddrs:  []string{"192.0.2.10:47800"},
			wantDialer: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := mustOpenLocalDocs(t, t.TempDir())
			rec := testRemoteHostRecord("0123456789abcdef", "host")
			tc.mutate(&rec)
			adoptWorkspaceID(t, svc, rec.WorkspaceID)

			reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
			if err := reg.load(); err != nil {
				t.Fatalf("registry load: %v", err)
			}
			if err := reg.upsert(rec); err != nil {
				t.Fatalf("upsert: %v", err)
			}

			configs := make(chan remote.ClientConfig, 16)
			mgr := newRemoteHostManager(reg, svc, remoteHostManagerConfig{
				dial: func(_ context.Context, cfg remote.ClientConfig) (*remote.Client, error) {
					select {
					case configs <- cfg:
					default:
					}
					return nil, errors.New("test: host unreachable")
				},
				initialBackoff: 10 * time.Millisecond,
				maxBackoff:     20 * time.Millisecond,
				reconcileEvery: time.Second,
				triggerDelay:   time.Millisecond,
			})
			if err := mgr.start(t.Context()); err != nil {
				t.Fatalf("start: %v", err)
			}
			t.Cleanup(mgr.stop)

			var got remote.ClientConfig
			select {
			case got = <-configs:
			case <-time.After(5 * time.Second):
				t.Fatal("the worker never reached the dial seam")
			}
			if !slices.Equal(got.Addrs, tc.wantAddrs) {
				t.Fatalf("dial config addrs = %v, want %v", got.Addrs, tc.wantAddrs)
			}
			if tc.wantDialer != (got.Dialer != nil) {
				t.Fatalf("dial config Dialer set = %v, want %v", got.Dialer != nil, tc.wantDialer)
			}
			if got.CertFingerprint != rec.CertFingerprint || got.DeviceID != rec.DeviceID {
				t.Fatalf("dial config identity = %q/%q, want the record's", got.DeviceID, got.CertFingerprint)
			}
		})
	}
}
