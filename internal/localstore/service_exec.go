package localstore

import (
	"fmt"
	"jijm/internal/core"
	"sort"
	"strings"

	"jijm/internal/doc"
)

// This file is the document half of the host executor: it answers which user
// items a chat bound to this host still owes a turn, and claims one item
// atomically before a turn starts. The App half (chat_executor.go) drives the
// turn through the normal chat.send orchestration.

// ChatExecItem is the document view of one user item the executor may run.
type ChatExecItem = core.ChatExecItem

// execUserItemLocked reports whether one document item is a remote user
// message the executor may take: only the author's own user rows run here.
// A row this device authored is either history (legacy migration) or already
// delivered through the live chat.send path, so it is never a queued item.
func (s *Service) execUserItemLocked(item *doc.Item) bool {
	return item != nil && item.Kind == "user" && item.Author != "" && item.Author != s.deviceID
}

// chatExecBoundLocked reports whether this device runs the chat. An empty
// host id is a legacy row created before host binding existed and belongs to
// the local host (spec 7.6/8.4).
func (s *Service) chatExecBoundLocked(chatID string) bool {
	if IsMainGroupChatID(chatID) {
		// The main group feed is a document of messages, never a chat. Its
		// user rows must not reach the executor even when the workspace row is
		// missing and the startup scan would otherwise adopt the document.
		return false
	}
	meta := s.workspace.Chats[chatID]
	if meta == nil || meta.Deleted {
		return false
	}
	return meta.HostID == "" || meta.HostID == s.deviceID
}

// chatExecRecoverableLocked reports whether startup recovery may rewrite the
// running items of one chat as interrupted. Unlike execution, recovery also
// covers a chat document that has no workspace row yet: the row is written
// after the document, so a crash in between leaves an orphan doc only this
// device could have been running.
func (s *Service) chatExecRecoverableLocked(chatID string) bool {
	if IsMainGroupChatID(chatID) {
		return false
	}
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		return true
	}
	if meta.Deleted {
		return false
	}
	return meta.HostID == "" || meta.HostID == s.deviceID
}

// ChatExecCandidates returns the user items of one bound chat that are
// waiting for a turn. bound is false when this device does not own the chat,
// in which case nothing may be queued or run. The executor orders them.
func (s *Service) ChatExecCandidates(chatID string) (items []ChatExecItem, bound bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	return s.ChatExecCandidatesLocked(chatID)
}

// ChatExecCandidatesLocked is ChatExecCandidates under the service lock, so
// the startup scan can share the same runnable-item rule (design 5.3).
func (s *Service) ChatExecCandidatesLocked(chatID string) (items []ChatExecItem, bound bool, err error) {
	if !s.chatExecBoundLocked(chatID) {
		return nil, false, nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return nil, true, err
	}
	type entry struct {
		id   string
		item *doc.Item
	}
	entries := make([]entry, 0, len(chat.Items))
	for id, item := range chat.Items {
		if !s.execUserItemLocked(item) {
			continue
		}
		state := ""
		if item.Exec != nil {
			state = item.Exec.State
		}
		switch state {
		case "", "queued", "waiting_blob":
		default:
			continue
		}
		entries = append(entries, entry{id: id, item: item})
	}
	out := make([]ChatExecItem, 0, len(entries))
	for _, entry := range entries {
		item := entry.item
		state, attempt := "", 0
		if item.Exec != nil {
			state, attempt = item.Exec.State, item.Exec.Attempt
		}
		out = append(out, ChatExecItem{
			ItemID:    entry.id,
			HLC:       item.HLC,
			Author:    item.Author,
			Text:      core.DocItemText(item),
			CreatedMS: item.CreatedMS,
			Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
			ExecState: state,
			Attempt:   attempt,
		})
	}
	return out, true, nil
}

// ClaimChatExec re-checks the host binding, the item and its exec state, then
// writes item.exec=running under the same lock. A concurrent chat.send for
// the same item id sees running and does not start a second turn.
func (s *Service) ClaimChatExec(chatID, itemID string, wantAttempt int) (ChatExecItem, int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ChatExecItem{}, 0, false, ErrClosed
	}
	if !s.chatExecBoundLocked(chatID) {
		return ChatExecItem{}, 0, false, nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return ChatExecItem{}, 0, false, err
	}
	item := chat.Items[itemID]
	if !s.execUserItemLocked(item) {
		return ChatExecItem{}, 0, false, nil
	}
	state, attempt := "", 0
	if item.Exec != nil {
		state, attempt = item.Exec.State, item.Exec.Attempt
	}
	switch state {
	case "", "queued", "waiting_blob":
	default:
		return ChatExecItem{}, 0, false, nil
	}
	if attempt <= 0 {
		attempt = 1
	}
	if wantAttempt > attempt {
		attempt = wantAttempt
	}
	if err := s.appendChatOpLocked(chatID, "item.exec", chatExecPayload{
		ItemID: itemID, State: "running", HostID: s.deviceID, Attempt: attempt,
	}); err != nil {
		return ChatExecItem{}, 0, false, err
	}
	return ChatExecItem{
		ItemID:    itemID,
		HLC:       item.HLC,
		Author:    item.Author,
		Text:      core.DocItemText(item),
		CreatedMS: item.CreatedMS,
		Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
		ExecState: "running",
		Attempt:   attempt,
	}, attempt, true, nil
}

// ChatExecItem re-reads one item the executor may act on. The blob timeout
// uses it to decide, at the deadline, whether the item still waits for bytes
// and which bytes it names. ok is false when the item vanished, is not a
// remote user row, or the chat is bound to another host.
func (s *Service) ChatExecItem(chatID, itemID string) (ChatExecItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ChatExecItem{}, false, ErrClosed
	}
	if !s.chatExecBoundLocked(chatID) {
		return ChatExecItem{}, false, nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return ChatExecItem{}, false, err
	}
	item := chat.Items[itemID]
	if !s.execUserItemLocked(item) {
		return ChatExecItem{}, false, nil
	}
	state, attempt := "", 0
	if item.Exec != nil {
		state, attempt = item.Exec.State, item.Exec.Attempt
	}
	return ChatExecItem{
		ItemID:    itemID,
		HLC:       item.HLC,
		Author:    item.Author,
		Text:      core.DocItemText(item),
		CreatedMS: item.CreatedMS,
		Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
		ExecState: state,
		Attempt:   attempt,
	}, true, nil
}

// ExecChatIDs lists the chats this device runs, sorted. It is the open-time
// scan: items that arrived while the process was down are queued from here,
// not by polling the filesystem.
func (s *Service) ExecChatIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	out := make([]string, 0, len(s.workspace.Chats))
	for id, meta := range s.workspace.Chats {
		if meta == nil || meta.Deleted || IsMainGroupChatID(id) {
			continue
		}
		if meta.HostID != "" && meta.HostID != s.deviceID {
			continue
		}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// StartupChatExecScan is the open-time walk of the chat documents: it turns
// every running item this host owns into interrupted, reports documents that
// cannot be read, and returns the chats that still have runnable items for
// the executor pump. Documents load one at a time through chatDocLocked, so
// the resident set never exceeds maxLoadedChatDocs even here (design 5.3).
func (s *Service) StartupChatExecScan() ([]string, error) {
	chatIDs, err := localChatDocIDs(s.dir)
	if err != nil {
		return nil, err
	}
	candidates := make([]string, 0)
	var unreadable []string
	var firstErr error
	for _, chatID := range chatIDs {
		if IsMainGroupChatID(chatID) {
			// A feed document has no workspace row by design; it must not be
			// recovered as an orphan chat and executed.
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, ErrClosed
		}
		if meta := s.workspace.Chats[chatID]; meta != nil && meta.Deleted {
			s.mu.Unlock()
			continue
		}
		if !s.chatExecRecoverableLocked(chatID) {
			s.mu.Unlock()
			continue
		}
		if s.chats[chatID] == nil && s.index != nil {
			if entry, ok := s.index.ValidEntry(s.store, chatID); ok {
				s.observeHLC(entry.MaxHLC)
				if !entry.HasActiveExec && !entry.HasRunningExec {
					s.mu.Unlock()
					continue
				}
			}
		}
		chat, err := s.chatDocLocked(chatID)
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", chatID, err))
			s.mu.Unlock()
			continue
		}
		for itemID, item := range chat.Items {
			if item.Exec == nil || item.Exec.State != "running" {
				continue
			}
			err := s.appendChatOpLocked(chatID, "item.exec", chatExecPayload{
				ItemID: itemID, State: "interrupted", HostID: s.deviceID,
				Attempt: item.Exec.Attempt,
			})
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		items, bound, err := s.ChatExecCandidatesLocked(chatID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			s.mu.Unlock()
			continue
		}
		if bound && len(items) > 0 {
			candidates = append(candidates, chatID)
		}
		s.mu.Unlock()
	}
	if len(unreadable) > 0 {
		// One damaged chat must not take down the workspace and every other
		// chat. The document stays out of s.chats, so a later access still
		// reports the error instead of starting an empty replacement.
		s.mu.Lock()
		if !s.closed {
			s.loadWarning = fmt.Errorf("app: unreadable chat documents: %s", strings.Join(unreadable, "; "))
		}
		s.mu.Unlock()
	}
	return candidates, firstErr
}

// ChatMeta returns one live chat row as the UI uses it.
func (s *Service) ChatMeta(chatID string) (core.Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.workspace.Chats[chatID]
	if meta == nil || meta.Deleted {
		return core.Chat{}, false
	}
	return s.chatProjectionLocked(chatID, meta), true
}

// HasBlob reports whether the local blob store holds one attachment. An
// invalid id cannot name a stored blob and is reported as absent.
func (s *Service) HasBlob(blobID string) bool {
	ok, err := s.BlobStored(blobID)
	return err == nil && ok
}

// PutChatBlobs stores picture bytes that arrived through the live
// chat.send/chat.image path. It writes no document ops; the chat scan is
// re-triggered when bytes were stored so an item in waiting_blob can run.
func (s *Service) PutChatBlobs(chatID string, images []core.ChatImage) error {
	if len(images) == 0 {
		return nil
	}
	stored := false
	for _, image := range images {
		if len(image.Data) == 0 {
			continue
		}
		// PutBlob announces new bytes to the App, which clears the picture's
		// "missing" mark so a row already drawn as a placeholder repaints.
		// Writing through the store directly left that mark in place and the
		// bubble stayed an icon until the chat was shown again.
		if _, err := s.PutBlob(image.Data); err != nil {
			return err
		}
		stored = true
	}
	if stored {
		s.docChanged("chat-" + chatID)
	}
	return nil
}

// SetDocumentChangeHook installs the one App callback that turns document
// writes into executor work. It is called without the service lock.
func (s *Service) SetDocumentChangeHook(fn func(docID string)) {
	s.mu.Lock()
	s.docChangeHook = fn
	s.mu.Unlock()
}

// docChanged invokes the installed hook outside the service lock.
func (s *Service) docChanged(docID string) {
	s.mu.Lock()
	hook := s.docChangeHook
	s.mu.Unlock()
	if hook != nil {
		hook(docID)
	}
}
