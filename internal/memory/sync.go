package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Row is one memory write as it travels through the workspace document. Entry
// and Goal are nil on a deletion, where Scope and the ids locate the record.
type Row struct {
	Type      string `json:"type"`
	Scope     Scope  `json:"scope,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	BotID     string `json:"bot_id,omitempty"`
	Entry     *Entry `json:"entry,omitempty"`
	Goal      *Goal  `json:"goal,omitempty"`
}

// Sink receives every local memory write. data is the Row JSON; deleted marks
// a tombstone.
type Sink func(id string, data []byte, deleted bool)

// SetSink installs the sync sink. A nil sink turns mirroring off.
func (s *Store) SetSink(sink Sink) { s.sink = sink }

func (s *Store) emitRow(id string, row Row, deleted bool) {
	if s.sink == nil || strings.TrimSpace(id) == "" {
		return
	}
	data, err := json.Marshal(row)
	if err != nil {
		return
	}
	s.sink(id, data, deleted)
}

// ApplyRow materializes one row from the workspace document without mirroring
// it back. It is idempotent: a live row rewrites the same file, and a deletion
// writes the same tombstone.
func (s *Store) ApplyRow(id string, data []byte, deleted bool) error {
	id = strings.TrimSpace(id)
	if err := validateID("id", id); err != nil {
		return err
	}
	var row Row
	if len(data) > 0 {
		if err := json.Unmarshal(data, &row); err != nil {
			return fmt.Errorf("memory: decode synced row %s: %w", id, err)
		}
	}
	if deleted {
		switch row.Type {
		case "goal":
			err := s.deleteGoalQuiet(row.ProjectID, row.BotID, id, false)
			if err == nil || !errors.Is(err, ErrNotFound) {
				return err
			}
			return s.writeTombstone(Tombstone{
				ID: id, Scope: ScopeProject, ProjectID: row.ProjectID, BotID: row.BotID,
				Kind: KindGoal, DeletedAt: s.clock(), Reason: "synced deletion",
			})
		default:
			if row.Entry != nil {
				if _, _, err := s.findEntry(id); err == nil {
					return s.deleteEntryQuiet(id, "synced deletion", false)
				}
				return s.writeTombstone(Tombstone{
					ID: id, Scope: row.Entry.Scope, ProjectID: row.Entry.ProjectID,
					BotID: normalizeBotID(row.Entry.ProjectID, row.Entry.BotID), Kind: row.Entry.Kind,
					Source: row.Entry.Source, DeletedAt: s.clock(), Reason: "synced deletion",
				})
			}
			return s.writeTombstone(Tombstone{
				ID: id, Scope: row.Scope, ProjectID: row.ProjectID, BotID: row.BotID,
				DeletedAt: s.clock(), Reason: "synced deletion",
			})
		}
	}
	if len(data) == 0 {
		return fmt.Errorf("memory: synced row %s has no data", id)
	}
	switch row.Type {
	case "entry":
		if row.Entry == nil {
			return fmt.Errorf("memory: synced row %s has no entry", id)
		}
		e := *row.Entry
		e.ID = id
		_, err := s.writeEntry(e, false)
		return err
	case "goal":
		if row.Goal == nil {
			return fmt.Errorf("memory: synced row %s has no goal", id)
		}
		g := *row.Goal
		g.ID = id
		_, err := s.saveGoal(g, false)
		return err
	}
	return fmt.Errorf("memory: synced row %s has unknown type %q", id, row.Type)
}
