// Package localsync implements the transport-agnostic core of jijm's
// local-first sync protocol.
//
// A connection starts with sync.hello carrying the sender's schema, workspace
// and device ids and the documents it holds with their version vectors. The
// peer answers with sync.plan, which names every document and whether it can
// serve an incremental delta ("updates") or needs a complete snapshot. A
// sync.pull asks for one document; the responder replies with sync.ops when
// the requester's version vector is covered and the op log is complete, and
// with sync.snapshot otherwise. sync.push and sync.ops apply remote ops and
// return sync.ack with the resulting version vector. Large payloads travel as
// sync.chunk frames.
//
// Snapshots are complete materialized documents, never mergeable deltas. A
// receiver accepts one only when the snapshot's version vector covers its
// current vector; otherwise it leaves local state untouched and returns an
// ack carrying its own vector so the sender can push the missing ops first.
//
// M3 does not merge divergent snapshots. When a snapshot does not cover the
// local vector and neither peer can still serve the ops the other lacks
// (both compacted them), Handle returns ErrSnapshotDiverged; the workspace
// must be reset or re-paired. Real sync users stay off this path until a
// merge is implemented.
//
// The package is pure: it performs no I/O. Storage is behind Store; transport
// is the caller's business. Engine.Handle is synchronous and is not safe for
// concurrent use.
package localsync

import (
	"encoding/json"
	"errors"
	"fmt"

	"jijm/internal/doc"
)

// Protocol message types. Every frame is a Message whose payload is the
// matching struct below.
const (
	TypeHello    = "sync.hello"
	TypePlan     = "sync.plan"
	TypePull     = "sync.pull"
	TypeSnapshot = "sync.snapshot"
	TypePush     = "sync.push"
	TypeChunk    = "sync.chunk"
	TypeAck      = "sync.ack"
	TypeOps      = "sync.ops"
)

// Plan modes. ModeSnapshot means the document must move as a complete
// snapshot; ModeUpdates means the op log can serve the missing delta.
const (
	ModeSnapshot = "snapshot"
	ModeUpdates  = "updates"
)

// Message is the wire envelope. Payload is the JSON encoding of the struct
// selected by Type.
type Message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
	// Epoch is the workspace sync epoch the sender built this message under.
	// It is the same token the host reports as sync_epoch in its hello event.
	// The receiver rejects a non-empty epoch that differs from its own, which
	// keeps a reset or re-paired device from replaying stale batches. Older
	// peers omit it and stay compatible.
	Epoch string `json:"sync_epoch,omitempty"`
}

// NewMessage builds a Message by marshaling payload.
func NewMessage(typ string, payload any) (Message, error) {
	if typ == "" {
		return Message{}, errors.New("localsync: empty message type")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return Message{}, fmt.Errorf("localsync: marshal %s payload: %w", typ, err)
	}
	return Message{Type: typ, Payload: data}, nil
}

// Decode unmarshals the payload into v.
func (m Message) Decode(v any) error {
	if len(m.Payload) == 0 {
		return fmt.Errorf("localsync: %s message has no payload", m.Type)
	}
	if err := json.Unmarshal(m.Payload, v); err != nil {
		return fmt.Errorf("localsync: decode %s payload: %w", m.Type, err)
	}
	return nil
}

// Hello announces the sender's schema, workspace, device and the documents it
// holds with their version vectors.
type Hello struct {
	Schema      int               `json:"schema"`
	WorkspaceID string            `json:"workspace_id"`
	DeviceID    string            `json:"device_id"`
	Docs        map[string]doc.VV `json:"docs"`
}

// Plan answers a Hello. VV is the planner's version vector for the document.
type Plan struct {
	Docs []PlanDoc `json:"docs"`
}

// PlanDoc describes one document. Mode is ModeSnapshot or ModeUpdates.
type PlanDoc struct {
	Doc  string `json:"doc"`
	VV   doc.VV `json:"vv"`
	Mode string `json:"mode"`
}

// Pull asks for one document from the receiver. VV is the requester's current
// version vector. MaxBytes optionally caps the size of an unchunked reply; a
// larger reply is split into sync.chunk frames.
type Pull struct {
	Doc      string `json:"doc"`
	VV       doc.VV `json:"vv"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// Snapshot is a complete materialized document at VV. Data is the document's
// snapshot JSON, including its per-field metadata. SenderComplete reports
// whether the sender's op log can still serve every op above the requester's
// vector. A receiver combines it with its own log state to tell a recoverable
// rejection from a divergent one: if neither side can serve the ops the other
// lacks, no snapshot exchange can merge them.
//
// DeviceID is the document device that authored the snapshot envelope. A
// receiver bound to a peer device rejects a snapshot naming another one; an
// older sender omits the field and is accepted unchanged.
type Snapshot struct {
	Doc            string          `json:"doc"`
	VV             doc.VV          `json:"vv"`
	Data           json.RawMessage `json:"data"`
	SenderComplete bool            `json:"sender_complete,omitempty"`
	DeviceID       string          `json:"device_id,omitempty"`
}

// Push carries ops for one document. Applying it is idempotent; duplicate and
// out-of-order ops are safe.
type Push struct {
	Doc string   `json:"doc"`
	Ops []doc.Op `json:"ops"`
}

// Chunk is one piece of a serialized Message. Reassembled bytes form a
// complete Message envelope, which is then handled normally.
type Chunk struct {
	TransferID string `json:"transfer_id"`
	Seq        uint64 `json:"seq"`
	Final      bool   `json:"final"`
	Data       []byte `json:"data"`
}

// Ack confirms the receiver's version vector for a document after applying
// ops or a snapshot. When a snapshot is rejected, the Ack carries the
// receiver's current VV instead; the sender must push the ops that VV lacks
// before sending a new snapshot.
type Ack struct {
	Doc string `json:"doc"`
	VV  doc.VV `json:"vv"`
}

// Ops is an incremental op push for one document.
type Ops struct {
	Doc string   `json:"doc"`
	Ops []doc.Op `json:"ops"`
}
