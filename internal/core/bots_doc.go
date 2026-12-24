package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const ProjectBotsMax = 16

var (
	ErrProjectBotMissing = errors.New("app: project has no bot record")

	ErrBotProjectMissing = errors.New("app: bot project is missing from the projects document")
)

type projectBotStore interface {
	ProjectBot(projectID string) (Bot, bool, error)
	EnsureProjectBot(projectID string, now time.Time) (Bot, bool, error)
	UpdateProjectBot(bot Bot) (Bot, error)
}

type projectBotsStore interface {
	ProjectBots(projectID string) ([]Bot, error)
}

func LoadBot(ctx context.Context, docs DocStore, projectID string) (Bot, bool, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return Bot{}, false, errors.New("bot project id is empty")
	}
	if bs, ok := docs.(projectBotStore); ok {
		if err := ctx.Err(); err != nil {
			return Bot{}, false, err
		}
		return bs.ProjectBot(projectID)
	}
	bots, err := ListBots(ctx, docs, projectID)
	if err != nil {
		return Bot{}, false, err
	}
	for _, bot := range bots {
		if bot.Key() == projectID {
			return bot, true, nil
		}
	}
	return Bot{}, false, nil
}

func ListBots(ctx context.Context, docs DocStore, projectID string) ([]Bot, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil, errors.New("bot project id is empty")
	}
	if bs, ok := docs.(projectBotsStore); ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return bs.ProjectBots(projectID)
	}
	projects, _, err := LoadProjects(ctx, docs)
	if err != nil {
		return nil, err
	}
	for _, p := range projects {
		if p.ID != projectID {
			continue
		}
		return ProjectBots(p), nil
	}
	return nil, nil
}

func BotByKey(ctx context.Context, docs DocStore, projectID, key string) (Bot, bool, error) {
	bots, err := ListBots(ctx, docs, projectID)
	if err != nil {
		return Bot{}, false, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Bot{}, false, nil
	}
	for _, bot := range bots {
		if bot.Key() == key {
			return bot, true, nil
		}
	}
	return Bot{}, false, nil
}

func EnsureProjectBot(ctx context.Context, docs DocStore, projectID string, now time.Time) (bot Bot, created bool, err error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return Bot{}, false, errors.New("bot project id is empty")
	}
	if bs, ok := docs.(projectBotStore); ok {
		if err := ctx.Err(); err != nil {
			return Bot{}, false, err
		}
		return bs.EnsureProjectBot(projectID, now)
	}
	projects, version, err := LoadProjects(ctx, docs)
	if err != nil {
		return Bot{}, false, err
	}
	for i := range projects {
		if projects[i].ID != projectID {
			continue
		}
		for _, existing := range ProjectBots(projects[i]) {
			if existing.Key() == projectID {

				return existing, false, nil
			}
		}
		bot = DefaultBot(projectID, now)
		if err := bot.Validate(); err != nil {
			return Bot{}, false, err
		}
		bots := append([]Bot{bot.Clone()}, ProjectBots(projects[i])...)
		projects[i].Bots = bots
		projects[i].Bot = nil
		if _, err := SaveProjects(ctx, docs, projects, version, projects); err != nil {
			return Bot{}, false, err
		}
		return bot, true, nil
	}
	return Bot{}, false, ErrBotProjectMissing
}

func UpdateBot(ctx context.Context, docs DocStore, bot Bot) (Bot, error) {
	bot = bot.Normalized()
	if err := bot.Validate(); err != nil {
		return Bot{}, err
	}
	if bs, ok := docs.(projectBotStore); ok {
		if err := ctx.Err(); err != nil {
			return Bot{}, err
		}
		return bs.UpdateProjectBot(bot)
	}
	projects, version, err := LoadProjects(ctx, docs)
	if err != nil {
		return Bot{}, err
	}
	for i := range projects {
		if projects[i].ID != bot.ProjectID {
			continue
		}
		bots := ProjectBots(projects[i])
		key := bot.Key()
		index := -1
		for j := range bots {
			if bots[j].Key() == key {
				index = j
				break
			}
		}
		if index < 0 {
			return Bot{}, ErrProjectBotMissing
		}
		existing := bots[index]
		if existing.Created != 0 {
			bot.Created = existing.Created
		}
		bot.ProjectID = projects[i].ID
		if bot.Key() == projects[i].ID {

			bot.ID = projects[i].ID
		}
		bots[index] = bot.Clone()
		projects[i].Bots = bots
		projects[i].Bot = nil
		if _, err := SaveProjects(ctx, docs, projects, version, projects); err != nil {
			return Bot{}, err
		}
		return bot, nil
	}
	return Bot{}, ErrBotProjectMissing
}

func ProjectBots(p Project) []Bot {
	bots, _ := NormalizeProjectBots(p.ID, p.Bots, p.Bot)
	return bots
}

func ProjectBot(p Project) (Bot, bool) {
	key := strings.TrimSpace(p.ID)
	for _, bot := range ProjectBots(p) {
		if bot.Key() == key {
			return bot, true
		}
	}
	if p.Bot != nil {
		bot := p.Bot.Normalized()
		if bot.ProjectID == "" {
			bot.ProjectID = key
		}
		return bot, true
	}
	return Bot{}, false
}

func ProjectBotByKey(p Project, key string) (Bot, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Bot{}, false
	}
	for _, bot := range ProjectBots(p) {
		if bot.Key() == key {
			return bot, true
		}
	}
	return Bot{}, false
}

func NormalizeProjectBots(projectID string, bots []Bot, legacy *Bot) ([]Bot, []string) {
	projectID = strings.TrimSpace(projectID)
	var diags []string
	list := bots
	switch {
	case len(list) > 0 && legacy != nil:

		normalizedLegacy := legacy.Normalized()
		if normalizedLegacy.ProjectID == "" {
			normalizedLegacy.ProjectID = projectID
		}
		matched := false
		for _, bot := range list {
			n := bot.Normalized()
			if n.ProjectID == "" {
				n.ProjectID = projectID
			}
			if n.Key() == projectID && SameBot(n, normalizedLegacy) {
				matched = true
				break
			}
		}
		if !matched {
			diags = append(diags, fmt.Sprintf(
				"project %q: legacy bot record diverges from the bots list; the list wins", projectID))
		}
	case len(list) == 0 && legacy != nil:
		list = []Bot{*legacy}
	}

	out := make([]Bot, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, bot := range list {
		n := bot.Normalized()
		if n.ProjectID == "" {

			n.ProjectID = projectID
		}
		key := n.Key()
		if key == projectID && n.ID == "" {

			n.ID = projectID
		}
		if key == "" {
			diags = append(diags, fmt.Sprintf("project %q: bot record with no id was ignored", projectID))
			continue
		}
		if seen[key] {
			diags = append(diags, fmt.Sprintf(
				"project %q: duplicate bot id %q was ignored", projectID, key))
			continue
		}
		seen[key] = true
		out = append(out, n)
	}

	if len(out) == 0 {
		return nil, diags
	}
	sort.SliceStable(out, func(i, j int) bool {
		iPrimary := out[i].Key() == projectID
		jPrimary := out[j].Key() == projectID
		if iPrimary != jPrimary {
			return iPrimary
		}
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].Key() < out[j].Key()
	})
	if len(out) > ProjectBotsMax {
		diags = append(diags, fmt.Sprintf(
			"project %q has %d bots; keeping the first %d", projectID, len(out), ProjectBotsMax))
		out = out[:ProjectBotsMax]
	}
	return out, diags
}

func SameBot(a, b Bot) bool {
	return SameBotRecord(&a, &b)
}

func SameBotList(a, b []Bot) bool {
	if len(a) != len(b) {
		return false
	}
	byKey := make(map[string]Bot, len(a))
	for _, bot := range a {
		byKey[bot.Key()] = bot
	}
	for _, bot := range b {
		other, ok := byKey[bot.Key()]
		if !ok || !SameBot(other, bot) {
			return false
		}
	}
	return true
}

func SameBotRecord(left, right *Bot) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left.ID != right.ID || left.ProjectID != right.ProjectID || left.Name != right.Name ||
		left.Instructions != right.Instructions || left.Model != right.Model ||
		left.Effort != right.Effort || left.MemoryScope != right.MemoryScope ||
		left.ProactiveLevel != right.ProactiveLevel || left.Created != right.Created {
		return false
	}
	if len(left.Skills) != len(right.Skills) {
		return false
	}
	for i := range left.Skills {
		if left.Skills[i] != right.Skills[i] {
			return false
		}
	}
	return true
}
