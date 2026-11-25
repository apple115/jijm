package localstore

import "jijm/internal/core"

// lostBotNameRepair restores the bot names a lossy snapshot import dropped on
// 2026-11-19 (see Workspace.OverlayLocalState). The import left the default
// record the 18:16 startup wrote, so each entry matches on the exact default
// signature: the primary bot is still named "Bot" and carries the creation
// second every default written by that startup shared. Any other name or
// creation time means the person (or a later write) already owns the record,
// and the repair leaves it alone. Removing this file after the repair has run
// on every replica is safe.
var lostBotNameRepair = []struct {
	ProjectID string
	Name      string
}{
	{ProjectID: "1862dd32", Name: "jijm迭代"},
	{ProjectID: "6af8fec1", Name: "努力工作"},
	{ProjectID: "dc723f0d", Name: "juzi大师"},
}

// LostBotDefaultCreated is the second the reset records were created at. The
// defaults were written in one batch, so all of them share it.
const LostBotDefaultCreated = int64(1795083363)

// repairLostBotNames rewrites the recorded names through UpdateProjectBot,
// the same call the person's rename uses, so each repair is an ordinary
// replicated project.upsert. A record that no longer matches the default
// signature is skipped, which makes a second run a no-op.
func (s *Service) RepairLostBotNames() (int, error) {
	repaired := 0
	for _, entry := range lostBotNameRepair {
		bot, ok, err := s.ProjectBot(entry.ProjectID)
		if err != nil {
			return repaired, err
		}
		if !ok || bot.Name != core.BotDefaultName || bot.Created != LostBotDefaultCreated {
			continue
		}
		bot.Name = entry.Name
		if _, err := s.UpdateProjectBot(bot); err != nil {
			return repaired, err
		}
		repaired++
	}
	return repaired, nil
}
