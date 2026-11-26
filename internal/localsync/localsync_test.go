package localsync_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

func TestConvergence(t *testing.T) {
	orders := map[string][]int{
		"a-then-b": {0, 1},
		"b-then-a": {1, 0},
	}
	for _, pushFirst := range []bool{true, false} {
		mode := "pull-first"
		if pushFirst {
			mode = "push-first"
		}
		for name, order := range orders {
			t.Run(mode+"/"+name, func(t *testing.T) {
				aStore, bStore := seededStores(t)
				a := newEngine(aStore, "dev-a")
				b := newEngine(bStore, "dev-b")

				planA := planFor(t, a, b)
				planB := planFor(t, b, a)

				jobs := []func(){
					func() { exchange(t, a, b, aStore, bStore, planA, pushFirst) },
					func() { exchange(t, b, a, bStore, aStore, planB, pushFirst) },
				}
				for _, i := range order {
					jobs[i]()
				}
				assertConverged(t, aStore, bStore)
			})
		}
	}
}

func TestDuplicateAndReorderedOps(t *testing.T) {
	store := newFakeStore()
	engine := newEngine(store, "dev-b")

	first := []doc.Op{
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
			"id": "p1", "name": "alpha", "created_at": int64(1),
		}),
		workspaceOp(t, "dev-a", 2, 1001, "project.upsert", map[string]any{
			"id": "p1", "name": "beta",
		}),
		workspaceOp(t, "dev-a", 3, 1002, "project.upsert", map[string]any{
			"id": "p2", "name": "gamma", "created_at": int64(3),
		}),
	}
	ack := pushOps(t, engine, "workspace", first)
	if !sameVV(ack.VV, doc.VV{"dev-a": 3}) {
		t.Fatalf("ack vv = %v, want dev-a:3", ack.VV)
	}
	if got := store.workspace().Projects["p1"].Name; got != "beta" {
		t.Fatalf("p1 name = %q, want beta", got)
	}

	// Duplicates and a reordered replay are no-ops.
	ack = pushOps(t, engine, "workspace", []doc.Op{first[2], first[0], first[1], first[1]})
	if !sameVV(ack.VV, doc.VV{"dev-a": 3}) {
		t.Fatalf("duplicate push ack vv = %v, want dev-a:3", ack.VV)
	}
	if got := store.workspace().Projects["p1"].Name; got != "beta" {
		t.Fatalf("p1 name after duplicates = %q, want beta", got)
	}

	// A gap is buffered and changes nothing until the missing op arrives.
	fifth := workspaceOp(t, "dev-a", 5, 1004, "project.upsert", map[string]any{
		"id": "p4", "name": "epsilon", "created_at": int64(5),
	})
	ack = pushOps(t, engine, "workspace", []doc.Op{fifth})
	if !sameVV(ack.VV, doc.VV{"dev-a": 3}) {
		t.Fatalf("buffered push ack vv = %v, want dev-a:3", ack.VV)
	}
	if store.workspace().Projects["p4"] != nil {
		t.Fatal("buffered op was applied before its gap filled")
	}

	fourth := workspaceOp(t, "dev-a", 4, 1003, "project.upsert", map[string]any{
		"id": "p3", "name": "delta", "created_at": int64(4),
	})
	ack = pushOps(t, engine, "workspace", []doc.Op{fourth})
	if !sameVV(ack.VV, doc.VV{"dev-a": 5}) {
		t.Fatalf("gap-filling push ack vv = %v, want dev-a:5", ack.VV)
	}
	if store.workspace().Projects["p3"] == nil || store.workspace().Projects["p4"] == nil {
		t.Fatal("gap fill did not drain the buffered op")
	}

	// Replaying the buffered op after it applied is still a no-op.
	ack = pushOps(t, engine, "workspace", []doc.Op{fifth})
	if !sameVV(ack.VV, doc.VV{"dev-a": 5}) {
		t.Fatalf("replayed buffered op ack vv = %v, want dev-a:5", ack.VV)
	}
}

func TestOpsEventAppliesIncrementalOps(t *testing.T) {
	store := newFakeStore()
	engine := newEngine(store, "dev-b")
	op := workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "p1", "name": "alpha", "created_at": int64(1),
	})

	out := handle(t, engine, message(t, localsync.TypeOps, localsync.Ops{
		Doc: "workspace",
		Ops: []doc.Op{op},
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("ops response = %v, want one ack", messageTypes(out))
	}
	ack := decode[localsync.Ack](t, out[0])
	if !sameVV(ack.VV, doc.VV{"dev-a": 1}) {
		t.Fatalf("ack vv = %v, want dev-a:1", ack.VV)
	}
	if got := store.workspace().Projects["p1"].Name; got != "alpha" {
		t.Fatalf("p1 name = %q, want alpha", got)
	}
}

func TestPushRejectsOpsFromAnotherDocument(t *testing.T) {
	store := newFakeStore()
	engine := newEngine(store, "dev-b")
	op := chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{
		"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000),
	})

	_, err := engine.Handle(message(t, localsync.TypePush, localsync.Push{
		Doc: "workspace",
		Ops: []doc.Op{op},
	}))
	if err == nil {
		t.Fatal("push with an op from another document was accepted")
	}
	if len(store.docs) != 0 {
		t.Fatal("rejected push changed store state")
	}
}

func TestPullReturnsOpsWhenDeltaIsComplete(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{"id": "p1", "name": "alpha", "created_at": int64(1)}),
		workspaceOp(t, "dev-a", 2, 1001, "project.upsert", map[string]any{"id": "p2", "name": "beta", "created_at": int64(2)}),
		workspaceOp(t, "dev-a", 3, 1002, "project.upsert", map[string]any{"id": "p3", "name": "gamma", "created_at": int64(3)}),
	)
	bStore := newFakeStore()
	bStore.apply(t, workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{"id": "p1", "name": "alpha", "created_at": int64(1)}))

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace",
		VV:  bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeOps {
		t.Fatalf("pull response = %v, want one %s", messageTypes(out), localsync.TypeOps)
	}
	payload := decode[localsync.Ops](t, out[0])
	if len(payload.Ops) != 2 || payload.Ops[0].Seq != 2 || payload.Ops[1].Seq != 3 {
		t.Fatalf("pull ops = %+v, want seq 2 and 3", payload.Ops)
	}

	for _, resp := range out {
		handle(t, b, resp)
	}
	if !sameVV(bStore.vv("workspace"), doc.VV{"dev-a": 3}) {
		t.Fatalf("receiver vv = %v, want dev-a:3", bStore.vv("workspace"))
	}
	if bStore.workspace().Projects["p2"] == nil || bStore.workspace().Projects["p3"] == nil {
		t.Fatal("receiver did not apply the pulled ops")
	}
}

func TestPullSnapshotWhenDeltaIsIncomplete(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t,
		chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000)}),
		chatOp(t, "c1", "dev-a", 2, 1001, "item.text", map[string]any{"id": "m1", "text": "hello"}),
		chatOp(t, "c1", "dev-a", 3, 1002, "item.add", map[string]any{"id": "m2", "kind": "user", "author": "dev-a", "created_ms": int64(1002)}),
	)
	aStore.compact("chat-c1", doc.VV{"dev-a": 2})

	bStore := newFakeStore()
	bStore.apply(t, chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000)}))

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "chat-c1",
		VV:  bStore.vv("chat-c1"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("pull response = %v, want one %s", messageTypes(out), localsync.TypeSnapshot)
	}
	snap := decode[localsync.Snapshot](t, out[0])
	if !sameVV(snap.VV, doc.VV{"dev-a": 3}) {
		t.Fatalf("snapshot vv = %v, want dev-a:3", snap.VV)
	}

	acks := handle(t, b, out[0])
	if len(acks) != 1 || acks[0].Type != localsync.TypeAck {
		t.Fatalf("snapshot response = %v, want one ack", messageTypes(acks))
	}
	ack := decode[localsync.Ack](t, acks[0])
	if !ack.VV.Covers(snap.VV) {
		t.Fatalf("snapshot covering the receiver vv was rejected: ack %v, snapshot %v", ack.VV, snap.VV)
	}
	if got := bStore.chat("c1").Items["m1"].MaterializedText(); got != "hello" {
		t.Fatalf("m1 text = %q, want hello", got)
	}
	if bStore.chat("c1").Items["m2"] == nil {
		t.Fatal("snapshot did not materialize m2")
	}
	if !sameVV(bStore.vv("chat-c1"), doc.VV{"dev-a": 3}) {
		t.Fatalf("receiver vv = %v, want dev-a:3", bStore.vv("chat-c1"))
	}
}

func TestSnapshotRejectedWhenItDoesNotCoverLocalVV(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t, workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "p1", "name": "alpha", "created_at": int64(1),
	}))
	bStore := newFakeStore()
	bStore.apply(t, workspaceOp(t, "dev-b", 1, 2000, "host.upsert", map[string]any{
		"id": "h1", "name": "box", "kind": "mac",
	}))

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace",
		VV:  bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("pull response = %v, want one snapshot", messageTypes(out))
	}
	snap := decode[localsync.Snapshot](t, out[0])

	acks := handle(t, b, out[0])
	if len(acks) != 1 || acks[0].Type != localsync.TypeAck {
		t.Fatalf("snapshot response = %v, want one ack", messageTypes(acks))
	}
	ack := decode[localsync.Ack](t, acks[0])
	if ack.VV.Covers(snap.VV) {
		t.Fatalf("snapshot %v should not cover local vv %v", snap.VV, ack.VV)
	}
	if !sameVV(ack.VV, doc.VV{"dev-b": 1}) {
		t.Fatalf("rejection ack vv = %v, want dev-b:1", ack.VV)
	}

	// The rejected snapshot must not have replaced local state.
	if !sameVV(bStore.vv("workspace"), doc.VV{"dev-b": 1}) {
		t.Fatalf("rejected snapshot changed vv to %v", bStore.vv("workspace"))
	}
	if bStore.workspace().Projects["p1"] != nil {
		t.Fatal("rejected snapshot applied remote project state")
	}
	if bStore.workspace().Hosts["h1"] == nil {
		t.Fatal("rejected snapshot lost local host state")
	}
}

func TestSnapshotHandshakeAfterCompaction(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{"id": "p1", "name": "alpha", "created_at": int64(1)}),
		workspaceOp(t, "dev-a", 2, 1001, "project.upsert", map[string]any{"id": "p2", "name": "beta", "created_at": int64(2)}),
		workspaceOp(t, "dev-a", 3, 1002, "project.upsert", map[string]any{"id": "p3", "name": "gamma", "created_at": int64(3)}),
	)
	aStore.compact("workspace", doc.VV{"dev-a": 2})

	bStore := newFakeStore()
	bStore.apply(t, workspaceOp(t, "dev-b", 1, 2000, "host.upsert", map[string]any{
		"id": "h1", "name": "box", "kind": "mac",
	}))

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	plan := planFor(t, a, b)
	if len(plan.Docs) != 1 || plan.Docs[0].Doc != "workspace" || plan.Docs[0].Mode != localsync.ModeSnapshot {
		t.Fatalf("plan = %+v, want a snapshot for workspace", plan.Docs)
	}

	// The first snapshot does not cover B's offline op, so B rejects it.
	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace",
		VV:  bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("first pull response = %v, want one snapshot", messageTypes(out))
	}
	first := decode[localsync.Snapshot](t, out[0])
	acks := handle(t, b, out[0])
	ack := decode[localsync.Ack](t, acks[0])
	if ack.VV.Covers(first.VV) {
		t.Fatalf("first snapshot %v unexpectedly covered %v", first.VV, ack.VV)
	}
	if bStore.workspace().Projects["p1"] != nil {
		t.Fatal("rejected first snapshot applied remote state")
	}

	// B pushes what the snapshot lacked, then retries the pull. The snapshot
	// VV is A's vector, so it names exactly the B ops A does not have.
	ops, complete, err := bStore.OpsSince("workspace", first.VV)
	if err != nil {
		t.Fatal(err)
	}
	if !complete || len(ops) != 1 {
		t.Fatalf("B delta = %d ops, complete %v; want one op", len(ops), complete)
	}
	pushOps(t, a, "workspace", ops)

	out = handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace",
		VV:  bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("second pull response = %v, want one snapshot", messageTypes(out))
	}
	second := decode[localsync.Snapshot](t, out[0])
	if !second.VV.Covers(bStore.vv("workspace")) {
		t.Fatalf("second snapshot %v does not cover %v", second.VV, bStore.vv("workspace"))
	}
	acks = handle(t, b, out[0])
	ack = decode[localsync.Ack](t, acks[0])
	if !ack.VV.Covers(second.VV) {
		t.Fatalf("second snapshot was rejected: ack %v, snapshot %v", ack.VV, second.VV)
	}

	if bStore.workspace().Projects["p1"] == nil || bStore.workspace().Projects["p3"] == nil {
		t.Fatal("B did not materialize A's projects from the snapshot")
	}
	if !sameVV(bStore.vv("workspace"), doc.VV{"dev-a": 3, "dev-b": 1}) {
		t.Fatalf("B vv = %v, want dev-a:3 dev-b:1", bStore.vv("workspace"))
	}
	assertConverged(t, aStore, bStore)
}

func TestPlanModes(t *testing.T) {
	aStore := newFakeStore()
	bStore := newFakeStore()

	// workspace: both have state, but A compacted, so B's covered vv still
	// cannot be served as a delta.
	aStore.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{"id": "p1", "name": "alpha", "created_at": int64(1)}),
		workspaceOp(t, "dev-a", 2, 1001, "project.upsert", map[string]any{"id": "p2", "name": "beta", "created_at": int64(2)}),
		workspaceOp(t, "dev-a", 3, 1002, "project.upsert", map[string]any{"id": "p3", "name": "gamma", "created_at": int64(3)}),
	)
	aStore.compact("workspace", doc.VV{"dev-a": 2})
	bStore.apply(t, workspaceOp(t, "dev-b", 1, 2000, "host.upsert", map[string]any{
		"id": "h1", "name": "box", "kind": "mac",
	}))

	// chat-c1 exists only on A: B needs a snapshot.
	aStore.apply(t, chatOp(t, "c1", "dev-a", 1, 1003, "item.add", map[string]any{
		"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1003),
	}))

	// chat-c2 is on both sides and B is behind with a complete log: updates.
	shared := chatOp(t, "c2", "dev-a", 1, 1004, "item.add", map[string]any{
		"id": "m2", "kind": "user", "author": "dev-a", "created_ms": int64(1004),
	})
	aStore.apply(t, shared)
	bStore.apply(t, shared)

	// chat-c3 exists only on B: A needs a snapshot from B.
	bStore.apply(t, chatOp(t, "c3", "dev-b", 1, 2001, "item.add", map[string]any{
		"id": "m3", "kind": "user", "author": "dev-b", "created_ms": int64(2001),
	}))

	// chat-c4 is covered but compacted: snapshot even though B's vv is old.
	aStore.apply(t,
		chatOp(t, "c4", "dev-a", 1, 1005, "item.add", map[string]any{"id": "m4", "kind": "user", "author": "dev-a", "created_ms": int64(1005)}),
		chatOp(t, "c4", "dev-a", 2, 1006, "item.text", map[string]any{"id": "m4", "text": "hi"}),
		chatOp(t, "c4", "dev-a", 3, 1007, "item.add", map[string]any{"id": "m5", "kind": "user", "author": "dev-a", "created_ms": int64(1007)}),
	)
	aStore.compact("chat-c4", doc.VV{"dev-a": 2})
	bStore.apply(t, chatOp(t, "c4", "dev-a", 1, 1005, "item.add", map[string]any{
		"id": "m4", "kind": "user", "author": "dev-a", "created_ms": int64(1005),
	}))

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")
	plan := planFor(t, a, b)

	modes := make(map[string]string, len(plan.Docs))
	vvs := make(map[string]doc.VV, len(plan.Docs))
	for _, pd := range plan.Docs {
		modes[pd.Doc] = pd.Mode
		vvs[pd.Doc] = pd.VV
	}

	want := map[string]string{
		"workspace": localsync.ModeSnapshot,
		"chat-c1":   localsync.ModeSnapshot,
		"chat-c2":   localsync.ModeUpdates,
		"chat-c3":   localsync.ModeSnapshot,
		"chat-c4":   localsync.ModeSnapshot,
	}
	for docID, mode := range want {
		if modes[docID] != mode {
			t.Fatalf("%s mode = %q, want %q (all modes: %v)", docID, modes[docID], mode, modes)
		}
	}
	if !sameVV(vvs["workspace"], doc.VV{"dev-a": 3}) {
		t.Fatalf("workspace plan vv = %v, want dev-a:3", vvs["workspace"])
	}
	if len(vvs["chat-c3"]) != 0 {
		t.Fatalf("chat-c3 plan vv = %v, want empty because A lacks it", vvs["chat-c3"])
	}
}

func TestSchemaMismatchIsTypedAndChangesNothing(t *testing.T) {
	store := newFakeStore()
	engine := newEngine(store, "dev-a")

	hello := engine.Hello()
	hello.Schema = doc.Schema + 1

	_, err := engine.Handle(message(t, localsync.TypeHello, hello))
	if err == nil {
		t.Fatal("schema mismatch was accepted")
	}
	var schemaErr *localsync.SchemaError
	if !errors.As(err, &schemaErr) {
		t.Fatalf("error %v is not a *localsync.SchemaError", err)
	}
	if schemaErr.Local != doc.Schema || schemaErr.Remote != doc.Schema+1 {
		t.Fatalf("schema error = %+v, want local %d remote %d", schemaErr, doc.Schema, doc.Schema+1)
	}
	if len(store.docs) != 0 {
		t.Fatal("schema mismatch changed store state")
	}
}

func TestWorkspaceMismatchIsRejected(t *testing.T) {
	store := newFakeStore()
	engine := newEngine(store, "dev-a")

	hello := engine.Hello()
	hello.WorkspaceID = "another-workspace"

	_, err := engine.Handle(message(t, localsync.TypeHello, hello))
	if err == nil {
		t.Fatal("workspace mismatch was accepted")
	}
	var workspaceErr *localsync.WorkspaceError
	if !errors.As(err, &workspaceErr) {
		t.Fatalf("error %v is not a *localsync.WorkspaceError", err)
	}
	if workspaceErr.Local != testWorkspaceID || workspaceErr.Remote != "another-workspace" {
		t.Fatalf("workspace error = %+v", workspaceErr)
	}
}

func TestHelloListsLocalDocuments(t *testing.T) {
	store := newFakeStore()
	store.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{"id": "p1", "name": "alpha", "created_at": int64(1)}),
		chatOp(t, "c1", "dev-a", 1, 1001, "item.add", map[string]any{"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1001)}),
	)
	engine := newEngine(store, "dev-a")

	hello := engine.Hello()
	if hello.Schema != doc.Schema || hello.WorkspaceID != testWorkspaceID || hello.DeviceID != "dev-a" {
		t.Fatalf("hello envelope = %+v", hello)
	}
	if !sameVV(hello.Docs["workspace"], doc.VV{"dev-a": 1}) {
		t.Fatalf("workspace vv = %v, want dev-a:1", hello.Docs["workspace"])
	}
	if _, ok := hello.Docs["chat-c1"]; !ok {
		t.Fatalf("hello docs = %v, want chat-c1", hello.Docs)
	}

	msg, err := engine.HelloMessage()
	if err != nil {
		t.Fatalf("hello message: %v", err)
	}
	if msg.Type != localsync.TypeHello {
		t.Fatalf("hello message type = %q", msg.Type)
	}
	decoded := decode[localsync.Hello](t, msg)
	if !reflect.DeepEqual(decoded.Docs, hello.Docs) {
		t.Fatalf("hello message docs = %v, want %v", decoded.Docs, hello.Docs)
	}
}

func TestLocalOpsProducesIncrementalPush(t *testing.T) {
	store := newFakeStore()
	op := workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "p1", "name": "alpha", "created_at": int64(1),
	})
	store.apply(t, op)
	engine := newEngine(store, "dev-a")

	msgs, err := engine.LocalOps("workspace", []doc.Op{op})
	if err != nil {
		t.Fatalf("local ops: %v", err)
	}
	if len(msgs) != 1 || msgs[0].Type != localsync.TypeOps {
		t.Fatalf("local ops messages = %v, want one %s", messageTypes(msgs), localsync.TypeOps)
	}
	payload := decode[localsync.Ops](t, msgs[0])
	if payload.Doc != "workspace" || len(payload.Ops) != 1 || payload.Ops[0].Seq != 1 {
		t.Fatalf("local ops payload = %+v", payload)
	}

	if _, err := engine.LocalOps("workspace", []doc.Op{
		chatOp(t, "c1", "dev-a", 1, 1001, "item.add", map[string]any{"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1001)}),
	}); err == nil {
		t.Fatal("local ops accepted an op from another document")
	}
}

func TestLocalOpsChunksLargeBatch(t *testing.T) {
	store := newFakeStore()
	big := string(make([]byte, 600*1024))
	ops := []doc.Op{
		chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000)}),
		chatOp(t, "c1", "dev-a", 2, 1001, "item.text", map[string]any{"id": "m1", "text": big}),
	}
	store.apply(t, ops...)
	engine := newEngine(store, "dev-a")

	msgs, err := engine.LocalOps("chat-c1", ops)
	if err != nil {
		t.Fatalf("local ops: %v", err)
	}
	if len(msgs) < 2 {
		t.Fatalf("large local ops produced %d messages, want chunks", len(msgs))
	}

	peerStore := newFakeStore()
	peer := newEngine(peerStore, "dev-b")
	for _, msg := range msgs {
		if msg.Type != localsync.TypeChunk {
			t.Fatalf("large local ops message type = %q, want %q", msg.Type, localsync.TypeChunk)
		}
		handle(t, peer, msg)
	}
	if got := peerStore.chat("c1").Items["m1"].MaterializedText(); got != big {
		t.Fatalf("reassembled text length = %d, want %d", len(got), len(big))
	}
}

// TestPlanListsWorkspaceBeforeChats pins the plan order: the workspace carries
// chat metadata, so it must arrive before the chat documents that depend on a
// workspace row.
func TestPlanListsWorkspaceBeforeChats(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
			"id": "p1", "name": "alpha", "created_at": int64(1),
		}),
		chatOp(t, "c1", "dev-a", 1, 1001, "item.add", map[string]any{
			"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1001),
		}),
	)
	a := newEngine(aStore, "dev-a")
	b := newEngine(newFakeStore(), "dev-b")

	plan := planFor(t, a, b)
	if len(plan.Docs) != 2 {
		t.Fatalf("plan docs = %+v, want workspace and chat-c1", plan.Docs)
	}
	if plan.Docs[0].Doc != localsync.WorkspaceDoc {
		t.Fatalf("plan docs = %+v, want %q first", plan.Docs, localsync.WorkspaceDoc)
	}
	if plan.Docs[1].Doc != "chat-c1" {
		t.Fatalf("plan docs = %+v, want chat-c1 second", plan.Docs)
	}
}

// TestSnapshotImportRaceReturnsAck covers a local write landing between the
// engine's coverage check and the store's import: the store reports
// doc.ErrSnapshotNotCovered, and the engine must reject the snapshot with an
// Ack carrying the current vector instead of failing the session.
func TestSnapshotImportRaceReturnsAck(t *testing.T) {
	senderStore := newFakeStore()
	senderStore.apply(t, workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "p1", "name": "shared", "created_at": int64(1),
	}))
	receiverStore := newFakeStore()
	receiverStore.apply(t, workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
		"id": "p1", "name": "shared", "created_at": int64(1),
	}))
	receiverStore.importErr = fmt.Errorf("fake import race: %w", doc.ErrSnapshotNotCovered)

	data, vv, err := senderStore.Snapshot("workspace")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	receiver := newEngine(receiverStore, "dev-b")
	out, err := receiver.Handle(message(t, localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "workspace", VV: vv, Data: data,
	}))
	if err != nil {
		t.Fatalf("import race returned an error: %v", err)
	}
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("import race response = %v, want one ack", messageTypes(out))
	}
	ack := decode[localsync.Ack](t, out[0])
	if !sameVV(ack.VV, doc.VV{"dev-a": 1}) {
		t.Fatalf("ack vv = %v, want the receiver's current dev-a:1", ack.VV)
	}
	if !sameVV(receiverStore.vv("workspace"), doc.VV{"dev-a": 1}) {
		t.Fatalf("import race changed the receiver vv to %v", receiverStore.vv("workspace"))
	}
	if got := receiverStore.workspace().Projects["p1"].Name; got != "shared" {
		t.Fatalf("import race changed the receiver state: p1 name = %q", got)
	}
}

func bothCompactedWorkspaceStores(t *testing.T) (*fakeStore, *fakeStore) {
	t.Helper()
	aStore := newFakeStore()
	aStore.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
			"id": "pa", "name": "alpha", "created_at": int64(1),
		}),
		workspaceOp(t, "dev-a", 2, 1001, "project.upsert", map[string]any{
			"id": "pa", "name": "alpha two",
		}),
	)
	aStore.compact("workspace", doc.VV{"dev-a": 2})

	bStore := newFakeStore()
	bStore.apply(t,
		workspaceOp(t, "dev-b", 1, 2000, "project.upsert", map[string]any{
			"id": "pb", "name": "beta", "created_at": int64(2),
		}),
		workspaceOp(t, "dev-b", 2, 2001, "project.upsert", map[string]any{
			"id": "pb", "name": "beta two",
		}),
	)
	bStore.compact("workspace", doc.VV{"dev-b": 2})
	return aStore, bStore
}

// TestBothCompactedDivergenceIsTyped covers the recovery limit for a store
// that cannot merge snapshots: when both peers compacted after divergent
// writes, neither snapshot covers the other, neither op log can serve the
// missing delta, and the attempt must return the typed divergence error
// immediately instead of acking forever.
func TestBothCompactedDivergenceIsTyped(t *testing.T) {
	aStore, bStore := bothCompactedWorkspaceStores(t)
	a := newEngine(aStore, "dev-a")
	b := newEngine(plainStore{Store: bStore}, "dev-b")

	// A serves its snapshot for B's vector. One handling step must report the
	// divergence; there is no op either side can still send.
	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace", VV: bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("pull response = %v, want one snapshot", messageTypes(out))
	}
	_, err := b.Handle(out[0])
	if !errors.Is(err, localsync.ErrSnapshotDiverged) {
		t.Fatalf("divergent snapshot = %v, want ErrSnapshotDiverged", err)
	}
	if !sameVV(bStore.vv("workspace"), doc.VV{"dev-b": 2}) {
		t.Fatalf("divergent snapshot changed the receiver vv to %v", bStore.vv("workspace"))
	}
	if bStore.workspace().Projects["pa"] != nil {
		t.Fatal("divergent snapshot applied the sender's project")
	}
	if bStore.workspace().Projects["pb"].Name != "beta two" {
		t.Fatal("divergent snapshot changed the receiver's own project")
	}
}

func TestBothCompactedWorkspaceSnapshotsMerge(t *testing.T) {
	aStore, bStore := bothCompactedWorkspaceStores(t)
	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	out := handle(t, a, message(t, localsync.TypePull, localsync.Pull{
		Doc: "workspace", VV: bStore.vv("workspace"),
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeSnapshot {
		t.Fatalf("pull response = %v, want one snapshot", messageTypes(out))
	}
	replies := handle(t, b, out[0])
	if len(replies) != 1 || replies[0].Type != localsync.TypeAck {
		t.Fatalf("merged snapshot response = %v, want one ack", messageTypes(replies))
	}
	want := doc.VV{"dev-a": 2, "dev-b": 2}
	if ack := decode[localsync.Ack](t, replies[0]); !sameVV(ack.VV, want) {
		t.Fatalf("merge ack vv = %v, want %v", ack.VV, want)
	}
	if !sameVV(bStore.vv("workspace"), want) {
		t.Fatalf("merge did not keep the union vv: %v", bStore.vv("workspace"))
	}
	ws := bStore.workspace()
	if got := ws.Projects["pa"]; got == nil || got.Name != "alpha two" {
		t.Fatalf("merged pa = %+v, want the sender's alpha two", got)
	}
	if got := ws.Projects["pb"]; got == nil || got.Name != "beta two" {
		t.Fatalf("merged pb = %+v, want the receiver's beta two", got)
	}
}

func TestBothCompactedWorkspaceConverges(t *testing.T) {
	aStore, bStore := bothCompactedWorkspaceStores(t)
	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	data, vv, err := aStore.Snapshot("workspace")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	replies := handle(t, b, message(t, localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "workspace", VV: vv, Data: data,
	}))
	if len(replies) != 1 || replies[0].Type != localsync.TypeAck {
		t.Fatalf("merged snapshot response = %v, want one ack", messageTypes(replies))
	}

	pullDoc(t, b, a, aStore, "workspace")

	assertWorkspaceConverged(t, aStore.workspace().Snapshot(), bStore.workspace().Snapshot())
}

func TestBothCompactedChatSnapshotsMerge(t *testing.T) {
	aStore := newFakeStore()
	aStore.apply(t,
		chatOp(t, "c1", "dev-a", 1, 1000, "item.add", map[string]any{
			"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1000),
		}),
		chatOp(t, "c1", "dev-a", 2, 1001, "item.text", map[string]any{
			"id": "m1", "text": "hello from a",
		}),
	)
	aStore.compact("chat-c1", doc.VV{"dev-a": 2})

	bStore := newFakeStore()
	bStore.apply(t,
		chatOp(t, "c1", "dev-b", 1, 2000, "item.add", map[string]any{
			"id": "m2", "kind": "user", "author": "dev-b", "created_ms": int64(2000),
		}),
		chatOp(t, "c1", "dev-b", 2, 2001, "item.text", map[string]any{
			"id": "m2", "text": "hello from b",
		}),
	)
	bStore.compact("chat-c1", doc.VV{"dev-b": 2})

	a := newEngine(aStore, "dev-a")
	b := newEngine(bStore, "dev-b")

	data, vv, err := aStore.Snapshot("chat-c1")
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	replies := handle(t, b, message(t, localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "chat-c1", VV: vv, Data: data,
	}))
	if len(replies) != 1 || replies[0].Type != localsync.TypeAck {
		t.Fatalf("merged chat snapshot response = %v, want one ack", messageTypes(replies))
	}
	want := doc.VV{"dev-a": 2, "dev-b": 2}
	if ack := decode[localsync.Ack](t, replies[0]); !sameVV(ack.VV, want) {
		t.Fatalf("merge ack vv = %v, want %v", ack.VV, want)
	}
	chat := bStore.chat("c1")
	if got := chat.Items["m1"]; got == nil || got.MaterializedText() != "hello from a" {
		t.Fatalf("merged m1 = %+v, want the sender's item", got)
	}
	if got := chat.Items["m2"]; got == nil || got.MaterializedText() != "hello from b" {
		t.Fatalf("merged m2 = %+v, want the receiver's item", got)
	}

	pullDoc(t, b, a, aStore, "chat-c1")

	assertChatsConverged(t, aStore, bStore)
}

// TestDeletedDocumentIsAcked covers a chat tombstoned on this device while a
// peer still plans to sync it: pull, push and snapshot must acknowledge with
// an empty vector instead of failing the session.
func TestDeletedDocumentIsAcked(t *testing.T) {
	store := newFakeStore()
	store.gone = map[string]bool{"chat-gone": true}
	e := newEngine(store, "dev-a")

	out := handle(t, e, message(t, localsync.TypePull, localsync.Pull{Doc: "chat-gone"}))
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("pull of a deleted document = %v, want one ack", messageTypes(out))
	}
	if ack := decode[localsync.Ack](t, out[0]); len(ack.VV) != 0 {
		t.Fatalf("pull ack vv = %v, want empty", ack.VV)
	}

	op := chatOp(t, "gone", "dev-b", 1, 3000, "item.add", map[string]any{
		"id": "m1", "kind": "user", "author": "dev-b", "created_ms": int64(3000),
	})
	if ack := pushOps(t, e, "chat-gone", []doc.Op{op}); len(ack.VV) != 0 {
		t.Fatalf("push ack vv = %v, want empty", ack.VV)
	}

	raw, err := json.Marshal(doc.NewChatDoc("gone").Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	out = handle(t, e, message(t, localsync.TypeSnapshot, localsync.Snapshot{
		Doc: "chat-gone", VV: doc.VV{}, Data: raw,
	}))
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("snapshot for a deleted document = %v, want one ack", messageTypes(out))
	}
	if ack := decode[localsync.Ack](t, out[0]); len(ack.VV) != 0 {
		t.Fatalf("snapshot ack vv = %v, want empty", ack.VV)
	}
}
