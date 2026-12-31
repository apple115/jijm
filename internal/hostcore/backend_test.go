package hostcore

import (
	"errors"
	"fmt"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
)

func openStoreBackendService(t *testing.T) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func storeBackendHello(t *testing.T, workspaceID, deviceID string) localsync.Message {
	t.Helper()
	msg, err := localsync.NewMessage(localsync.TypeHello, localsync.Hello{
		Schema:      doc.Schema,
		WorkspaceID: workspaceID,
		DeviceID:    deviceID,
		Docs:        map[string]doc.VV{},
	})
	if err != nil {
		t.Fatalf("build hello: %v", err)
	}
	return msg
}

func TestStoreBackendInvalidatesCachedEnginesOnExternalWorkspaceAdoption(t *testing.T) {
	host := openStoreBackendService(t)
	peer := openStoreBackendService(t)
	oldID, newID := host.WorkspaceID(), peer.WorkspaceID()
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)

	oldHello := storeBackendHello(t, oldID, "phone")
	if _, err := backend.Sync("phone", []localsync.Message{oldHello}); err != nil {
		t.Fatal(err)
	}
	if err := host.AdoptWorkspace(newID); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Sync("phone", []localsync.Message{oldHello}); err == nil {
		t.Fatal("sync accepted a hello for the previous workspace")
	} else {
		var mismatch *localsync.WorkspaceError
		if !errors.As(err, &mismatch) || mismatch.Local != newID || mismatch.Remote != oldID {
			t.Fatalf("old workspace hello: %v", err)
		}
	}
	newHello := storeBackendHello(t, newID, "phone")
	out, err := backend.Sync("phone", []localsync.Message{newHello})
	if err != nil || len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("new workspace hello: %v, %v", out, err)
	}
}

func TestStoreBackendInvalidatesCachedEnginesOnWorkspaceAdoption(t *testing.T) {
	host := openStoreBackendService(t)
	peer := openStoreBackendService(t)
	oldWorkspaceID := host.WorkspaceID()
	newWorkspaceID := peer.WorkspaceID()
	if oldWorkspaceID == newWorkspaceID {
		t.Fatal("the fixture needs two different workspace ids")
	}

	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)

	out, err := backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, oldWorkspaceID, "phone-a"),
	})
	if err != nil {
		t.Fatalf("cached sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("cached sync response = %v, want one plan", out)
	}

	out, err = backend.Sync("phone-b", []localsync.Message{
		storeBackendHello(t, newWorkspaceID, "phone-b"),
	})
	if err != nil {
		t.Fatalf("adopting sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("adopting sync response = %v, want one plan", out)
	}
	if got := host.WorkspaceID(); got != newWorkspaceID {
		t.Fatalf("host workspace id = %q, want adopted %q", got, newWorkspaceID)
	}

	_, err = backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, oldWorkspaceID, "phone-a"),
	})
	var mismatch *localsync.WorkspaceError
	if !errors.As(err, &mismatch) {
		t.Fatalf("stale cached engine answered for %q: %v", oldWorkspaceID, err)
	}
	if mismatch.Local != newWorkspaceID || mismatch.Remote != oldWorkspaceID {
		t.Fatalf("mismatch = %+v, want local %q remote %q", mismatch, newWorkspaceID, oldWorkspaceID)
	}

	out, err = backend.Sync("phone-a", []localsync.Message{
		storeBackendHello(t, newWorkspaceID, "phone-a"),
	})
	if err != nil {
		t.Fatalf("rebuilt sync: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("rebuilt sync response = %v, want one plan", out)
	}
}

// A paired host link relays ops authored by other devices (full-mesh
// replication): once its hello binds the peer to a known workspace host,
// its pushes of phone-authored ops must be accepted. An end device that
// is not a workspace host stays author-bound and its forged push is refused.
func TestStoreBackendTrustedHostPeerMayRelayOps(t *testing.T) {
	host := openStoreBackendService(t)
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)
	policy := localsync.Policy{Epoch: "epoch-1", BindAuthors: true}
	const peerHost = "peerhost00000001"
	push := func(device string, seq uint64, typ string, payload map[string]any) localsync.Message {
		t.Helper()
		op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
		if err != nil {
			t.Fatalf("build %s op: %v", typ, err)
		}
		msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: []doc.Op{op}})
		if err != nil {
			t.Fatalf("build push: %v", err)
		}
		return msg
	}

	if _, err := backend.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		storeBackendHello(t, host.WorkspaceID(), peerHost),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		push(peerHost, 1, "host.upsert", map[string]any{
			"id": peerHost, "name": "PeerMac", "kind": "macos", "last_seen_ms": int64(1001),
		}),
	}); err != nil {
		t.Fatal(err)
	}
	if !host.IsWorkspaceHost(peerHost) {
		t.Fatal("peer host was not registered as a workspace host")
	}
	if _, err := backend.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		push("phone-device", 1, "chat.upsert", map[string]any{
			"id": "9f8e7d6c", "title": "relay", "created_at": int64(1001), "updated_at": int64(1001),
		}),
	}); err != nil {
		t.Fatalf("trusted host relay rejected: %v", err)
	}

	if _, err := backend.SyncWithPolicy("auth-phone", policy, []localsync.Message{
		storeBackendHello(t, host.WorkspaceID(), "phone-device"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.SyncWithPolicy("auth-phone", policy, []localsync.Message{
		push(peerHost, 2, "chat.upsert", map[string]any{
			"id": "9f8e7d6d", "title": "forge", "created_at": int64(1002), "updated_at": int64(1002),
		}),
	}); err == nil {
		t.Fatal("non-host device forged op was accepted")
	}
}

// One paired credential may be shared by a host relay and a phone: both
// authenticate as the same device id but announce different document
// devices in their hellos. After the host identity is bound, the phone's
// hello and its own-authored pushes must be accepted on the same engine,
// and the host's relayed pushes keep working.
func TestStoreBackendSharedCredentialHostAndPhoneSync(t *testing.T) {
	host := openStoreBackendService(t)
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)
	policy := localsync.Policy{Epoch: "epoch-1", BindAuthors: true}
	const peerHost = "peerhost00000001"
	const sharedAuth = "auth-shared"
	push := func(device string, seq uint64, typ string, payload map[string]any) localsync.Message {
		t.Helper()
		op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(2000 + seq)}, typ, payload)
		if err != nil {
			t.Fatalf("build %s op: %v", typ, err)
		}
		msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: []doc.Op{op}})
		if err != nil {
			t.Fatalf("build push: %v", err)
		}
		return msg
	}
	sync := func(msgs ...localsync.Message) error {
		t.Helper()
		_, err := backend.SyncWithPolicy(sharedAuth, policy, msgs)
		return err
	}

	if err := sync(storeBackendHello(t, host.WorkspaceID(), peerHost)); err != nil {
		t.Fatal(err)
	}
	if err := sync(push(peerHost, 1, "host.upsert", map[string]any{
		"id": peerHost, "name": "PeerMac", "kind": "macos", "last_seen_ms": int64(2001),
	})); err != nil {
		t.Fatal(err)
	}
	// The phone presents the same credential with its own document device.
	if err := sync(storeBackendHello(t, host.WorkspaceID(), "phone-device")); err != nil {
		t.Fatalf("phone hello on shared credential rejected: %v", err)
	}
	if err := sync(push("phone-device", 1, "chat.upsert", map[string]any{
		"id": "9f8e7d6c", "title": "relay", "created_at": int64(2001), "updated_at": int64(2001),
	})); err != nil {
		t.Fatalf("phone push on shared credential rejected: %v", err)
	}
	if err := sync(storeBackendHello(t, host.WorkspaceID(), peerHost)); err != nil {
		t.Fatalf("host hello after phone rejected: %v", err)
	}
	if err := sync(push(peerHost, 2, "chat.upsert", map[string]any{
		"id": "9f8e7d6d", "title": "host", "created_at": int64(2002), "updated_at": int64(2002),
	})); err != nil {
		t.Fatalf("host push after phone rejected: %v", err)
	}
}

// Regression: after a host restart (fresh StoreBackend with empty engine map),
// a known peer host's Hello sets policy.Trusted=true and policy.PeerHost=peerHost.
// notePeerDevice must still bind e.peerDevice to peerHost so subsequent non-Hello
// pushes carrying relayed/mixed-author ops remain trusted instead of failing with
// ErrForgedOp forever.
func TestStoreBackendKnownHostRelaysMixedOpsAfterRestart(t *testing.T) {
	host := openStoreBackendService(t)
	const peerHost = "peerhost00000001"
	policy := localsync.Policy{Epoch: "epoch-1", BindAuthors: true}

	op := func(device string, seq uint64, typ string, payload map[string]any) doc.Op {
		t.Helper()
		o, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(3000 + seq)}, typ, payload)
		if err != nil {
			t.Fatalf("build %s op: %v", typ, err)
		}
		return o
	}
	pushOps := func(ops ...doc.Op) localsync.Message {
		t.Helper()
		msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: ops})
		if err != nil {
			t.Fatalf("build push: %v", err)
		}
		return msg
	}

	// Register peerHost in workspace.Hosts before restart.
	if err := host.SyncApply("workspace", []doc.Op{
		op(peerHost, 1, "host.upsert", map[string]any{
			"id": peerHost, "name": "PeerMac", "kind": "macos", "last_seen_ms": int64(3001),
		}),
	}); err != nil {
		t.Fatalf("seed peerHost: %v", err)
	}
	if !host.IsWorkspaceHost(peerHost) {
		t.Fatal("peerHost was not registered as a workspace host")
	}

	// Fresh StoreBackend simulates a host restart where engine.PeerDevice() starts empty.
	restarted := &StoreBackend{}
	restarted.Configure(func() core.DocService { return host }, nil)

	if _, err := restarted.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		storeBackendHello(t, host.WorkspaceID(), peerHost),
	}); err != nil {
		t.Fatalf("hello after restart: %v", err)
	}
	// Mixed-author push in the next RPC (no Hello in this batch).
	if _, err := restarted.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		pushOps(
			op(peerHost, 2, "chat.upsert", map[string]any{"id": "c1", "title": "mac", "created_at": int64(3002), "updated_at": int64(3002)}),
			op("phone-device", 1, "chat.upsert", map[string]any{"id": "c2", "title": "phone", "created_at": int64(3001), "updated_at": int64(3001)}),
		),
	}); err != nil {
		t.Fatalf("mixed-author push after restart rejected: %v", err)
	}
	// Phone-only push followed by peerHost push must also stay trusted.
	if _, err := restarted.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		pushOps(op("phone-device", 2, "chat.upsert", map[string]any{"id": "c3", "title": "phone2", "created_at": int64(3002), "updated_at": int64(3002)})),
	}); err != nil {
		t.Fatalf("phone-only relayed push after restart rejected: %v", err)
	}
	if _, err := restarted.SyncWithPolicy("auth-peer", policy, []localsync.Message{
		pushOps(op(peerHost, 3, "chat.upsert", map[string]any{"id": "c4", "title": "mac2", "created_at": int64(3003), "updated_at": int64(3003)})),
	}); err != nil {
		t.Fatalf("host push after phone relay rejected: %v", err)
	}
}

// Regression: importing a workspace snapshot resets lastHostTouchMS, so calling
// TouchLocalHost after Handle immediately bumped the host's VV past the Ack.VV
// just returned to the client. TouchLocalHost must run before Hello/Pull, never
// mutating workspace behind a Push/Snapshot Ack.
func TestStoreBackendSnapshotImportAckMatchesPostCallVV(t *testing.T) {
	host := openStoreBackendService(t)
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)

	snapRaw, snapVV, err := host.SyncSnapshot("workspace")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc:      "workspace",
		VV:       snapVV,
		Data:     snapRaw,
		DeviceID: "peerhost00000001",
	})
	if err != nil {
		t.Fatalf("build snapshot msg: %v", err)
	}
	replies, err := backend.Sync("auth-peer", []localsync.Message{msg})
	if err != nil {
		t.Fatalf("sync snapshot: %v", err)
	}
	if len(replies) != 1 || replies[0].Type != localsync.TypeAck {
		t.Fatalf("replies = %v, want one ack", replies)
	}
	var ack localsync.Ack
	if err := replies[0].Decode(&ack); err != nil {
		t.Fatalf("decode ack: %v", err)
	}
	postVV, err := host.SyncVV("workspace")
	if err != nil {
		t.Fatalf("post vv: %v", err)
	}
	if !ack.VV.Covers(postVV) || !postVV.Covers(ack.VV) {
		t.Fatalf("snapshot ack vv %v diverged from post-call host vv %v", ack.VV, postVV)
	}
}

// One paired credential may be held by two end devices (phone and iPad)
// with distinct document devices. Each connection announces its own device;
// the first one must not lock the other out of syncing on the shared credential.
func TestStoreBackendSharedCredentialTwoEndDevicesSync(t *testing.T) {
	host := openStoreBackendService(t)
	backend := &StoreBackend{}
	backend.Configure(func() core.DocService { return host }, nil)
	const (
		sharedAuth = "auth-shared"
		phone      = "phone-device"
		ipad       = "ipad-device"
	)
	policyFor := func(peerDoc string) localsync.Policy {
		return localsync.Policy{Epoch: "epoch-1", BindAuthors: true, PeerDoc: peerDoc}
	}
	push := func(device string, seq uint64) localsync.Message {
		t.Helper()
		op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(4000 + seq)}, "chat.upsert", map[string]any{
			"id": fmt.Sprintf("%08x", seq), "title": device, "created_at": int64(4001), "updated_at": int64(4001),
		})
		if err != nil {
			t.Fatalf("build %s op: %v", device, err)
		}
		msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: "workspace", Ops: []doc.Op{op}})
		if err != nil {
			t.Fatalf("build push: %v", err)
		}
		return msg
	}
	sync := func(peerDoc string, msgs ...localsync.Message) error {
		t.Helper()
		_, err := backend.SyncWithPolicy(sharedAuth, policyFor(peerDoc), msgs)
		return err
	}

	if err := sync(phone, storeBackendHello(t, host.WorkspaceID(), phone)); err != nil {
		t.Fatalf("phone hello: %v", err)
	}
	if err := sync(phone, push(phone, 1)); err != nil {
		t.Fatalf("phone push: %v", err)
	}
	if err := sync(ipad, storeBackendHello(t, host.WorkspaceID(), ipad)); err != nil {
		t.Fatalf("ipad hello on shared credential rejected: %v", err)
	}
	if err := sync(ipad, push(ipad, 2)); err != nil {
		t.Fatalf("ipad push on shared credential rejected: %v", err)
	}
	if err := sync(phone, push(phone, 3)); err != nil {
		t.Fatalf("phone push after ipad hello rejected: %v", err)
	}
	if err := sync(ipad, push(phone, 4)); !errors.Is(err, localsync.ErrForgedOp) {
		t.Fatalf("forged push on ipad connection error = %v, want ErrForgedOp", err)
	}
	if err := sync(ipad, storeBackendHello(t, host.WorkspaceID(), phone)); !errors.Is(err, localsync.ErrPeerDevice) {
		t.Fatalf("foreign hello on ipad connection error = %v, want ErrPeerDevice", err)
	}
}
