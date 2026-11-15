package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// ErrSyncSnapshotStale is returned by SyncImportSnapshot when the snapshot's
// version vector does not cover the local one. The caller must push its local
// ops first and pull a fresh snapshot (spec 8.3); the document is untouched.
// It wraps doc.ErrSnapshotNotCovered so the sync engine can turn the race
// between its coverage check and the import into a rejection Ack.
var ErrSyncSnapshotStale = fmt.Errorf("app: sync snapshot does not cover the local version vector: %w", doc.ErrSnapshotNotCovered)

// ErrSyncUnknownDocument is returned when a sync document id is neither the
// workspace document nor a chat document, or when a chat document has no live
// workspace row. An unknown chat is out of sync scope and is never loaded or
// written.
var ErrSyncUnknownDocument = errors.New("app: sync document is not \"workspace\" or \"chat-<id>\"")

// ErrSyncDeletedDocument is returned when a sync document's workspace row is
// tombstoned. The chat document is history the person asked to delete; sync
// must not read it or recreate it. It wraps localsync.ErrDocDeleted so the
// engine acknowledges the peer instead of failing the session.
var ErrSyncDeletedDocument = fmt.Errorf("app: sync document is deleted: %w", localsync.ErrDocDeleted)

// syncWorkspaceDoc is the workspace document's sync id. Chat documents are
// addressed as "chat-" + chat id.
const syncWorkspaceDoc = "workspace"

// syncChatMetaLocked requires a live workspace row before a sync operation may
// touch a chat document. A chat id without a row is unknown; a tombstoned row
// is deleted. Both are out of sync scope: the document must not be loaded,
// snapshotted, announced or written.
func (s *localDocsService) syncChatMetaLocked(chatID string) error {
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		// Also ErrDocNotFound: the document is absent from this store's sync
		// scope, so a planner may request it from a peer. Writes still check
		// the row, which the peer's workspace carries first.
		return fmt.Errorf("%w: %w: chat %s has no workspace row",
			ErrSyncUnknownDocument, localsync.ErrDocNotFound, chatID)
	}
	if meta.Deleted {
		return fmt.Errorf("%w: chat %s", ErrSyncDeletedDocument, chatID)
	}
	return nil
}

// syncChatID splits a chat document id and rejects names the store would
// refuse anyway, so an unknown id is reported as ErrSyncUnknownDocument.
func syncChatID(docID string) (string, bool) {
	id, ok := strings.CutPrefix(docID, "chat-")
	if !ok || id == "" || id == "." || id == ".." ||
		strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", false
	}
	return id, true
}

// SyncSnapshot returns the complete materialized state of one document as the
// JSON of doc.Workspace.Snapshot or doc.ChatDoc.Snapshot, plus its version
// vector. The vector is a copy: callers may compare or send it without
// touching the live document.
func (s *localDocsService) SyncSnapshot(docID string) (json.RawMessage, doc.VV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, errLocalDocsClosed
	}
	if docID == syncWorkspaceDoc {
		snapshot := s.workspace.Snapshot()
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return nil, nil, fmt.Errorf("app: marshal workspace snapshot: %w", err)
		}
		return raw, cloneSyncVV(snapshot.VV), nil
	}
	chatID, ok := syncChatID(docID)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	if err := s.syncChatMetaLocked(chatID); err != nil {
		return nil, nil, err
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, nil, err
	}
	snapshot := chat.Snapshot()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, nil, fmt.Errorf("app: marshal chat %s snapshot: %w", chatID, err)
	}
	return raw, cloneSyncVV(snapshot.VV), nil
}

// SyncOpsSince returns the log ops a peer at vv has not seen, ordered by
// (device, seq). complete is false when a peer still needs an applied op that
// compaction already dropped: the caller must send a snapshot instead. Ops
// still waiting on a sequence gap stay in the log and are included.
func (s *localDocsService) SyncOpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, errLocalDocsClosed
	}
	var (
		logOps  []doc.Op
		localVV doc.VV
	)
	if docID == syncWorkspaceDoc {
		ops, err := s.store.ReadWorkspaceOps()
		if err != nil {
			return nil, false, fmt.Errorf("app: read workspace ops: %w", err)
		}
		logOps, localVV = ops, s.workspace.VV
	} else {
		chatID, ok := syncChatID(docID)
		if !ok {
			return nil, false, fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
		}
		if err := s.syncChatMetaLocked(chatID); err != nil {
			return nil, false, err
		}
		chat, err := s.chatDocLocked(chatID)
		if err != nil {
			return nil, false, err
		}
		ops, err := s.store.ReadChatOps(chatID)
		if err != nil {
			return nil, false, fmt.Errorf("app: read chat %s ops: %w", chatID, err)
		}
		logOps, localVV = ops, chat.VV
	}
	ops, complete := selectSyncOps(logOps, localVV, vv)
	return ops, complete, nil
}

// selectSyncOps picks the ops above peerVV and proves continuity per device.
// Every sequence from peerVV+1 through the local vv must still be in the log:
// compaction drops runs from the front, and a failed append can leave a hole
// above peerVV+1, either of which makes a delta insufficient.
func selectSyncOps(logOps []doc.Op, localVV, peerVV doc.VV) ([]doc.Op, bool) {
	ordered := append([]doc.Op(nil), logOps...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Device != ordered[j].Device {
			return ordered[i].Device < ordered[j].Device
		}
		return ordered[i].Seq < ordered[j].Seq
	})

	present := make(map[string]map[uint64]bool)
	for _, op := range ordered {
		if present[op.Device] == nil {
			present[op.Device] = make(map[uint64]bool)
		}
		present[op.Device][op.Seq] = true
	}

	selected := make([]doc.Op, 0, len(ordered))
	for _, op := range ordered {
		if op.Seq > peerVV[op.Device] {
			selected = append(selected, op)
		}
	}

	for device, local := range localVV {
		if peerVV[device] >= local {
			// The peer already has every applied op this device produced.
			continue
		}
		// Every applied sequence the peer lacks must still be in the log, not
		// only the next one. An op that applied but whose append failed leaves
		// a hole; checking peerVV+1 alone would call that log complete and the
		// peer would silently skip the missing op.
		for seq := peerVV[device] + 1; seq <= local; seq++ {
			if !present[device][seq] {
				return selected, false
			}
		}
	}
	return selected, true
}

// SyncApply applies remote ops idempotently. Duplicates (seq at or below the
// local vv) and ops already buffered on a gap are skipped, so replaying a
// batch is safe. Ops are applied before they are appended: an op the core
// rejects must never reach the log where it would poison the next load. A gap
// op is validated on an empty document first because the core buffers it
// without decoding its payload.
func (s *localDocsService) SyncApply(docID string, ops []doc.Op) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errLocalDocsClosed
	}
	var (
		err    error
		pruned []string
	)
	if docID == syncWorkspaceDoc {
		pruned, err = s.syncApplyWorkspaceLocked(ops)
	} else if chatID, ok := syncChatID(docID); ok {
		err = s.syncApplyChatLocked(chatID, docID, ops)
	} else {
		err = fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	s.mu.Unlock()
	// A remote tombstone must stop the chat's turn even when a later op in
	// the batch fails: the prune already happened and the App must not keep
	// running a deleted chat (spec 8.3/9). The hook runs outside the lock.
	s.notifyChatPruned(pruned)
	if err == nil && len(ops) > 0 {
		// The executor is event-driven: a pushed batch (even one the version
		// vector drops as duplicate) is the chance to re-scan the chat.
		s.docChanged(docID)
	}
	return err
}

func (s *localDocsService) syncApplyWorkspaceLocked(ops []doc.Op) ([]string, error) {
	if len(ops) == 0 {
		return nil, nil
	}
	// Remote ops change the project and chat projections as soon as they
	// apply. Move both CAS tokens first, as ImportWorkspaceOps does, so a list
	// captured before the batch fails and merges instead of replacing (or
	// tombstoning) rows this batch brought in.
	s.revisions[ProjectsDoc]++
	s.revisions[ChatsDoc]++

	pending := make(map[syncOpKey]bool)
	for _, op := range s.workspace.PendingOps() {
		pending[syncOpKey{device: op.Device, seq: op.Seq}] = true
	}
	for _, op := range ops {
		if err := checkSyncOp(op, syncWorkspaceDoc); err != nil {
			return nil, fmt.Errorf("app: sync workspace: %w", err)
		}
		key := syncOpKey{device: op.Device, seq: op.Seq}
		if op.Seq <= s.workspace.VV[op.Device] || pending[key] {
			continue
		}
		if op.Seq > s.workspace.VV[op.Device]+1 {
			if err := validateSyncWorkspaceOp(op); err != nil {
				return nil, fmt.Errorf("app: sync workspace op %s/%d: %w", op.Device, op.Seq, err)
			}
		}
		// Apply before logging, as the migration does: an op the core rejects
		// must not be left in the log. A failed append after a successful
		// apply is retryable; the retry is a duplicate and the next snapshot
		// persists the applied state.
		if err := s.workspace.Apply(op); err != nil {
			return nil, fmt.Errorf("app: sync apply workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
		if err := s.store.AppendWorkspaceOp(op); err != nil {
			return nil, fmt.Errorf("app: sync append workspace op: %w", err)
		}
		if s.workspace.VV[op.Device] < op.Seq {
			pending[key] = true
		}
		s.observeHLC(op.HLC)
		s.noteWorkspaceOpLocked(op)
	}
	s.maybeCompactWorkspaceLocked()
	// A remote chat.delete must remove the chat document, its backup and its
	// op log, not only the workspace row (spec 8.3).
	return s.pruneDeletedChatsLocked(), nil
}

func (s *localDocsService) syncApplyChatLocked(chatID, docID string, ops []doc.Op) error {
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		return fmt.Errorf("%w: %w: chat %s has no workspace row",
			ErrSyncUnknownDocument, localsync.ErrDocNotFound, chatID)
	}
	if meta.Deleted {
		// The workspace tombstone is authoritative (spec 8.3). Late item ops
		// for a deleted chat are ignored: never applied, logged or
		// materialized, so they cannot recreate the document.
		return nil
	}
	if len(ops) == 0 {
		return nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	hadPending := len(chat.PendingOps()) > 0
	execChanged := false
	pending := make(map[syncOpKey]bool)
	for _, op := range chat.PendingOps() {
		pending[syncOpKey{device: op.Device, seq: op.Seq}] = true
	}
	for _, op := range ops {
		if err := checkSyncOp(op, docID); err != nil {
			return fmt.Errorf("app: sync chat %s: %w", chatID, err)
		}
		if op.Type == "item.exec" || op.Type == "item.retry" {
			execChanged = true
		}
		key := syncOpKey{device: op.Device, seq: op.Seq}
		if op.Seq <= chat.VV[op.Device] || pending[key] {
			continue
		}
		if op.Seq > chat.VV[op.Device]+1 {
			if err := validateSyncChatOp(chatID, op); err != nil {
				return fmt.Errorf("app: sync chat %s op %s/%d: %w", chatID, op.Device, op.Seq, err)
			}
		}
		if err := chat.Apply(op); err != nil {
			return fmt.Errorf("app: sync apply chat %s op %s/%d: %w", chatID, op.Device, op.Seq, err)
		}
		if err := s.store.AppendChatOp(chatID, op); err != nil {
			return fmt.Errorf("app: sync append chat %s op: %w", chatID, err)
		}
		if chat.VV[op.Device] < op.Seq {
			pending[key] = true
		}
		s.observeHLC(op.HLC)
		s.noteChatOpLocked(chatID, op)
	}
	s.maybeCompactChatLocked(chatID)
	if execChanged || hadPending {
		// A gap op that filled can carry a waiting_blob state, and an exec
		// op changes it directly; refresh the blob wait index (design 5.5).
		s.reindexChatBlobWaitsLocked(chatID)
	}
	return nil
}

type syncOpKey struct {
	device string
	seq    uint64
}

// checkSyncOp rejects an op that cannot belong to the named document before
// the duplicate check can mistake a malformed envelope for an old op.
func checkSyncOp(op doc.Op, docID string) error {
	if op.Doc != docID {
		return fmt.Errorf("got op for document %q", op.Doc)
	}
	if op.V != doc.Schema {
		return fmt.Errorf("unsupported op version %d", op.V)
	}
	if op.Device == "" || op.Seq == 0 {
		return errors.New("op missing device or sequence")
	}
	if len(op.Payload) == 0 {
		return errors.New("op missing payload")
	}
	return nil
}

// validateSyncWorkspaceOp applies an op to an empty document with its own
// sequence forced contiguous. The core's gap buffer does not decode payloads,
// so this is what catches an unsupported type or malformed payload before it
// is written to the log.
func validateSyncWorkspaceOp(op doc.Op) error {
	if op.Seq == 0 {
		return errors.New("doc: sequence must be positive")
	}
	scratch := doc.NewWorkspace("", 0)
	scratch.VV[op.Device] = op.Seq - 1
	return scratch.Apply(op)
}

func validateSyncChatOp(chatID string, op doc.Op) error {
	if op.Seq == 0 {
		return errors.New("doc: sequence must be positive")
	}
	scratch := doc.NewChatDoc(chatID)
	scratch.VV[op.Device] = op.Seq - 1
	return scratch.Apply(op)
}

// SyncImportSnapshot replaces a document with a peer's complete snapshot. The
// snapshot is accepted only when its schema, document id and workspace id
// match and its vv covers the local one; otherwise the document is untouched.
// The applied op log is cleared because the snapshot already contains those
// ops. Ops still waiting on a sequence gap are not covered by the snapshot
// and are replayed into the imported state so they stay in the log.
func (s *localDocsService) SyncImportSnapshot(docID string, data json.RawMessage) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errLocalDocsClosed
	}
	var (
		err    error
		pruned []string
	)
	if docID == syncWorkspaceDoc {
		pruned, err = s.syncImportWorkspaceLocked(data)
	} else if chatID, ok := syncChatID(docID); ok {
		if err = s.syncChatMetaLocked(chatID); err == nil {
			err = s.syncImportChatLocked(chatID, data)
		}
	} else {
		err = fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	s.mu.Unlock()
	// A snapshot may carry tombstones applied just before a later failure;
	// stop those chats' turns outside the lock either way (spec 8.3/9).
	s.notifyChatPruned(pruned)
	if err == nil {
		s.docChanged(docID)
	}
	return err
}

func (s *localDocsService) syncImportWorkspaceLocked(data json.RawMessage) ([]string, error) {
	var snapshot doc.Workspace
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("app: decode sync workspace snapshot: %w", err)
	}
	if snapshot.Schema != doc.Schema {
		return nil, fmt.Errorf("app: sync workspace snapshot schema %d, want %d", snapshot.Schema, doc.Schema)
	}
	if snapshot.WorkspaceID == "" || snapshot.WorkspaceID != s.workspace.WorkspaceID {
		return nil, fmt.Errorf("app: sync workspace snapshot id %q does not match %q",
			snapshot.WorkspaceID, s.workspace.WorkspaceID)
	}
	if !snapshot.VV.Covers(s.workspace.VV) {
		return nil, fmt.Errorf("%w: workspace snapshot %v, local %v",
			ErrSyncSnapshotStale, snapshot.VV, s.workspace.VV)
	}
	normalizeSyncWorkspace(&snapshot)
	for _, op := range s.workspace.PendingOps() {
		if err := snapshot.Apply(op); err != nil {
			return nil, fmt.Errorf("app: replay pending workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
	}
	if err := s.store.CompactWorkspace(&snapshot); err != nil {
		return nil, fmt.Errorf("app: persist workspace snapshot: %w", err)
	}
	s.workspace = &snapshot
	s.observeWorkspace(&snapshot)
	pending := snapshot.PendingOps()
	s.workspaceOps = len(pending)
	s.workspaceBytes = localOpsBytes(pending)
	s.revisions[ProjectsDoc]++
	s.revisions[ChatsDoc]++
	// The imported projection may not carry this host's row. Clear the touch
	// window so the next sync re-asserts it instead of trusting a write that
	// predates the replacement.
	s.lastHostTouchMS = 0
	// The imported snapshot may carry chat.delete tombstones. Apply the same
	// pruning a local chat-list write does so the deleted documents and their
	// logs do not outlive the workspace row.
	return s.pruneDeletedChatsLocked(), nil
}

func (s *localDocsService) syncImportChatLocked(chatID string, data json.RawMessage) error {
	var snapshot doc.ChatDoc
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("app: decode sync chat %s snapshot: %w", chatID, err)
	}
	if snapshot.Schema != doc.Schema {
		return fmt.Errorf("app: sync chat %s snapshot schema %d, want %d", chatID, snapshot.Schema, doc.Schema)
	}
	if snapshot.ChatID != chatID {
		return fmt.Errorf("app: sync chat snapshot id %q does not match %q", snapshot.ChatID, chatID)
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	if !snapshot.VV.Covers(chat.VV) {
		return fmt.Errorf("%w: chat %s snapshot %v, local %v",
			ErrSyncSnapshotStale, chatID, snapshot.VV, chat.VV)
	}
	normalizeSyncChat(&snapshot)
	for _, op := range chat.PendingOps() {
		if err := snapshot.Apply(op); err != nil {
			return fmt.Errorf("app: replay pending chat %s op %s/%d: %w", chatID, op.Device, op.Seq, err)
		}
	}
	if err := s.store.CompactChat(&snapshot); err != nil {
		return fmt.Errorf("app: persist chat %s snapshot: %w", chatID, err)
	}
	pending := snapshot.PendingOps()
	s.chatOps[chatID] = len(pending)
	s.chatBytes[chatID] = localOpsBytes(pending)
	// Register through the shared path so the imported document is touched
	// and the resident set is evicted back to the limit (design 5.4).
	s.registerChatDocLocked(chatID, &snapshot)
	s.evictChatDocsLocked()
	return nil
}

// normalizeSyncWorkspace restores the map keys the snapshot JSON omits and
// makes the maps writable, so a later op cannot panic on a nil map or a nil
// row decoded from an incomplete snapshot.
func normalizeSyncWorkspace(w *doc.Workspace) {
	if w.Projects == nil {
		w.Projects = make(map[string]*doc.Project)
	}
	if w.Chats == nil {
		w.Chats = make(map[string]*doc.ChatMeta)
	}
	if w.Hosts == nil {
		w.Hosts = make(map[string]*doc.Host)
	}
	if w.VV == nil {
		w.VV = doc.VV{}
	}
	for id, project := range w.Projects {
		if project == nil {
			delete(w.Projects, id)
			continue
		}
		project.ID = id
		if project.Fields == nil {
			project.Fields = make(map[string]doc.Stamp)
		}
	}
	for id, chat := range w.Chats {
		if chat == nil {
			delete(w.Chats, id)
			continue
		}
		chat.ID = id
		if chat.Fields == nil {
			chat.Fields = make(map[string]doc.Stamp)
		}
	}
	for id, host := range w.Hosts {
		if host == nil {
			delete(w.Hosts, id)
			continue
		}
		host.ID = id
		if host.Fields == nil {
			host.Fields = make(map[string]doc.Stamp)
		}
	}
}

func normalizeSyncChat(c *doc.ChatDoc) {
	if c.Items == nil {
		c.Items = make(map[string]*doc.Item)
	}
	if c.VV == nil {
		c.VV = doc.VV{}
	}
	for id, item := range c.Items {
		if item == nil {
			delete(c.Items, id)
			continue
		}
		item.ID = id
		if item.Fields == nil {
			item.Fields = make(map[string]doc.Field)
		}
	}
}

func cloneSyncVV(vv doc.VV) doc.VV {
	out := make(doc.VV, len(vv))
	for device, seq := range vv {
		out[device] = seq
	}
	return out
}
