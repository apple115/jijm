package localsync_test

import (
	"encoding/json"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

type countingVVStore struct {
	*fakeStore
	snapshotCalls int
	vvCalls       int
	opsSinceCalls int
}

func (s *countingVVStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	s.snapshotCalls++
	return s.fakeStore.Snapshot(docID)
}

func (s *countingVVStore) VV(docID string) (doc.VV, error) {
	s.vvCalls++
	_, vv, err := s.fakeStore.Snapshot(docID)
	return vv, err
}

func (s *countingVVStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	s.opsSinceCalls++
	return s.fakeStore.OpsSince(docID, vv)
}

var _ localsync.VVReader = (*countingVVStore)(nil)

func vvTestOp(t *testing.T, docID, device string, seq uint64, ms int64) doc.Op {
	t.Helper()
	if docID == localsync.WorkspaceDoc {
		op, err := doc.NewOp(docID, device, seq, doc.HLC{MS: ms}, "chat.upsert", map[string]any{
			"id": "a", "title": "chat a",
		})
		if err != nil {
			t.Fatalf("NewOp workspace: %v", err)
		}
		return op
	}
	op, err := doc.NewOp(docID, device, seq, doc.HLC{MS: ms}, "item.add", map[string]any{
		"id": "i1", "kind": "user", "author": device, "created_ms": ms,
	})
	if err != nil {
		t.Fatalf("NewOp: %v", err)
	}
	return op
}

func TestVVReaderAvoidsSnapshotOnHelloPlanDeltaPullAndPush(t *testing.T) {
	clientRaw := newFakeStore()
	hostRaw := newFakeStore()

	// Seed 5 identical docs on both sides.
	for _, id := range []string{"workspace", "chat-a", "chat-b", "chat-c", "chat-d"} {
		op := vvTestOp(t, id, "host", 1, 100)
		if err := hostRaw.Apply(id, []doc.Op{op}); err != nil {
			t.Fatalf("host apply %s: %v", id, err)
		}
		if err := clientRaw.Apply(id, []doc.Op{op}); err != nil {
			t.Fatalf("client apply %s: %v", id, err)
		}
	}
	// Client adds one new op to chat-d.
	clientOp := vvTestOp(t, "chat-d", "client", 1, 200)
	if err := clientRaw.Apply("chat-d", []doc.Op{clientOp}); err != nil {
		t.Fatalf("client apply chat-d: %v", err)
	}

	clientStore := &countingVVStore{fakeStore: clientRaw}
	hostStore := &countingVVStore{fakeStore: hostRaw}

	clientEngine := localsync.New(clientStore, "ws-1", "client")
	hostEngine := localsync.New(hostStore, "ws-1", "host")

	// 1. Hello on client should use VV(), never Snapshot().
	helloMsg, err := clientEngine.HelloMessage()
	if err != nil {
		t.Fatalf("HelloMessage: %v", err)
	}
	if clientStore.snapshotCalls != 0 {
		t.Fatalf("client HelloMessage called Snapshot %d times, want 0", clientStore.snapshotCalls)
	}
	if clientStore.vvCalls == 0 {
		t.Fatalf("client HelloMessage did not call VV()")
	}

	// 2. Plan on host should use VV(), never Snapshot(), and skip OpsSince for unchanged docs.
	replies, err := hostEngine.Handle(helloMsg)
	if err != nil {
		t.Fatalf("host Handle(hello): %v", err)
	}
	if len(replies) != 1 || replies[0].Type != localsync.TypePlan {
		t.Fatalf("host hello reply = %v, want single plan", replies)
	}
	if hostStore.snapshotCalls != 0 {
		t.Fatalf("host buildPlan called Snapshot %d times, want 0", hostStore.snapshotCalls)
	}
	if hostStore.opsSinceCalls != 0 {
		t.Fatalf("host buildPlan called OpsSince %d times for unchanged/ahead-peer docs, want 0", hostStore.opsSinceCalls)
	}

	// 3. Push on host should apply and ack using VV(), never Snapshot().
	pushMsg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
		Doc: "chat-d",
		Ops: []doc.Op{clientOp},
	})
	if err != nil {
		t.Fatalf("NewMessage(push): %v", err)
	}
	ackReplies, err := hostEngine.Handle(pushMsg)
	if err != nil {
		t.Fatalf("host Handle(push): %v", err)
	}
	if len(ackReplies) != 1 || ackReplies[0].Type != localsync.TypeAck {
		t.Fatalf("host push reply = %v, want single ack", ackReplies)
	}
	if hostStore.snapshotCalls != 0 {
		t.Fatalf("host handlePush called Snapshot %d times, want 0", hostStore.snapshotCalls)
	}

	// 4. Delta pull on host (when op log covers requester VV) should also avoid Snapshot().
	hostOp := vvTestOp(t, "chat-d", "host", 2, 300)
	if err := hostRaw.Apply("chat-d", []doc.Op{hostOp}); err != nil {
		t.Fatalf("host apply chat-d op 2: %v", err)
	}
	pullMsg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{
		Doc: "chat-d",
		VV:  doc.VV{"host": 1, "client": 1},
	})
	if err != nil {
		t.Fatalf("NewMessage(pull): %v", err)
	}
	pullReplies, err := hostEngine.Handle(pullMsg)
	if err != nil {
		t.Fatalf("host Handle(pull): %v", err)
	}
	if len(pullReplies) != 1 || pullReplies[0].Type != localsync.TypeOps {
		t.Fatalf("host pull reply = %v, want single ops", pullReplies)
	}
	if hostStore.snapshotCalls != 0 {
		t.Fatalf("host delta handlePull called Snapshot %d times, want 0", hostStore.snapshotCalls)
	}
}
