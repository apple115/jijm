package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"jijm/internal/doc"
)

func (s *Service) BotMemoryRows() map[string]doc.BotMemoryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make(map[string]doc.BotMemoryRecord, len(s.workspace.BotMemory))
	for id, row := range s.workspace.BotMemory {
		if row != nil {
			copy := *row
			copy.Data = append(json.RawMessage(nil), row.Data...)
			rows[id] = copy
		}
	}
	return rows
}

func (s *Service) CompareAndSetBotMemory(id string, data []byte, deleted bool, expected doc.Stamp) (doc.BotMemoryRecord, error) {
	var written doc.BotMemoryRecord
	if strings.TrimSpace(id) == "" || !json.Valid(data) {
		return written, errors.New("无效的记忆记录")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return written, ErrClosed
	}
	old := s.workspace.BotMemory[id]
	if old == nil && expected != (doc.Stamp{}) || old != nil && (old.Deleted || old.Stamp != expected) {
		s.mu.Unlock()
		return written, errors.New("这条记忆已变动，请刷新后重试")
	}
	err := s.appendWorkspaceOpLocked("bot.memory", doc.BotMemoryChange{ID: id, Data: data, Deleted: deleted})
	if err == nil {
		written = *s.workspace.BotMemory[id]
		written.Data = append(json.RawMessage(nil), written.Data...)
	}
	s.mu.Unlock()
	if err != nil {
		return written, err
	}
	if err = s.Flush(context.Background()); err != nil {
		return written, err
	}
	s.docChanged("workspace")
	return written, nil
}
