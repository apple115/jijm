package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"jijm/internal/doc"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

// clientSyncStore adapts the local document service to the sync engine when
// this desktop is the client of one remote host. It is scoped to that host
// (spec 5, 8.4): Docs announces the workspace and only the live chats whose
// workspace row binds them to hostID. Local chats and chats bound to another
// host stay off this connection; the workspace still carries their metadata
// between hosts through the clients that hold them.
//
// Apply and ImportSnapshot deliberately stay unfiltered. The host decides what
// it sends, and a first push may carry a chat document whose workspace row this
// client has not applied yet; a client-side scope check there would drop a
// legitimate snapshot instead of letting the workspace row land first.
//
// This type deliberately duplicates the thin forwarding of localSyncStore:
// the host side is owned by the sync wire work, and this side keeps its own
// per-host document scope independent of that filter.
type clientSyncStore struct {
	svc    *localDocsService
	mgr    *remoteHostManager
	hostID string
}

var (
	_ localsync.Store            = (*clientSyncStore)(nil)
	_ localsync.DocLister        = (*clientSyncStore)(nil)
	_ localsync.SnapshotImporter = (*clientSyncStore)(nil)
)

func (s *clientSyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	return s.svc.SyncSnapshot(docID)
}

func (s *clientSyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	return s.svc.SyncOpsSince(docID, vv)
}

func (s *clientSyncStore) Apply(docID string, ops []doc.Op) error {
	s.beginApply()
	defer s.endApply()
	return s.svc.SyncApply(docID, ops)
}

func (s *clientSyncStore) ImportSnapshot(docID string, data json.RawMessage) error {
	s.beginApply()
	defer s.endApply()
	return s.svc.SyncImportSnapshot(docID, data)
}

func (s *clientSyncStore) beginApply() {
	if s.mgr != nil {
		s.mgr.beginApply()
	}
}

func (s *clientSyncStore) endApply() {
	if s.mgr != nil {
		s.mgr.endApply()
	}
}

// Docs lists this connection's document set: the workspace first, then every
// non-deleted chat bound to hostID with a readable document. A chat without a
// live workspace row, with an empty host row (a local chat), bound to another
// host, or with a damaged op log is skipped, exactly like the host store; one
// bad document must not take the whole session down.
func (s *clientSyncStore) Docs() ([]string, error) {
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()
	if s.svc.closed {
		return nil, errLocalDocsClosed
	}
	ids := make([]string, 0, len(s.svc.workspace.Chats)+1)
	ids = append(ids, syncWorkspaceDoc)
	for id, meta := range s.svc.workspace.Chats {
		if meta == nil || meta.Deleted {
			continue
		}
		// An empty host row is local (legacy rows included), and another
		// host's chat is not this connection's business.
		if meta.HostID == "" || meta.HostID != s.hostID {
			continue
		}
		if _, err := s.svc.chatDocLocked(id); err != nil {
			continue
		}
		ids = append(ids, "chat-"+id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == syncWorkspaceDoc) != (ids[j] == syncWorkspaceDoc) {
			return ids[i] == syncWorkspaceDoc
		}
		return ids[i] < ids[j]
	})
	return ids, nil
}

// remoteSyncSession is one hello/plan/pull/push exchange with one host. It is
// created per session on the worker goroutine and is never shared: the engine
// and the chunk reassembler are connection state.
//
// The host replies to a pull with ops or a snapshot; the plan's mode is the
// host's expectation at hello time and the pull's version vector makes the
// final choice. A rejected snapshot (one that does not cover local writes) is
// answered by pushing those writes and pulling again, at most three rounds.
// Acknowledgements are informational for the host (localsync.Handle ignores
// them), so the engine's own outgoing acks are not sent back; the push path
// already carries the client's vector.
type remoteSyncSession struct {
	mgr         *remoteHostManager
	client      *remote.Client
	engine      *localsync.Engine
	store       *clientSyncStore
	reassembler localsync.Reassembler
}

func newRemoteSyncSession(mgr *remoteHostManager, client *remote.Client, engine *localsync.Engine, store *clientSyncStore) *remoteSyncSession {
	return &remoteSyncSession{mgr: mgr, client: client, engine: engine, store: store}
}

type pullOutcome int

const (
	pullGone pullOutcome = iota
	pullApplied
	pullRejected
)

// maxRemoteSyncSnapshotRounds bounds the rejected-snapshot handshake. Three
// rounds is enough for one local write landing between the coverage check and
// the import; a fourth means the documents keep diverging.
const maxRemoteSyncSnapshotRounds = 3

// run performs one complete session and returns how many plan documents it
// processed.
func (s *remoteSyncSession) run(ctx context.Context) (int, error) {
	hello, err := s.engine.HelloMessage()
	if err != nil {
		return 0, fmt.Errorf("app: remote sync hello: %w", err)
	}
	replies, err := s.call(ctx, []localsync.Message{hello})
	if err != nil {
		return 0, err
	}
	plan, err := syncPlanFrom(replies)
	if err != nil {
		return 0, err
	}

	docs := 0
	var firstErr error
	for _, planDoc := range orderedSyncPlan(plan) {
		processed, err := s.exchangeDocument(ctx, planDoc)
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

// remoteSyncPageBytes bounds the encoded messages in one outbound sync
// request. A chunk message (~683 KiB encoded) is over the budget and travels
// alone, which still fits one frame; a message is never split across pages
// because only whole messages are meaningful to the engine.
const remoteSyncPageBytes = 512 << 10

// call sends one logical batch of sync messages and returns the host's whole
// logical reply. A message whose encoded form exceeds the protocol's chunk
// ceiling travels as sync.chunk frames; the frames are then packed into
// request pages that each fit one encrypted frame. Every response page is
// drained before the next request, so the concatenation of all pages is the
// backend's reply array.
func (s *remoteSyncSession) call(ctx context.Context, messages []localsync.Message) ([]localsync.Message, error) {
	outbound, err := chunkRemoteSyncMessages(messages)
	if err != nil {
		return nil, err
	}
	pages, err := pageRemoteSyncMessages(outbound, remoteSyncPageBytes)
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

// callPage performs one sync request and reports whether the host still holds
// a queued tail.
func (s *remoteSyncSession) callPage(ctx context.Context, messages []localsync.Message) ([]localsync.Message, bool, error) {
	var result struct {
		Messages []localsync.Message `json:"messages"`
		More     bool                `json:"more"`
	}
	if err := s.client.Call(ctx, "sync", map[string]any{"messages": messages}, &result); err != nil {
		return nil, false, err
	}
	return result.Messages, result.More, nil
}

// pageRemoteSyncMessages splits messages into request pages whose encoded
// forms fit budget. A single message over the budget travels alone. The
// result is never empty: an empty batch still makes one (no-op) request.
func pageRemoteSyncMessages(messages []localsync.Message, budget int) ([][]localsync.Message, error) {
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

// chunkRemoteSyncMessages splits messages above localsync.MaxChunkSize. One
// encoded message is carried whole across its chunk frames, exactly like the
// engine's own respond and the iOS client's chunkOutbound.
func chunkRemoteSyncMessages(messages []localsync.Message) ([]localsync.Message, error) {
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
		transferID, err := newRemoteSyncTransferID()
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

func newRemoteSyncTransferID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("app: create sync transfer id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

// syncPlanFrom finds the plan in a hello's replies.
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

// orderedSyncPlan puts the workspace first: its chat rows are the precondition
// for importing a chat document.
func orderedSyncPlan(plan localsync.Plan) []localsync.PlanDoc {
	docs := append([]localsync.PlanDoc(nil), plan.Docs...)
	sort.Slice(docs, func(i, j int) bool {
		left, right := docs[i].Doc, docs[j].Doc
		if (left == syncWorkspaceDoc) != (right == syncWorkspaceDoc) {
			return left == syncWorkspaceDoc
		}
		return left < right
	})
	return docs
}

// exchangeDocument syncs one planned document in both directions.
func (s *remoteSyncSession) exchangeDocument(ctx context.Context, planDoc localsync.PlanDoc) (bool, error) {
	docID := planDoc.Doc
	if docID == "" {
		return false, nil
	}
	if len(planDoc.VV) == 0 {
		// The host holds nothing for this document. Push our complete state
		// when we have one; a document neither side holds is already equal.
		return s.pushSnapshotIfPresent(ctx, docID)
	}

	hostVV := planDoc.VV
	for round := 0; round < maxRemoteSyncSnapshotRounds; round++ {
		localVV, exists, err := s.localVV(docID)
		if err != nil {
			return false, err
		}
		pull, err := localsync.NewMessage(localsync.TypePull, localsync.Pull{Doc: docID, VV: localVV})
		if err != nil {
			return false, err
		}
		replies, err := s.call(ctx, []localsync.Message{pull})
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
			return true, nil
		case pullApplied:
			if _, err := s.pushLocalOps(ctx, docID, hostVV); err != nil {
				return false, err
			}
			return true, nil
		case pullRejected:
			// Our local writes kept the snapshot from covering us. The host
			// needs them before it can produce a snapshot both sides accept.
			next, err := s.pushLocalOps(ctx, docID, hostVV)
			if err != nil {
				return false, err
			}
			hostVV = next
			if !exists {
				return true, nil
			}
		}
	}
	return false, fmt.Errorf("app: remote sync snapshot handshake did not settle for %s after %d rounds",
		docID, maxRemoteSyncSnapshotRounds)
}

// localVV returns the local version vector and whether the document exists.
// A tombstoned or absent chat is not a session failure.
func (s *remoteSyncSession) localVV(docID string) (doc.VV, bool, error) {
	_, vv, err := s.store.Snapshot(docID)
	if err != nil {
		if syncDocGone(err) {
			return doc.VV{}, false, nil
		}
		return nil, false, err
	}
	return vv, true, nil
}

// applyPullReplies applies the host's answer to one pull. It uses its own
// reassembler instead of handing chunks to the engine so it can inspect the
// snapshot envelope before the engine imports it; that is what separates a
// covering snapshot (applied) from a stale one (rejected, push and re-pull).
func (s *remoteSyncSession) applyPullReplies(docID string, replies []localsync.Message, hostVV doc.VV, exists bool) (pullOutcome, doc.VV, error) {
	outcome := pullGone
	sawPayload := false
	for _, msg := range replies {
		inner, err := s.resolveMessage(msg)
		if err != nil {
			return outcome, hostVV, err
		}
		if inner.Type == "" {
			// Not the last chunk of a transfer yet.
			continue
		}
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
				// The host's snapshot predates local writes. Do not touch
				// local state; the caller pushes and pulls again.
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

// resolveMessage turns one reply into the message it carries. A sync.chunk
// frame is folded into the transfer; an incomplete transfer yields an empty
// Message.
func (s *remoteSyncSession) resolveMessage(msg localsync.Message) (localsync.Message, error) {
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

// pushSnapshotIfPresent sends our complete document when the host has none.
func (s *remoteSyncSession) pushSnapshotIfPresent(ctx context.Context, docID string) (bool, error) {
	data, vv, err := s.store.Snapshot(docID)
	if err != nil {
		if syncDocGone(err) {
			return false, nil
		}
		return false, err
	}
	if len(vv) == 0 {
		// An empty document carries no state; the host asks again if needed.
		return false, nil
	}
	senderComplete := false
	if _, complete, err := s.store.OpsSince(docID, doc.VV{}); err == nil {
		senderComplete = complete
	}
	msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
		Doc: docID, VV: vv, Data: data, SenderComplete: senderComplete,
	})
	if err != nil {
		return false, err
	}
	replies, err := s.call(ctx, []localsync.Message{msg})
	if err != nil {
		return false, err
	}
	if err := s.checkReplies(docID, replies); err != nil {
		return false, err
	}
	return true, nil
}

// pushLocalOps sends the ops the host lacks. When the local log can no longer
// prove continuity the complete snapshot is the only usable delta. It returns
// the host's acknowledged vector, or a local best guess when the host sent no
// ack.
func (s *remoteSyncSession) pushLocalOps(ctx context.Context, docID string, hostVV doc.VV) (doc.VV, error) {
	data, localVV, err := s.store.Snapshot(docID)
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
	if !complete {
		msg, err := localsync.NewMessage(localsync.TypeSnapshot, localsync.Snapshot{
			Doc: docID, VV: localVV, Data: data, SenderComplete: false,
		})
		if err != nil {
			return hostVV, err
		}
		replies, err := s.call(ctx, []localsync.Message{msg})
		if err != nil {
			return hostVV, err
		}
		return s.ackVV(docID, replies, localVV)
	}
	if len(ops) == 0 {
		return localVV, nil
	}
	msg, err := localsync.NewMessage(localsync.TypePush, localsync.Push{Doc: docID, Ops: ops})
	if err != nil {
		return hostVV, err
	}
	replies, err := s.call(ctx, []localsync.Message{msg})
	if err != nil {
		return hostVV, err
	}
	return s.ackVV(docID, replies, hostVV)
}

// ackVV returns the vector the host acknowledged for one document.
func (s *remoteSyncSession) ackVV(docID string, replies []localsync.Message, fallback doc.VV) (doc.VV, error) {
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

// checkReplies rejects a malformed reply batch without interpreting it.
func (s *remoteSyncSession) checkReplies(docID string, replies []localsync.Message) error {
	for _, msg := range replies {
		if _, err := s.resolveMessage(msg); err != nil {
			return err
		}
	}
	return nil
}

// syncDocGone reports an absent or tombstoned document. Neither is a session
// failure: a chat delete travels in the workspace document.
func syncDocGone(err error) bool {
	return errors.Is(err, localsync.ErrDocNotFound) || errors.Is(err, localsync.ErrDocDeleted)
}

// sessionDead reports whether the client's frame loop stopped, so a document
// error means "connection gone" rather than "this document is bad".
func sessionDead(client *remote.Client) bool {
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

// WorkspaceIdentity reports this app's live document identity for pairing
// links. The mobile listener caches the identity in remote.Config at startup,
// but a host may adopt a peer's workspace at runtime (spec 7.2); PairingURI
// consults this method so a link generated after adoption names the adopted
// workspace instead of the stale cached id.
func (a *App) WorkspaceIdentity() (workspaceID, hostID, hostKind string) {
	if a.localDocs == nil {
		return "", "", ""
	}
	return a.localDocs.WorkspaceID(), a.localDocs.DeviceID(), localDocsHostKind()
}
