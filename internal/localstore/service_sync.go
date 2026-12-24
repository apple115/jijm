package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/core"
	"jijm/internal/model"
	"sort"
	"strings"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

var ErrSyncSnapshotStale = fmt.Errorf("app: sync snapshot does not cover the local version vector: %w", doc.ErrSnapshotNotCovered)

var ErrSyncUnknownDocument = errors.New("app: sync document is not \"workspace\" or \"chat-<id>\"")

var ErrSyncDeletedDocument = fmt.Errorf("app: sync document is deleted: %w", localsync.ErrDocDeleted)

const SyncWorkspaceDoc = model.SyncWorkspaceDoc

func (s *Service) syncChatMetaLocked(chatID string) error {
	meta := s.workspace.Chats[chatID]
	if meta == nil {

		return fmt.Errorf("%w: %w: chat %s has no workspace row",
			ErrSyncUnknownDocument, localsync.ErrDocNotFound, chatID)
	}
	if meta.Deleted {
		return fmt.Errorf("%w: chat %s", ErrSyncDeletedDocument, chatID)
	}
	return nil
}

func SyncChatID(docID string) (string, bool) {
	id, ok := strings.CutPrefix(docID, "chat-")
	if !ok || id == "" || id == "." || id == ".." ||
		strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return "", false
	}
	return id, true
}

type SyncBlobRef = model.SyncBlobRef

func (s *Service) SyncChatBlobRefs(docID string) ([]SyncBlobRef, doc.VV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, ErrClosed
	}
	chatID, ok := SyncChatID(docID)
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
	ids := make([]string, 0, len(chat.Items))
	for id := range chat.Items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var refs []SyncBlobRef
	for _, id := range ids {
		item := chat.Items[id]
		if item == nil || len(item.Blobs) == 0 {
			continue
		}
		state := ""
		if item.Exec != nil {
			state = item.Exec.State
		}
		for _, blob := range item.Blobs {
			if blob.BlobID == "" {
				continue
			}
			refs = append(refs, SyncBlobRef{
				ID:     blob.BlobID,
				Kind:   item.Kind,
				Author: item.Author,
				State:  state,
			})
		}
	}
	return refs, cloneSyncVV(chat.VV), nil
}

func (s *Service) SyncVV(docID string) (doc.VV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	if docID == SyncWorkspaceDoc {
		return cloneSyncVV(s.workspace.VV), nil
	}
	chatID, ok := SyncChatID(docID)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	if err := s.syncChatMetaLocked(chatID); err != nil {
		return nil, err
	}
	if chat := s.chats[chatID]; chat != nil {
		return cloneSyncVV(chat.VV), nil
	}
	if s.index != nil {
		if entry, valid := s.index.ValidEntry(s.store, chatID); valid {
			return cloneSyncVV(entry.VV), nil
		}
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, err
	}
	return cloneSyncVV(chat.VV), nil
}

func (s *Service) SyncSnapshot(docID string) (json.RawMessage, doc.VV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, nil, ErrClosed
	}
	if docID == SyncWorkspaceDoc {
		snapshot := s.workspace.Snapshot()
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return nil, nil, fmt.Errorf("app: marshal workspace snapshot: %w", err)
		}
		return raw, cloneSyncVV(snapshot.VV), nil
	}
	chatID, ok := SyncChatID(docID)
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

func (s *Service) SyncOpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if s.writer != nil && s.writer.HasAnyPending() {
		_ = s.writer.Flush(context.Background())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	var (
		logOps  []doc.Op
		localVV doc.VV
	)
	if docID == SyncWorkspaceDoc {
		ops, err := s.store.ReadWorkspaceOps()
		if err != nil {
			return nil, false, fmt.Errorf("app: read workspace ops: %w", err)
		}
		logOps, localVV = ops, s.workspace.VV
	} else {
		chatID, ok := SyncChatID(docID)
		if !ok {
			return nil, false, fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
		}
		if err := s.syncChatMetaLocked(chatID); err != nil {
			return nil, false, err
		}
		if s.chats[chatID] == nil && s.index != nil {
			if entry, valid := s.index.ValidEntry(s.store, chatID); valid && vv.Covers(entry.VV) {
				return []doc.Op{}, true, nil
			}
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

			continue
		}

		for seq := peerVV[device] + 1; seq <= local; seq++ {
			if !present[device][seq] {
				return selected, false
			}
		}
	}
	return selected, true
}

func (s *Service) SyncApply(docID string, ops []doc.Op) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	if err := localsync.CheckOpsClock(docID, ops, time.Now()); err != nil {
		s.mu.Unlock()
		return err
	}
	var (
		err    error
		pruned []string
	)
	if docID == SyncWorkspaceDoc {
		pruned, err = s.syncApplyWorkspaceLocked(ops)
	} else if chatID, ok := SyncChatID(docID); ok {
		err = s.syncApplyChatLocked(chatID, docID, ops)
	} else {
		err = fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	s.mu.Unlock()
	if err == nil && len(ops) > 0 {
		if ferr := s.Flush(context.Background()); ferr != nil {
			err = ferr
		}
	}
	s.notifyChatPruned(pruned)
	if err == nil && len(ops) > 0 {
		s.docChanged(docID)
	}
	return err
}

func (s *Service) syncApplyWorkspaceLocked(ops []doc.Op) ([]string, error) {
	if len(ops) == 0 {
		return nil, nil
	}

	s.revisions[core.ProjectsDoc]++
	s.revisions[core.ChatsDoc]++

	pending := make(map[syncOpKey]bool)
	for _, op := range s.workspace.PendingOps() {
		pending[syncOpKey{device: op.Device, seq: op.Seq}] = true
	}
	applied := make([]doc.Op, 0, len(ops))
	for _, op := range ops {
		if err := checkSyncOp(op, SyncWorkspaceDoc); err != nil {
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
		if err := s.workspace.Apply(op); err != nil {
			return nil, fmt.Errorf("app: sync apply workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
		applied = append(applied, op)
		if s.workspace.VV[op.Device] < op.Seq {
			pending[key] = true
		}
		s.observeHLC(op.HLC)
		s.noteWorkspaceOpLocked(op)
	}
	if len(applied) > 0 {
		s.refreshWorkspaceViewLocked()
		if s.writer != nil {
			s.writer.AppendWorkspaceOps(applied, true)
		} else if err := s.store.AppendWorkspaceOps(applied); err != nil {
			return nil, fmt.Errorf("app: sync append workspace op: %w", err)
		}
	}
	s.maybeCompactWorkspaceLocked()
	return s.pruneDeletedChatsLocked(), nil
}

func (s *Service) syncApplyChatLocked(chatID, docID string, ops []doc.Op) error {
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		return fmt.Errorf("%w: %w: chat %s has no workspace row",
			ErrSyncUnknownDocument, localsync.ErrDocNotFound, chatID)
	}
	if meta.Deleted {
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
	applied := make([]doc.Op, 0, len(ops))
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
		applied = append(applied, op)
		if chat.VV[op.Device] < op.Seq {
			pending[key] = true
		}
		s.observeHLC(op.HLC)
		s.noteChatOpLocked(chatID, op)
	}
	if len(applied) > 0 {
		s.invalidateChatItemsLocked(chatID)
		if s.writer != nil {
			s.writer.AppendChatOps(chatID, applied, true)
		} else if err := s.store.AppendChatOps(chatID, applied); err != nil {
			return fmt.Errorf("app: sync append chat %s op: %w", chatID, err)
		}
	}
	s.maybeCompactChatLocked(chatID)
	if execChanged || hadPending {
		s.reindexChatBlobWaitsLocked(chatID)
	}
	return nil
}

type syncOpKey struct {
	device string
	seq    uint64
}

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

func (s *Service) SyncImportSnapshot(docID string, data json.RawMessage) error {
	_, err := s.syncImportSnapshot(docID, data, false)
	return err
}

func (s *Service) SyncMergeSnapshot(docID string, data json.RawMessage) (doc.VV, error) {
	return s.syncImportSnapshot(docID, data, true)
}

func (s *Service) syncImportSnapshot(docID string, data json.RawMessage, merge bool) (doc.VV, error) {
	if s.writer != nil && s.writer.HasAnyPending() {
		_ = s.writer.Flush(context.Background())
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	var (
		err    error
		pruned []string
		vv     doc.VV
	)
	if docID == SyncWorkspaceDoc {
		pruned, vv, err = s.syncImportWorkspaceLocked(data, merge)
	} else if chatID, ok := SyncChatID(docID); ok {
		if err = s.syncChatMetaLocked(chatID); err == nil {
			vv, err = s.syncImportChatLocked(chatID, data, merge)
		}
	} else {
		err = fmt.Errorf("%w: %q", ErrSyncUnknownDocument, docID)
	}
	s.mu.Unlock()

	s.notifyChatPruned(pruned)
	if err != nil {
		return nil, err
	}
	s.docChanged(docID)
	return vv, nil
}

func (s *Service) syncImportWorkspaceLocked(data json.RawMessage, merge bool) ([]string, doc.VV, error) {
	var snapshot doc.Workspace
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, nil, fmt.Errorf("app: decode sync workspace snapshot: %w", err)
	}
	if snapshot.Schema != doc.Schema {
		return nil, nil, fmt.Errorf("app: sync workspace snapshot schema %d, want %d", snapshot.Schema, doc.Schema)
	}
	if snapshot.WorkspaceID == "" || snapshot.WorkspaceID != s.workspace.WorkspaceID {
		return nil, nil, fmt.Errorf("app: sync workspace snapshot id %q does not match %q",
			snapshot.WorkspaceID, s.workspace.WorkspaceID)
	}
	if merge {
		snapshot.VV = snapshot.VV.Union(s.workspace.VV)
	} else if !snapshot.VV.Covers(s.workspace.VV) {
		return nil, nil, fmt.Errorf("%w: workspace snapshot %v, local %v",
			ErrSyncSnapshotStale, snapshot.VV, s.workspace.VV)
	}
	doc.NormalizeWorkspace(&snapshot)

	snapshot.OverlayLocalState(s.workspace)
	for _, op := range s.workspace.PendingOps() {
		if err := snapshot.Apply(op); err != nil {
			return nil, nil, fmt.Errorf("app: replay pending workspace op %s/%d: %w", op.Device, op.Seq, err)
		}
	}
	if s.writer != nil {
		s.writer.CompactWorkspace(snapshot.CloneSnapshot(), snapshot.PendingOps())
	} else if err := s.store.CompactWorkspace(&snapshot); err != nil {
		return nil, nil, fmt.Errorf("app: persist workspace snapshot: %w", err)
	}
	s.workspace = &snapshot
	s.observeWorkspace(&snapshot)
	s.refreshWorkspaceViewLocked()
	pending := snapshot.PendingOps()
	s.workspaceOps = len(pending)
	s.workspaceBytes = localOpsBytes(pending)
	s.revisions[core.ProjectsDoc]++
	s.revisions[core.ChatsDoc]++

	s.lastHostTouchMS = 0

	return s.pruneDeletedChatsLocked(), cloneSyncVV(snapshot.VV), nil
}

func (s *Service) syncImportChatLocked(chatID string, data json.RawMessage, merge bool) (doc.VV, error) {
	var snapshot doc.ChatDoc
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("app: decode sync chat %s snapshot: %w", chatID, err)
	}
	if snapshot.Schema != doc.Schema {
		return nil, fmt.Errorf("app: sync chat %s snapshot schema %d, want %d", chatID, snapshot.Schema, doc.Schema)
	}
	if snapshot.ChatID != chatID {
		return nil, fmt.Errorf("app: sync chat snapshot id %q does not match %q", snapshot.ChatID, chatID)
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, err
	}
	if merge {
		snapshot.VV = snapshot.VV.Union(chat.VV)
	} else if !snapshot.VV.Covers(chat.VV) {
		return nil, fmt.Errorf("%w: chat %s snapshot %v, local %v",
			ErrSyncSnapshotStale, chatID, snapshot.VV, chat.VV)
	}
	normalizeSyncChat(&snapshot)
	snapshot.OverlayLocalState(chat)
	for _, op := range chat.PendingOps() {
		if err := snapshot.Apply(op); err != nil {
			return nil, fmt.Errorf("app: replay pending chat %s op %s/%d: %w", chatID, op.Device, op.Seq, err)
		}
	}
	if s.writer != nil {
		s.writer.CompactChat(chatID, snapshot.CloneSnapshot(), snapshot.PendingOps())
	} else if err := s.store.CompactChat(&snapshot); err != nil {
		return nil, fmt.Errorf("app: persist chat %s snapshot: %w", chatID, err)
	}
	pending := snapshot.PendingOps()
	s.chatOps[chatID] = len(pending)
	s.chatBytes[chatID] = localOpsBytes(pending)

	s.registerChatDocLocked(chatID, &snapshot)
	s.invalidateChatItemsLocked(chatID)
	if s.index != nil {
		s.index.UpdateFromDoc(s.store, chatID, &snapshot)
		if s.writer != nil {
			index := s.index
			s.writer.EnqueueTask(false, func() error { return index.Save() })
		} else {
			_ = s.index.Save()
		}
	}
	s.evictChatDocsLocked(chatID)
	return cloneSyncVV(snapshot.VV), nil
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
