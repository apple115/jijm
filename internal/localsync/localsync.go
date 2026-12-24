package localsync

import (
	"encoding/json"
	"errors"
	"fmt"

	"jijm/internal/doc"
)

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

const (
	ModeSnapshot = "snapshot"
	ModeUpdates  = "updates"
)

type Message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`

	Epoch string `json:"sync_epoch,omitempty"`
}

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

func (m Message) Decode(v any) error {
	if len(m.Payload) == 0 {
		return fmt.Errorf("localsync: %s message has no payload", m.Type)
	}
	if err := json.Unmarshal(m.Payload, v); err != nil {
		return fmt.Errorf("localsync: decode %s payload: %w", m.Type, err)
	}
	return nil
}

type Hello struct {
	Schema      int               `json:"schema"`
	WorkspaceID string            `json:"workspace_id"`
	DeviceID    string            `json:"device_id"`
	Docs        map[string]doc.VV `json:"docs"`
}

type Plan struct {
	Docs []PlanDoc `json:"docs"`
}

type PlanDoc struct {
	Doc  string `json:"doc"`
	VV   doc.VV `json:"vv"`
	Mode string `json:"mode"`
}

type Pull struct {
	Doc      string `json:"doc"`
	VV       doc.VV `json:"vv"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

type Snapshot struct {
	Doc            string          `json:"doc"`
	VV             doc.VV          `json:"vv"`
	Data           json.RawMessage `json:"data"`
	SenderComplete bool            `json:"sender_complete,omitempty"`
	DeviceID       string          `json:"device_id,omitempty"`
}

type Push struct {
	Doc string   `json:"doc"`
	Ops []doc.Op `json:"ops"`
}

type Chunk struct {
	TransferID string `json:"transfer_id"`
	Seq        uint64 `json:"seq"`
	Final      bool   `json:"final"`
	Data       []byte `json:"data"`
}

type Ack struct {
	Doc string `json:"doc"`
	VV  doc.VV `json:"vv"`
}

type Ops struct {
	Doc string   `json:"doc"`
	Ops []doc.Op `json:"ops"`
}
