package hostcore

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

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

func testRemoteHostPSK(seed byte) []byte {
	psk := make([]byte, remote.PSKSize)
	for i := range psk {
		psk[i] = seed + byte(i)
	}
	return psk
}

func testRemoteHostRecord(hostID, name string) HostRecord {
	return HostRecord{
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

func mustOpenLocalDocs(t *testing.T, dir string) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(dir)
	if err != nil {
		t.Fatalf("OpenService(%q): %v", dir, err)
	}
	svc.SetBlobPruneLogf(func(string, ...any) {})
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func adoptWorkspaceID(t *testing.T, svc *localstore.Service, id string) {
	t.Helper()
	if err := svc.AdoptWorkspace(id); err != nil {
		t.Fatalf("AdoptWorkspace: %v", err)
	}
}

func writeLocalChats(t *testing.T, svc *localstore.Service, chats []core.Chat) uint64 {
	t.Helper()
	for _, chat := range chats {
		if err := svc.CreateChatRow(chat); err != nil {
			t.Fatalf("CreateChatRow: %v", err)
		}
	}
	return 0
}

func TestRemoteHostRegistryRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := NewHostRegistry(path)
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

	reloaded := NewHostRegistry(path)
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
	if file.Version != hostsVersion || len(file.Hosts) != 1 {
		t.Fatalf("saved file = %+v, want version %d and one host", file, hostsVersion)
	}
}

func TestRemoteHostRegistryFileMode0600(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hosts.json")
	reg := NewHostRegistry(path)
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
	reg := NewHostRegistry(path)
	if err := reg.load(); err == nil {
		t.Fatal("load accepted a corrupt hosts.json")
	}
	if got := reg.list(); len(got) != 0 {
		t.Fatalf("corrupt file yielded hosts %+v, want none", got)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(raw) != broken {
		t.Fatalf("corrupt file was replaced with %q", raw)
	}
}

func TestHostRecordFromURIName(t *testing.T) {
	uri, err := remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        "0d1e2f3a-4455-4678-9abc-def012345678",
		DeviceName:      "iPhone",
		HostName:        "Studio Mac",
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             testRemoteHostPSK(1),
		Port:            47800,
		Hosts:           []string{"192.0.2.10"},
		WorkspaceID:     "8f3a1c2d4e5f6071",
		HostID:          "0123456789abcdef",
		HostKind:        "macos",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := HostRecordFromURI(uri, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rec.Name != "Studio Mac" || rec.HostID != "0123456789abcdef" {
		t.Fatalf("record = %+v, want name Studio Mac for host 0123456789abcdef", rec)
	}
}

func TestHostRegistryFillName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := NewHostRegistry(path)
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := reg.upsert(testRemoteHostRecord("0123456789abcdef", "")); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !reg.fillName("0123456789abcdef", "Synced Name") {
		t.Fatal("fillName = false, want the nameless record filled")
	}
	if reg.fillName("0123456789abcdef", "Other") {
		t.Fatal("fillName replaced an existing name")
	}
	reloaded := NewHostRegistry(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	got := reloaded.list()
	if len(got) != 1 || got[0].Name != "Synced Name" {
		t.Fatalf("reloaded hosts = %+v, want the filled name persisted", got)
	}
	if err := reg.upsert(testRemoteHostRecord("0123456789abcdef", "")); err != nil {
		t.Fatalf("nameless re-pair upsert: %v", err)
	}
	if got := reg.list(); len(got) != 1 || got[0].Name != "Synced Name" {
		t.Fatalf("after nameless re-pair = %+v, want the name kept", got)
	}
}

func TestRemoteHostRegistryUpsertAndRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := NewHostRegistry(path)
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	first := testRemoteHostRecord("0123456789abcdef", "first")
	if err := reg.upsert(first); err != nil {
		t.Fatalf("upsert first: %v", err)
	}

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
	byID := make(map[string]HostRecord, len(all))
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

	reloaded := NewHostRegistry(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.list(); len(got) != 1 || got[0].HostID != "fedcba9876543210" {
		t.Fatalf("reloaded hosts after remove = %+v", got)
	}
}

func TestRemoteHostRecordNeedsEndpoint(t *testing.T) {
	reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	rec := testRemoteHostRecord("0123456789abcdef", "nowhere")
	rec.Addrs = nil
	if err := reg.upsert(rec); err == nil {
		t.Fatal("a record with neither addresses nor relay details was accepted")
	}

	rec.RelayURL = "wss://relay.example/sync"
	rec.Room = strings.Repeat("ab", 16)
	if err := reg.upsert(rec); err != nil {
		t.Fatalf("relay-only record: %v", err)
	}

	rec.Room = ""
	if err := reg.upsert(rec); err == nil {
		t.Fatal("a relay without a room was accepted")
	}
}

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

	reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	mgr := NewPairedHostManager(reg, nil, ManagerConfig{})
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

	reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	mgr := NewPairedHostManager(reg, nil, ManagerConfig{})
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

func TestRemoteHostSyncNowTriggersASession(t *testing.T) {

	reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatalf("load: %v", err)
	}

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
	mgr := NewPairedHostManager(reg, svc, ManagerConfig{
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     40 * time.Millisecond,
		ReconcileEvery: time.Second,
		TriggerDelay:   time.Millisecond,
		DialTimeout:    100 * time.Millisecond,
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

func testOtherWorkspaceID(local string) string {
	if local == "8f3a1c2d4e5f6071" {
		return "7f3a1c2d4e5f6071"
	}
	return "8f3a1c2d4e5f6071"
}

func testRemoteHostWorker(mgr *PairedHostManager, rec HostRecord) *PairedHostWorker {
	return &PairedHostWorker{
		mgr:     mgr,
		record:  rec,
		trigger: make(chan struct{}, 1),
		done:    make(chan struct{}),
		cancel:  func() {},
	}
}

func startTestRemoteHostWorker(t *testing.T, w *PairedHostWorker) func() {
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

func TestRemoteHostWorkerAdoptsHostWorkspaceWhenEmpty(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	hostWorkspace := testOtherWorkspaceID(svc.WorkspaceID())
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = hostWorkspace

	notices := &noticeCollector{}
	dialed := make(chan remote.ClientConfig, 8)
	mgr := NewPairedHostManager(nil, svc, ManagerConfig{
		Dial: func(_ context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
			select {
			case dialed <- cfg:
			default:
			}
			return nil, errors.New("test: host unreachable")
		},
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     20 * time.Millisecond,
		ReconcileEvery: 10 * time.Millisecond,
		TriggerDelay:   time.Millisecond,
		Notice:         notices.add,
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
	raw, err := os.ReadFile(svc.JoinMarkerPath())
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

func TestRemoteHostWorkerNonEmptyWorkspaceDialsWithoutAdopting(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	localID := svc.WorkspaceID()
	writeLocalChats(t, svc, []core.Chat{{ID: "c1c1c1c1", Title: "local chat", Created: 1, Updated: 1}})
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = testOtherWorkspaceID(localID)

	notices := &noticeCollector{}
	dialed := make(chan remote.ClientConfig, 8)
	mgr := NewPairedHostManager(nil, svc, ManagerConfig{
		Dial: func(_ context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
			select {
			case dialed <- cfg:
			default:
			}
			return nil, errors.New("test: host unreachable")
		},
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     20 * time.Millisecond,
		ReconcileEvery: 10 * time.Millisecond,
		TriggerDelay:   time.Millisecond,
		Notice:         notices.add,
	})
	w := testRemoteHostWorker(mgr, rec)

	// The mismatched record must not block the dial: the id could
	// belong to a brand-new empty host that adopts the local
	// workspace at sync hello. What must stay impossible is the
	// local workspace adopting the other id.
	if err := w.workspaceReady(); err != nil {
		t.Fatalf("workspaceReady refused the dial: %v", err)
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("workspaceReady changed a non-empty workspace id: %q -> %q", localID, got)
	}

	startTestRemoteHostWorker(t, w)
	select {
	case <-dialed:
	case <-time.After(2 * time.Second):
		t.Fatal("the worker never dialed; it refused instead of letting sync hello negotiate")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("a non-empty workspace changed id: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.JoinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the dial left a join marker: %v", err)
	}
	if texts := notices.snapshot(); len(texts) != 0 {
		t.Fatalf("a plain dial failure produced notices %q, want none", texts)
	}
}

func TestRemoteHostWorkerAdoptionIsIdempotent(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = testOtherWorkspaceID(svc.WorkspaceID())
	w := testRemoteHostWorker(NewPairedHostManager(nil, svc, ManagerConfig{}), rec)

	if err := w.workspaceReady(); err != nil {
		t.Fatalf("first workspace check: %v", err)
	}
	first, err := os.ReadFile(svc.JoinMarkerPath())
	if err != nil {
		t.Fatalf("join marker after adoption: %v", err)
	}
	if err := w.workspaceReady(); err != nil {
		t.Fatalf("second workspace check: %v", err)
	}
	if got := svc.WorkspaceID(); got != rec.WorkspaceID {
		t.Fatalf("workspace id after the second check = %q, want %q", got, rec.WorkspaceID)
	}
	second, err := os.ReadFile(svc.JoinMarkerPath())
	if err != nil {
		t.Fatalf("join marker after the second check: %v", err)
	}
	if string(second) != string(first) {
		t.Fatalf("join marker was rewritten: %q -> %q", first, second)
	}
}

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
	w := testRemoteHostWorker(NewPairedHostManager(nil, svc, ManagerConfig{}), rec)

	if err := w.workspaceReady(); err == nil {
		t.Fatal("adoption succeeded despite the blocked snapshot write")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("a failed adoption changed the id: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.JoinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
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

func TestRemoteHostWorkerDoesNotAdoptInvalidHostWorkspace(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	localID := svc.WorkspaceID()
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	rec.WorkspaceID = "not-a-workspace"
	w := testRemoteHostWorker(NewPairedHostManager(nil, svc, ManagerConfig{}), rec)

	if err := w.workspaceReady(); err == nil {
		t.Fatal("workspaceReady accepted a record with an invalid workspace id")
	}
	if got := svc.WorkspaceID(); got != localID {
		t.Fatalf("an invalid host id changed the local workspace: %q -> %q", localID, got)
	}
	if _, err := os.Stat(svc.JoinMarkerPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an invalid host id left a join marker: %v", err)
	}
}

func TestRemoteHostClientConfigRelayFallback(t *testing.T) {
	relayURL := "wss://relay.example/sync"
	room := strings.Repeat("ab", 16)
	cases := []struct {
		name       string
		mutate     func(*HostRecord)
		wantAddrs  []string
		wantDialer bool
	}{
		{
			name: "relay appended after every direct address",
			mutate: func(rec *HostRecord) {
				rec.Addrs = []string{"192.0.2.10:47800", "198.51.100.7:47800"}
				rec.RelayURL = relayURL
				rec.Room = room
			},
			wantAddrs:  []string{"192.0.2.10:47800", "198.51.100.7:47800", remote.RelayCandidateAddr},
			wantDialer: true,
		},
		{
			name: "relay-only record dials the relay candidate",
			mutate: func(rec *HostRecord) {
				rec.Addrs = nil
				rec.RelayURL = relayURL
				rec.Room = room
			},
			wantAddrs:  []string{remote.RelayCandidateAddr},
			wantDialer: true,
		},
		{
			name:       "no relay details keeps the direct config",
			mutate:     func(*HostRecord) {},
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

			reg := NewHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
			if err := reg.load(); err != nil {
				t.Fatalf("registry load: %v", err)
			}
			if err := reg.upsert(rec); err != nil {
				t.Fatalf("upsert: %v", err)
			}

			configs := make(chan remote.ClientConfig, 16)
			mgr := NewPairedHostManager(reg, svc, ManagerConfig{
				Dial: func(_ context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
					select {
					case configs <- cfg:
					default:
					}
					return nil, errors.New("test: host unreachable")
				},
				InitialBackoff: 10 * time.Millisecond,
				MaxBackoff:     20 * time.Millisecond,
				ReconcileEvery: time.Second,
				TriggerDelay:   time.Millisecond,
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
