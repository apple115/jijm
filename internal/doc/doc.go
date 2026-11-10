// Package doc implements the local-first CRDT document core shared by the
// desktop, hosts and the iOS client. It is deliberately pure Go: no cgo, no
// database driver, no UI or network dependency. The same operation and
// snapshot shapes are implemented in Swift under ios/JijmMobile/Doc.
//
// A document is a set of LWW fields, append-only text chunks, grow-only
// tombstones and a per-device version vector. Ops are idempotent and may
// arrive out of order; a gap is buffered until the missing sequence arrives.
package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// Schema is the document and operation schema version.
const Schema = 1

// ErrSnapshotNotCovered reports that a snapshot's version vector does not
// cover the receiver's current vector. A store returns it when an import races
// a local write; sync treats it as a stale snapshot rejection rather than a
// protocol failure.
var ErrSnapshotNotCovered = errors.New("doc: snapshot does not cover the receiver version vector")

// HLC is a hybrid logical clock. Ordering is (MS, Counter); the device id is
// the final tie-breaker in Stamp.
type HLC struct {
	MS      int64  `json:"ms"`
	Counter uint32 `json:"counter"`
}

// Compare returns -1, 0 or 1 as h is before, equal to or after other.
func (h HLC) Compare(other HLC) int {
	switch {
	case h.MS < other.MS:
		return -1
	case h.MS > other.MS:
		return 1
	case h.Counter < other.Counter:
		return -1
	case h.Counter > other.Counter:
		return 1
	default:
		return 0
	}
}

// Stamp is the LWW version of one field. Device breaks an HLC tie.
type Stamp struct {
	HLC    HLC    `json:"hlc"`
	Device string `json:"device"`
}

// After reports whether s wins over other under (HLC, device).
func (s Stamp) After(other Stamp) bool {
	if cmp := s.HLC.Compare(other.HLC); cmp != 0 {
		return cmp > 0
	}
	return s.Device > other.Device
}

// VV is a version vector: the highest contiguous sequence applied for each
// device in one document.
type VV map[string]uint64

// Covers reports whether v has seen every op named by other.
func (v VV) Covers(other VV) bool {
	for device, seq := range other {
		if v[device] < seq {
			return false
		}
	}
	return true
}

// Op is one document operation. Payload is type-specific JSON.
type Op struct {
	V       int             `json:"v"`
	Doc     string          `json:"doc"`
	Device  string          `json:"device"`
	Seq     uint64          `json:"seq"`
	HLC     HLC             `json:"hlc"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// NewOp builds an op with the current schema and a JSON payload.
func NewOp(doc, device string, seq uint64, hlc HLC, typ string, payload any) (Op, error) {
	if doc == "" {
		return Op{}, errors.New("doc: empty document name")
	}
	if device == "" {
		return Op{}, errors.New("doc: empty device id")
	}
	if seq == 0 {
		return Op{}, errors.New("doc: sequence must be positive")
	}
	if typ == "" {
		return Op{}, errors.New("doc: empty op type")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Op{}, fmt.Errorf("doc: marshal %s payload: %w", typ, err)
	}
	return Op{V: Schema, Doc: doc, Device: device, Seq: seq, HLC: hlc, Type: typ, Payload: raw}, nil
}

func (op Op) validate() error {
	if op.V != Schema {
		return fmt.Errorf("doc: unsupported op version %d", op.V)
	}
	if op.Doc == "" || op.Device == "" || op.Seq == 0 {
		return errors.New("doc: op missing doc, device or sequence")
	}
	if len(op.Payload) == 0 {
		return errors.New("doc: op missing payload")
	}
	return nil
}

// pendingOps buffers ops that arrived before their sequence gap filled.
type pendingOps map[string]map[uint64]Op

func (p pendingOps) add(op Op) {
	if p[op.Device] == nil {
		p[op.Device] = make(map[uint64]Op)
	}
	p[op.Device][op.Seq] = op
}

func (p pendingOps) take(device string, seq uint64) (Op, bool) {
	bySeq := p[device]
	if bySeq == nil {
		return Op{}, false
	}
	op, ok := bySeq[seq]
	if ok {
		delete(bySeq, seq)
	}
	return op, ok
}

// sorted returns the buffered ops in a deterministic (device, seq) order.
func (p pendingOps) sorted() []Op {
	var ops []Op
	for _, bySeq := range p {
		for _, op := range bySeq {
			ops = append(ops, op)
		}
	}
	sort.Slice(ops, func(i, j int) bool {
		if ops[i].Device != ops[j].Device {
			return ops[i].Device < ops[j].Device
		}
		return ops[i].Seq < ops[j].Seq
	})
	return ops
}

// setField applies an LWW field update and reports whether it won.
func setField(fields map[string]Stamp, name string, stamp Stamp) bool {
	if old, ok := fields[name]; ok && !stamp.After(old) {
		return false
	}
	fields[name] = stamp
	return true
}

// applySequenced applies op when its sequence is contiguous, buffers it when
// there is a gap, and ignores duplicates. applyOne must be idempotent.
func applySequenced(vv VV, pending *pendingOps, op Op, applyOne func(Op) error) error {
	if vv == nil {
		return errors.New("doc: nil version vector")
	}
	if *pending == nil {
		*pending = pendingOps{}
	}
	if op.Seq <= vv[op.Device] {
		return nil
	}
	if op.Seq > vv[op.Device]+1 {
		pending.add(op)
		return nil
	}
	if err := applyOne(op); err != nil {
		return err
	}
	vv[op.Device] = op.Seq
	for {
		next := vv[op.Device] + 1
		buffered, ok := pending.take(op.Device, next)
		if !ok {
			break
		}
		if err := applyOne(buffered); err != nil {
			return err
		}
		vv[op.Device] = next
	}
	return nil
}
