package hostcore

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

const divergenceWorkspaceID = "ws-divergence-test"
const divergenceDevA = "aaaaaaaaaaaaaaaa"
const divergenceDevB = "bbbbbbbbbbbbbbbb"

type divergenceStore struct {
	ws    *doc.Workspace
	log   []doc.Op
	floor doc.VV
}

func newDivergenceStore() *divergenceStore {
	return &divergenceStore{ws: doc.NewWorkspace(divergenceWorkspaceID, 0), floor: doc.VV{}}
}

func cloneDivergenceVV(vv doc.VV) doc.VV {
	out := make(doc.VV, len(vv))
	for k, v := range vv {
		out[k] = v
	}
	return out
}

func (s *divergenceStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	if docID != "workspace" {
		return nil, nil, localsync.ErrDocNotFound
	}
	snap := s.ws.Snapshot()
	data, err := json.Marshal(&snap)
	if err != nil {
		return nil, nil, err
	}
	return data, cloneDivergenceVV(snap.VV), nil
}

func (s *divergenceStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if docID != "workspace" {
		return nil, false, localsync.ErrDocNotFound
	}
	for device, seq := range s.floor {
		if vv[device] < seq {
			return nil, false, nil
		}
	}
	out := make([]doc.Op, 0, len(s.log))
	for _, op := range s.log {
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

func (s *divergenceStore) Apply(docID string, ops []doc.Op) error {
	if docID != "workspace" {
		return localsync.ErrDocNotFound
	}
	for _, op := range ops {
		before := s.ws.VV[op.Device]
		if err := s.ws.Apply(op); err != nil {
			return err
		}
		if op.Seq > before {
			s.log = append(s.log, op)
		}
	}
	return nil
}

func (s *divergenceStore) ImportSnapshot(docID string, data json.RawMessage) error {
	if docID != "workspace" {
		return localsync.ErrDocNotFound
	}
	w := doc.NewWorkspace(divergenceWorkspaceID, 0)
	if err := json.Unmarshal(data, w); err != nil {
		return fmt.Errorf("decode workspace snapshot: %w", err)
	}
	s.ws = w
	s.floor = cloneDivergenceVV(w.VV)
	s.log = nil
	return nil
}

func (s *divergenceStore) MergeSnapshot(docID string, data json.RawMessage) (doc.VV, error) {
	if docID != "workspace" {
		return nil, localsync.ErrDocNotFound
	}
	w := doc.NewWorkspace(divergenceWorkspaceID, 0)
	if err := json.Unmarshal(data, w); err != nil {
		return nil, fmt.Errorf("decode workspace snapshot: %w", err)
	}
	w.OverlayLocalState(s.ws)
	w.VV = w.VV.Union(s.ws.VV)
	s.ws = w
	s.floor = cloneDivergenceVV(w.VV)
	s.log = nil
	return cloneDivergenceVV(w.VV), nil
}

func (s *divergenceStore) VV(docID string) (doc.VV, error) {
	if docID != "workspace" {
		return nil, localsync.ErrDocNotFound
	}
	return cloneDivergenceVV(s.ws.VV), nil
}

func (s *divergenceStore) Docs() ([]string, error) { return []string{"workspace"}, nil }

func (s *divergenceStore) compact() {
	s.floor = cloneDivergenceVV(s.ws.VV)
	s.log = nil
}

func (s *divergenceStore) author(t *testing.T, device string, seq uint64, chatID string) {
	t.Helper()
	op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: 1000 + int64(seq)}, "chat.upsert", map[string]any{"id": chatID, "title": chatID})
	if err != nil {
		t.Fatalf("new op: %v", err)
	}
	if err := s.Apply("workspace", []doc.Op{op}); err != nil {
		t.Fatalf("author apply: %v", err)
	}
}

type divergenceClient struct {
	server    *localsync.Engine
	done      chan struct{}
	afterCall func(messages []localsync.Message)
}

func (c *divergenceClient) Call(_ context.Context, method string, params, result any) error {
	if method != "sync" {
		return fmt.Errorf("unexpected method %q", method)
	}
	p, ok := params.(map[string]any)
	if !ok {
		return fmt.Errorf("unexpected sync params %T", params)
	}
	var messages []localsync.Message
	if raw, ok := p["messages_zstd"].([]byte); ok && len(raw) > 0 {
		decoded, err := model.DecodeSyncMessagesZstd(raw)
		if err != nil {
			return err
		}
		messages = decoded
	} else if msgs, ok := p["messages"].([]localsync.Message); ok {
		messages = msgs
	}
	var replies []localsync.Message
	for _, msg := range messages {
		out, err := c.server.Handle(msg)
		if err != nil {
			return err
		}
		replies = append(replies, out...)
	}
	if c.afterCall != nil {
		c.afterCall(messages)
	}
	res, ok := result.(*model.SyncResult)
	if !ok {
		return fmt.Errorf("unexpected sync result %T", result)
	}
	res.Messages = replies
	res.More = false
	return nil
}

func (c *divergenceClient) Close() error { return nil }
func (c *divergenceClient) Done() <-chan struct{} {
	if c.done == nil {
		c.done = make(chan struct{})
	}
	return c.done
}
func (c *divergenceClient) Events() <-chan model.RemoteEvent { return nil }
func (c *divergenceClient) Hello() (model.ServerHello, bool) {
	return model.ServerHello{}, true
}
func (c *divergenceClient) Err() error { return nil }

var _ core.PairedClient = (*divergenceClient)(nil)

func runDivergenceSession(t *testing.T, storeA, storeB *divergenceStore) error {
	t.Helper()
	engineB := localsync.New(storeB, divergenceWorkspaceID, divergenceDevB)
	client := &divergenceClient{server: engineB, done: make(chan struct{})}
	engineA := localsync.New(storeA, divergenceWorkspaceID, divergenceDevA)
	session := NewSyncSession(client, engineA, storeA)
	session.BindPeerDevice(divergenceDevB)
	_, err := session.Run(context.Background())
	return err
}

func wantConverged(t *testing.T, store *divergenceStore, want doc.VV, chats ...string) {
	t.Helper()
	if got := store.ws.VV; len(got) != len(want) || fmt.Sprint(got) != fmt.Sprint(want) {
		// map Sprint order is deterministic in Go for maps? sort keys instead
		keys := make([]string, 0, len(want))
		for k := range want {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if got[k] != want[k] {
				t.Fatalf("VV[%s] = %d, want %d (full got=%v want=%v)", k, got[k], want[k], got, want)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("VV = %v, want %v", got, want)
		}
	}
	for _, id := range chats {
		if store.ws.Chats[id] == nil {
			t.Fatalf("workspace missing chat row %q (have %v)", id, store.ws.Chats)
		}
	}
}

func seedDivergent(t *testing.T, compactA, compactB bool) (*divergenceStore, *divergenceStore) {
	t.Helper()
	a := newDivergenceStore()
	for i := uint64(1); i <= 3; i++ {
		a.author(t, divergenceDevA, i, fmt.Sprintf("chat-a%d", i))
	}
	if compactA {
		a.compact()
	}
	b := newDivergenceStore()
	for i := uint64(1); i <= 2; i++ {
		b.author(t, divergenceDevB, i, fmt.Sprintf("chat-b%d", i))
	}
	if compactB {
		b.compact()
	}
	return a, b
}

var divergenceWantVV = doc.VV{divergenceDevA: 3, divergenceDevB: 2}
var divergenceChats = []string{"chat-a1", "chat-a2", "chat-a3", "chat-b1", "chat-b2"}

// The incident shape: side A compacted its op log (its ops since B's VV are
// only in its snapshot), side B is ahead with newer ops still in its log.
// Pull of B's snapshot is rejected (VV regression on A), push of A's
// snapshot is no-op acked (B's log is complete since A's VV). Pre-fix this
// errors with "snapshot handshake did not settle" and never converges.
func TestSyncSessionDivergentCompactedSideConverges(t *testing.T) {
	a, b := seedDivergent(t, true, false)
	if err := runDivergenceSession(t, a, b); err != nil {
		t.Fatalf("sync session: %v", err)
	}
	wantConverged(t, a, divergenceWantVV, divergenceChats...)
	wantConverged(t, b, divergenceWantVV, divergenceChats...)
}

func TestSyncSessionDivergentBothCompactedConverges(t *testing.T) {
	a, b := seedDivergent(t, true, true)
	if err := runDivergenceSession(t, a, b); err != nil {
		t.Fatalf("sync session: %v", err)
	}
	wantConverged(t, a, divergenceWantVV, divergenceChats...)
	wantConverged(t, b, divergenceWantVV, divergenceChats...)
}

func TestSyncSessionDivergentRemoteCompactedConverges(t *testing.T) {
	a, b := seedDivergent(t, false, true)
	if err := runDivergenceSession(t, a, b); err != nil {
		t.Fatalf("sync session: %v", err)
	}
	wantConverged(t, a, divergenceWantVV, divergenceChats...)
	wantConverged(t, b, divergenceWantVV, divergenceChats...)
}

func TestSyncSessionDivergentUncompactedConverges(t *testing.T) {
	a, b := seedDivergent(t, false, false)
	if err := runDivergenceSession(t, a, b); err != nil {
		t.Fatalf("sync session: %v", err)
	}
	wantConverged(t, a, divergenceWantVV, divergenceChats...)
	wantConverged(t, b, divergenceWantVV, divergenceChats...)
}

// Regression: when side B writes a new op right after serving a Pull (before
// side A's covering snapshot arrives), B rejects A's snapshot with a no-op Ack
// carrying B's newer VV. exchangeDocument must retry instead of silently
// returning success with B still missing A's state.
func TestSyncSessionDivergentConcurrentRemoteWriteAfterPullConverges(t *testing.T) {
	a, b := seedDivergent(t, true, false)
	injected := false
	engineB := localsync.New(b, divergenceWorkspaceID, divergenceDevB)
	client := &divergenceClient{
		server: engineB,
		done:   make(chan struct{}),
		afterCall: func(messages []localsync.Message) {
			if injected {
				return
			}
			for _, m := range messages {
				if m.Type == localsync.TypePull {
					injected = true
					b.author(t, divergenceDevB, 3, "chat-b3")
					return
				}
			}
		},
	}
	engineA := localsync.New(a, divergenceWorkspaceID, divergenceDevA)
	session := NewSyncSession(client, engineA, a)
	session.BindPeerDevice(divergenceDevB)
	if _, err := session.Run(context.Background()); err != nil {
		t.Fatalf("sync session: %v", err)
	}
	wantVV := doc.VV{divergenceDevA: 3, divergenceDevB: 3}
	wantChats := append(append([]string(nil), divergenceChats...), "chat-b3")
	wantConverged(t, a, wantVV, wantChats...)
	wantConverged(t, b, wantVV, wantChats...)
}

// Regression: PushDirty with an unknown knownHostVV entry takes
// pushSnapshotIfPresent (which sets SenderComplete=true when A's log is
// complete). If B already has compacted divergent state, B replies with a
// no-op Ack carrying B's VV; pushSnapshotIfPresent must fall through to
// exchangeDocument instead of silently returning success.
func TestSyncSessionPushDirtyUnknownHostVVConvergesOnDivergence(t *testing.T) {
	a, b := seedDivergent(t, false, true)
	engineB := localsync.New(b, divergenceWorkspaceID, divergenceDevB)
	client := &divergenceClient{server: engineB, done: make(chan struct{})}
	engineA := localsync.New(a, divergenceWorkspaceID, divergenceDevA)
	session := NewSyncSession(client, engineA, a)
	session.BindPeerDevice(divergenceDevB)
	session.SetKnownHostVV(map[string]doc.VV{})
	if _, err := session.PushDirty(context.Background(), []string{"workspace"}); err != nil {
		t.Fatalf("push dirty: %v", err)
	}
	wantConverged(t, a, divergenceWantVV, divergenceChats...)
	wantConverged(t, b, divergenceWantVV, divergenceChats...)
}
