package localstore

import (
	"encoding/json"
	"fmt"
	"sort"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

type LocalSyncStore struct {
	svc         *Service
	boundOnly   bool
	docFilter   func(meta *doc.ChatMeta) bool
	beforeApply func()
	afterApply  func()
}

func NewSyncStore(svc *Service, boundOnly bool) *LocalSyncStore {
	s := &LocalSyncStore{svc: svc, boundOnly: boundOnly}
	if boundOnly {
		s.docFilter = func(meta *doc.ChatMeta) bool {
			return meta.HostID == "" || meta.HostID == s.svc.deviceID
		}
	}
	return s
}

func NewClientSyncStore(svc *Service, hostID string, before, after func()) *LocalSyncStore {
	s := &LocalSyncStore{
		svc: svc,
		docFilter: func(meta *doc.ChatMeta) bool {
			return meta.HostID != "" && meta.HostID == hostID
		},
	}
	s.beforeApply = before
	s.afterApply = after
	return s
}

var (
	_ localsync.Store            = (*LocalSyncStore)(nil)
	_ localsync.DocLister        = (*LocalSyncStore)(nil)
	_ localsync.VVReader         = (*LocalSyncStore)(nil)
	_ localsync.SnapshotImporter = (*LocalSyncStore)(nil)
	_ localsync.SnapshotMerger   = (*LocalSyncStore)(nil)
)

func (s *LocalSyncStore) outOfScopeChat(docID string) bool {
	if !s.boundOnly {
		return false
	}
	chatID, ok := SyncChatID(docID)
	if !ok {
		return false
	}
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()
	meta := s.svc.workspace.Chats[chatID]
	return meta != nil && !meta.Deleted && meta.HostID != "" && meta.HostID != s.svc.deviceID
}

func syncUnboundChatError(docID string) error {
	return fmt.Errorf("%w: chat document %s is bound to another host", localsync.ErrDocNotFound, docID)
}

func (s *LocalSyncStore) VV(docID string) (doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, syncUnboundChatError(docID)
	}
	return s.svc.SyncVV(docID)
}

func (s *LocalSyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, nil, syncUnboundChatError(docID)
	}
	return s.svc.SyncSnapshot(docID)
}

func (s *LocalSyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if s.outOfScopeChat(docID) {
		return nil, false, syncUnboundChatError(docID)
	}
	return s.svc.SyncOpsSince(docID, vv)
}

func (s *LocalSyncStore) Apply(docID string, ops []doc.Op) error {
	if s.outOfScopeChat(docID) {
		return syncUnboundChatError(docID)
	}
	if s.beforeApply != nil {
		s.beforeApply()
	}
	if s.afterApply != nil {
		defer s.afterApply()
	}
	return s.svc.SyncApply(docID, ops)
}

func (s *LocalSyncStore) ImportSnapshot(docID string, data json.RawMessage) error {
	if s.outOfScopeChat(docID) {
		return syncUnboundChatError(docID)
	}
	if s.beforeApply != nil {
		s.beforeApply()
	}
	if s.afterApply != nil {
		defer s.afterApply()
	}
	return s.svc.SyncImportSnapshot(docID, data)
}

func (s *LocalSyncStore) MergeSnapshot(docID string, data json.RawMessage) (doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, syncUnboundChatError(docID)
	}
	if s.beforeApply != nil {
		s.beforeApply()
	}
	if s.afterApply != nil {
		defer s.afterApply()
	}
	return s.svc.SyncMergeSnapshot(docID, data)
}

func (s *LocalSyncStore) Docs() ([]string, error) {
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()
	if s.svc.closed {
		return nil, ErrClosed
	}
	ids := make([]string, 0, len(s.svc.workspace.Chats)+1)
	ids = append(ids, SyncWorkspaceDoc)
	for id, meta := range s.svc.workspace.Chats {
		if meta == nil || meta.Deleted {
			continue
		}
		if s.docFilter != nil {
			if !s.docFilter(meta) {
				continue
			}
		} else if s.boundOnly && meta.HostID != "" && meta.HostID != s.svc.deviceID {
			continue
		}
		if s.svc.chats[id] == nil && s.svc.index != nil {
			if _, ok := s.svc.index.ValidEntry(s.svc.store, id); ok {
				ids = append(ids, "chat-"+id)
				continue
			}
		}
		if _, err := s.svc.chatDocLocked(id); err != nil {
			continue
		}
		ids = append(ids, "chat-"+id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if (ids[i] == SyncWorkspaceDoc) != (ids[j] == SyncWorkspaceDoc) {
			return ids[i] == SyncWorkspaceDoc
		}
		return ids[i] < ids[j]
	})
	return ids, nil
}
