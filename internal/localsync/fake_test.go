package localsync_test

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

const testWorkspaceID = "ws-test"

// fakeStore is an in-memory Store backed by the real doc CRDT. It keeps the
// op log so OpsSince can answer deltas, and a compaction floor so tests can
// model an op log that no longer reaches an old version vector.
type fakeStore struct {
	docs map[string]*fakeDoc
	// gone models a document that exists only as a tombstone: every access
	// reports localsync.ErrDocDeleted.
	gone map[string]bool
	// importErr, when set, is returned by ImportSnapshot. It models a store
	// that rejects a snapshot after the engine's coverage check, for example
	// because a local write landed in between.
	importErr error
}

type fakeDoc struct {
	ws    *doc.Workspace
	chat  *doc.ChatDoc
	log   []doc.Op
	floor doc.VV
}

func newFakeStore() *fakeStore {
	return &fakeStore{docs: make(map[string]*fakeDoc)}
}

func (s *fakeStore) workspace() *doc.Workspace {
	d := s.docs["workspace"]
	if d == nil {
		d = &fakeDoc{ws: doc.NewWorkspace(testWorkspaceID, 0), floor: doc.VV{}}
		s.docs["workspace"] = d
	}
	return d.ws
}

func (s *fakeStore) chat(id string) *doc.ChatDoc {
	docID := "chat-" + id
	d := s.docs[docID]
	if d == nil {
		d = &fakeDoc{chat: doc.NewChatDoc(id), floor: doc.VV{}}
		s.docs[docID] = d
	}
	return d.chat
}

func (s *fakeStore) apply(t *testing.T, ops ...doc.Op) {
	t.Helper()
	for _, op := range ops {
		if err := s.Apply(op.Doc, []doc.Op{op}); err != nil {
			t.Fatalf("apply %s: %v", op.Type, err)
		}
	}
}

func (s *fakeStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	if s.gone[docID] {
		return nil, nil, fmt.Errorf("fake: %w: %s", localsync.ErrDocDeleted, docID)
	}
	d := s.docs[docID]
	if d == nil {
		return nil, nil, localsync.ErrDocNotFound
	}
	var value any
	switch {
	case d.ws != nil:
		snap := d.ws.Snapshot()
		value = &snap
	case d.chat != nil:
		snap := d.chat.Snapshot()
		value = &snap
	default:
		return nil, nil, fmt.Errorf("fake: document %q has no state", docID)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, nil, err
	}
	return data, cloneVV(d.vv()), nil
}

func (s *fakeStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if s.gone[docID] {
		return nil, false, fmt.Errorf("fake: %w: %s", localsync.ErrDocDeleted, docID)
	}
	d := s.docs[docID]
	if d == nil {
		return nil, true, nil
	}
	for device, seq := range d.floor {
		if vv[device] < seq {
			return nil, false, nil
		}
	}
	out := make([]doc.Op, 0, len(d.log))
	for _, op := range d.log {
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

func (s *fakeStore) Apply(docID string, ops []doc.Op) error {
	if s.gone[docID] {
		return fmt.Errorf("fake: %w: %s", localsync.ErrDocDeleted, docID)
	}
	d := s.docs[docID]
	if d == nil {
		created, err := newFakeDoc(docID)
		if err != nil {
			return err
		}
		d = created
		s.docs[docID] = d
	}
	for _, op := range ops {
		if op.Doc != docID {
			return fmt.Errorf("fake: op names document %q, want %q", op.Doc, docID)
		}
		before := d.vv()[op.Device]
		var err error
		if d.ws != nil {
			err = d.ws.Apply(op)
		} else {
			err = d.chat.Apply(op)
		}
		if err != nil {
			return err
		}
		if op.Seq > before && !d.hasOp(op.Device, op.Seq) {
			d.log = append(d.log, op)
		}
	}
	return nil
}

func (s *fakeStore) ImportSnapshot(docID string, data json.RawMessage) error {
	if s.gone[docID] {
		return fmt.Errorf("fake: %w: %s", localsync.ErrDocDeleted, docID)
	}
	if s.importErr != nil {
		return s.importErr
	}
	d, err := newFakeDoc(docID)
	if err != nil {
		return err
	}
	if d.ws != nil {
		w := doc.NewWorkspace(testWorkspaceID, 0)
		if err := json.Unmarshal(data, w); err != nil {
			return fmt.Errorf("fake: decode workspace snapshot: %w", err)
		}
		d.ws = w
	} else {
		c := doc.NewChatDoc(strings.TrimPrefix(docID, "chat-"))
		if err := json.Unmarshal(data, c); err != nil {
			return fmt.Errorf("fake: decode chat snapshot: %w", err)
		}
		d.chat = c
	}
	d.floor = cloneVV(d.vv())
	d.log = nil
	s.docs[docID] = d
	return nil
}

func (s *fakeStore) MergeSnapshot(docID string, data json.RawMessage) (doc.VV, error) {
	if s.gone[docID] {
		return nil, fmt.Errorf("fake: %w: %s", localsync.ErrDocDeleted, docID)
	}
	d, err := newFakeDoc(docID)
	if err != nil {
		return nil, err
	}
	local := s.docs[docID]
	if d.ws != nil {
		w := doc.NewWorkspace(testWorkspaceID, 0)
		if err := json.Unmarshal(data, w); err != nil {
			return nil, fmt.Errorf("fake: decode workspace snapshot: %w", err)
		}
		if local != nil && local.ws != nil {
			w.OverlayLocalState(local.ws)
			w.VV = w.VV.Union(local.ws.VV)
		}
		d.ws = w
	} else {
		c := doc.NewChatDoc(strings.TrimPrefix(docID, "chat-"))
		if err := json.Unmarshal(data, c); err != nil {
			return nil, fmt.Errorf("fake: decode chat snapshot: %w", err)
		}
		if local != nil && local.chat != nil {
			c.OverlayLocalState(local.chat)
			c.VV = c.VV.Union(local.chat.VV)
		}
		d.chat = c
	}
	d.floor = cloneVV(d.vv())
	d.log = nil
	s.docs[docID] = d
	return cloneVV(d.vv()), nil
}

func (s *fakeStore) Docs() ([]string, error) {
	ids := make([]string, 0, len(s.docs))
	for id := range s.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

func (s *fakeStore) vv(docID string) doc.VV {
	d := s.docs[docID]
	if d == nil {
		return doc.VV{}
	}
	return cloneVV(d.vv())
}

func (s *fakeStore) has(docID string) bool {
	_, ok := s.docs[docID]
	return ok
}

// compact drops ops covered by through from the log and remembers the floor,
// so a peer behind the floor must be served a snapshot.
func (s *fakeStore) compact(docID string, through doc.VV) {
	d := s.docs[docID]
	if d == nil {
		panic("fake: compact missing document " + docID)
	}
	kept := d.log[:0]
	for _, op := range d.log {
		if op.Seq > through[op.Device] {
			kept = append(kept, op)
		}
	}
	d.log = kept
	if d.floor == nil {
		d.floor = doc.VV{}
	}
	for device, seq := range through {
		if seq > d.floor[device] {
			d.floor[device] = seq
		}
	}
}

func newFakeDoc(docID string) (*fakeDoc, error) {
	switch {
	case docID == "workspace":
		return &fakeDoc{ws: doc.NewWorkspace(testWorkspaceID, 0), floor: doc.VV{}}, nil
	case strings.HasPrefix(docID, "chat-"):
		return &fakeDoc{chat: doc.NewChatDoc(strings.TrimPrefix(docID, "chat-")), floor: doc.VV{}}, nil
	default:
		return nil, fmt.Errorf("fake: unknown document %q", docID)
	}
}

func (d *fakeDoc) vv() doc.VV {
	if d.ws != nil {
		return d.ws.VV
	}
	return d.chat.VV
}

func (d *fakeDoc) hasOp(device string, seq uint64) bool {
	for _, op := range d.log {
		if op.Device == device && op.Seq == seq {
			return true
		}
	}
	return false
}

func cloneVV(v doc.VV) doc.VV {
	out := make(doc.VV, len(v))
	for device, seq := range v {
		out[device] = seq
	}
	return out
}

func sameVV(a, b doc.VV) bool {
	if len(a) != len(b) {
		return false
	}
	for device, seq := range a {
		if b[device] != seq {
			return false
		}
	}
	return true
}

func workspaceOp(t *testing.T, device string, seq uint64, ms int64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("workspace", device, seq, doc.HLC{MS: ms}, typ, payload)
	if err != nil {
		t.Fatalf("new workspace op: %v", err)
	}
	return op
}

func chatOp(t *testing.T, chatID, device string, seq uint64, ms int64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: ms}, typ, payload)
	if err != nil {
		t.Fatalf("new chat op: %v", err)
	}
	return op
}

func newEngine(store localsync.Store, device string) *localsync.Engine {
	return localsync.New(store, testWorkspaceID, device)
}

type plainStore struct {
	localsync.Store
}

func message(t *testing.T, typ string, payload any) localsync.Message {
	t.Helper()
	m, err := localsync.NewMessage(typ, payload)
	if err != nil {
		t.Fatalf("new %s message: %v", typ, err)
	}
	return m
}

func decode[T any](t *testing.T, m localsync.Message) T {
	t.Helper()
	var value T
	if err := m.Decode(&value); err != nil {
		t.Fatalf("decode %s: %v", m.Type, err)
	}
	return value
}

func handle(t *testing.T, e *localsync.Engine, m localsync.Message) []localsync.Message {
	t.Helper()
	out, err := e.Handle(m)
	if err != nil {
		t.Fatalf("handle %s: %v", m.Type, err)
	}
	return out
}

func messageTypes(msgs []localsync.Message) []string {
	types := make([]string, len(msgs))
	for i, m := range msgs {
		types[i] = m.Type
	}
	return types
}

func planFor(t *testing.T, planner, requester *localsync.Engine) localsync.Plan {
	t.Helper()
	out := handle(t, planner, message(t, localsync.TypeHello, requester.Hello()))
	if len(out) != 1 || out[0].Type != localsync.TypePlan {
		t.Fatalf("hello response = %v, want one %s", messageTypes(out), localsync.TypePlan)
	}
	return decode[localsync.Plan](t, out[0])
}

func pushOps(t *testing.T, e *localsync.Engine, docID string, ops []doc.Op) localsync.Ack {
	t.Helper()
	out := handle(t, e, message(t, localsync.TypePush, localsync.Push{Doc: docID, Ops: ops}))
	if len(out) != 1 || out[0].Type != localsync.TypeAck {
		t.Fatalf("push response = %v, want one %s", messageTypes(out), localsync.TypeAck)
	}
	return decode[localsync.Ack](t, out[0])
}

// exchange drives one side of a sync: `to` pushes the ops `from` lacks and
// pulls the documents `from` holds. The plan was computed by `from` from
// `to`'s hello. When pullFirst is false the push happens before the pull.
func exchange(t *testing.T, from, to *localsync.Engine, fromStore, toStore *fakeStore, plan localsync.Plan, pushFirst bool) {
	t.Helper()
	if pushFirst {
		pushMissing(t, from, to, toStore, plan)
	}
	for _, pd := range plan.Docs {
		if !fromStore.has(pd.Doc) {
			continue
		}
		pullDoc(t, from, to, toStore, pd.Doc)
	}
	if !pushFirst {
		pushMissing(t, from, to, toStore, plan)
	}
}

func pushMissing(t *testing.T, from, to *localsync.Engine, toStore *fakeStore, plan localsync.Plan) {
	t.Helper()
	for _, pd := range plan.Docs {
		ops, complete, err := toStore.OpsSince(pd.Doc, pd.VV)
		if err != nil {
			t.Fatalf("ops since %s: %v", pd.Doc, err)
		}
		if !complete || len(ops) == 0 {
			continue
		}
		pushOps(t, from, pd.Doc, ops)
	}
}

func pullDoc(t *testing.T, from, to *localsync.Engine, toStore *fakeStore, docID string) {
	t.Helper()
	for attempt := 0; attempt < 4; attempt++ {
		responses := handle(t, from, message(t, localsync.TypePull, localsync.Pull{
			Doc: docID,
			VV:  toStore.vv(docID),
		}))
		var snapshot *localsync.Snapshot
		var ack *localsync.Ack
		for _, resp := range responses {
			if resp.Type == localsync.TypeSnapshot {
				snap := decode[localsync.Snapshot](t, resp)
				snapshot = &snap
			}
			for _, out := range handle(t, to, resp) {
				if out.Type == localsync.TypeAck {
					got := decode[localsync.Ack](t, out)
					ack = &got
				}
				handle(t, from, out)
			}
		}
		if snapshot == nil || ack == nil || ack.VV.Covers(snapshot.VV) {
			return
		}
		// The snapshot carries the sender's VV, so it names exactly which
		// local ops the sender lacks.
		ops, _, err := toStore.OpsSince(docID, snapshot.VV)
		if err != nil {
			t.Fatalf("ops since rejected snapshot: %v", err)
		}
		if len(ops) == 0 {
			t.Fatalf("snapshot for %s rejected but no ops to push", docID)
		}
		pushOps(t, from, docID, ops)
	}
	t.Fatalf("pull %s did not settle", docID)
}

// seededStores writes offline state on both sides: overlapping project and
// chat metadata, a chat both sides wrote to, a chat only B has, and a chat
// only A has.
func seededStores(t *testing.T) (*fakeStore, *fakeStore) {
	t.Helper()
	a := newFakeStore()
	b := newFakeStore()

	a.apply(t,
		workspaceOp(t, "dev-a", 1, 1000, "project.upsert", map[string]any{
			"id": "p1", "name": "alpha", "path": "/a", "created_at": int64(1),
		}),
		workspaceOp(t, "dev-a", 2, 1001, "chat.upsert", map[string]any{
			"id": "c1", "title": "one", "project_id": "p1", "host_id": "h1", "created_at": int64(2),
		}),
		chatOp(t, "c1", "dev-a", 1, 1002, "item.add", map[string]any{
			"id": "m1", "kind": "user", "author": "dev-a", "created_ms": int64(1002),
		}),
		chatOp(t, "c1", "dev-a", 2, 1003, "item.text", map[string]any{
			"id": "m1", "text": "hello from a",
		}),
		chatOp(t, "c3", "dev-a", 1, 1004, "item.add", map[string]any{
			"id": "m3", "kind": "user", "author": "dev-a", "created_ms": int64(1004),
		}),
	)

	b.apply(t,
		workspaceOp(t, "dev-b", 1, 2000, "project.upsert", map[string]any{
			"id": "p1", "name": "beta",
		}),
		workspaceOp(t, "dev-b", 2, 2001, "chat.upsert", map[string]any{
			"id": "c1", "title": "two",
		}),
		chatOp(t, "c1", "dev-b", 1, 2002, "item.add", map[string]any{
			"id": "m2", "kind": "user", "author": "dev-b", "created_ms": int64(2002),
		}),
		chatOp(t, "c1", "dev-b", 2, 2003, "item.text", map[string]any{
			"id": "m2", "text": "hello from b",
		}),
		chatOp(t, "c2", "dev-b", 1, 2004, "item.add", map[string]any{
			"id": "m4", "kind": "user", "author": "dev-b", "created_ms": int64(2004),
		}),
	)
	return a, b
}

func assertConverged(t *testing.T, a, b *fakeStore) {
	t.Helper()
	assertWorkspaceConverged(t, a.workspace().Snapshot(), b.workspace().Snapshot())
	assertChatsConverged(t, a, b)
}

func assertWorkspaceConverged(t *testing.T, a, b doc.Workspace) {
	t.Helper()
	if !sameVV(a.VV, b.VV) {
		t.Fatalf("workspace vv diverged: %v vs %v", a.VV, b.VV)
	}
	if len(a.Projects) != len(b.Projects) {
		t.Fatalf("workspace projects diverged: %d vs %d", len(a.Projects), len(b.Projects))
	}
	for id, ap := range a.Projects {
		bp := b.Projects[id]
		if bp == nil {
			t.Fatalf("project %s missing on the other side", id)
		}
		if ap.Name != bp.Name || ap.Path != bp.Path || ap.HostID != bp.HostID ||
			ap.CreatedAt != bp.CreatedAt || ap.Deleted != bp.Deleted {
			t.Fatalf("project %s diverged: %+v vs %+v", id, ap, bp)
		}
	}
	if len(a.Chats) != len(b.Chats) {
		t.Fatalf("workspace chats diverged: %d vs %d", len(a.Chats), len(b.Chats))
	}
	for id, ac := range a.Chats {
		bc := b.Chats[id]
		if bc == nil {
			t.Fatalf("chat %s missing on the other side", id)
		}
		if ac.Title != bc.Title || ac.ProjectID != bc.ProjectID || ac.HostID != bc.HostID ||
			ac.Model != bc.Model || ac.Effort != bc.Effort || ac.Mode != bc.Mode ||
			ac.SessionID != bc.SessionID || ac.CreatedAt != bc.CreatedAt ||
			ac.UpdatedAt != bc.UpdatedAt || ac.Deleted != bc.Deleted {
			t.Fatalf("chat %s diverged: %+v vs %+v", id, ac, bc)
		}
	}
	if len(a.Hosts) != len(b.Hosts) {
		t.Fatalf("workspace hosts diverged: %d vs %d", len(a.Hosts), len(b.Hosts))
	}
	for id, ah := range a.Hosts {
		bh := b.Hosts[id]
		if bh == nil {
			t.Fatalf("host %s missing on the other side", id)
		}
		if ah.Name != bh.Name || ah.Kind != bh.Kind || ah.LastSeenMS != bh.LastSeenMS {
			t.Fatalf("host %s diverged: %+v vs %+v", id, ah, bh)
		}
	}
}

func assertChatsConverged(t *testing.T, a, b *fakeStore) {
	t.Helper()
	idsA, idsB := chatDocIDs(a), chatDocIDs(b)
	if strings.Join(idsA, ",") != strings.Join(idsB, ",") {
		t.Fatalf("chat documents diverged: %v vs %v", idsA, idsB)
	}
	for _, docID := range idsA {
		ac := a.docs[docID].chat.Snapshot()
		bc := b.docs[docID].chat.Snapshot()
		if !sameVV(ac.VV, bc.VV) {
			t.Fatalf("%s vv diverged: %v vs %v", docID, ac.VV, bc.VV)
		}
		if len(ac.Items) != len(bc.Items) {
			t.Fatalf("%s items diverged: %d vs %d", docID, len(ac.Items), len(bc.Items))
		}
		for itemID, ai := range ac.Items {
			bi := bc.Items[itemID]
			if bi == nil {
				t.Fatalf("%s item %s missing on the other side", docID, itemID)
			}
			if ai.Kind != bi.Kind || ai.Author != bi.Author || ai.CreatedMS != bi.CreatedMS || ai.HLC != bi.HLC {
				t.Fatalf("%s item %s diverged: %+v vs %+v", docID, itemID, ai, bi)
			}
			if ai.MaterializedText() != bi.MaterializedText() {
				t.Fatalf("%s item %s text diverged: %q vs %q", docID, itemID, ai.MaterializedText(), bi.MaterializedText())
			}
			if len(ai.Fields) != len(bi.Fields) {
				t.Fatalf("%s item %s fields diverged", docID, itemID)
			}
			if !sameBlobs(ai, bi) {
				t.Fatalf("%s item %s blobs diverged", docID, itemID)
			}
		}
	}
}

func chatDocIDs(s *fakeStore) []string {
	var ids []string
	for id, d := range s.docs {
		if d.chat != nil {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func sameBlobs(a, b *doc.Item) bool {
	idsA := make([]string, len(a.Blobs))
	for i, blob := range a.Blobs {
		idsA[i] = blob.BlobID
	}
	idsB := make([]string, len(b.Blobs))
	for i, blob := range b.Blobs {
		idsB[i] = blob.BlobID
	}
	sort.Strings(idsA)
	sort.Strings(idsB)
	return strings.Join(idsA, ",") == strings.Join(idsB, ",")
}
