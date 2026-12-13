package localstore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"jijm/internal/doc"
)

// BotMemoryRow is one synced bot memory record as the host reads it.
type BotMemoryRow struct {
	Data    json.RawMessage
	Deleted bool
	Stamp   doc.Stamp
}

// BotMemoryRows returns a detached copy of every synced memory row.
func (s *Service) BotMemoryRows() map[string]BotMemoryRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]BotMemoryRow, len(s.workspace.BotMemory))
	for id, record := range s.workspace.BotMemory {
		if record == nil {
			continue
		}
		row := BotMemoryRow{Deleted: record.Deleted, Stamp: record.Stamp}
		if len(record.Data) > 0 {
			row.Data = append(json.RawMessage(nil), record.Data...)
		}
		out[id] = row
	}
	return out
}

// BotMemoryPut writes one memory row to the synced workspace document.
func (s *Service) BotMemoryPut(id string, data []byte, deleted bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("app: bot memory row has an empty id")
	}
	change := doc.BotMemoryChange{ID: id, Deleted: deleted}
	if len(data) > 0 {
		change.Data = append(json.RawMessage(nil), data...)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	err := s.appendWorkspaceOpLocked("bot.memory", change)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if ferr := s.Flush(context.Background()); ferr != nil {
		return ferr
	}
	s.docChanged("workspace")
	return nil
}
