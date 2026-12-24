package localstore

import "jijm/internal/core"

var lostBotNameRepair = []struct {
	ProjectID string
	Name      string
}{
	{ProjectID: "1862dd32", Name: "jijm迭代"},
	{ProjectID: "6af8fec1", Name: "努力工作"},
	{ProjectID: "dc723f0d", Name: "juzi大师"},
}

const LostBotDefaultCreated = int64(1795083363)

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
