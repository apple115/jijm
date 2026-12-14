package hostcore

import (
	"encoding/json"
	"fmt"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/memory"
)

func OpenSyncedMemory(docs *localstore.Service, root string) (*memory.Store, error) {
	rows := docs.BotMemoryRows()
	store, err := memory.OpenWorkspace(root, func(id string, data []byte, deleted bool) error {
		written, err := docs.CompareAndSetBotMemory(id, data, deleted, rows[id].Stamp)
		if err == nil {
			rows[id] = written
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	for id, row := range rows {
		if err := store.ApplyRow(id, row.Data, row.Deleted); err != nil {
			return nil, fmt.Errorf("bot memory %q: %w", id, err)
		}
	}
	return store, nil
}

func SeedBotMemory(docs *localstore.Service, root string) (int, error) {
	store, err := memory.Open(root)
	if err != nil {
		return 0, err
	}
	projects := docs.ProjectList()
	homes := make(map[string]core.Project)
	byKey := make(map[string]string)
	for _, p := range projects {
		if !p.BotHome {
			continue
		}
		homes[p.ID] = p
		for _, bot := range core.ProjectBots(p) {
			key := core.NormalizeChatRef(bot.Key())
			if _, exists := byKey[key]; exists {
				byKey[key] = ""
			} else {
				byKey[key] = p.ID
			}
		}
	}
	resolve := func(projectID, botID string) string {
		key := core.NormalizeChatRef(botID)
		for _, candidate := range []string{projectID, botHomeIDFor(projectID, key), byKey[key]} {
			if _, ok := core.FindBot(homes[candidate], key); ok {
				return candidate
			}
		}
		return projectID
	}
	entries, err := store.ListEntries("", "", "")
	if err != nil {
		return 0, err
	}
	goals, err := store.AllGoals()
	if err != nil {
		return 0, err
	}
	tombs, err := store.Tombstones()
	if err != nil {
		return 0, err
	}
	rows := docs.BotMemoryRows()
	seeded := 0
	put := func(id string, row memory.Row) error {
		if _, exists := rows[id]; exists {
			return nil
		}
		data, err := json.Marshal(row)
		if err != nil {
			return err
		}
		written, err := docs.CompareAndSetBotMemory(id, data, row.Tombstone != nil, rows[id].Stamp)
		if err != nil {
			return err
		}
		rows[id] = written
		seeded++
		return nil
	}
	for _, t := range tombs {
		if t.Scope == memory.ScopeGlobal || t.ProjectID == "" {
			continue
		}
		if t.Scope == memory.ScopeBot {
			if t.BotID == "" {
				t.BotID = t.ProjectID
			}
			t.ProjectID = resolve(t.ProjectID, t.BotID)
		}
		if err := put(t.ID, memory.Row{Tombstone: &t}); err != nil {
			return seeded, err
		}
	}
	for _, e := range entries {
		if e.Scope == memory.ScopeGlobal {
			continue
		}
		if e.Scope == memory.ScopeBot {
			e.ProjectID = resolve(e.ProjectID, e.BotID)
		}
		if err := e.Validate(); err != nil {
			return seeded, err
		}
		if err := put(e.ID, memory.Row{Type: "entry", Scope: e.Scope, ProjectID: e.ProjectID, BotID: e.BotID, Entry: &e}); err != nil {
			return seeded, err
		}
	}
	for _, g := range goals {
		if err := g.Validate(); err != nil {
			return seeded, err
		}
		if err := put(g.ID, memory.Row{Type: "goal", Scope: memory.ScopeProject, ProjectID: g.ProjectID, BotID: g.BotID, Goal: &g}); err != nil {
			return seeded, err
		}
	}
	return seeded, nil
}
