package localstore

import (
	"errors"
	"fmt"
	"jijm/internal/model"
	"os"
	"path/filepath"
	"strings"
)

const localDocsJoinFile = "workspace.join"

var (
	ErrWorkspaceNotEmpty = model.ErrWorkspaceNotEmpty

	ErrWorkspaceJoined = model.ErrWorkspaceJoined
)

func (s *Service) CanAdoptWorkspace(peerID string) (bool, error) {
	if !IsLocalHexID(peerID) {
		return false, fmt.Errorf("app: peer workspace id %q is not 16 lowercase hex", peerID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrClosed
	}
	if peerID == s.workspace.WorkspaceID {

		return true, nil
	}
	if s.joinedWorkspace {
		return false, nil
	}
	return s.workspaceEmptyLocked(), nil
}

func (s *Service) AdoptWorkspace(peerID string) error {
	if !IsLocalHexID(peerID) {
		return fmt.Errorf("app: peer workspace id %q is not 16 lowercase hex", peerID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if peerID == s.workspace.WorkspaceID {
		return nil
	}
	if s.joinedWorkspace {
		return ErrWorkspaceJoined
	}
	if !s.workspaceEmptyLocked() {
		return ErrWorkspaceNotEmpty
	}

	if err := writeLocalFileAtomic(s.joinMarkerPath(), []byte(peerID)); err != nil {
		return fmt.Errorf("app: write workspace join marker: %w", err)
	}
	previous := s.workspace.WorkspaceID
	s.workspace.WorkspaceID = peerID
	if err := s.store.SaveWorkspace(s.workspace); err != nil {
		s.workspace.WorkspaceID = previous
		_ = os.Remove(s.joinMarkerPath())
		return fmt.Errorf("app: persist adopted workspace id: %w", err)
	}
	s.joinedWorkspace = true
	return nil
}

func (s *Service) workspaceEmptyLocked() bool {
	return len(s.workspace.Projects) == 0 && len(s.workspace.Chats) == 0
}

func (s *Service) joinMarkerPath() string {
	return filepath.Join(s.dir, localDocsJoinFile)
}

func (s *Service) loadJoinedWorkspace() error {
	path := s.joinMarkerPath()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app: read workspace join marker: %w", err)
	}
	id := strings.TrimSpace(string(raw))
	if !IsLocalHexID(id) {
		return fmt.Errorf("app: workspace join marker %s does not hold 16 lowercase hex", path)
	}
	s.joinedWorkspace = id == s.workspace.WorkspaceID
	return nil
}
