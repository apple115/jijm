package remote

import (
	"sync"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

type peerDocRecordingBackend struct {
	*fakeBackend
	mu       sync.Mutex
	peerDocs []string
}

func (b *peerDocRecordingBackend) SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	b.peerDocs = append(b.peerDocs, policy.PeerDoc)
	b.mu.Unlock()
	return nil, nil
}

func (b *peerDocRecordingBackend) recordedPeerDocs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.peerDocs...)
}

func TestServerSyncPolicyTracksConnectionDocumentDevice(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	backend := &peerDocRecordingBackend{fakeBackend: newFakeBackend()}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	dial := func(clientDevice string) *testClient {
		t.Helper()
		client := dialTestClient(t, srv.Addr().String(), certPEM, device)
		client.readEvent(t, "hello", 2*time.Second)
		hello, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
			Schema:      doc.Schema,
			WorkspaceID: "0123456789abcdef",
			DeviceID:    clientDevice,
			Docs:        map[string]doc.VV{},
		})
		if err != nil {
			t.Fatal(err)
		}
		if resp := callSync(t, client, map[string]any{"messages": []localsync.Message{hello}}); !resp.OK {
			t.Fatalf("hello from %s failed: %+v", clientDevice, resp.Error)
		}
		return client
	}

	phone := dial("phone-device")
	ipad := dial("ipad-device")
	pull, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: "workspace"})
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range []*testClient{phone, ipad} {
		if resp := callSync(t, client, map[string]any{"messages": []localsync.Message{pull}}); !resp.OK {
			t.Fatalf("pull failed: %+v", resp.Error)
		}
	}

	got := backend.recordedPeerDocs()
	want := []string{"phone-device", "ipad-device", "phone-device", "ipad-device"}
	if len(got) != len(want) {
		t.Fatalf("recorded peer docs = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("recorded peer docs = %v, want %v", got, want)
		}
	}
}
