package localstore

import (
	"encoding/json"
	"fmt"
	"sort"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// LocalSyncStore adapts the desktop local document service to the sync
// engine's Store. It is deliberately thin: the service owns the documents,
// the op logs and every protocol-relevant check; this type only forwards.
//
// boundOnly narrows the store to this host's sync scope (spec 5, 8.4): the
// workspace plus chats whose workspace row names this device or no host. A
// client-role engine passes false and sees every chat the workspace carries.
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

// NewClientSyncStore adapts the local document service to the sync engine
// when this desktop is the client of one remote host. Docs announces the
// workspace and only the live chats whose workspace row binds them to hostID,
// while Apply and ImportSnapshot remain unfiltered and bracket writes with
// before/after when they are present.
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

// outOfScopeChat reports whether docID names a live chat bound to another
// host while this store serves only bound chats. An absent or tombstoned row
// is left to the service, which reports the typed unknown/deleted error the
// engine already handles.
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

// syncUnboundChatError tells the engine a chat document is outside this
// store's scope. It wraps localsync.ErrDocNotFound so a pull is answered with
// an empty ack and a push is acknowledged without being applied: another
// host's chat is never served and never written here.
func syncUnboundChatError(docID string) error {
	return fmt.Errorf("%w: chat document %s is bound to another host", localsync.ErrDocNotFound, docID)
}

// VV returns the document's version vector without marshaling its snapshot.
func (s *LocalSyncStore) VV(docID string) (doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, syncUnboundChatError(docID)
	}
	return s.svc.SyncVV(docID)
}

// Snapshot returns the complete materialized document and its version vector.
func (s *LocalSyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, nil, syncUnboundChatError(docID)
	}
	return s.svc.SyncSnapshot(docID)
}

// OpsSince returns the ops a peer at vv has not seen. complete is false when
// compaction has dropped an op the peer still needs, so a snapshot is
// required instead.
func (s *LocalSyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if s.outOfScopeChat(docID) {
		return nil, false, syncUnboundChatError(docID)
	}
	return s.svc.SyncOpsSince(docID, vv)
}

// Apply applies remote ops idempotently.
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

// ImportSnapshot replaces a document with a peer's complete snapshot. The
// service checks the schema, document id, workspace id and version vector
// before touching state.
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

// Docs lists the documents this store announces: the workspace first, then
// every non-deleted chat document that has a live workspace row and can be
// snapshotted. A bound-only store (the host role) leaves out chats bound to
// another host: this host neither holds nor serves them (spec 5, 8.4). A chat
// document without a row is out of sync scope and is not announced; an
// unreadable chat is skipped so one damaged document cannot take the whole
// session down. The workspace leads because it carries the chat metadata a
// peer needs before it can accept a chat document.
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
