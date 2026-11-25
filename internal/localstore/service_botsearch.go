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
	if len(ids) == 0 {
		return nil, nil
	}
	sort.Strings(ids)
	var rows []core.BotHistoryRow
	for _, id := range ids {
		chat, err := s.chatDocLocked(id)
		if err != nil {
			continue
		}
		rows = append(rows, core.BotHistoryRowsFromDoc(id, chat)...)
	}
	return rows, nil
}
