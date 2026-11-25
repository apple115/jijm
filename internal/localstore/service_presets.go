package localstore

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"

	"jijm/internal/core"
)

func newTerminalPresetID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "tp-" + hex.EncodeToString(b[:])
}

type localTerminalPresetUpsert struct {
	ID           string            `json:"id"`
	Name         *string           `json:"name,omitempty"`
	Command      *string           `json:"command,omitempty"`
	HostCommands map[string]string `json:"host_commands"`
	CreatedAt    *int64            `json:"created_at,omitempty"`
}

type localTerminalPresetDelete struct {
	ID string `json:"id"`
}

// TerminalPresets returns every non-deleted preset in the workspace document,
// ordered by creation time then name.
func (s *Service) TerminalPresets() []core.TerminalPreset {
	if s == nil {
		return nil
	}
	if s.wsView != nil {
		rows := s.wsView.TerminalPresets()
		out := make([]core.TerminalPreset, len(rows))
		for i, row := range rows {
			out[i] = core.TerminalPreset{
				ID:           row.ID,
				Name:         row.Name,
				Command:      row.Command,
				HostCommands: row.HostCommands,
				CreatedAt:    row.CreatedAt,
			}
		}
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workspace == nil {
		return nil
	}
	out := make([]core.TerminalPreset, 0, len(s.workspace.TerminalPresets))
	for id, row := range s.workspace.TerminalPresets {
		if row == nil || row.Deleted {
			continue
		}
		var hcMap map[string]string
		if len(row.HostCommands) > 0 {
			hcMap = make(map[string]string, len(row.HostCommands))
			for k, v := range row.HostCommands {
				hcMap[k] = v
			}
		}
		out = append(out, core.TerminalPreset{
			ID:           id,
			Name:         row.Name,
			Command:      row.Command,
			HostCommands: hcMap,
			CreatedAt:    row.CreatedAt,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// UpsertTerminalPreset writes a terminal_preset.upsert op into doc.Workspace.
func (s *Service) UpsertTerminalPreset(p core.TerminalPreset) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		p.ID = newTerminalPresetID()
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Command = strings.TrimSpace(p.Command)
	if p.Name == "" || p.Command == "" {
		return errors.New("app: terminal preset requires name and command")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	name := p.Name
	cmd := p.Command
	hcMap := make(map[string]string, len(p.HostCommands))
	for k, v := range p.HostCommands {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			hcMap[k] = v
		}
	}
	payload := localTerminalPresetUpsert{
		ID:           p.ID,
		Name:         &name,
		Command:      &cmd,
		HostCommands: hcMap,
	}
	if existing := s.workspace.TerminalPresets[p.ID]; existing == nil || existing.CreatedAt == 0 {
		now := p.CreatedAt
		if now == 0 {
			now = time.Now().UnixMilli()
		}
		payload.CreatedAt = &now
	}
	err := s.appendWorkspaceOpLocked("terminal_preset.upsert", payload)
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}

// DeleteTerminalPreset writes a terminal_preset.delete tombstone for id.
func (s *Service) DeleteTerminalPreset(id string) error {
	if s == nil {
		return errors.New("app: local docs unavailable")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("app: terminal preset id is empty")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrClosed
	}
	err := s.appendWorkspaceOpLocked("terminal_preset.delete", localTerminalPresetDelete{ID: id})
	s.mu.Unlock()
	if err == nil {
		s.docChanged("workspace")
	}
	return err
}
