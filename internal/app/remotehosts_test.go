package app

import (
	"encoding/base64"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
