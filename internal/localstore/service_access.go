package localstore

import (
	"sort"
	"strings"

	"jijm/internal/doc"
)

const (
	DeviceFile                  = localDocsDeviceFile
	MaxLoadedChatDocs           = maxLoadedChatDocs
	HostBindingRepairMarkerFile = localHostBindingRepairMarker
)

type (
	HostUpsert              = localHostUpsert
	ChatItemAdd             = chatItemAdd
	ChatTextChunk           = chatTextChunk
	HostBindingRepairMarker = hostBindingRepairMarker
)

func SelectSyncOps(logOps []doc.Op, localVV, peerVV doc.VV) ([]doc.Op, bool) {
	return selectSyncOps(logOps, localVV, peerVV)
}

func (s *Service) WorkspaceDoc() *doc.Workspace {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil {
		return nil
	}
	return s.workspace.CloneSnapshot()
}

func (s *Service) Store() *doc.Store {
	return s.store
}

func (s *Service) AppendWorkspaceOp(typ string, payload any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.appendWorkspaceOpLocked(typ, payload)
}

func (s *Service) LoadedChatIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]string, 0, len(s.chats))
	for id := range s.chats {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *Service) ChatDocLoaded(chatID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.chats[chatID]
	return ok
}

func (s *Service) SaveChatDoc(chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	return s.store.SaveChat(chat)
}

func (s *Service) CompactNow(docID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if docID == "workspace" {
		if err := s.store.CompactWorkspace(s.workspace); err != nil {
			return err
		}
		pending := s.workspace.PendingOps()
		s.workspaceOps = len(pending)
		s.workspaceBytes = localOpsBytes(pending)
		return nil
	}
	chatID := strings.TrimPrefix(docID, "chat-")
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return err
	}
	if err := s.store.CompactChat(chat); err != nil {
		return err
	}
	pending := chat.PendingOps()
	s.chatOps[chatID] = len(pending)
	s.chatBytes[chatID] = localOpsBytes(pending)
	return nil
}

func (s *Service) BeginBlobWrite(blobID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blobWrites == nil {
		s.blobWrites = make(map[string]int)
	}
	s.blobWrites[blobID]++
}

func (s *Service) FinishBlobWrite(blobID string) {
	s.finishBlobWrite(blobID)
}

func (s *Service) ExpireHostTouch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastHostTouchMS = 0
}

func (s *Service) MigrationMarkerPath() string {
	return s.migrationMarkerPath()
}

func (s *Service) JoinMarkerPath() string {
	return s.joinMarkerPath()
}

func (s *Service) HostBindingRepairMarkerPath() string {
	return s.hostBindingRepairMarkerPath()
}
