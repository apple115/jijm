package core

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ProjectBotsMax caps one project's bot list: the primary plus 15 more.
// The cap bounds both the row size and the number of running workers one
// project can own. A read keeps the first records in display order and
// reports the rest instead of deleting them.
const ProjectBotsMax = 16

var (
	// ErrProjectBotMissing means a project's bot record was asked for an
	// update but the project has none yet. EnsureProjectBot is the create
	// path.
	ErrProjectBotMissing = errors.New("app: project has no bot record")
	// ErrBotProjectMissing means the bot's project is not in the projects
	// document. A bot belongs to exactly one project and never outlives it.
	ErrBotProjectMissing = errors.New("app: bot project is missing from the projects document")
)

// projectBotStore is implemented by localDocsService so bot reads and writes
// operate directly on the project row and emit field-level workspace ops
// without full-table LoadProjects/SaveProjects round-trips.
type projectBotStore interface {
	ProjectBot(projectID string) (Bot, bool, error)
	EnsureProjectBot(projectID string, now time.Time) (Bot, bool, error)
	UpdateProjectBot(bot Bot) (Bot, error)
}

// projectBotsStore is the list-shaped read a multi-bot row needs. A store that
// implements it answers ListBots from its own projection; anything else goes
// through LoadProjects, whose read normalization synthesizes and orders the
// list.
type projectBotsStore interface {
	ProjectBots(projectID string) ([]Bot, error)
}

// LoadBot reads a project's primary bot record and reports whether it exists.
// A project without a primary bot (or an unknown project id) is not an error:
// the caller decides whether to create one. A stored record is normalized on
// the way out, so a hand edit that drops memory_scope still reads as the v1
// default.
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

// ListBots is the project's bot list: every record, normalized, deduplicated
// by Key, primary first and capped at ProjectBotsMax. A project with no bot
// (or an unknown project id) is an empty list, not an error.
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

// BotByKey reads one bot of a project by its Key. It is the lookup behind a
// chat's BotID: the key is the explicit id, or the project id for the legacy
// primary. A missing bot is not an error.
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

// EnsureProjectBot returns the project's primary bot, creating it with the v1
// defaults when the project has none. created reports whether this call wrote
// the record, so the caller can tell a first visit from a later one.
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
				// Another instance created it between the read and this
				// loop, or it was already stored; its record wins.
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

// UpdateBot validates a changed record and writes it back into its project's
// bot list, matched by Key. The identity and creation time are the stored
// ones: the key the update matched never moves, and created never moves. The
// record must already exist, so an update cannot silently create a second bot
// for a project.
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
			// A primary write stores its explicit id, so a legacy record
			// gains one the first time it is written.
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

// ProjectBots returns a project's bot list in read order: normalized,
// deduplicated by Key, primary first, then Created then Key. A project whose
// row has no Bots but still carries the legacy Bot reads as that one record,
// which is the whole read migration; nothing is written back.
func ProjectBots(p Project) []Bot {
	bots, _ := NormalizeProjectBots(p.ID, p.Bots, p.Bot)
	return bots
}

// ProjectBot returns the project's primary record (Key() == p.ID), falling
// back to the legacy Bot alias. It is the compatibility entry point for code
// that predates per-bot routing.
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

// ProjectBotByKey returns one record of the project by its Key, for a caller
// that already has the project in hand.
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

// NormalizeProjectBots applies the read rules to one project row, in order:
// synthesize the list from the legacy record when no list exists, fill an
// empty ProjectID from the row, apply the record defaults, dedupe by Key
// (first wins), sort the primary first and then by Created then Key, and cap
// the list at ProjectBotsMax. Diagnostics describe a divergent legacy record,
// a duplicate key or a list over the cap; they never change what is on disk.
func NormalizeProjectBots(projectID string, bots []Bot, legacy *Bot) ([]Bot, []string) {
	projectID = strings.TrimSpace(projectID)
	var diags []string
	list := bots
	switch {
	case len(list) > 0 && legacy != nil:
		// Both shapes are present: the list is authoritative, but a legacy
		// record that disagrees with the list's primary is worth a
		// diagnostic because it is a hand edit or a merge remnant.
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
			// The project row is the authority for the id, so a record
			// written without one still belongs to this project.
			n.ProjectID = projectID
		}
		key := n.Key()
		if key == projectID && n.ID == "" {
			// The primary is written with an explicit id: Key() still falls
			// back to ProjectID for records written before multi-bot, but a
			// write stores the identity it means.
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

// SameBot reports whether two records carry the same data. Order of Skills is
// part of the record, because a rewrite must not silently reorder them.
func SameBot(a, b Bot) bool {
	return SameBotRecord(&a, &b)
}

// SameBotList reports whether two bot lists hold the same records, ignoring
// order: the lists are matched by Key and each pair is compared by field, so a
// reorder alone is not a change.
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

// SameBotRecord reports whether two project bot records carry the same data,
// so a save writes a record once and never rewrites an identical one. Nil
// means "no record" and equals only nil.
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
