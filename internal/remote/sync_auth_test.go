package remote

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

const syncAuthWorkspaceID = "0123456789abcdef"

// newSyncAuthTestServer starts a loopback host whose sync backend is a real
// engine over store, with a deterministic epoch so the wire can be checked.
func newSyncAuthTestServer(t *testing.T, store *memorySyncStore, epoch string) (*Server, *syncTestBackend, Device, []byte) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	backend := &syncTestBackend{fakeBackend: newFakeBackend()}
	backend.engine = localsync.New(store, syncAuthWorkspaceID, "host-device")
	srv := New(Config{
		Addr:      "127.0.0.1:0",
		Port:      DefaultPort,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
		Devices:   []Device{device},
		SyncEpoch: epoch,
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, backend, device, certPEM
}

// openSyncAuthClient dials, consumes the hello event and opens a document sync
// session as clientDevice.
func openSyncAuthClient(t *testing.T, srv *Server, certPEM []byte, device Device, clientDevice string) (*testClient, *localsync.Engine) {
	t.Helper()
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	engine := localsync.New(newMemorySyncStore(syncAuthWorkspaceID), syncAuthWorkspaceID, clientDevice)
	hello, err := engine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}
	decodeSyncResult(t, callSync(t, client, map[string]any{"messages": []localsync.Message{hello}}))
	return client, engine
}

func workspaceProject(t *testing.T, store *memorySyncStore, id string) *doc.Project {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.ws.Projects[id]
}

// TestServerSyncRejectsForgedOps covers author binding on the wire: a paired
// connection that announced dev-a in sync.hello cannot push an op authored by
// another device, and the host document is untouched.
func TestServerSyncRejectsForgedOps(t *testing.T) {
	hostStore := newMemorySyncStore(syncAuthWorkspaceID)
	srv, _, device, certPEM := newSyncAuthTestServer(t, hostStore, "epoch-auth")
	client, _ := openSyncAuthClient(t, srv, certPEM, device, "client-device")

	forged, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "workspace",
		Ops: testWorkspaceOps(t, "other-device"),
	})
	if err != nil {
		t.Fatal(err)
	}
	resp := callSync(t, client, map[string]any{"messages": []localsync.Message{forged}})
	if resp.OK || resp.Error == nil || resp.Error.Code != "forged_op" {
		t.Fatalf("forged push response = %+v, want forged_op", resp)
	}
	if workspaceProject(t, hostStore, "1a2b3c4d") != nil {
		t.Fatal("forged push reached the host document")
	}

	valid, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "workspace",
		Ops: testWorkspaceOps(t, "client-device"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp := callSync(t, client, map[string]any{"messages": []localsync.Message{valid}}); !resp.OK {
		t.Fatalf("valid push failed: %+v", resp.Error)
	}
	if workspaceProject(t, hostStore, "1a2b3c4d") == nil {
		t.Fatal("valid push did not reach the host document")
	}
}

// TestServerSyncTrustedDeviceMayRelayOps covers the explicit host-to-host
// exception: a device the host config marks trusted may push another device's
// ops, like the same-user Unix socket already may.
func TestServerSyncTrustedDeviceMayRelayOps(t *testing.T) {
	hostStore := newMemorySyncStore(syncAuthWorkspaceID)
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("peer host")
	if err != nil {
		t.Fatal(err)
	}
	backend := &syncTestBackend{fakeBackend: newFakeBackend()}
	backend.engine = localsync.New(hostStore, syncAuthWorkspaceID, "host-device")
	srv := New(Config{
		Addr:          "127.0.0.1:0",
		Port:          DefaultPort,
		CertPEM:       certPEM,
		KeyPEM:        keyPEM,
		Devices:       []Device{device},
		SyncEpoch:     "epoch-auth",
		TrustedDevice: func(string) bool { return true },
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client, _ := openSyncAuthClient(t, srv, certPEM, device, "client-device")
	relayed, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "workspace",
		Ops: testWorkspaceOps(t, "other-device"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp := callSync(t, client, map[string]any{"messages": []localsync.Message{relayed}}); !resp.OK {
		t.Fatalf("trusted relay failed: %+v", resp.Error)
	}
	if workspaceProject(t, hostStore, "1a2b3c4d") == nil {
		t.Fatal("trusted relay did not reach the host document")
	}
}

// TestServerSyncRejectsSnapshotFromAnotherDevice covers snapshot author
// binding: the envelope names dev-b on dev-a's connection and is refused
// before coverage or import.
func TestServerSyncRejectsSnapshotFromAnotherDevice(t *testing.T) {
	hostStore := newMemorySyncStore(syncAuthWorkspaceID)
	srv, _, device, certPEM := newSyncAuthTestServer(t, hostStore, "epoch-auth")
	client, _ := openSyncAuthClient(t, srv, certPEM, device, "client-device")

	raw, err := json.Marshal(doc.NewWorkspace(syncAuthWorkspaceID, 1))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc:      "workspace",
		VV:       doc.VV{},
		Data:     raw,
		DeviceID: "other-device",
	})
	if err != nil {
		t.Fatal(err)
	}
	resp := callSync(t, client, map[string]any{"messages": []localsync.Message{msg}})
	if resp.OK || resp.Error == nil || resp.Error.Code != "device_mismatch" {
		t.Fatalf("mismatched snapshot response = %+v, want device_mismatch", resp)
	}
}

// TestServerSyncRejectsStaleEpoch covers the epoch on op batches: the host
// stamps its epoch on replies, refuses a batch built under an older epoch
// without applying it, and accepts the current one.
func TestServerSyncRejectsStaleEpoch(t *testing.T) {
	hostStore := newMemorySyncStore(syncAuthWorkspaceID)
	srv, _, device, certPEM := newSyncAuthTestServer(t, hostStore, "epoch-auth")

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	engine := localsync.New(newMemorySyncStore(syncAuthWorkspaceID), syncAuthWorkspaceID, "client-device")
	hello, err := engine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}
	resp := callSync(t, client, map[string]any{"messages": []localsync.Message{hello}})
	batch := decodeSyncResult(t, resp)
	if len(batch) != 1 || batch[0].Epoch != "epoch-auth" {
		t.Fatalf("plan epoch = %q, want epoch-auth", batch[0].Epoch)
	}
	var result struct {
		SyncEpoch string `json:"sync_epoch"`
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.SyncEpoch != "epoch-auth" {
		t.Fatalf("sync result epoch = %q, want epoch-auth", result.SyncEpoch)
	}

	ops := testWorkspaceOps(t, "client-device")
	stale, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: ops})
	if err != nil {
		t.Fatal(err)
	}
	stale.Epoch = "epoch-old"
	resp = callSync(t, client, map[string]any{"messages": []localsync.Message{stale}})
	if resp.OK || resp.Error == nil || resp.Error.Code != "sync_epoch_mismatch" {
		t.Fatalf("stale epoch response = %+v, want sync_epoch_mismatch", resp)
	}
	if workspaceProject(t, hostStore, "1a2b3c4d") != nil {
		t.Fatal("stale-epoch batch reached the host document")
	}

	current, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: ops})
	if err != nil {
		t.Fatal(err)
	}
	current.Epoch = "epoch-auth"
	if resp := callSync(t, client, map[string]any{"messages": []localsync.Message{current}}); !resp.OK {
		t.Fatalf("current-epoch push failed: %+v", resp.Error)
	}
	if workspaceProject(t, hostStore, "1a2b3c4d") == nil {
		t.Fatal("current-epoch push did not reach the host document")
	}
}
