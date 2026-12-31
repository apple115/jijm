package localsync

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"jijm/internal/doc"
)

var (
	ErrDocNotFound = errors.New("localsync: document not found")

	ErrDocDeleted = errors.New("localsync: document is deleted")

	ErrSnapshotUnsupported = errors.New("localsync: store does not support snapshot import")

	ErrSnapshotDiverged = errors.New("localsync: snapshots diverged; both sides compacted the ops needed to merge, reset or re-pair the workspace")

	ErrEpochMismatch = errors.New("localsync: sync epoch mismatch")

	ErrPeerDevice = errors.New("localsync: peer document device mismatch")

	ErrForgedOp = errors.New("localsync: op author does not match the connection device")

	ErrClockSkew = errors.New("localsync: op timestamp is too far in the future")
)

const MaxClockSkew = 15 * time.Minute

type EpochError struct {
	Local  string
	Remote string
}

func (e *EpochError) Error() string {
	return fmt.Sprintf("localsync: sync epoch mismatch: local %q, message %q", e.Local, e.Remote)
}

func (e *EpochError) Unwrap() error { return ErrEpochMismatch }

type PeerDeviceError struct {
	Expected string
	Got      string
}

func (e *PeerDeviceError) Error() string {
	return fmt.Sprintf("localsync: peer document device mismatch: connection is %q, message is %q", e.Expected, e.Got)
}

func (e *PeerDeviceError) Unwrap() error { return ErrPeerDevice }

type ForgedOpError struct {
	Doc    string
	Device string
	Seq    uint64
	Author string
}

func (e *ForgedOpError) Error() string {
	return fmt.Sprintf("localsync: op for %s %s/%d is not authored by the connection device %q",
		e.Doc, e.Author, e.Seq, e.Device)
}

func (e *ForgedOpError) Unwrap() error { return ErrForgedOp }

type ClockSkewError struct {
	Doc    string
	Device string
	Seq    uint64
	HLC    doc.HLC
	Now    time.Time
}

func (e *ClockSkewError) Error() string {
	skew := time.Duration(e.HLC.MS-e.Now.UnixMilli()) * time.Millisecond
	return fmt.Sprintf("localsync: op %s/%d for %s is %s in the future (max %s)",
		e.Device, e.Seq, e.Doc, skew.Round(time.Second), MaxClockSkew)
}

func (e *ClockSkewError) Unwrap() error { return ErrClockSkew }

func CheckOpsClock(docID string, ops []doc.Op, now time.Time) error {
	limit := now.Add(MaxClockSkew).UnixMilli()
	for _, op := range ops {
		if op.HLC.MS > limit {
			return &ClockSkewError{Doc: docID, Device: op.Device, Seq: op.Seq, HLC: op.HLC, Now: now}
		}
	}
	return nil
}

const WorkspaceDoc = "workspace"

type SchemaError struct {
	Local  int
	Remote int
}

func (e *SchemaError) Error() string {
	return fmt.Sprintf("localsync: schema mismatch: local %d, remote %d", e.Local, e.Remote)
}

type WorkspaceError struct {
	Local  string
	Remote string
}

func (e *WorkspaceError) Error() string {
	return fmt.Sprintf("localsync: workspace mismatch: local %q, remote %q", e.Local, e.Remote)
}

type Store interface {
	Snapshot(docID string) (json.RawMessage, doc.VV, error)
	OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error)
	Apply(docID string, ops []doc.Op) error
}

type DocLister interface {
	Docs() ([]string, error)
}

type VVReader interface {
	VV(docID string) (doc.VV, error)
}

type SnapshotImporter interface {
	ImportSnapshot(docID string, data json.RawMessage) error
}

type SnapshotMerger interface {
	MergeSnapshot(docID string, data json.RawMessage) (doc.VV, error)
}

type Policy struct {
	Epoch string

	Trusted bool

	BindAuthors bool

	// PeerHost is the known workspace-host device announcing itself in
	// the current message's hello, when any. On a trusted link it becomes
	// the bound peer device: several document devices may share one
	// paired credential (a host relay and a phone), and the host identity
	// is the stable binding for author checks.
	PeerHost string

	// PeerDoc is the document device announced by the connection holding
	// this policy, when known. One paired credential may carry several
	// document devices (phone and iPad), so peer engines are scoped to
	// both the credential and this announced device.
	PeerDoc string
}

type Watermark struct {
	Seq uint64
	HLC doc.HLC
}

type Engine struct {
	store       Store
	workspaceID string
	deviceID    string
	docs        map[string]struct{}
	reassembler *Reassembler

	policy     Policy
	peerDevice string
	watermarks map[string]map[string]Watermark
}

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

func (e *Engine) SetPolicy(policy Policy) {
	e.policy = policy
}

func (e *Engine) SetPeerDevice(deviceID string) {
	e.peerDevice = deviceID
}

func (e *Engine) PeerDevice() string { return e.peerDevice }

func (e *Engine) DeviceID() string { return e.deviceID }

func (e *Engine) Watermarks(docID string) map[string]Watermark {
	per := e.watermarks[docID]
	out := make(map[string]Watermark, len(per))
	for device, mark := range per {
		out[device] = mark
	}
	return out
}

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

func (e *Engine) HelloMessage() (Message, error) {
	hello, err := e.buildHello()
	if err != nil {
		return Message{}, err
	}
	msg, err := NewMessage(TypeHello, hello)
	if err != nil {
		return Message{}, err
	}
	e.stamp(&msg)
	return msg, nil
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

func (e *Engine) Handle(msg Message) ([]Message, error) {
	if err := e.checkEpoch(msg); err != nil {
		return nil, err
	}
	out, err := e.handle(msg)
	if err != nil {
		return nil, err
	}
	for i := range out {
		e.stamp(&out[i])
	}
	return out, nil
}

func (e *Engine) handle(msg Message) ([]Message, error) {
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
	if err := e.notePeerDevice(hello.DeviceID); err != nil {
		return nil, err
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

			continue
		}

		pd := PlanDoc{Doc: id}
		switch {
		case !localHas:

			pd.VV = doc.VV{}
			pd.Mode = ModeSnapshot
		case !peerHas || len(peerVV) == 0:

			pd.VV = cloneVV(localVV)
			pd.Mode = ModeSnapshot
		case !localVV.Covers(peerVV):

			pd.VV = cloneVV(localVV)
			pd.Mode = ModeSnapshot
		case sameVV(localVV, peerVV):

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
	if _, err := e.docVV(pull.Doc); docGone(err) {
		return ackEmpty(pull.Doc)
	} else if err != nil {
		return nil, err
	}

	if len(pull.VV) > 0 {
		ops, complete, err := e.store.OpsSince(pull.Doc, pull.VV)
		if docGone(err) {
			return ackEmpty(pull.Doc)
		}
		if err != nil {
			return nil, err
		}
		if complete {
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
		SenderComplete: false,
		DeviceID:       e.deviceID,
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

	if err := e.notePeerDevice(snap.DeviceID); err != nil {
		return nil, err
	}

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

		if !localVV.Covers(snap.VV) {
			_, complete, err := e.store.OpsSince(snap.Doc, snap.VV)
			if err != nil {
				return nil, err
			}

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
					e.recordWatermarks(snap.Doc, nil, mergedVV)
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
	e.recordWatermarks(snap.Doc, nil, snap.VV)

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

	if err := CheckOpsClock(docID, ops, time.Now()); err != nil {
		return nil, err
	}
	if err := e.checkPushAuthors(docID, ops); err != nil {
		return nil, err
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
	e.recordWatermarks(docID, ops, vv)
	response, err := NewMessage(TypeAck, Ack{Doc: docID, VV: cloneVV(vv)})
	if err != nil {
		return nil, err
	}
	return []Message{response}, nil
}

func (e *Engine) checkEpoch(msg Message) error {
	if e.policy.Epoch == "" || msg.Epoch == "" || msg.Epoch == e.policy.Epoch {
		return nil
	}
	return &EpochError{Local: e.policy.Epoch, Remote: msg.Epoch}
}

func (e *Engine) stamp(msg *Message) {
	if e.policy.Epoch != "" {
		msg.Epoch = e.policy.Epoch
	}
}

func (e *Engine) notePeerDevice(deviceID string) error {
	if deviceID == "" {
		return nil
	}
	if e.peerDevice != "" {
		if deviceID != e.peerDevice {
			if !e.policy.Trusted {
				return &PeerDeviceError{Expected: e.peerDevice, Got: deviceID}
			}
			if e.policy.PeerHost == deviceID {
				e.peerDevice = deviceID
			}
			return nil
		}
		return nil
	}
	if e.policy.PeerHost == deviceID || (e.policy.BindAuthors && !e.policy.Trusted) {
		e.peerDevice = deviceID
	}
	return nil
}

func (e *Engine) checkPushAuthors(docID string, ops []doc.Op) error {
	if !e.policy.BindAuthors || e.policy.Trusted || len(ops) == 0 {
		return nil
	}
	if e.peerDevice == "" {
		author := ops[0].Device
		for _, op := range ops[1:] {
			if op.Device != author {
				return &ForgedOpError{Doc: docID, Device: author, Seq: op.Seq, Author: op.Device}
			}
		}
		e.peerDevice = author
	}
	for _, op := range ops {
		if op.Device != e.peerDevice {
			return &ForgedOpError{Doc: docID, Device: e.peerDevice, Seq: op.Seq, Author: op.Device}
		}
	}
	return nil
}

func (e *Engine) recordWatermarks(docID string, ops []doc.Op, vv doc.VV) {
	if docID == "" {
		return
	}
	if e.watermarks == nil {
		e.watermarks = make(map[string]map[string]Watermark)
	}
	per := e.watermarks[docID]
	if per == nil {
		per = make(map[string]Watermark)
		e.watermarks[docID] = per
	}
	for _, op := range ops {
		mark := per[op.Device]
		if op.Seq > mark.Seq {
			mark.Seq = op.Seq
		}
		if op.HLC.Compare(mark.HLC) > 0 {
			mark.HLC = op.HLC
		}
		per[op.Device] = mark
	}
	for device, seq := range vv {
		mark := per[device]
		if seq > mark.Seq {
			mark.Seq = seq
			per[device] = mark
		}
	}
}

func docGone(err error) bool {
	return errors.Is(err, ErrDocNotFound) || errors.Is(err, ErrDocDeleted)
}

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

func (e *Engine) respond(msg Message, maxBytes int) ([]Message, error) {
	e.stamp(&msg)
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

func cloneVV(v doc.VV) doc.VV { return doc.CloneVV(v) }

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
