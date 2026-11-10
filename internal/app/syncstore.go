package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"jijm/internal/doc"
)

// ErrSyncSnapshotStale is returned by SyncImportSnapshot when the snapshot's
// version vector does not cover the local one. The caller must push its local
// ops first and pull a fresh snapshot (spec 8.3); the document is untouched.
var ErrSyncSnapshotStale = errors.New("app: sync snapshot does not cover the local version vector")

// ErrSyncUnknownDocument is returned when a sync document id is neither the
// workspace document nor a chat document.
var ErrSyncUnknownDocument = errors.New("app: sync document is not \"workspace\" or \"chat-<id>\"")

// syncWorkspaceDoc is the workspace document's sync id. Chat documents are
// addressed as "chat-" + chat id.
const syncWorkspaceDoc = "workspace"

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
// Applied ops are appended to the log in sequence order, and compaction only
// removes them from the front, so the presence of peer+1 proves the whole run
// through the local vv is still in the log.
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
		if !present[device][peerVV[device]+1] {
			// Compaction dropped the next op the peer needs, or this device's
			// vv is ahead with no log to prove continuity.
			return selected, false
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
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	if docID == syncWorkspaceDoc {
		return s.syncApplyWorkspaceLocked(ops)
	}
	chatID, ok := syncChatID(docID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	return s.syncApplyChatLocked(chatID, docID, ops)
}

func (s *localDocsService) syncApplyWorkspaceLocked(ops []doc.Op) error {
	if len(ops) == 0 {
		return nil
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
			return fmt.Errorf("app: sync workspace: %w", err)
		}
		key := syncOpKey{device: op.Device, seq: op.Seq}
		if op.Seq <= s.workspace.VV[op.Device] || pending[key] {
			continue
		}
		if op.Seq > s.workspace.VV[op.Device]+1 {
			if err := validateSyncWorkspaceOp(op); err != nil {
				return fmt.Errorf("app: sync workspace op %s/%d: %w", op.Device, op.Seq, err)
			}
		}
		// Apply before logging, as the migration does: an op the core rejects
		// must not be left in the log. A failed append after a successful
		// apply is retryable; the retry is a duplicate and the next snapshot
		// persists the applied state.
		if err := s.workspace.Apply(op); err != nil {
			return fmt.Errorf("app: sync apply workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
		if err := s.store.AppendWorkspaceOp(op); err != nil {
			return fmt.Errorf("app: sync append workspace op: %w", err)
		}
		if s.workspace.VV[op.Device] < op.Seq {
			pending[key] = true
		}
		s.observeHLC(op.HLC)
		s.noteWorkspaceOpLocked(op)
	}
	s.maybeCompactWorkspaceLocked()
	return nil
}

func (s *localDocsService) syncApplyChatLocked(chatID, docID string, ops []doc.Op) error {
	if len(ops) == 0 {
		return nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	pending := make(map[syncOpKey]bool)
	for _, op := range chat.PendingOps() {
		pending[syncOpKey{device: op.Device, seq: op.Seq}] = true
	}
	for _, op := range ops {
		if err := checkSyncOp(op, docID); err != nil {
			return fmt.Errorf("app: sync chat %s: %w", chatID, err)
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
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	if docID == syncWorkspaceDoc {
		return s.syncImportWorkspaceLocked(data)
	}
	chatID, ok := syncChatID(docID)
	if !ok {
		return fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	return s.syncImportChatLocked(chatID, data)
}

func (s *localDocsService) syncImportWorkspaceLocked(data json.RawMessage) error {
	var snapshot doc.Workspace
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("app: decode sync workspace snapshot: %w", err)
	}
	if snapshot.Schema != doc.Schema {
		return fmt.Errorf("app: sync workspace snapshot schema %d, want %d", snapshot.Schema, doc.Schema)
	}
	if snapshot.WorkspaceID == "" || snapshot.WorkspaceID != s.workspace.WorkspaceID {
		return fmt.Errorf("app: sync workspace snapshot id %q does not match %q",
			snapshot.WorkspaceID, s.workspace.WorkspaceID)
	}
	if !snapshot.VV.Covers(s.workspace.VV) {
		return fmt.Errorf("%w: workspace snapshot %v, local %v",
			ErrSyncSnapshotStale, snapshot.VV, s.workspace.VV)
	}
	normalizeSyncWorkspace(&snapshot)
	for _, op := range s.workspace.PendingOps() {
		if err := snapshot.Apply(op); err != nil {
			return fmt.Errorf("app: replay pending workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
	}
	if err := s.store.CompactWorkspace(&snapshot); err != nil {
		return fmt.Errorf("app: persist workspace snapshot: %w", err)
	}
	s.workspace = &snapshot
	s.observeWorkspace(&snapshot)
	pending := snapshot.PendingOps()
	s.workspaceOps = len(pending)
	s.workspaceBytes = localOpsBytes(pending)
	s.revisions[ProjectsDoc]++
	s.revisions[ChatsDoc]++
	return nil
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
	s.chats[chatID] = &snapshot
	s.observeChat(&snapshot)
	pending := snapshot.PendingOps()
	s.chatOps[chatID] = len(pending)
	s.chatBytes[chatID] = localOpsBytes(pending)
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
