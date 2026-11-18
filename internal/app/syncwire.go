package app

import (
	"encoding/json"
	"fmt"
	"sort"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// localSyncStore adapts the desktop local document service to the sync
// engine's Store. It is deliberately thin: the service owns the documents,
// the op logs and every protocol-relevant check; this type only forwards.
//
// boundOnly narrows the store to this host's sync scope (spec 5, 8.4): the
// workspace plus chats whose workspace row names this device or no host. A
// client-role engine passes false and sees every chat the workspace carries.
type localSyncStore struct {
	svc         *localDocsService
	boundOnly   bool
	docFilter   func(meta *doc.ChatMeta) bool
	beforeApply func()
	afterApply  func()
}

func newLocalSyncStore(svc *localDocsService, boundOnly bool) *localSyncStore {
	s := &localSyncStore{svc: svc, boundOnly: boundOnly}
	if boundOnly {
		s.docFilter = func(meta *doc.ChatMeta) bool {
			return meta.HostID == "" || meta.HostID == s.svc.deviceID
		}
	}
	return s
}

// newClientSyncStore adapts the local document service to the sync engine when
// this desktop is the client of one remote host. Docs announces the workspace
// and only the live chats whose workspace row binds them to hostID, while
// Apply and ImportSnapshot remain unfiltered and bracket writes with
// mgr.beginApply/endApply when mgr is present.
func newClientSyncStore(svc *localDocsService, mgr *remoteHostManager, hostID string) *localSyncStore {
	s := &localSyncStore{
		svc: svc,
		docFilter: func(meta *doc.ChatMeta) bool {
			return meta.HostID != "" && meta.HostID == hostID
		},
	}
	if mgr != nil {
		s.beforeApply = mgr.beginApply
		s.afterApply = mgr.endApply
	}
	return s
}

var (
	_ localsync.Store            = (*localSyncStore)(nil)
	_ localsync.DocLister        = (*localSyncStore)(nil)
	_ localsync.SnapshotImporter = (*localSyncStore)(nil)
)

// outOfScopeChat reports whether docID names a live chat bound to another
// host while this store serves only bound chats. An absent or tombstoned row
// is left to the service, which reports the typed unknown/deleted error the
// engine already handles.
func (s *localSyncStore) outOfScopeChat(docID string) bool {
	if !s.boundOnly {
		return false
	}
	chatID, ok := syncChatID(docID)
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

// Snapshot returns the complete materialized document and its version vector.
func (s *localSyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	if s.outOfScopeChat(docID) {
		return nil, nil, syncUnboundChatError(docID)
	}
	return s.svc.SyncSnapshot(docID)
}

// OpsSince returns the ops a peer at vv has not seen. complete is false when
// compaction has dropped an op the peer still needs, so a snapshot is
// required instead.
func (s *localSyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	if s.outOfScopeChat(docID) {
		return nil, false, syncUnboundChatError(docID)
	}
	return s.svc.SyncOpsSince(docID, vv)
}

// Apply applies remote ops idempotently.
func (s *localSyncStore) Apply(docID string, ops []doc.Op) error {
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
func (s *localSyncStore) ImportSnapshot(docID string, data json.RawMessage) error {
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

// Docs lists the documents this store announces: the workspace first, then
// every non-deleted chat document that has a live workspace row and can be
// snapshotted. A bound-only store (the host role) leaves out chats bound to
// another host: this host neither holds nor serves them (spec 5, 8.4). A chat
// document without a row is out of sync scope and is not announced; an
// unreadable chat is skipped so one damaged document cannot take the whole
// session down. The workspace leads because it carries the chat metadata a
// peer needs before it can accept a chat document.
func (s *localSyncStore) Docs() ([]string, error) {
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
		if s.docFilter != nil {
			if !s.docFilter(meta) {
				continue
			}
		} else if s.boundOnly && meta.HostID != "" && meta.HostID != s.svc.deviceID {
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
