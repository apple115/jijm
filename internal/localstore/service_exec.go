package localstore

import (
	"fmt"
	"jijm/internal/core"
	"sort"
	"strings"

	"jijm/internal/doc"
)

type ChatExecItem = core.ChatExecItem

func (s *Service) execRunnableLocked(item *doc.Item) bool {
	if item == nil || item.Kind != "user" || item.Exec == nil {
		return false
	}
	return item.Exec.State == "queued" || item.Exec.State == "waiting_blob"
}

func (s *Service) chatExecBoundLocked(chatID string) bool {
	meta := s.workspace.Chats[chatID]
	if meta == nil || meta.Deleted {
		return false
	}
	return meta.HostID == "" || meta.HostID == s.deviceID
}

func (s *Service) chatExecRecoverableLocked(chatID string) bool {
	meta := s.workspace.Chats[chatID]
	if meta == nil {
		return true
	}
	if meta.Deleted {
		return false
	}
	return meta.HostID == "" || meta.HostID == s.deviceID
}

func (s *Service) ChatExecCandidates(chatID string) (items []ChatExecItem, bound bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	return s.ChatExecCandidatesLocked(chatID)
}

func (s *Service) ChatExecCandidatesLocked(chatID string) (items []ChatExecItem, bound bool, err error) {
	if !s.chatExecBoundLocked(chatID) {
		return nil, false, nil
	}
	if s.chats[chatID] == nil && s.index != nil {
		if entry, ok := s.index.ValidEntry(s.store, chatID); ok {
			s.observeHLC(entry.MaxHLC)
			if !entry.HasPendingExecFor() {
				return nil, true, nil
			}
		}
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
		if !s.execRunnableLocked(item) {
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
	if !s.execRunnableLocked(item) {
		return ChatExecItem{}, 0, false, nil
	}
	attempt := item.Exec.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	if wantAttempt > attempt {
		attempt = wantAttempt
	}
	if err := s.appendChatOpLocked(chatID, "item.exec", chatExecPayload{
		ItemID: itemID, State: "running", Attempt: attempt,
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
	if !s.execRunnableLocked(item) {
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

func (s *Service) ExecChatIDs() []string {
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

func (s *Service) StartupChatExecScan() ([]string, error) {
	chatIDs, err := localChatDocIDs(s.dir)
	if err != nil {
		return nil, err
	}
	candidates := make([]string, 0)
	var unreadable []string
	var firstErr error
	for _, chatID := range chatIDs {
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
				if !entry.HasRunningExec && !entry.HasPendingExecFor() {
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
				ItemID: itemID, State: "interrupted",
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

		s.mu.Lock()
		if !s.closed {
			s.loadWarning = fmt.Errorf("app: unreadable chat documents: %s", strings.Join(unreadable, "; "))
		}
		s.mu.Unlock()
	}
	return candidates, firstErr
}

func (s *Service) ChatMeta(chatID string) (core.Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := s.workspace.Chats[chatID]
	if meta == nil || meta.Deleted {
		return core.Chat{}, false
	}
	return s.chatProjectionLocked(chatID, meta), true
}

func (s *Service) HasBlob(blobID string) bool {
	ok, err := s.BlobStored(blobID)
	return err == nil && ok
}

func (s *Service) PutChatBlobs(chatID string, images []core.ChatImage) error {
	if len(images) == 0 {
		return nil
	}
	stored := false
	for _, image := range images {
		if len(image.Data) == 0 {
			continue
		}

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

func (s *Service) SetDocumentChangeHook(fn func(docID string)) {
	s.mu.Lock()
	s.docChangeHook = fn
	s.mu.Unlock()
}

func (s *Service) docChanged(docID string) {
	s.mu.Lock()
	hook := s.docChangeHook
	s.mu.Unlock()
	if hook != nil {
		hook(docID)
	}
}
