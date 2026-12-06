package localsync_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func projectOp(t *testing.T, device string, seq uint64, ms int64, id string) doc.Op {
	t.Helper()
	return workspaceOp(t, device, seq, ms, "project.upsert", map[string]any{
		"id": id, "name": id, "path": "/" + id, "created_at": int64(1),
	})
}

// helloInto binds a host engine to peer's document device, as the first batch
// of a real session does.
func helloInto(t *testing.T, host, peer *localsync.Engine) {
	t.Helper()
	handle(t, host, message(t, localsync.TypeHello, peer.Hello()))
}

// TestPushRejectsForgedOps is the core author-binding rule: once a connection
// announces its document device, a push carrying another device's op is
// refused whole and nothing reaches the store.
func TestPushRejectsForgedOps(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{Epoch: "epoch-1", BindAuthors: true})
	peer := newEngine(newFakeStore(), "dev-a")
	helloInto(t, host, peer)

	forged := projectOp(t, "dev-b", 1, 1000, "p-forged")
	_, err := host.Handle(message(t, localsync.TypePush, localsync.Push{
		Doc: "workspace", Ops: []doc.Op{forged},
	}))
	if !errors.Is(err, localsync.ErrForgedOp) {
		t.Fatalf("forged push error = %v, want ErrForgedOp", err)
	}
	var forgedErr *localsync.ForgedOpError
	if !errors.As(err, &forgedErr) || forgedErr.Author != "dev-b" || forgedErr.Device != "dev-a" {
		t.Fatalf("forged push error = %#v, want author dev-b on dev-a's connection", err)
	}
	if store.has("workspace") {
		t.Fatalf("forged push created the workspace document: %v", store.vv("workspace"))
	}

	valid := projectOp(t, "dev-a", 1, 1000, "p-ok")
	ack := pushOps(t, host, "workspace", []doc.Op{valid})
	if ack.VV["dev-a"] != 1 {
		t.Fatalf("ack vv = %v, want dev-a at 1", ack.VV)
	}
	if store.workspace().Projects["p-ok"] == nil {
		t.Fatalf("valid op did not apply: %v", store.workspace().Projects)
	}
	if store.workspace().Projects["p-forged"] != nil {
		t.Fatalf("forged op applied after all: %v", store.workspace().Projects)
	}
}

// TestPushRejectsMixedAuthors covers a batch that tries to smuggle a forged op
// behind a valid one: the batch is refused before anything applies.
func TestPushRejectsMixedAuthors(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{BindAuthors: true})
	peer := newEngine(newFakeStore(), "dev-a")
	helloInto(t, host, peer)

	_, err := host.Handle(message(t, localsync.TypePush, localsync.Push{
		Doc: "workspace",
		Ops: []doc.Op{
			projectOp(t, "dev-a", 1, 1000, "p-a"),
			projectOp(t, "dev-b", 1, 1001, "p-b"),
		},
	}))
	if !errors.Is(err, localsync.ErrForgedOp) {
		t.Fatalf("mixed-author push error = %v, want ErrForgedOp", err)
	}
	if store.has("workspace") {
		t.Fatalf("mixed-author push applied ops: %v", store.vv("workspace"))
	}
}

// TestPushBindsFirstAuthorForAnUnboundPeer covers a peer that pushes before it
// says hello: the first all-single-author batch pins the device, and a later
// different author is refused.
func TestPushBindsFirstAuthorForAnUnboundPeer(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{BindAuthors: true})

	ack := pushOps(t, host, "workspace", []doc.Op{projectOp(t, "dev-a", 1, 1000, "p-a")})
	if ack.VV["dev-a"] != 1 {
		t.Fatalf("ack vv = %v, want dev-a at 1", ack.VV)
	}
	if got := host.PeerDevice(); got != "dev-a" {
		t.Fatalf("bound peer device = %q, want dev-a", got)
	}
	_, err := host.Handle(message(t, localsync.TypePush, localsync.Push{
		Doc: "workspace", Ops: []doc.Op{projectOp(t, "dev-b", 1, 1000, "p-b")},
	}))
	if !errors.Is(err, localsync.ErrForgedOp) {
		t.Fatalf("second author error = %v, want ErrForgedOp", err)
	}
}

// TestTrustedPolicyAllowsRelayedOps keeps the same-user Unix socket (and an
// explicitly trusted host-to-host link) able to relay another device's ops.
func TestTrustedPolicyAllowsRelayedOps(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{BindAuthors: true, Trusted: true})
	peer := newEngine(newFakeStore(), "dev-a")
	helloInto(t, host, peer)

	ack := pushOps(t, host, "workspace", []doc.Op{projectOp(t, "dev-b", 1, 1000, "p-relayed")})
	if ack.VV["dev-b"] != 1 {
		t.Fatalf("ack vv = %v, want relayed dev-b at 1", ack.VV)
	}
	if host.PeerDevice() != "" {
		t.Fatalf("trusted connection pinned a peer device %q", host.PeerDevice())
	}
}

// TestSnapshotDeviceMismatchRejected covers snapshot author binding: a
// snapshot naming a device other than the bound peer is refused before any
// state is touched.
func TestSnapshotDeviceMismatchRejected(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{BindAuthors: true})
	peer := newEngine(newFakeStore(), "dev-a")
	helloInto(t, host, peer)

	snap, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc:      "workspace",
		VV:       doc.VV{"dev-b": 1},
		Data:     json.RawMessage(`{"schema":1}`),
		DeviceID: "dev-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = host.Handle(snap)
	if !errors.Is(err, localsync.ErrPeerDevice) {
		t.Fatalf("snapshot from another device error = %v, want ErrPeerDevice", err)
	}
	if store.has("workspace") {
		t.Fatalf("rejected snapshot created the workspace document")
	}
}

// TestSnapshotWithoutDeviceIDStaysCompatible keeps an older sender working:
// the snapshot is imported, but it does not pin or conflict with an author.
func TestSnapshotWithoutDeviceIDStaysCompatible(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	host.SetPolicy(localsync.Policy{BindAuthors: true})
	peer := newEngine(newFakeStore(), "dev-a")
	helloInto(t, host, peer)

	peerStore := newFakeStore()
	peerStore.apply(t, projectOp(t, "dev-a", 1, 1000, "p-old"))
	data, vv, err := peerStore.Snapshot("workspace")
	if err != nil {
		t.Fatal(err)
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "workspace", VV: vv, Data: data,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := host.Handle(msg)
	if err != nil {
		t.Fatalf("snapshot without device id: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("snapshot response = %v, want one ack", messageTypes(out))
	}
	if store.workspace().Projects["p-old"] == nil {
		t.Fatalf("compatible snapshot was not imported: %v", store.workspace().Projects)
	}
}

// TestEpochMismatchRejected refuses a batch built under another epoch while an
// epoch-less older peer stays accepted. Outgoing replies carry the current
// epoch.
func TestEpochMismatchRejected(t *testing.T) {
	host := newEngine(newFakeStore(), "host-device")
	host.SetPolicy(localsync.Policy{Epoch: "epoch-new"})
	peer := newEngine(newFakeStore(), "dev-a")

	stale, err := localsync.NewMessage(localsync.TypeHello, peer.Hello())
	if err != nil {
		t.Fatal(err)
	}
	stale.Epoch = "epoch-old"
	if _, err := host.Handle(stale); !errors.Is(err, localsync.ErrEpochMismatch) {
		t.Fatalf("stale epoch error = %v, want ErrEpochMismatch", err)
	}

	out := handle(t, host, message(t, localsync.TypeHello, peer.Hello()))
	if len(out) != 1 || out[0].Epoch != "epoch-new" {
		t.Fatalf("plan epoch = %q, want epoch-new", out[0].Epoch)
	}
}

// TestFutureClockSkewRejected refuses an op batched more than MaxClockSkew in
// the future and accepts a legitimate skew under the bound.
func TestFutureClockSkewRejected(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")

	now := time.Now()
	future := projectOp(t, "dev-a", 1, now.Add(localsync.MaxClockSkew+time.Minute).UnixMilli(), "p-future")
	_, err := host.Handle(message(t, localsync.TypePush, localsync.Push{
		Doc: "workspace", Ops: []doc.Op{future},
	}))
	if !errors.Is(err, localsync.ErrClockSkew) {
		t.Fatalf("future push error = %v, want ErrClockSkew", err)
	}
	var skewErr *localsync.ClockSkewError
	if !errors.As(err, &skewErr) || skewErr.Device != "dev-a" || skewErr.Seq != 1 {
		t.Fatalf("future push error = %#v, want dev-a/1", err)
	}
	if store.has("workspace") {
		t.Fatalf("future op reached the store: %v", store.vv("workspace"))
	}

	near := projectOp(t, "dev-a", 1, now.Add(2*time.Minute).UnixMilli(), "p-near")
	ack := pushOps(t, host, "workspace", []doc.Op{near})
	if ack.VV["dev-a"] != 1 {
		t.Fatalf("near-skew ack vv = %v, want dev-a at 1", ack.VV)
	}
}

// TestWatermarksAdvanceWithoutRegressing covers the cheap per-device
// watermark: applied sequences and HLCs advance, duplicates do not regress
// them, and the op log is untouched.
func TestWatermarksAdvanceWithoutRegressing(t *testing.T) {
	store := newFakeStore()
	host := newEngine(store, "host-device")
	now := time.Now()
	first := projectOp(t, "dev-a", 1, now.Add(-2*time.Hour).UnixMilli(), "p-1")
	second := projectOp(t, "dev-a", 2, now.Add(-time.Hour).UnixMilli(), "p-2")
	pushOps(t, host, "workspace", []doc.Op{first, second})

	marks := host.Watermarks("workspace")
	if marks["dev-a"].Seq != 2 || marks["dev-a"].HLC.MS != second.HLC.MS {
		t.Fatalf("watermark = %+v, want seq 2 at %d", marks["dev-a"], second.HLC.MS)
	}

	// Replaying an older duplicate keeps the ack and watermark at 2.
	replay := projectOp(t, "dev-a", 1, now.Add(-9*time.Hour).UnixMilli(), "p-1")
	ack := pushOps(t, host, "workspace", []doc.Op{replay})
	if ack.VV["dev-a"] != 2 {
		t.Fatalf("duplicate ack vv = %v, want dev-a at 2", ack.VV)
	}
	marks = host.Watermarks("workspace")
	if marks["dev-a"].Seq != 2 || marks["dev-a"].HLC.MS != second.HLC.MS {
		t.Fatalf("watermark regressed to %+v", marks["dev-a"])
	}
	if len(store.docs["workspace"].log) != 2 {
		t.Fatalf("op log length = %d, want 2 (ops are never deleted)", len(store.docs["workspace"].log))
	}
}
