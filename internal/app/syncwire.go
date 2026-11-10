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

// Docs lists the documents this store announces: the workspace plus every
// non-deleted chat document. Chats come from the workspace projection and
// from documents already loaded on disk, so a chat written just before a
// crash can still sync before its workspace row arrives. Tombstoned chats are
// never announced. The result is sorted.
func (s *localSyncStore) Docs() ([]string, error) {
	s.svc.mu.Lock()
	defer s.svc.mu.Unlock()
	if s.svc.closed {
		return nil, errLocalDocsClosed
	}
	ids := make(map[string]struct{}, len(s.svc.chats)+1)
	ids[syncWorkspaceDoc] = struct{}{}
	for id, meta := range s.svc.workspace.Chats {
		if meta == nil || meta.Deleted {
			continue
		}
		ids["chat-"+id] = struct{}{}
	}
	for id := range s.svc.chats {
		if meta := s.svc.workspace.Chats[id]; meta != nil && meta.Deleted {
			continue
		}
		ids["chat-"+id] = struct{}{}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}
