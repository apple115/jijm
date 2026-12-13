package hostcore

import (
	"encoding/json"
	"errors"

	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/memory"
)

// OpenSyncedMemory returns this host's memory store after materializing every
// newer synced row into its files, with all local writes mirrored back to the
// workspace document.
func OpenSyncedMemory(docs *localstore.Service, root string, seen map[string]doc.Stamp) (*memory.Store, error) {
	store, err := memory.Open(root)
	if err != nil {
		return nil, err
	}
	if err := syncRows(docs, store, seen); err != nil {
		return nil, err
	}
	store.SetSink(func(id string, data []byte, deleted bool) {
		_ = docs.BotMemoryPut(id, data, deleted)
	})
	return store, nil
}

func syncRows(docs *localstore.Service, store *memory.Store, seen map[string]doc.Stamp) error {
	for id, row := range docs.BotMemoryRows() {
		if stamp, ok := seen[id]; ok && !row.Stamp.After(stamp) {
			continue
		}
		if err := store.ApplyRow(id, row.Data, row.Deleted); err != nil &&
			!errors.Is(err, memory.ErrTombstoned) {
			return err
		}
		seen[id] = row.Stamp
	}
	return nil
}

// SeedBotMemory copies existing memory files into the synced document once, so
// a bot's learned preferences follow it to the other hosts. A bot preference
// found under a project moves to that bot's home; project entries keep their
// real project.
func SeedBotMemory(docs *localstore.Service, root string) (int, error) {
	store, err := memory.Open(root)
	if err != nil {
		return 0, err
	}
	homes := make(map[string]string)
	for _, project := range docs.ProjectList() {
		if !project.BotHome {
			continue
		}
		for _, bot := range core.ProjectBots(project) {
			if key := core.NormalizeChatRef(bot.Key()); key != "" {
				homes[key] = project.ID
			}
		}
	}
	entries, err := store.ListEntries("", "", "")
	if err != nil {
		return 0, err
	}
	rows := docs.BotMemoryRows()
	seeded := 0
	for _, entry := range entries {
		if entry.Scope == memory.ScopeGlobal {
			continue
		}
		if _, ok := rows[entry.ID]; ok {
			continue
		}
		rowEntry := entry
		if entry.Scope == memory.ScopeBot {
			if home := homes[core.NormalizeChatRef(entry.BotID)]; home != "" {
				rowEntry.ProjectID = home
			}
		}
		data, err := json.Marshal(memory.Row{
			Type: "entry", Scope: rowEntry.Scope, ProjectID: rowEntry.ProjectID,
			BotID: rowEntry.BotID, Entry: &rowEntry,
		})
		if err != nil {
			return seeded, err
		}
		if err := docs.BotMemoryPut(entry.ID, data, false); err != nil {
			return seeded, err
		}
		seeded++
	}
	return seeded, nil
}
