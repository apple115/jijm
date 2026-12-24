package hostcore

import (
	"context"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

func testHostRecord(hostID, name string) HostRecord {
	psk := make([]byte, remote.PSKSize)
	for i := range psk {
		psk[i] = byte(i + 1)
	}
	return HostRecord{
		HostID:          hostID,
		Name:            name,
		Kind:            "linux",
		Addrs:           []string{"192.0.2.10:47800"},
		CertFingerprint: strings.Repeat("ab", 32),
		PSK:             base64.RawURLEncoding.EncodeToString(psk),
		WorkspaceID:     "8f3a1c2d4e5f6071",
		DeviceID:        "0d1e2f3a-4455-4678-9abc-def012345678",
		PairedAtMS:      1762764000000,
	}
}

func TestHostReloadsPairingsChangedByDesktop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	manager := NewPairedHostManager(NewHostRegistry(path), nil, PairedHostManagerConfig{ReadOnlyRegistry: true})
	if err := manager.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer manager.Stop()
	desktop := NewHostRegistry(path)
	record := testHostRecord("0123456789abcdef", "VPS")
	if err := desktop.Upsert(record); err != nil {
		t.Fatal(err)
	}
	if err := manager.ReloadRegistry(); err != nil {
		t.Fatal(err)
	}
	if states := manager.States(); len(states) != 1 || states[0].HostID != record.HostID {
		t.Fatalf("host did not pick up the desktop pairing: %+v", states)
	}
	if err := desktop.Remove(record.HostID); err != nil {
		t.Fatal(err)
	}
	if err := manager.ReloadRegistry(); err != nil {
		t.Fatal(err)
	}
	if states := manager.States(); len(states) != 0 {
		t.Fatalf("host kept a pairing the desktop removed: %+v", states)
	}
}

func TestHostRegistryKeepsHostsJSONShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	reg := NewHostRegistry(path)
	if err := reg.Load(); err != nil {
		t.Fatalf("load missing: %v", err)
	}
	want := testHostRecord("0123456789abcdef", "VPS")
	want.LastSeenMS = 1762764999000
	if err := reg.Upsert(want); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	reloaded := NewHostRegistry(path)
	if err := reloaded.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, ok := reloaded.Get(want.HostID)
	if !ok || got.Name != want.Name || got.Kind != want.Kind || got.LastSeenMS != want.LastSeenMS {
		t.Fatalf("reloaded host = %+v, want %+v", got, want)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"version": 1`) || !strings.Contains(string(raw), `"hosts"`) {
		t.Fatalf("hosts.json shape changed: %s", raw)
	}
}

type pairedSyncBackend struct {
	remote.Backend
	store *StoreBackend
}

func (b pairedSyncBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	return b.store.Sync(deviceID, messages)
}

func (b pairedSyncBackend) SetSyncPolicy(deviceID string, policy localsync.Policy) {
	b.store.SetSyncPolicy(deviceID, policy)
}

func TestStartPairedHostsSyncsWorkspace(t *testing.T) {
	hostSvc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hostSvc.Close() })
	hostSvc.SetBlobPruneLogf(func(string, ...any) {})
	clientSvc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientSvc.Close() })
	clientSvc.SetBlobPruneLogf(func(string, ...any) {})

	projectID := "1a2b3c4d"
	if err := hostSvc.UpsertProject(core.Project{ID: projectID, Name: "shared", Path: "/tmp/shared", Created: 1762764000}); err != nil {
		t.Fatal(err)
	}
	device, err := remote.NewDevice("client")
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	store := &StoreBackend{}
	store.Configure(func() core.DocService { return hostSvc }, nil)
	backend := &pairedSyncBackend{store: store}
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    core.LocalDocsHostKind(),
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	addr, ok := srv.Addr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("server address %T", srv.Addr())
	}
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	uri, err := remote.PairingURI(remote.Pairing{
		Version:         remote.ProtocolVersion,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		CertFingerprint: fingerprint,
		PSK:             device.PSK,
		Port:            addr.Port,
		Hosts:           []string{"127.0.0.1"},
		WorkspaceID:     hostSvc.WorkspaceID(),
		HostID:          hostSvc.DeviceID(),
		HostKind:        core.LocalDocsHostKind(),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("JIJM_HOSTS", filepath.Join(t.TempDir(), "hosts.json"))
	mgr := StartPairedHosts(t.Context(), clientSvc, nil)
	t.Cleanup(mgr.Stop)
	if err := mgr.LoadError(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if _, err := mgr.AddHost(uri); err != nil {
		t.Fatalf("add host: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if len(clientSvc.ProjectList()) == 1 {
			if clientSvc.WorkspaceID() != hostSvc.WorkspaceID() {
				t.Fatalf("client workspace = %s, want adoption of %s", clientSvc.WorkspaceID(), hostSvc.WorkspaceID())
			}
			mgr.Stop()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("client did not pull the project; state=%+v", mgr.States())
}

// TestRelayTransportCarriesPairingKey: a record with a relay candidate opens
// its shared transport through the relay branch, which must fill the spec's
// pairing key like every other dial (withPairingKey) instead of handing the
// dial a config whose PSK is empty.
func TestRelayTransportCarriesPairingKey(t *testing.T) {
	rec := testHostRecord("0123456789abcdef", "Relay Mac")
	rec.RelayURL = "wss://relay.example.test"
	rec.Room = strings.Repeat("a1", 16)
	if err := rec.validate(); err != nil {
		t.Fatalf("record does not validate: %v", err)
	}

	var dialedPSK []byte
	cfg := PairedHostManagerConfig{
		Dial: func(_ context.Context, c core.ClientConfig) (core.PairedClient, error) {
			dialedPSK = append([]byte(nil), c.PSK...)
			return nil, context.DeadlineExceeded
		},
	}
	transport, err := cfg.openTransport(context.Background(), rec)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	if _, err := transport.OpenClient(context.Background(), core.ClientConfig{}); err == nil {
		t.Fatal("injected dial was expected to fail")
	}
	if len(dialedPSK) != remote.PSKSize {
		t.Fatalf("relay dial carried a %d-byte psk, want %d", len(dialedPSK), remote.PSKSize)
	}
}
