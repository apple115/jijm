package memory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type Row struct {
	Type      string     `json:"type"`
	Scope     Scope      `json:"scope,omitempty"`
	ProjectID string     `json:"project_id,omitempty"`
	BotID     string     `json:"bot_id,omitempty"`
	Entry     *Entry     `json:"entry,omitempty"`
	Goal      *Goal      `json:"goal,omitempty"`
	Tombstone *Tombstone `json:"tombstone,omitempty"`
}

type Sink func(id string, data []byte, deleted bool) error

func OpenWorkspace(root string, put Sink) (*Store, error) {
	if put == nil {
		return nil, errors.New("memory: workspace writer is required")
	}
	s, err := Open(root)
	if err != nil {
		return nil, err
	}
	s.rows = make(map[string]Row)
	s.sink = put
	return s, nil
}

func (s *Store) ApplyRow(id string, data []byte, deleted bool) error {
	if s.rows == nil {
		return errors.New("memory: missing workspace")
	}
	if err := validateID("id", id); err != nil {
		return err
	}
	var row Row
	if len(data) > 0 {
		if err := json.Unmarshal(data, &row); err != nil {
			return fmt.Errorf("memory: decode %s: %w", id, err)
		}
	}
	if deleted {
		if row.Tombstone == nil {
			row.Tombstone = &Tombstone{ID: id, Scope: row.Scope, ProjectID: row.ProjectID, BotID: row.BotID}
		}
		row.Entry, row.Goal = nil, nil
		row.Tombstone.ID = id
	} else {
		switch {
		case row.Type == "entry" && row.Entry != nil && row.Goal == nil:
			e := row.Entry
			e.ID = id
			if e.Scope == ScopeGlobal {
				return nil
			}
			e.normalize(s.clock())
			if e.Scope == ScopeGlobal {
				return errors.New("memory: workspace entry requires a bot or project")
			}
			if err := e.Validate(); err != nil {
				return err
			}
		case row.Type == "goal" && row.Goal != nil && row.Entry == nil:
			row.Goal.ID = id
			row.Goal.normalize(s.clock())
			if err := row.Goal.Validate(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("memory: invalid workspace row %q", id)
		}
		row.Tombstone = nil
	}
	s.rows[id] = row
	return nil
}

func (s *Store) persistRow(id string, row Row) error {
	previous := s.rows[id]
	if previous.Tombstone != nil {
		return ErrTombstoned
	}
	if previous.Type != "" && previous.Type != row.Type {
		return fmt.Errorf("memory: conflicting record %q", id)
	}
	data, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if err := s.sink(id, data, row.Tombstone != nil); err != nil {
		return err
	}
	s.rows[id] = row
	return nil
}

func workspaceID(prefix string) string {
	var buf [16]byte
	rand.Read(buf[:])
	return prefix + "-" + hex.EncodeToString(buf[:])
}

func (s *Store) workspaceEntries(scope Scope, projectID, botID string) ([]Entry, error) {
	var out []Entry
	if scope == "" {
		global, err := s.loadEntries(ScopeGlobal, "", "")
		if err != nil {
			return nil, err
		}
		out = global
	} else if _, err := s.entriesDir(scope, projectID, botID); err != nil {
		return nil, err
	}
	botID = entryBotID(scope, projectID, botID)
	for _, row := range s.rows {
		e := row.Entry
		if e == nil {
			continue
		}
		if scope != "" && (scope != e.Scope || e.ProjectID != projectID || (scope != ScopeProjectShared && e.BotID != botID)) {
			continue
		}
		out = append(out, *e)
	}
	return out, nil
}

func (s *Store) AllGoals() ([]Goal, error) {
	dirs, err := s.entriesDirs()
	if err != nil {
		return nil, err
	}
	var out []Goal
	for _, dir := range dirs {
		if dir.scope != ScopeProject {
			continue
		}
		goals, err := s.Goals(dir.projectID, dir.botID)
		if err != nil {
			return nil, err
		}
		out = append(out, goals...)
	}
	return out, nil
}

func (s *Store) workspaceGoals(projectID, botID string) []Goal {
	var out []Goal
	for _, row := range s.rows {
		if g := row.Goal; g != nil && g.ProjectID == projectID && g.BotID == botID {
			out = append(out, *g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created.Equal(out[j].Created) {
			return strings.Compare(out[i].ID, out[j].ID) < 0
		}
		return out[i].Created.Before(out[j].Created)
	})
	return out
}
