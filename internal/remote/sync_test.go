package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// memorySyncStore is a minimal in-memory localsync.Store for the transport
// test. The real desktop adapter is exercised in internal/app; here the
// point is the wire method, the authenticated identity and the error mapping.
type memorySyncStore struct {
	mu    sync.Mutex
	ws    *doc.Workspace
	chats map[string]*doc.ChatDoc
	ops   map[string][]doc.Op
	seen  map[string]bool
}

func newMemorySyncStore(workspaceID string) *memorySyncStore {
	return &memorySyncStore{
		ws:    doc.NewWorkspace(workspaceID, 1000),
		chats: make(map[string]*doc.ChatDoc),
		ops:   make(map[string][]doc.Op),
		seen:  make(map[string]bool),
	}
}

func (s *memorySyncStore) Apply(docID string, ops []doc.Op) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.applyLocked(docID, ops)
}

func (s *memorySyncStore) applyLocked(docID string, ops []doc.Op) error {
	for i, op := range ops {
		if op.Doc != docID {
			return fmt.Errorf("op %d names %q, want %q", i, op.Doc, docID)
		}
		var target interface{ Apply(doc.Op) error }
		switch {
		case docID == "workspace":
			target = s.ws
		case len(docID) > 5 && docID[:5] == "chat-":
			id := docID[5:]
			chat := s.chats[id]
			if chat == nil {
				chat = doc.NewChatDoc(id)
				s.chats[id] = chat
			}
			target = chat
		default:
			return fmt.Errorf("unknown document %q", docID)
		}
		if err := target.Apply(op); err != nil {
			return err
		}
		key := fmt.Sprintf("%s|%s|%d", docID, op.Device, op.Seq)
		if !s.seen[key] {
			s.seen[key] = true
			s.ops[docID] = append(s.ops[docID], op)
		}
	}
	return nil
}

func (s *memorySyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		snapshot any
		vv       doc.VV
	)
	if docID == "workspace" {
		snap := s.ws.Snapshot()
		snapshot, vv = snap, snap.VV
	} else if len(docID) > 5 && docID[:5] == "chat-" {
		chat := s.chats[docID[5:]]
		if chat == nil {
			return nil, nil, localsync.ErrDocNotFound
		}
		snap := chat.Snapshot()
		snapshot, vv = snap, snap.VV
	} else {
		return nil, nil, localsync.ErrDocNotFound
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, nil, err
	}
	return raw, cloneTestVV(vv), nil
}

func (s *memorySyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []doc.Op
	for _, op := range s.ops[docID] {
		if op.Seq > vv[op.Device] {
			out = append(out, op)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Device != out[j].Device {
			return out[i].Device < out[j].Device
		}
		return out[i].Seq < out[j].Seq
	})
	return out, true, nil
}

func (s *memorySyncStore) ImportSnapshot(docID string, data json.RawMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if docID == "workspace" {
		var ws doc.Workspace
		if err := json.Unmarshal(data, &ws); err != nil {
			return err
		}
		s.ws = &ws
		return nil
	}
	if len(docID) <= 5 || docID[:5] != "chat-" {
		return localsync.ErrDocNotFound
	}
	var chat doc.ChatDoc
	if err := json.Unmarshal(data, &chat); err != nil {
		return err
	}
	s.chats[docID[5:]] = &chat
	return nil
}

func (s *memorySyncStore) Docs() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{"workspace"}
	for id := range s.chats {
		out = append(out, "chat-"+id)
	}
	sort.Strings(out[1:])
	return out, nil
}

func cloneTestVV(vv doc.VV) doc.VV {
	out := make(doc.VV, len(vv))
	for device, seq := range vv {
		out[device] = seq
	}
	return out
}

func applyTestOps(t *testing.T, store *memorySyncStore, docID string, ops ...doc.Op) {
	t.Helper()
	if err := store.Apply(docID, ops); err != nil {
		t.Fatalf("apply %s: %v", docID, err)
	}
}

func testWorkspaceOps(t *testing.T, device string) []doc.Op {
	t.Helper()
	var ops []doc.Op
	add := func(seq uint64, typ string, payload map[string]any) {
		op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
		if err != nil {
			t.Fatalf("build %s: %v", typ, err)
		}
		ops = append(ops, op)
	}
	add(1, "project.upsert", map[string]any{
		"id": "1a2b3c4d", "name": "jijm", "host_id": "host-device",
		"path": "/tmp/jijm", "created_at": int64(1000),
	})
	add(2, "chat.upsert", map[string]any{
		"id": "9f8e7d6c", "title": "wire", "project_id": "1a2b3c4d",
		"host_id": "host-device", "created_at": int64(1000), "updated_at": int64(1000),
	})
	return ops
}

func testChatOps(t *testing.T, device, itemID, text string) []doc.Op {
	t.Helper()
	// Each device has its own contiguous sequence and clock base; the host's
	// clock is later only so the merged order is deterministic.
	start := uint64(1)
	base := int64(2000)
	if device == "host-device" {
		base = 3000
	}
	add, err := doc.NewOp("chat-9f8e7d6c", device, start, doc.HLC{MS: base + int64(start)}, "item.add", map[string]any{
		"id": itemID, "kind": "user", "author": device, "created_ms": base,
	})
	if err != nil {
		t.Fatal(err)
	}
	textOp, err := doc.NewOp("chat-9f8e7d6c", device, start+1, doc.HLC{MS: base + int64(start+1)}, "item.text", map[string]any{
		"id": itemID, "device": device, "seq": int(start + 1), "text": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	return []doc.Op{add, textOp}
}

// syncTestBackend delegates the sync method to the host engine while keeping
// the ordinary fake for the rest of the Backend surface.
type syncTestBackend struct {
	*fakeBackend
	mu       sync.Mutex
	engine   *localsync.Engine
	policies map[string]localsync.Policy
	devices  []string
}

func (b *syncTestBackend) SetSyncPolicy(deviceID string, policy localsync.Policy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.policies == nil {
		b.policies = make(map[string]localsync.Policy)
	}
	b.policies[deviceID] = policy
}

func (b *syncTestBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	b.devices = append(b.devices, deviceID)
	engine := b.engine
	policy := b.policies[deviceID]
	b.mu.Unlock()
	if engine == nil {
		return nil, errors.New("test backend has no engine")
	}
	engine.SetPolicy(policy)
	var out []localsync.Message
	for _, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil {
			return nil, err
		}
		out = append(out, replies...)
	}
	return out, nil
}

func (b *syncTestBackend) syncedDevices() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.devices...)
}

func callSync(t *testing.T, client *testClient, params any) serverMessage {
	t.Helper()
	return client.request(t, "sync", params)
}

func decodeSyncResult(t *testing.T, msg serverMessage) []localsync.Message {
	t.Helper()
	if !msg.OK {
		t.Fatalf("sync failed: %+v", msg.Error)
	}
	var result struct {
		Messages []localsync.Message `json:"messages"`
	}
	if err := json.Unmarshal(msg.Result, &result); err != nil {
		t.Fatalf("decode sync result %s: %v", msg.Result, err)
	}
	return result.Messages
}

// TestServerSyncConvergesDocuments is the M3 wire contract end to end: the
// host engine lives behind the server backend, a client engine in the test
// pushes its offline ops and pulls the host's, and both workspace and chat
// documents converge through the authenticated "sync" method.
func TestServerSyncConvergesDocuments(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	hostStore := newMemorySyncStore("0123456789abcdef")
	applyTestOps(t, hostStore, "workspace", testWorkspaceOps(t, "host-device")...)
	applyTestOps(t, hostStore, "chat-9f8e7d6c", testChatOps(t, "host-device", "1111111111111111", "host reply")...)

	backend := &syncTestBackend{fakeBackend: newFakeBackend()}
	backend.engine = localsync.New(hostStore, "0123456789abcdef", "host-device")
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

	clientStore := newMemorySyncStore("0123456789abcdef")
	applyTestOps(t, clientStore, "workspace", testWorkspaceOps(t, "host-device")...)
	applyTestOps(t, clientStore, "chat-9f8e7d6c", testChatOps(t, "client-device", "2222222222222222", "offline ping")...)
	clientEngine := localsync.New(clientStore, "0123456789abcdef", "client-device")

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	hello, err := clientEngine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}
	planMessages := decodeSyncResult(t, callSync(t, client, map[string]any{"messages": []localsync.Message{hello}}))
	if len(planMessages) != 1 || planMessages[0].Type != localsync.TypePlan {
		t.Fatalf("hello response = %v, want one plan", planMessages)
	}
	var plan localsync.Plan
	if err := planMessages[0].Decode(&plan); err != nil {
		t.Fatal(err)
	}
	hostVVs := make(map[string]doc.VV, len(plan.Docs))
	for _, pd := range plan.Docs {
		hostVVs[pd.Doc] = pd.VV
	}
	if _, ok := hostVVs["workspace"]; !ok {
		t.Fatalf("plan does not name the workspace: %+v", plan.Docs)
	}
	if _, ok := hostVVs["chat-9f8e7d6c"]; !ok {
		t.Fatalf("plan does not name the chat: %+v", plan.Docs)
	}

	// Push first: the host needs the client's chat ops before a pull can be
	// served as a delta (a snapshot would not be accepted over the client vv).
	var pushes []localsync.Message
	for _, pd := range plan.Docs {
		ops, complete, err := clientStore.OpsSince(pd.Doc, hostVVs[pd.Doc])
		if err != nil || !complete {
			t.Fatalf("client OpsSince(%s): complete=%v err=%v", pd.Doc, complete, err)
		}
		if len(ops) == 0 {
			continue
		}
		msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: pd.Doc, Ops: ops})
		if err != nil {
			t.Fatal(err)
		}
		pushes = append(pushes, msg)
	}
	if len(pushes) == 0 {
		t.Fatal("the client had no offline ops to push")
	}
	pushResponses := decodeSyncResult(t, callSync(t, client, map[string]any{"messages": pushes}))
	for _, msg := range pushResponses {
		if _, err := clientEngine.Handle(msg); err != nil {
			t.Fatalf("client handles push response: %v", err)
		}
	}

	// Pull after the push: each document is now a delta the client lacks.
	var pulls []localsync.Message
	for _, pd := range plan.Docs {
		_, vv, err := clientStore.Snapshot(pd.Doc)
		if err != nil {
			t.Fatalf("client snapshot %s: %v", pd.Doc, err)
		}
		msg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: pd.Doc, VV: vv})
		if err != nil {
			t.Fatal(err)
		}
		pulls = append(pulls, msg)
	}
	pullResponses := decodeSyncResult(t, callSync(t, client, map[string]any{"messages": pulls}))
	for _, msg := range pullResponses {
		if _, err := clientEngine.Handle(msg); err != nil {
			t.Fatalf("client handles pull response: %v", err)
		}
	}

	// The host must have the client's item, and the client the host's.
	assertChatText(t, hostStore, "chat-9f8e7d6c", "offline ping")
	assertChatText(t, clientStore, "chat-9f8e7d6c", "host reply")

	hostItems := chatTexts(t, hostStore, "chat-9f8e7d6c")
	clientItems := chatTexts(t, clientStore, "chat-9f8e7d6c")
	if len(hostItems) != 2 || len(clientItems) != 2 {
		t.Fatalf("host items = %v, client items = %v, want both items merged", hostItems, clientItems)
	}
	for _, text := range []string{"host reply", "offline ping"} {
		assertChatText(t, hostStore, "chat-9f8e7d6c", text)
		assertChatText(t, clientStore, "chat-9f8e7d6c", text)
	}

	// Workspace metadata converged.
	hostWS, _, err := hostStore.Snapshot("workspace")
	if err != nil {
		t.Fatal(err)
	}
	clientWS, _, err := clientStore.Snapshot("workspace")
	if err != nil {
		t.Fatal(err)
	}
	if string(hostWS) != string(clientWS) {
		t.Fatalf("workspace documents diverged:\nhost=%s\nclient=%s", hostWS, clientWS)
	}

	devices := backend.syncedDevices()
	if len(devices) == 0 || devices[0] != device.ID {
		t.Fatalf("backend device ids = %v, want the authenticated %q", devices, device.ID)
	}
}

func chatTexts(t *testing.T, store *memorySyncStore, docID string) []string {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	chat := store.chats[docID[5:]]
	if chat == nil {
		return nil
	}
	out := make([]string, 0, len(chat.Items))
	for _, item := range chat.Items {
		out = append(out, item.MaterializedText())
	}
	return out
}

func assertChatText(t *testing.T, store *memorySyncStore, docID, want string) {
	t.Helper()
	for _, text := range chatTexts(t, store, docID) {
		if text == want {
			return
		}
	}
	t.Fatalf("%s texts = %v, want %q", docID, chatTexts(t, store, docID), want)
}

// TestServerSyncRejectsAnotherWorkspace covers identity on the wire: a hello
// naming a different workspace is refused with the typed error code, and the
// host documents are untouched.
func TestServerSyncRejectsAnotherWorkspace(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	hostStore := newMemorySyncStore("0123456789abcdef")
	backend := &syncTestBackend{fakeBackend: newFakeBackend()}
	backend.engine = localsync.New(hostStore, "0123456789abcdef", "host-device")
	srv := New(Config{
		Addr: "127.0.0.1:0", Port: DefaultPort, CertPEM: certPEM, KeyPEM: keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	otherEngine := localsync.New(newMemorySyncStore("fedcba9876543210"), "fedcba9876543210", "client-device")
	hello, err := otherEngine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}
	resp := callSync(t, client, map[string]any{"messages": []localsync.Message{hello}})
	if resp.OK {
		t.Fatal("sync accepted another workspace")
	}
	if resp.Error == nil || resp.Error.Code != "workspace_mismatch" {
		t.Fatalf("sync error = %+v, want workspace_mismatch", resp.Error)
	}
	if before, _, _ := hostStore.Snapshot("workspace"); before == nil {
		t.Fatal("workspace unreadable after rejection")
	}
}

// TestServerSyncUsesAuthenticatedDevice covers the identity rule: a body
// device_id is never trusted; the backend receives the device id the
// connection authenticated as.
func TestServerSyncUsesAuthenticatedDevice(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	hostStore := newMemorySyncStore("0123456789abcdef")
	backend := &syncTestBackend{fakeBackend: newFakeBackend()}
	backend.engine = localsync.New(hostStore, "0123456789abcdef", "host-device")
	srv := New(Config{
		Addr: "127.0.0.1:0", Port: DefaultPort, CertPEM: certPEM, KeyPEM: keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	engine := localsync.New(newMemorySyncStore("0123456789abcdef"), "0123456789abcdef", "client-device")
	hello, err := engine.HelloMessage()
	if err != nil {
		t.Fatal(err)
	}
	resp := callSync(t, client, map[string]any{
		"device_id": "somebody-else",
		"messages":  []localsync.Message{hello},
	})
	if !resp.OK {
		t.Fatalf("sync failed: %+v", resp.Error)
	}
	devices := backend.syncedDevices()
	if len(devices) != 1 || devices[0] != device.ID {
		t.Fatalf("backend device ids = %v, want the authenticated %q", devices, device.ID)
	}
}
