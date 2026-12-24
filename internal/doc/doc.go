package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

const Schema = 1

var ErrSnapshotNotCovered = errors.New("doc: snapshot does not cover the receiver version vector")

type HLC struct {
	MS      int64  `json:"ms"`
	Counter uint32 `json:"counter"`
}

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

type Stamp struct {
	HLC    HLC    `json:"hlc"`
	Device string `json:"device"`
}

func (s Stamp) After(other Stamp) bool {
	if cmp := s.HLC.Compare(other.HLC); cmp != 0 {
		return cmp > 0
	}
	return s.Device > other.Device
}

type VV map[string]uint64

func (v VV) Covers(other VV) bool {
	for device, seq := range other {
		if v[device] < seq {
			return false
		}
	}
	return true
}

func (v VV) Union(other VV) VV {
	merged := make(VV, len(v)+len(other))
	for device, seq := range v {
		if seq > 0 {
			merged[device] = seq
		}
	}
	for device, seq := range other {
		if seq > merged[device] {
			merged[device] = seq
		}
	}
	return merged
}

type Op struct {
	V       int             `json:"v"`
	Doc     string          `json:"doc"`
	Device  string          `json:"device"`
	Seq     uint64          `json:"seq"`
	HLC     HLC             `json:"hlc"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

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

const (
	maxPendingOps   = 4096
	maxPendingBytes = 16 << 20
)

var ErrPendingFull = errors.New("doc: pending op buffer full")

type pendingOps map[string]map[uint64]Op

func pendingOpBytes(op Op) int {
	return len(op.Payload) + len(op.Device) + len(op.Type)
}

func (p pendingOps) size() (count, bytes int) {
	for _, bySeq := range p {
		for _, op := range bySeq {
			count++
			bytes += pendingOpBytes(op)
		}
	}
	return count, bytes
}

func (p pendingOps) bufferedBytes() int {
	_, bytes := p.size()
	return bytes
}

func (p pendingOps) add(op Op) error {
	count, bytes := p.size()
	bySeq := p[op.Device]
	if old, ok := bySeq[op.Seq]; ok {
		count--
		bytes -= pendingOpBytes(old)
	}
	if count >= maxPendingOps {
		return fmt.Errorf("%w: %d ops buffered, max %d", ErrPendingFull, count, maxPendingOps)
	}
	if size := pendingOpBytes(op); bytes+size > maxPendingBytes {
		return fmt.Errorf("%w: %d bytes buffered plus %d, max %d", ErrPendingFull, bytes, size, maxPendingBytes)
	}
	if bySeq == nil {
		bySeq = make(map[uint64]Op)
		p[op.Device] = bySeq
	}
	bySeq[op.Seq] = op
	return nil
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

func setField(fields map[string]Stamp, name string, stamp Stamp) bool {
	if old, ok := fields[name]; ok && !stamp.After(old) {
		return false
	}
	fields[name] = stamp
	return true
}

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
		return pending.add(op)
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
