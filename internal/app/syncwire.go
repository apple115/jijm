package app

import (
	"encoding/json"
	"sort"

	"jijm/internal/doc"
	"jijm/internal/localsync"
)

// localSyncStore adapts the desktop local document service to the sync
// engine's Store. It is deliberately thin: the service owns the documents,
// the op logs and every protocol-relevant check; this type only forwards.
type localSyncStore struct {
	svc *localDocsService
}

func newLocalSyncStore(svc *localDocsService) *localSyncStore {
	return &localSyncStore{svc: svc}
}

var (
	_ localsync.Store            = (*localSyncStore)(nil)
	_ localsync.DocLister        = (*localSyncStore)(nil)
	_ localsync.SnapshotImporter = (*localSyncStore)(nil)
)

// Snapshot returns the complete materialized document and its version vector.
func (s *localSyncStore) Snapshot(docID string) (json.RawMessage, doc.VV, error) {
	return s.svc.SyncSnapshot(docID)
}

// OpsSince returns the ops a peer at vv has not seen. complete is false when
// compaction has dropped an op the peer still needs, so a snapshot is
// required instead.
func (s *localSyncStore) OpsSince(docID string, vv doc.VV) ([]doc.Op, bool, error) {
	return s.svc.SyncOpsSince(docID, vv)
}

// Apply applies remote ops idempotently.
func (s *localSyncStore) Apply(docID string, ops []doc.Op) error {
	return s.svc.SyncApply(docID, ops)
}

// ImportSnapshot replaces a document with a peer's complete snapshot. The
// service checks the schema, document id, workspace id and version vector
// before touching state.
func (s *localSyncStore) ImportSnapshot(docID string, data json.RawMessage) error {
	return s.svc.SyncImportSnapshot(docID, data)
}

// Docs lists the documents this store announces: the workspace first, then
// every non-deleted chat document that has a live workspace row and can be
// snapshotted. A chat document without a row is out of sync scope and is not
// announced; an unreadable chat is skipped so one damaged document cannot take
// the whole session down. The workspace leads because it carries the chat
// metadata a peer needs before it can accept a chat document.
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
