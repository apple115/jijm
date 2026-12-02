package localsync

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"jijm/internal/doc"
)

var (
	// ErrDocNotFound is returned by a Store when a document does not exist.
	ErrDocNotFound = errors.New("localsync: document not found")

	// ErrDocDeleted is returned by a Store when a document exists only as a
	// tombstone. It is not an error in the session: the peer is acknowledged
	// with an empty vector and the workspace delete propagates separately.
	ErrDocDeleted = errors.New("localsync: document is deleted")

	// ErrSnapshotUnsupported is returned when a snapshot must be imported but
	// the Store does not implement SnapshotImporter.
	ErrSnapshotUnsupported = errors.New("localsync: store does not support snapshot import")

	// ErrSnapshotDiverged is returned when a snapshot does not cover the local
	// vector, the local op log cannot produce the ops the sender lacks, and the
	// Store does not implement SnapshotMerger. Both sides compacted the ops
	// needed to merge, so the workspace must be reset or re-paired.
	ErrSnapshotDiverged = errors.New("localsync: snapshots diverged; both sides compacted the ops needed to merge, reset or re-pair the workspace")
)

// WorkspaceDoc is the document id of the workspace document. Hello and plan
// messages list it before chat documents so a peer applies new chat metadata
// before it can accept that chat's own document.
const WorkspaceDoc = "workspace"

// SchemaError reports a schema mismatch between peers. Schema currently has
// no minor component, so any difference is a major mismatch. Sync is refused
// rather than silently downgraded.
type SchemaError struct {
	Local  int
	Remote int
}

func (e *SchemaError) Error() string {
	return fmt.Sprintf("localsync: schema mismatch: local %d, remote %d", e.Local, e.Remote)
}

// WorkspaceError reports a peer connected to a different workspace.
type WorkspaceError struct {
	Local  string
	Remote string
}

func (e *WorkspaceError) Error() string {
	return fmt.Sprintf("localsync: workspace mismatch: local %q, remote %q", e.Local, e.Remote)
}

// Store is the document storage the sync engine reads and writes. Snapshot
// returns a complete materialized document and its version vector. OpsSince
// returns the ops after vv; complete is false when compaction has discarded
// ops the peer would need, so a snapshot is required instead. Apply must be
// idempotent and accept duplicate and out-of-order ops.
type Store interface {
	Snapshot(docID string) (json.RawMessage, doc.VV, error)
	OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error)
	Apply(docID string, ops []doc.Op) error
}

// DocLister is an optional Store capability. Engine.Hello uses it to announce
// every local document; without it only documents observed through Handle or
// LocalOps are announced.
type DocLister interface {
	Docs() ([]string, error)
}

// VVReader is an optional Store capability that returns a document's version
// vector without materializing or marshaling its snapshot payload. When
// implemented, the engine uses it for hello, plan, ack, and delta checks,
// falling back to Snapshot only when a full snapshot payload must be sent.
type VVReader interface {
	VV(docID string) (doc.VV, error)
}

// SnapshotImporter is an optional Store capability. It replaces a document
// with a complete snapshot. The engine only calls it after checking that the
// snapshot's version vector covers the local vector.
type SnapshotImporter interface {
	ImportSnapshot(docID string, data json.RawMessage) error
}

// SnapshotMerger is an optional Store capability. It merges a peer snapshot
// into the local document even when neither side's version vector covers the
// other, and returns the merged vector. The engine calls it only on the
// divergence path, after both op logs proved unable to bridge the gap.
type SnapshotMerger interface {
	MergeSnapshot(docID string, data json.RawMessage) (doc.VV, error)
}

// Engine is one peer's protocol state. New panics on a nil store or empty
// workspace or device id; those are wiring bugs.
type Engine struct {
	store       Store
	workspaceID string
	deviceID    string
	docs        map[string]struct{}
	reassembler *Reassembler
}

// New returns an engine for one workspace and device. The engine performs no
// I/O of its own; all document access goes through store.
func New(store Store, workspaceID, deviceID string) *Engine {
	if store == nil {
		panic("localsync: nil store")
	}
	if workspaceID == "" {
		panic("localsync: empty workspace id")
	}
	if deviceID == "" {
		panic("localsync: empty device id")
	}
	return &Engine{
		store:       store,
		workspaceID: workspaceID,
		deviceID:    deviceID,
		docs:        make(map[string]struct{}),
		reassembler: &Reassembler{},
	}
}

// Hello returns the local hello payload. It is best-effort: a store error
// yields the documents that could be read. Use HelloMessage to observe the
// error.
func (e *Engine) Hello() Hello {
	hello, err := e.buildHello()
	if err != nil {
		return Hello{
			Schema:      doc.Schema,
			WorkspaceID: e.workspaceID,
			DeviceID:    e.deviceID,
			Docs:        map[string]doc.VV{},
		}
	}
	return hello
}

// HelloMessage returns sync.hello as a ready-to-send message.
func (e *Engine) HelloMessage() (Message, error) {
	hello, err := e.buildHello()
	if err != nil {
		return Message{}, err
	}
	return NewMessage(TypeHello, hello)
}

func (e *Engine) buildHello() (Hello, error) {
	ids, err := e.docIDs()
	if err != nil {
		return Hello{}, err
	}
	docs := make(map[string]doc.VV, len(ids))
	for _, id := range ids {
		vv, err := e.docVV(id)
		if err != nil {
			// A document this store cannot read must not block the rest of
			// the session. It stays out of the hello until it is readable.
			continue
		}
		docs[id] = cloneVV(vv)
	}
	return Hello{
		Schema:      doc.Schema,
		WorkspaceID: e.workspaceID,
		DeviceID:    e.deviceID,
		Docs:        docs,
	}, nil
}

// LocalOps wraps ops the local writer already applied into sync.ops messages,
// chunking a large batch. The ops are not applied again; the local store is
// expected to be current. Calling it with an empty slice still registers the
// document so Hello announces it.
func (e *Engine) LocalOps(docID string, ops []doc.Op) ([]Message, error) {
	if docID == "" {
		return nil, errors.New("localsync: empty document id")
	}
	for i, op := range ops {
		if op.Doc != docID {
			return nil, fmt.Errorf("localsync: op %d names document %q, want %q", i, op.Doc, docID)
		}
	}
	e.track(docID)
	msg, err := NewMessage(TypeOps, Ops{Doc: docID, Ops: normalizeOps(ops)})
	if err != nil {
		return nil, err
	}
	return e.respond(msg, 0)
}

// Handle consumes one message and returns the messages to send back. Plan and
// Ack are informational and produce no response.
func (e *Engine) Handle(msg Message) ([]Message, error) {
	switch msg.Type {
	case TypeHello:
		return e.handleHello(msg)
	case TypePlan:
		return nil, nil
	case TypePull:
		return e.handlePull(msg)
	case TypeSnapshot:
		return e.handleSnapshot(msg)
	case TypePush:
		return e.handlePush(msg)
	case TypeChunk:
		return e.handleChunk(msg)
	case TypeAck:
		return nil, nil
	case TypeOps:
		return e.handleOps(msg)
	default:
		return nil, fmt.Errorf("localsync: unsupported message type %q", msg.Type)
	}
}

func (e *Engine) handleHello(msg Message) ([]Message, error) {
	var hello Hello
	if err := msg.Decode(&hello); err != nil {
		return nil, err
	}
	if hello.Schema != doc.Schema {
		return nil, &SchemaError{Local: doc.Schema, Remote: hello.Schema}
	}
	if hello.WorkspaceID != e.workspaceID {
		return nil, &WorkspaceError{Local: e.workspaceID, Remote: hello.WorkspaceID}
	}
	if hello.DeviceID == "" {
		return nil, errors.New("localsync: hello missing device id")
	}
	plan, err := e.buildPlan(hello)
	if err != nil {
		return nil, err
	}
	response, err := NewMessage(TypePlan, plan)
	if err != nil {
		return nil, err
	}
	return []Message{response}, nil
}

// buildPlan compares the peer's hello with local state. For every document in
// either side it reports the local VV and how the peer can obtain the
// document: a snapshot when the peer lacks it, the local side lacks it, the
// peer's VV is not covered by the local snapshot VV, or the op log can no
// longer produce a delta; updates otherwise.
func (e *Engine) buildPlan(peer Hello) (Plan, error) {
	localIDs, err := e.docIDs()
	if err != nil {
		return Plan{}, err
	}
	set := make(map[string]struct{}, len(localIDs)+len(peer.Docs))
	for _, id := range localIDs {
		set[id] = struct{}{}
	}
	for id := range peer.Docs {
		set[id] = struct{}{}
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sortDocIDs(ids)

	plan := Plan{Docs: make([]PlanDoc, 0, len(ids))}
	for _, id := range ids {
		peerVV, peerHas := peer.Docs[id]
		localVV, err := e.docVV(id)
		localHas := true
		if errors.Is(err, ErrDocNotFound) {
			localHas = false
		} else if err != nil {
			// Skip a document this store cannot read (a damaged chat op log,
			// an out-of-scope chat id). The workspace and the healthy
			// documents still sync.
			continue
		}

		pd := PlanDoc{Doc: id}
		switch {
		case !localHas:
			// The peer must send this document; a snapshot always works.
			pd.VV = doc.VV{}
			pd.Mode = ModeSnapshot
		case !peerHas || len(peerVV) == 0:
			// The peer has nothing (or an empty document), so start with a
			// complete snapshot rather than replaying the whole op log.
			pd.VV = cloneVV(localVV)
			pd.Mode = ModeSnapshot
		case !localVV.Covers(peerVV):
			// The peer holds ops we lack; a snapshot we send now would not
			// cover its vector and would be rejected.
			pd.VV = cloneVV(localVV)
			pd.Mode = ModeSnapshot
		case sameVV(localVV, peerVV):
			// Both sides already hold the exact same version vector; no ops
			// are needed and reading the op log would be wasted I/O.
			pd.VV = cloneVV(localVV)
			pd.Mode = ModeUpdates
		default:
			_, complete, err := e.store.OpsSince(id, peerVV)
			if err != nil {
				return Plan{}, err
			}
			pd.VV = cloneVV(localVV)
			if complete {
				pd.Mode = ModeUpdates
			} else {
				pd.Mode = ModeSnapshot
			}
		}
		plan.Docs = append(plan.Docs, pd)
	}
	return plan, nil
}

func (e *Engine) handlePull(msg Message) ([]Message, error) {
	var pull Pull
	if err := msg.Decode(&pull); err != nil {
		return nil, err
	}
	if pull.Doc == "" {
		return nil, errors.New("localsync: pull missing document id")
	}
	localVV, err := e.docVV(pull.Doc)
	if docGone(err) {
		return ackEmpty(pull.Doc)
	}
	if err != nil {
		return nil, err
	}

	// A requester with an empty vector has no state for this document, so a
	// snapshot is both cheaper and safer than replaying the whole log.
	senderComplete := false
	if len(pull.VV) > 0 {
		ops, complete, err := e.store.OpsSince(pull.Doc, pull.VV)
		if err != nil {
			return nil, err
		}
		senderComplete = complete
		if localVV.Covers(pull.VV) && complete {
			response, err := NewMessage(TypeOps, Ops{Doc: pull.Doc, Ops: normalizeOps(ops)})
			if err != nil {
				return nil, err
			}
			return e.respond(response, pull.MaxBytes)
		}
	}

	data, localVV, err := e.store.Snapshot(pull.Doc)
	if docGone(err) {
		return ackEmpty(pull.Doc)
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("localsync: store returned an empty snapshot for %s", pull.Doc)
	}

	response, err := NewMessage(TypeSnapshot, Snapshot{
		Doc:            pull.Doc,
		VV:             cloneVV(localVV),
		Data:           data,
		SenderComplete: senderComplete,
	})
	if err != nil {
		return nil, err
	}
	return e.respond(response, pull.MaxBytes)
}

func (e *Engine) handleSnapshot(msg Message) ([]Message, error) {
	var snap Snapshot
	if err := msg.Decode(&snap); err != nil {
		return nil, err
	}
	if snap.Doc == "" {
		return nil, errors.New("localsync: snapshot missing document id")
	}
	if len(snap.Data) == 0 {
		return nil, errors.New("localsync: snapshot has no data")
	}

	// The snapshot data is a complete document. When it embeds a version
	// vector, it must agree with the envelope; a mismatched pair is a partial
	// or malformed snapshot and must never be applied.
	var probe struct {
		VV doc.VV `json:"vv"`
	}
	if err := json.Unmarshal(snap.Data, &probe); err != nil {
		return nil, fmt.Errorf("localsync: decode snapshot for %s: %w", snap.Doc, err)
	}
	if probe.VV != nil && !sameVV(probe.VV, snap.VV) {
		return nil, fmt.Errorf("localsync: snapshot for %s carries vv %v, envelope says %v",
			snap.Doc, probe.VV, snap.VV)
	}

	localVV, err := e.docVV(snap.Doc)
	if docGone(err) {
		localVV = doc.VV{}
	} else if err != nil {
		return nil, err
	}

	if !snap.VV.Covers(localVV) {
		// The local vector covering the snapshot means the receiver's own
		// snapshot carries the sender forward; the rejection handshake can
		// still merge. Otherwise check whether the op log can serve the
		// sender's missing ops.
		if !localVV.Covers(snap.VV) {
			_, complete, err := e.store.OpsSince(snap.Doc, snap.VV)
			if err != nil {
				return nil, err
			}
			// The sender reports whether its log can still serve the ops we
			// hold above its snapshot. When both sides compacted, neither can
			// push the delta the other needs; only a store that can merge the
			// snapshots recovers, and otherwise the divergence is terminal.
			if !complete && !snap.SenderComplete {
				if merger, ok := e.store.(SnapshotMerger); ok {
					mergedVV, err := merger.MergeSnapshot(snap.Doc, snap.Data)
					if docGone(err) {
						return ackEmpty(snap.Doc)
					}
					if err != nil {
						return nil, err
					}
					e.track(snap.Doc)
					response, err := NewMessage(TypeAck, Ack{Doc: snap.Doc, VV: cloneVV(mergedVV)})
					if err != nil {
						return nil, err
					}
					return []Message{response}, nil
				}
				return nil, fmt.Errorf("%w: document %s snapshot %v, local %v",
					ErrSnapshotDiverged, snap.Doc, snap.VV, localVV)
			}
		}
		// Reject without touching local state. The ack tells the sender which
		// ops to push before a snapshot can be accepted.
		response, err := NewMessage(TypeAck, Ack{Doc: snap.Doc, VV: cloneVV(localVV)})
		if err != nil {
			return nil, err
		}
		return []Message{response}, nil
	}

	importer, ok := e.store.(SnapshotImporter)
	if !ok {
		return nil, ErrSnapshotUnsupported
	}
	if err := importer.ImportSnapshot(snap.Doc, snap.Data); err != nil {
		if docGone(err) {
			return ackEmpty(snap.Doc)
		}
		if errors.Is(err, doc.ErrSnapshotNotCovered) {
			// A local write landed between the coverage check above and the
			// store's import. The store rejected the snapshot and left state
			// untouched; reject it like any stale snapshot so the sender
			// pushes the ops the current vector lacks.
			currentVV, readErr := e.docVV(snap.Doc)
			if docGone(readErr) {
				currentVV = doc.VV{}
			} else if readErr != nil {
				return nil, readErr
			}
			response, msgErr := NewMessage(TypeAck, Ack{Doc: snap.Doc, VV: cloneVV(currentVV)})
			if msgErr != nil {
				return nil, msgErr
			}
			return []Message{response}, nil
		}
		return nil, err
	}
	e.track(snap.Doc)

	response, err := NewMessage(TypeAck, Ack{Doc: snap.Doc, VV: cloneVV(snap.VV)})
	if err != nil {
		return nil, err
	}
	return []Message{response}, nil
}

func (e *Engine) handlePush(msg Message) ([]Message, error) {
	var push Push
	if err := msg.Decode(&push); err != nil {
		return nil, err
	}
	return e.applyAndAck(push.Doc, push.Ops)
}

func (e *Engine) handleOps(msg Message) ([]Message, error) {
	var ops Ops
	if err := msg.Decode(&ops); err != nil {
		return nil, err
	}
	return e.applyAndAck(ops.Doc, ops.Ops)
}

func (e *Engine) applyAndAck(docID string, ops []doc.Op) ([]Message, error) {
	if docID == "" {
		return nil, errors.New("localsync: empty document id")
	}
	for i, op := range ops {
		if op.Doc != docID {
			return nil, fmt.Errorf("localsync: op %d names document %q, want %q", i, op.Doc, docID)
		}
	}
	if err := e.store.Apply(docID, ops); err != nil {
		if docGone(err) {
			return ackEmpty(docID)
		}
		return nil, err
	}
	e.track(docID)

	vv, err := e.docVV(docID)
	if docGone(err) {
		vv = doc.VV{}
	} else if err != nil {
		return nil, err
	}
	response, err := NewMessage(TypeAck, Ack{Doc: docID, VV: cloneVV(vv)})
	if err != nil {
		return nil, err
	}
	return []Message{response}, nil
}

// docGone reports a document this store cannot read because it is absent
// (ErrDocNotFound) or exists only as a tombstone (ErrDocDeleted). Neither is a
// session failure: the chat delete travels in the workspace document, and the
// peer is acknowledged with an empty vector.
func docGone(err error) bool {
	return errors.Is(err, ErrDocNotFound) || errors.Is(err, ErrDocDeleted)
}

// ackEmpty tells a peer this device holds nothing for the document.
func ackEmpty(docID string) ([]Message, error) {
	response, err := NewMessage(TypeAck, Ack{Doc: docID, VV: doc.VV{}})
	if err != nil {
		return nil, err
	}
	return []Message{response}, nil
}

func (e *Engine) handleChunk(msg Message) ([]Message, error) {
	var chunk Chunk
	if err := msg.Decode(&chunk); err != nil {
		return nil, err
	}
	payload, complete, err := e.reassembler.Add(chunk)
	if err != nil {
		return nil, err
	}
	if !complete {
		return nil, nil
	}
	var inner Message
	if err := json.Unmarshal(payload, &inner); err != nil {
		return nil, fmt.Errorf("localsync: decode reassembled message: %w", err)
	}
	return e.Handle(inner)
}

// respond returns msg unchanged when it fits, or splits it into sync.chunk
// frames. maxBytes, when positive, caps the chunk size as well; the hard
// ceiling is MaxChunkSize.
func (e *Engine) respond(msg Message, maxBytes int) ([]Message, error) {
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("localsync: marshal %s: %w", msg.Type, err)
	}
	limit := MaxChunkSize
	if maxBytes > 0 && maxBytes < limit {
		limit = maxBytes
	}
	if len(payload) <= limit {
		return []Message{msg}, nil
	}
	transferID, err := newTransferID()
	if err != nil {
		return nil, err
	}
	chunks := splitChunks(transferID, payload, limit)
	out := make([]Message, 0, len(chunks))
	for _, chunk := range chunks {
		frame, err := NewMessage(TypeChunk, chunk)
		if err != nil {
			return nil, err
		}
		out = append(out, frame)
	}
	return out, nil
}

func (e *Engine) docIDs() ([]string, error) {
	set := make(map[string]struct{}, len(e.docs))
	if lister, ok := e.store.(DocLister); ok {
		ids, err := lister.Docs()
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			set[id] = struct{}{}
		}
	}
	for id := range e.docs {
		set[id] = struct{}{}
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sortDocIDs(ids)
	return ids, nil
}

// sortDocIDs orders the workspace first, then the remaining document ids.
func sortDocIDs(ids []string) {
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == WorkspaceDoc) != (ids[j] == WorkspaceDoc) {
			return ids[i] == WorkspaceDoc
		}
		return ids[i] < ids[j]
	})
}

func (e *Engine) docVV(docID string) (doc.VV, error) {
	if reader, ok := e.store.(VVReader); ok {
		return reader.VV(docID)
	}
	_, vv, err := e.store.Snapshot(docID)
	return vv, err
}

func (e *Engine) track(docID string) {
	e.docs[docID] = struct{}{}
}

func newTransferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("localsync: create transfer id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func normalizeOps(ops []doc.Op) []doc.Op {
	if ops == nil {
		return []doc.Op{}
	}
	return ops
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
