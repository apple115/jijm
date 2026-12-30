package hostcore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localsync"
	"jijm/internal/model"
)

type SyncSession struct {
	client      core.PairedClient
	engine      *localsync.Engine
	store       core.SyncStore
	reassembler localsync.Reassembler
	knownHostVV map[string]doc.VV

	// ownOpsOnly is set for end devices (the phone): the receiving host
	// author-binds untrusted links, so a push carrying another device's
	// ops is refused whole. End devices push only ops they authored;
	// relaying other devices' ops is the trusted host-to-host path.
	ownOpsOnly bool

	epoch string
}

func NewSyncSession(client core.PairedClient, engine *localsync.Engine, store core.SyncStore) *SyncSession {
	return &SyncSession{
		client:     client,
		engine:     engine,
		store:      store,
		ownOpsOnly: !isWorkspaceHostKind(core.LocalDocsHostKind()),
	}
}

func isWorkspaceHostKind(kind string) bool {
	switch kind {
	case "macos", "linux", "vps", "windows":
		return true
	}
	return false
}

func (s *SyncSession) BindPeerDevice(deviceID string) {
	s.engine.SetPeerDevice(deviceID)
}

func (s *SyncSession) setEpoch(epoch string) {
	if epoch == "" || epoch == s.epoch {
		return
	}
	s.epoch = epoch
	s.engine.SetPolicy(localsync.Policy{Epoch: epoch})
}

func (s *SyncSession) learnEpoch() {
	if hello, ok := s.client.Hello(); ok {
		s.setEpoch(hello.SyncEpoch)
	}
}

func (s *SyncSession) SetKnownHostVV(known map[string]doc.VV) {
	s.knownHostVV = known
}

func (s *SyncSession) recordHostVV(docID string, vv doc.VV) {
	if s.knownHostVV == nil || docID == "" {
		return
	}
	s.knownHostVV[docID] = cloneSyncVV(vv)
}

type pullOutcome int

const (
	pullGone pullOutcome = iota
	pullApplied
	pullRejected
)

const maxRemoteSyncSnapshotRounds = 3

const maxSyncPullBatch = 32

type pullBatchItem struct {
	planDoc localsync.PlanDoc
	localVV doc.VV
	exists  bool
}

func (s *SyncSession) Run(ctx context.Context) (int, error) {
	s.learnEpoch()
	hello, err := s.engine.HelloMessage()
	if err != nil {
		return 0, fmt.Errorf("app: remote sync hello: %w", err)
	}
	replies, err := s.Call(ctx, []localsync.Message{hello})
	if err != nil {
		return 0, err
	}
	plan, err := syncPlanFrom(replies)
	if err != nil {
		return 0, err
	}

	docs := 0
	var firstErr error
	var pullBatch []pullBatchItem

	recordErr := func(err error) bool {
		if err == nil {
			return false
		}
		if firstErr == nil {
			firstErr = err
		}
		return sessionDead(s.client)
	}

	flushPullBatch := func() bool {
		if len(pullBatch) == 0 {
			return false
		}
		batch := pullBatch
		pullBatch = nil
		n, err := s.exchangePullBatch(ctx, batch)
		docs += n
		return recordErr(err)
	}

	for _, planDoc := range orderedSyncPlan(plan) {
		docID := planDoc.Doc
		if docID == "" {
			continue
		}

		if docID == model.SyncWorkspaceDoc || len(planDoc.VV) == 0 {
			if flushPullBatch() {
				return docs, firstErr
			}
			processed, err := s.exchangeDocument(ctx, planDoc)
			if processed {
				docs++
			}
			if recordErr(err) {
				return docs, firstErr
			}
			continue
		}

		localVV, exists, err := s.localVV(docID)
		if err != nil {
			if recordErr(err) {
				return docs, firstErr
			}
			continue
		}
		if exists && sameSyncVV(localVV, planDoc.VV) {
			s.recordHostVV(docID, planDoc.VV)
			docs++
			continue
		}
		if exists && localVV.Covers(planDoc.VV) {

			processed, err := s.exchangeDocument(ctx, planDoc)
			if processed {
				docs++
			}
			if recordErr(err) {
				return docs, firstErr
			}
			continue
		}

		pullBatch = append(pullBatch, pullBatchItem{
			planDoc: planDoc,
			localVV: localVV,
			exists:  exists,
		})
		if len(pullBatch) >= maxSyncPullBatch {
			if flushPullBatch() {
				return docs, firstErr
			}
		}
	}
	if flushPullBatch() {
		return docs, firstErr
	}
	return docs, firstErr
}

func (s *SyncSession) exchangePullBatch(ctx context.Context, batch []pullBatchItem) (int, error) {
	pulls := make([]localsync.Message, 0, len(batch))
	for _, item := range batch {
		msg, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{
			Doc: item.planDoc.Doc,
			VV:  item.localVV,
		})
		if err != nil {
			return 0, err
		}
		pulls = append(pulls, msg)
	}
	replies, err := s.Call(ctx, pulls)
	if err != nil {
		return 0, err
	}

	byDoc := make(map[string][]localsync.Message, len(batch))
	for _, msg := range replies {
		inner, err := s.resolveMessage(msg)
		if err != nil {
			return 0, err
		}
		if inner.Type == "" {
			continue
		}
		if docID := syncMessageDocID(inner); docID != "" {
			byDoc[docID] = append(byDoc[docID], inner)
		}
	}

	docs := 0
	var firstErr error
	for _, item := range batch {
		docID := item.planDoc.Doc
		outcome, nextHostVV, err := s.applyResolvedPullReplies(docID, byDoc[docID], item.planDoc.VV, item.exists)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		switch outcome {
		case pullGone:
			s.recordHostVV(docID, doc.VV{})
			docs++
		case pullApplied:
			curLocalVV, curExists, err := s.localVV(docID)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if !curExists || nextHostVV.Covers(curLocalVV) {
				s.recordHostVV(docID, nextHostVV)
				docs++
				continue
			}
			ackVV, err := s.pushLocalOps(ctx, docID, nextHostVV)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if sessionDead(s.client) {
					return docs, err
				}
				continue
			}
			s.recordHostVV(docID, ackVV)
			afterLocalVV, afterExists, err := s.localVV(docID)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			if pushSettled(curLocalVV, ackVV, afterLocalVV, afterExists) {
				docs++
				continue
			}
			processed, err := s.exchangeDocument(ctx, localsync.PlanDoc{Doc: docID, VV: ackVV})
			if processed {
				docs++
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if sessionDead(s.client) {
					return docs, err
				}
			}
		case pullRejected:

			processed, err := s.exchangeDocument(ctx, item.planDoc)
			if processed {
				docs++
			}
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				if sessionDead(s.client) {
					return docs, err
				}
			}
		}
	}
	return docs, firstErr
}

func syncMessageDocID(msg localsync.Message) string {
	var envelope struct {
		Doc string `json:"doc"`
	}
	if err := msg.Decode(&envelope); err != nil {
		return ""
	}
	return envelope.Doc
}

func (s *SyncSession) PushDirty(ctx context.Context, docIDs []string) (int, error) {
	s.learnEpoch()
	ordered := orderedDocIDs(docIDs)
	docs := 0
	var firstErr error
	for _, docID := range ordered {
		if docID == "" {
			continue
		}
		processed, err := s.pushDirtyDocument(ctx, docID)
		if processed {
			docs++
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			if sessionDead(s.client) {
				return docs, err
			}
		}
	}
	return docs, firstErr
}

func (s *SyncSession) pushDirtyDocument(ctx context.Context, docID string) (bool, error) {
	localVV, exists, err := s.localVV(docID)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	var (
		hostVV doc.VV
		known  bool
	)
	if s.knownHostVV != nil {
		hostVV, known = s.knownHostVV[docID]
	}
	if !known || len(hostVV) == 0 {
		return s.pushSnapshotIfPresent(ctx, docID)
	}
	if sameSyncVV(localVV, hostVV) {
		return false, nil
	}
	ackVV, err := s.pushLocalOps(ctx, docID, hostVV)
	if err != nil {
		return false, err
	}
	s.recordHostVV(docID, ackVV)
	curLocalVV, curExists, err := s.localVV(docID)
	if err != nil {
		return true, err
	}
	if curExists && !pushSettled(localVV, ackVV, curLocalVV, curExists) {
		return s.exchangeDocument(ctx, localsync.PlanDoc{Doc: docID, VV: ackVV})
	}
	return true, nil
}

func orderedDocIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		left, right := out[i], out[j]
		if (left == model.SyncWorkspaceDoc) != (right == model.SyncWorkspaceDoc) {
			return left == model.SyncWorkspaceDoc
		}
		return left < right
	})
	return out
}

const remoteSyncPageBytes = 512 << 10

func (s *SyncSession) Call(ctx context.Context, messages []localsync.Message) ([]localsync.Message, error) {
	for i := range messages {
		if s.epoch != "" && messages[i].Epoch == "" {
			messages[i].Epoch = s.epoch
		}
	}
	outbound, err := ChunkSyncMessages(messages)
	if err != nil {
		return nil, err
	}
	pages, err := PageSyncMessages(outbound, remoteSyncPageBytes)
	if err != nil {
		return nil, err
	}
	var replies []localsync.Message
	for _, page := range pages {
		pageReplies, more, err := s.callPage(ctx, page)
		if err != nil {
			return nil, err
		}
		replies = append(replies, pageReplies...)
		for more {
			pageReplies, more, err = s.callPage(ctx, []localsync.Message{})
			if err != nil {
				return nil, err
			}
			replies = append(replies, pageReplies...)
		}
	}
	return replies, nil
}

func (s *SyncSession) callPage(ctx context.Context, messages []localsync.Message) ([]localsync.Message, bool, error) {
	params := map[string]any{"accept_zstd": true}
	if len(messages) > 0 {
		if compressed, ok, err := model.EncodeSyncMessagesZstd(messages); err == nil && ok {
			params["messages_zstd"] = compressed
		} else {
			params["messages"] = messages
		}
	} else {
		params["messages"] = messages
	}
	return s.callPageParams(ctx, params)
}

func (s *SyncSession) callPageParams(ctx context.Context, params map[string]any) ([]localsync.Message, bool, error) {
	var result model.SyncResult
	if err := s.client.Call(ctx, "sync", params, &result); err != nil {
		return nil, false, err
	}
	s.setEpoch(result.SyncEpoch)
	if len(result.MessagesZstd) > 0 {
		decoded, err := model.DecodeSyncMessagesZstd(result.MessagesZstd)
		if err != nil {
			return nil, false, err
		}
		return decoded, result.More, nil
	}
	return result.Messages, result.More, nil
}

func PageSyncMessages(messages []localsync.Message, budget int) ([][]localsync.Message, error) {
	pages := make([][]localsync.Message, 0, len(messages))
	page := make([]localsync.Message, 0, len(messages))
	total := 0
	for _, msg := range messages {
		encoded, err := json.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("app: encode %s: %w", msg.Type, err)
		}
		if len(page) > 0 && total+len(encoded) > budget {
			pages = append(pages, page)
			page = make([]localsync.Message, 0, len(messages))
			total = 0
		}
		page = append(page, msg)
		total += len(encoded)
	}
	if len(page) > 0 {
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		pages = append(pages, []localsync.Message{})
	}
	return pages, nil
}

func ChunkSyncMessages(messages []localsync.Message) ([]localsync.Message, error) {
	out := make([]localsync.Message, 0, len(messages))
	for _, msg := range messages {
		encoded, err := json.Marshal(msg)
		if err != nil {
			return nil, fmt.Errorf("app: encode %s: %w", msg.Type, err)
		}
		if len(encoded) <= localsync.MaxChunkSize {
			out = append(out, msg)
			continue
		}
		transferID, err := NewSyncTransferID()
		if err != nil {
			return nil, err
		}
		seq := uint64(0)
		for offset := 0; offset < len(encoded); offset += localsync.MaxChunkSize {
			end := offset + localsync.MaxChunkSize
			if end > len(encoded) {
				end = len(encoded)
			}
			frame, err := localsync.NewMessage(localsync.TypeChunk, localsync.Chunk{
				TransferID: transferID,
				Seq:        seq,
				Final:      end == len(encoded),
				Data:       encoded[offset:end],
			})
			if err != nil {
				return nil, err
			}
			out = append(out, frame)
			seq++
		}
	}
	return out, nil
}

func NewSyncTransferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("app: create sync transfer id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func syncPlanFrom(replies []localsync.Message) (localsync.Plan, error) {
	for _, msg := range replies {
		if msg.Type != localsync.TypePlan {
			continue
		}
		var plan localsync.Plan
		if err := msg.Decode(&plan); err != nil {
			return localsync.Plan{}, err
		}
		return plan, nil
	}
	return localsync.Plan{}, errors.New("app: remote sync hello returned no plan")
}

func orderedSyncPlan(plan localsync.Plan) []localsync.PlanDoc {
	docs := append([]localsync.PlanDoc(nil), plan.Docs...)
	sort.Slice(docs, func(i, j int) bool {
		left, right := docs[i].Doc, docs[j].Doc
		if (left == model.SyncWorkspaceDoc) != (right == model.SyncWorkspaceDoc) {
			return left == model.SyncWorkspaceDoc
		}
		return left < right
	})
	return docs
}

func (s *SyncSession) exchangeDocument(ctx context.Context, planDoc localsync.PlanDoc) (bool, error) {
	docID := planDoc.Doc
	if docID == "" {
		return false, nil
	}
	if len(planDoc.VV) == 0 {

		return s.pushSnapshotIfPresent(ctx, docID)
	}

	hostVV := planDoc.VV
	localVV, exists, err := s.localVV(docID)
	if err != nil {
		return false, err
	}
	if exists && sameSyncVV(localVV, hostVV) {
		s.recordHostVV(docID, hostVV)
		return true, nil
	}
	if exists && localVV.Covers(hostVV) {

		ackVV, err := s.pushLocalOps(ctx, docID, hostVV)
		if err != nil {
			return false, err
		}
		s.recordHostVV(docID, ackVV)
		curLocalVV, curExists, err := s.localVV(docID)
		if err != nil {
			return false, err
		}
		if pushSettled(localVV, ackVV, curLocalVV, curExists) {
			return true, nil
		}
		hostVV = ackVV
	}

	for round := 0; round < maxRemoteSyncSnapshotRounds; round++ {
		localVV, exists, err := s.localVV(docID)
		if err != nil {
			return false, err
		}
		pull, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: docID, VV: localVV})
		if err != nil {
			return false, err
		}
		replies, err := s.Call(ctx, []localsync.Message{pull})
		if err != nil {
			return false, err
		}
		outcome, nextHostVV, err := s.applyPullReplies(docID, replies, hostVV, exists)
		if err != nil {
			return false, err
		}
		hostVV = nextHostVV
		switch outcome {
		case pullGone:
			s.recordHostVV(docID, doc.VV{})
			return true, nil
		case pullApplied:
			curLocalVV, curExists, err := s.localVV(docID)
			if err != nil {
				return false, err
			}
			if !curExists || hostVV.Covers(curLocalVV) {
				s.recordHostVV(docID, hostVV)
				return true, nil
			}
			ackVV, err := s.pushLocalOps(ctx, docID, hostVV)
			if err != nil {
				return false, err
			}
			hostVV = ackVV
			s.recordHostVV(docID, hostVV)
			afterLocalVV, afterExists, err := s.localVV(docID)
			if err != nil {
				return false, err
			}
			if pushSettled(curLocalVV, ackVV, afterLocalVV, afterExists) {
				return true, nil
			}
		case pullRejected:

			next, err := s.pushLocalOps(ctx, docID, hostVV)
			if err != nil {
				return false, err
			}
			hostVV = next
			s.recordHostVV(docID, hostVV)
			if !exists {
				return true, nil
			}
		}
	}
	return false, fmt.Errorf("app: remote sync snapshot handshake did not settle for %s after %d rounds",
		docID, maxRemoteSyncSnapshotRounds)
}

func (s *SyncSession) localVV(docID string) (doc.VV, bool, error) {
	vv, err := s.store.VV(docID)
	if err != nil {
		if syncDocGone(err) {
			return doc.VV{}, false, nil
		}
		return nil, false, err
	}
	return vv, true, nil
}

func (s *SyncSession) applyPullReplies(docID string, replies []localsync.Message, hostVV doc.VV, exists bool) (pullOutcome, doc.VV, error) {
	resolved := make([]localsync.Message, 0, len(replies))
	for _, msg := range replies {
		inner, err := s.resolveMessage(msg)
		if err != nil {
			return pullGone, hostVV, err
		}
		if inner.Type == "" {

			continue
		}
		resolved = append(resolved, inner)
	}
	return s.applyResolvedPullReplies(docID, resolved, hostVV, exists)
}

func (s *SyncSession) applyResolvedPullReplies(docID string, resolved []localsync.Message, hostVV doc.VV, exists bool) (pullOutcome, doc.VV, error) {
	outcome := pullGone
	sawPayload := false
	for _, inner := range resolved {
		switch inner.Type {
		case localsync.TypeOps:
			var ops localsync.Ops
			if err := inner.Decode(&ops); err != nil {
				return outcome, hostVV, err
			}
			if ops.Doc != docID {
				continue
			}
			sawPayload = true
			if _, err := s.engine.Handle(inner); err != nil {
				return outcome, hostVV, err
			}
			outcome = pullApplied
		case localsync.TypeSnapshot:
			var snapshot localsync.Snapshot
			if err := inner.Decode(&snapshot); err != nil {
				return outcome, hostVV, err
			}
			if snapshot.Doc != docID {
				continue
			}
			sawPayload = true
			localVV, _, err := s.localVV(docID)
			if err != nil {
				return outcome, hostVV, err
			}
			if !snapshot.VV.Covers(localVV) {

				outcome = pullRejected
				continue
			}
			if _, err := s.engine.Handle(inner); err != nil {
				return outcome, hostVV, err
			}
			hostVV = snapshot.VV
			outcome = pullApplied
		case localsync.TypeAck:
			var ack localsync.Ack
			if err := inner.Decode(&ack); err != nil {
				return outcome, hostVV, err
			}
			if ack.Doc != docID {
				continue
			}
			sawPayload = true
			if len(ack.VV) == 0 && !exists {
				outcome = pullGone
				continue
			}
			hostVV = ack.VV
			outcome = pullApplied
		default:
			continue
		}
	}
	if !sawPayload {
		return outcome, hostVV, fmt.Errorf("app: remote sync pull for %s returned no payload", docID)
	}
	return outcome, hostVV, nil
}

func (s *SyncSession) resolveMessage(msg localsync.Message) (localsync.Message, error) {
	if msg.Type != localsync.TypeChunk {
		return msg, nil
	}
	var chunk localsync.Chunk
	if err := msg.Decode(&chunk); err != nil {
		return localsync.Message{}, err
	}
	payload, complete, err := s.reassembler.Add(chunk)
	if err != nil || !complete {
		return localsync.Message{}, err
	}
	var inner localsync.Message
	if err := json.Unmarshal(payload, &inner); err != nil {
		return localsync.Message{}, fmt.Errorf("app: decode reassembled sync message: %w", err)
	}
	return inner, nil
}

func (s *SyncSession) pushSnapshotIfPresent(ctx context.Context, docID string) (bool, error) {
	data, vv, err := s.store.Snapshot(docID)
	if err != nil {
		if syncDocGone(err) {
			return false, nil
		}
		return false, err
	}
	if len(vv) == 0 {

		return false, nil
	}
	senderComplete := false
	if _, complete, err := s.store.OpsSince(docID, doc.VV{}); err == nil {
		senderComplete = complete
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc: docID, VV: vv, Data: data, SenderComplete: senderComplete,
		DeviceID: s.engine.DeviceID(),
	})
	if err != nil {
		return false, err
	}
	replies, err := s.Call(ctx, []localsync.Message{msg})
	if err != nil {
		return false, err
	}
	ackVV, err := s.ackVV(docID, replies, vv)
	if err != nil {
		return false, err
	}
	s.recordHostVV(docID, ackVV)
	curLocalVV, curExists, err := s.localVV(docID)
	if err != nil {
		return true, err
	}
	if curExists && !pushSettled(vv, ackVV, curLocalVV, curExists) {
		return s.exchangeDocument(ctx, localsync.PlanDoc{Doc: docID, VV: ackVV})
	}
	return true, nil
}

func pushSettled(pushedVV, ackVV, afterLocalVV doc.VV, afterExists bool) bool {
	if len(ackVV) == 0 {
		return true
	}
	return ackVV.Covers(pushedVV) && (!afterExists || afterLocalVV.Covers(ackVV))
}

func (s *SyncSession) pushLocalOps(ctx context.Context, docID string, hostVV doc.VV) (doc.VV, error) {
	localVV, err := s.store.VV(docID)
	if err != nil {
		if syncDocGone(err) {
			return hostVV, nil
		}
		return hostVV, err
	}
	ops, complete, err := s.store.OpsSince(docID, hostVV)
	if err != nil {
		return hostVV, err
	}
	if s.ownOpsOnly && complete {
		own := make([]doc.Op, 0, len(ops))
		for _, op := range ops {
			if op.Device == s.engine.DeviceID() {
				own = append(own, op)
			}
		}
		ops = own
	}
	if !complete {
		data, snapVV, err := s.store.Snapshot(docID)
		if err != nil {
			if syncDocGone(err) {
				return hostVV, nil
			}
			return hostVV, err
		}
		msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
			Doc: docID, VV: snapVV, Data: data, SenderComplete: false,
			DeviceID: s.engine.DeviceID(),
		})
		if err != nil {
			return hostVV, err
		}
		replies, err := s.Call(ctx, []localsync.Message{msg})
		if err != nil {
			return hostVV, err
		}
		return s.ackVV(docID, replies, snapVV)
	}
	if len(ops) == 0 {
		return localVV, nil
	}
	msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: docID, Ops: ops})
	if err != nil {
		return hostVV, err
	}
	replies, err := s.Call(ctx, []localsync.Message{msg})
	if err != nil {
		return hostVV, err
	}
	return s.ackVV(docID, replies, hostVV)
}

func (s *SyncSession) ackVV(docID string, replies []localsync.Message, fallback doc.VV) (doc.VV, error) {
	for _, msg := range replies {
		inner, err := s.resolveMessage(msg)
		if err != nil {
			return fallback, err
		}
		if inner.Type != localsync.TypeAck {
			continue
		}
		var ack localsync.Ack
		if err := inner.Decode(&ack); err != nil {
			return fallback, err
		}
		if ack.Doc == docID {
			return ack.VV, nil
		}
	}
	return fallback, nil
}

func syncDocGone(err error) bool {
	return errors.Is(err, localsync.ErrDocNotFound) || errors.Is(err, localsync.ErrDocDeleted)
}

func sessionDead(client core.PairedClient) bool {
	if client == nil {
		return true
	}
	select {
	case <-client.Done():
		return true
	default:
		return false
	}
}

func sameSyncVV(a, b doc.VV) bool {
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

func cloneSyncVV(v doc.VV) doc.VV { return core.CloneVV(v) }
