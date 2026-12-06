package localstore

import (
	"jijm/internal/core"
	"sort"
	"strings"
)

// BotHistoryRows returns the searchable projection of every chat this bot owns
// in one project: its own bot chat and the work chats it opened. It reads the
// chat documents, which are the authoritative copy of the conversation, so it
// needs no second index and no transcript read.
//
// Scope rules, all deliberate:
//   - a chat bound to another bot, or a person's own chat, is never included;
//   - a row a subagent produced is left out, exactly as the transcript replay
//     dropped sidechain lines;
//   - run cards and permission cards are not conversation content;
//   - a damaged chat document is skipped instead of failing the whole search,
//     so one bad chat cannot take the tool down.
//
// The caller owns the result and may search it off the UI thread: this method
// copies everything it needs while holding the service lock and returns plain
// data.
func (s *Service) BotHistoryRows(projectID, botID string) ([]core.BotHistoryRow, error) {
	projectID = strings.TrimSpace(projectID)
	botID = strings.TrimSpace(botID)
	if projectID == "" || botID == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	ids := s.botHistoryChatIDsLocked(projectID, botID)
	if len(ids) == 0 {
		return nil, nil
	}
	return s.botHistoryRowsLocked(ids)
}

func (s *Service) BotHistoryRowsForChats(chatIDs []string) ([]core.BotHistoryRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	return s.botHistoryRowsLocked(chatIDs)
}

func (s *Service) SearchHistoryChatIDs(projectID, botID, terms string) ([]string, bool, error) {
	projectID = strings.TrimSpace(projectID)
	botID = strings.TrimSpace(botID)
	if projectID == "" || botID == "" {
		return nil, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, ErrClosed
	}
	if s.index == nil {
		return nil, false, nil
	}
	ids := s.botHistoryChatIDsLocked(projectID, botID)
	if len(ids) == 0 {
		return nil, false, nil
	}
	for _, id := range ids {
		if !s.index.HasChatItems(id) {
			return nil, false, nil
		}
	}
	hits, ok, err := s.index.SearchChatItems(terms, 200)
	if err != nil || !ok {
		return nil, false, err
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	seen := make(map[string]bool, len(hits))
	out := make([]string, 0, len(hits))
	for _, hit := range hits {
		if !allowed[hit.ChatID] || seen[hit.ChatID] {
			continue
		}
		seen[hit.ChatID] = true
		out = append(out, hit.ChatID)
	}
	return out, len(out) > 0, nil
}

func (s *Service) botHistoryChatIDsLocked(projectID, botID string) []string {
	ids := make([]string, 0, len(s.workspace.Chats))
	for id, meta := range s.workspace.Chats {
		if meta == nil || meta.Deleted {
			continue
		}
		if strings.TrimSpace(meta.ProjectID) != projectID {
			continue
		}
		if strings.TrimSpace(meta.BotID) != botID {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (s *Service) botHistoryRowsLocked(chatIDs []string) ([]core.BotHistoryRow, error) {
	var rows []core.BotHistoryRow
	for _, id := range chatIDs {
		if strings.TrimSpace(id) == "" {
			continue
		}
		chat, err := s.chatDocLocked(id)
		if err != nil {
			continue
		}
		if s.index != nil {
			s.queueChatItemCache(id, chatItemsFromDoc(chat), chat.VV)
		}
		rows = append(rows, core.BotHistoryRowsFromDoc(id, chat)...)
	}
	return rows, nil
}
