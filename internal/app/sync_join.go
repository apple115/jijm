package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// localDocsJoinFile records the workspace id this host adopted when it joined
// another device's workspace. A host whose current id equals the record has
// already joined: a later hello for a different workspace is refused even
// while the document still has no project or chat rows, because a workspace
// id is created once and v1 never merges workspaces (spec 7.2).
const localDocsJoinFile = "workspace.join"

var (
	// errWorkspaceNotEmpty refuses a join into a workspace that already has
	// project or chat rows. A tombstone is history too: v1 does not merge.
	errWorkspaceNotEmpty = errors.New("app: workspace already has projects or chats; v1 does not merge workspaces")
	// errWorkspaceJoined refuses a second join after this host adopted a
	// workspace id. The adopted id is the host's identity, not a pairing hint.
	errWorkspaceJoined = errors.New("app: host already joined a workspace; v1 does not merge workspaces")
)

// CanAdoptWorkspace reports whether this service may replace its workspace id
// with peerID. Only an empty workspace can join: any project or chat row,
// including a tombstone, is history v1 cannot merge. A host that already
// joined a workspace refuses, and the peer id must be 16 lowercase hex.
func (s *localDocsService) CanAdoptWorkspace(peerID string) (bool, error) {
	if !isLocalHexID(peerID) {
		return false, fmt.Errorf("app: peer workspace id %q is not 16 lowercase hex", peerID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, errLocalDocsClosed
	}
	if peerID == s.workspace.WorkspaceID {
		// The peer names this workspace: there is nothing to adopt.
		return true, nil
	}
	if s.joinedWorkspace {
		return false, nil
	}
	return s.workspaceEmptyLocked(), nil
}

// AdoptWorkspace rewrites the workspace document id to peerID and persists
// it. The local host row and every local op stay in place: only the document
// envelope identity changes, never the CRDT state. The empty and joined
// checks run under the same lock as the write, and a failed snapshot write
// restores the old id, so a failure leaves the workspace untouched.
func (s *localDocsService) AdoptWorkspace(peerID string) error {
	if !isLocalHexID(peerID) {
		return fmt.Errorf("app: peer workspace id %q is not 16 lowercase hex", peerID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errLocalDocsClosed
	}
	if peerID == s.workspace.WorkspaceID {
		return nil
	}
	if s.joinedWorkspace {
		return errWorkspaceJoined
	}
	if !s.workspaceEmptyLocked() {
		return errWorkspaceNotEmpty
	}
	// The marker goes first: a crash between the two writes leaves the old
	// snapshot id beside a marker naming the new one, which loadJoinedWorkspace
	// treats as "not joined" so the join can be retried.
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

// workspaceEmptyLocked is the join precondition: no project and no chat rows
// at all. A tombstone is history, so a deleted row still makes the host
// non-empty (spec 7.2; v1 has no workspace merge).
func (s *localDocsService) workspaceEmptyLocked() bool {
	return len(s.workspace.Projects) == 0 && len(s.workspace.Chats) == 0
}

func (s *localDocsService) joinMarkerPath() string {
	return filepath.Join(s.dir, localDocsJoinFile)
}

// loadJoinedWorkspace records whether the on-disk join marker names the
// current workspace id. A marker left by a crash before the snapshot write
// names the old id and is ignored, so an interrupted join stays retryable.
func (s *localDocsService) loadJoinedWorkspace() error {
	path := s.joinMarkerPath()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("app: read workspace join marker: %w", err)
	}
	id := strings.TrimSpace(string(raw))
	if !isLocalHexID(id) {
		return fmt.Errorf("app: workspace join marker %s does not hold 16 lowercase hex", path)
	}
	s.joinedWorkspace = id == s.workspace.WorkspaceID
	return nil
}
