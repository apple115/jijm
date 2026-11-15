package app

import (
	"fmt"
	"sort"
	"strings"

	"jijm/internal/doc"
)

// This file is the document half of the host executor: it answers which user
// items a chat bound to this host still owes a turn, and claims one item
// atomically before a turn starts. The App half (chat_executor.go) drives the
// turn through the normal chat.send orchestration.

// chatExecItem is the document view of one user item the executor may run.
type chatExecItem struct {
	ItemID    string
	HLC       doc.HLC
	Author    string
	Text      string
	CreatedMS int64
	Blobs     []doc.BlobRef
	// ExecState is "" when the item was never queued, otherwise the state of
	// item.exec (queued or waiting_blob are runnable here; terminal states
	// need an item.retry first).
	ExecState string
	// Attempt is the retry attempt carried by item.exec, zero for a fresh
	// item.
	Attempt int
}

// execUserItemLocked reports whether one document item is a remote user
// message the executor may take: only the author's own user rows run here.
// A row this device authored is either history (legacy migration) or already
// delivered through the live chat.send path, so it is never a queued item.
func (s *localDocsService) execUserItemLocked(item *doc.Item) bool {
	return item != nil && item.Kind == "user" && item.Author != "" && item.Author != s.deviceID
}

// chatExecBoundLocked reports whether this device runs the chat. An empty
// host id is a legacy row created before host binding existed and belongs to
// the local host (spec 7.6/8.4).
func (s *localDocsService) chatExecBoundLocked(chatID string) bool {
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
func (s *localDocsService) chatExecRecoverableLocked(chatID string) bool {
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		return true
	}
	if meta.Deleted {
		return false
	}
	return meta.HostID == "" || meta.HostID == s.deviceID
}

// chatExecCandidates returns the user items of one bound chat that are
// waiting for a turn, ordered by (HLC, author, id). bound is false when this
// device does not own the chat, in which case nothing may be queued or run.
func (s *localDocsService) chatExecCandidates(chatID string) (items []chatExecItem, bound bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, errLocalDocsClosed
	}
	return s.chatExecCandidatesLocked(chatID)
}

// chatExecCandidatesLocked is chatExecCandidates under the service lock, so
// the startup scan can share the same runnable-item rule (design 5.3).
func (s *localDocsService) chatExecCandidatesLocked(chatID string) (items []chatExecItem, bound bool, err error) {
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
	sort.Slice(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if cmp := left.item.HLC.Compare(right.item.HLC); cmp != 0 {
			return cmp < 0
		}
		if left.item.Author != right.item.Author {
			return left.item.Author < right.item.Author
		}
		return left.id < right.id
	})
	out := make([]chatExecItem, 0, len(entries))
	for _, entry := range entries {
		item := entry.item
		state, attempt := "", 0
		if item.Exec != nil {
			state, attempt = item.Exec.State, item.Exec.Attempt
		}
		out = append(out, chatExecItem{
			ItemID:    entry.id,
			HLC:       item.HLC,
			Author:    item.Author,
			Text:      docItemText(item),
			CreatedMS: item.CreatedMS,
			Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
			ExecState: state,
			Attempt:   attempt,
		})
	}
	return out, true, nil
}

// claimChatExec re-checks the host binding, the item and its exec state, then
// writes item.exec=running under the same lock. A concurrent chat.send for
// the same item id sees running and does not start a second turn.
func (s *localDocsService) claimChatExec(chatID, itemID string, wantAttempt int) (chatExecItem, int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return chatExecItem{}, 0, false, errLocalDocsClosed
	}
	if !s.chatExecBoundLocked(chatID) {
		return chatExecItem{}, 0, false, nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return chatExecItem{}, 0, false, err
	}
	item := chat.Items[itemID]
	if !s.execUserItemLocked(item) {
		return chatExecItem{}, 0, false, nil
	}
	state, attempt := "", 0
	if item.Exec != nil {
		state, attempt = item.Exec.State, item.Exec.Attempt
	}
	switch state {
	case "", "queued", "waiting_blob":
	default:
		return chatExecItem{}, 0, false, nil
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
		return chatExecItem{}, 0, false, err
	}
	return chatExecItem{
		ItemID:    itemID,
		HLC:       item.HLC,
		Author:    item.Author,
		Text:      docItemText(item),
		CreatedMS: item.CreatedMS,
		Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
		ExecState: "running",
		Attempt:   attempt,
	}, attempt, true, nil
}

// chatExecItem re-reads one item the executor may act on. The blob timeout
// uses it to decide, at the deadline, whether the item still waits for bytes
// and which bytes it names. ok is false when the item vanished, is not a
// remote user row, or the chat is bound to another host.
func (s *localDocsService) chatExecItem(chatID, itemID string) (chatExecItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return chatExecItem{}, false, errLocalDocsClosed
	}
	if !s.chatExecBoundLocked(chatID) {
		return chatExecItem{}, false, nil
	}
	chat, err := s.chatDocLocked(chatID)
	if err != nil {
		return chatExecItem{}, false, err
	}
	item := chat.Items[itemID]
	if !s.execUserItemLocked(item) {
		return chatExecItem{}, false, nil
	}
	state, attempt := "", 0
	if item.Exec != nil {
		state, attempt = item.Exec.State, item.Exec.Attempt
	}
	return chatExecItem{
		ItemID:    itemID,
		HLC:       item.HLC,
		Author:    item.Author,
		Text:      docItemText(item),
		CreatedMS: item.CreatedMS,
		Blobs:     append([]doc.BlobRef(nil), item.Blobs...),
		ExecState: state,
		Attempt:   attempt,
	}, true, nil
}

// execChatIDs lists the chats this device runs, sorted. It is the open-time
// scan: items that arrived while the process was down are queued from here,
// not by polling the filesystem.
func (s *localDocsService) execChatIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	out := make([]string, 0, len(s.workspace.Chats))
	for id, meta := range s.workspace.Chats {
		if meta == nil || meta.Deleted {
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
func (s *localDocsService) StartupChatExecScan() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errLocalDocsClosed
	}
	chatIDs, err := localChatDocIDs(s.dir)
	if err != nil {
		return nil, err
	}
	candidates := make([]string, 0)
	var unreadable []string
	var firstErr error
	for _, chatID := range chatIDs {
		if meta := s.workspace.Chats[chatID]; meta != nil && meta.Deleted {
			continue
		}
		if !s.chatExecRecoverableLocked(chatID) {
			// Another host owns this chat's execution; this device must not
			// rewrite its running state (spec 9).
			continue
		}
		chat, err := s.chatDocLocked(chatID)
		if err != nil {
			unreadable = append(unreadable, fmt.Sprintf("%s: %v", chatID, err))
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
		items, bound, err := s.chatExecCandidatesLocked(chatID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if bound && len(items) > 0 {
			candidates = append(candidates, chatID)
		}
	}
	if len(unreadable) > 0 {
		// One damaged chat must not take down the workspace and every other
		// chat. The document stays out of s.chats, so a later access still
		// reports the error instead of starting an empty replacement.
		s.loadWarning = fmt.Errorf("app: unreadable chat documents: %s", strings.Join(unreadable, "; "))
	}
	return candidates, firstErr
}

// chatMeta returns one live chat row as the UI uses it.
func (s *localDocsService) chatMeta(chatID string) (Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.workspace.Chats[chatID]
	if meta == nil || meta.Deleted {
		return Chat{}, false
	}
	return s.chatProjectionLocked(chatID, meta), true
}

// hasBlob reports whether the local blob store holds one attachment. An
// invalid id cannot name a stored blob and is reported as absent.
func (s *localDocsService) hasBlob(blobID string) bool {
	ok, err := s.blobStored(blobID)
	return err == nil && ok
}

// putChatBlobs stores picture bytes that arrived through the live
// chat.send/chat.image path. It writes no document ops; the chat scan is
// re-triggered when bytes were stored so an item in waiting_blob can run.
func (s *localDocsService) putChatBlobs(chatID string, images []ChatImage) error {
	if len(images) == 0 {
		return nil
	}
	stored := false
	for _, image := range images {
		if len(image.Data) == 0 {
			continue
		}
		// putBlob announces new bytes to the App, which clears the picture's
		// "missing" mark so a row already drawn as a placeholder repaints.
		// Writing through the store directly left that mark in place and the
		// bubble stayed an icon until the chat was shown again.
		if _, err := s.putBlob(image.Data); err != nil {
			return err
		}
		stored = true
	}
	if stored {
		s.docChanged("chat-" + chatID)
	}
	return nil
}

// setDocumentChangeHook installs the one App callback that turns document
// writes into executor work. It is called without the service lock.
func (s *localDocsService) setDocumentChangeHook(fn func(docID string)) {
	s.mu.Lock()
	s.docChangeHook = fn
	s.mu.Unlock()
}

// docChanged invokes the installed hook outside the service lock.
func (s *localDocsService) docChanged(docID string) {
	s.mu.Lock()
	hook := s.docChangeHook
	s.mu.Unlock()
	if hook != nil {
		hook(docID)
	}
}
