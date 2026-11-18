package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Chat roles. A chat is one of three things: the person talking to jijm
// (user), the project bot's own conversation (bot), or a chat the bot
// opened to get work done (work). A chat written before the field existed has
// no role and is a user chat; nothing is migrated (docs/project-bot.md 7).
const (
	ChatRoleUser = "user"
	ChatRoleBot  = "bot"
	ChatRoleWork = "work"
)

// ChatRoleOf is a chat's role with the legacy default applied: an empty or
// unknown role reads as a user chat.
func ChatRoleOf(c Chat) string { return normalizeChatRole(c.Role) }

// normalizeStoredChatRole is the read rule for the stored value itself: it
// only trims and lowercases. An empty role stays empty, so a document written
// before roles existed is never rewritten just because it was read; ChatRoleOf
// is what makes such a chat a user chat.
func normalizeStoredChatRole(role string) string {
	return strings.ToLower(strings.TrimSpace(role))
}

// normalizeChatRole folds a stored role onto the three known values. Anything
// this build does not know reads as a user chat, so an older document never
// hides a chat from the person who wrote it.
func normalizeChatRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case ChatRoleBot:
		return ChatRoleBot
	case ChatRoleWork:
		return ChatRoleWork
	default:
		return ChatRoleUser
	}
}

// normalizeChatRef trims a chat reference (bot_id, parent_chat). The
// reference is not resolved here: a dangling id must survive a read so the UI
// can still show the chat it was written on.
func normalizeChatRef(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// The bot record's enumerations. memory_scope says which memory the bot may
// write; proactive_level says how loudly it may speak. v1 is one bot per
// project, quiet, with project memory.
const (
	BotMemoryScopeProject = "project"
	BotMemoryScopeGlobal  = "global"

	BotProactiveQuiet  = "quiet"
	BotProactiveNormal = "normal"
	BotProactiveActive = "active"

	// BotDefaultName is the bot's name when a project gets one. The person
	// may rename the bot; the name is not an identity.
	BotDefaultName = "Bot"

	// Limits keep one record small enough to live in the project row and its
	// instructions small enough to be a prompt segment rather than a document.
	botNameMaxRunes        = 60
	botModelMaxRunes       = 128
	botProjectIDMaxLen     = 128
	botInstructionsMaxSize = 16 << 10
	botSkillMaxRunes       = 40
	botSkillsMax           = 32

	// projectBotsMax caps one project's bot list: the primary plus 15 more.
	// The cap bounds both the row size and the number of running workers one
	// project can own. A read keeps the first records in display order and
	// reports the rest instead of deleting them.
	projectBotsMax = 16
)

var (
	// ErrProjectBotMissing means a project's bot record was asked for an
	// update but the project has none yet. EnsureProjectBot is the create
	// path.
	ErrProjectBotMissing = errors.New("app: project has no bot record")
	// ErrBotProjectMissing means the bot's project is not in the projects
	// document. A bot belongs to exactly one project and never outlives it.
	ErrBotProjectMissing = errors.New("app: bot project is missing from the projects document")
)

// Bot is one project's bot record. It is plain data stored on the project
// row's Bots list (Project.Bots) so a bot is persisted with its project, not
// in a store of its own. A project has one to sixteen bots; the primary one
// keeps the legacy identity (its key is the project id).
//
// ProjectID names the project the bot belongs to and never changes after
// creation. ID is the bot's stable identity inside that project and is what
// Chat.BotID carries; an empty ID means a record written before multi-bot,
// whose key falls back to ProjectID. New records always store an explicit ID.
type Bot struct {
	// ID is the bot's stable identity inside its project. Empty in a record
	// written before multi-bot means "the legacy bot": Key() falls back to
	// ProjectID. New bots always store an explicit id.
	ID string `json:"id,omitempty"`

	ProjectID      string   `json:"project_id"`
	Name           string   `json:"name"`
	Instructions   string   `json:"instructions,omitempty"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	MemoryScope    string   `json:"memory_scope,omitempty"`
	ProactiveLevel string   `json:"proactive_level,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	Created        int64    `json:"created"`
}

// Key is the value a chat's bot_id holds for this bot: the explicit ID when
// the record has one, the project id for a legacy record. It is the identity
// every bot list is matched and deduplicated by.
func (b Bot) Key() string {
	if id := strings.TrimSpace(b.ID); id != "" {
		return id
	}
	return strings.TrimSpace(b.ProjectID)
}

// Clone returns a record with its skill slice detached from the receiver.
func (b Bot) Clone() Bot {
	if b.Skills != nil {
		b.Skills = append([]string(nil), b.Skills...)
	}
	return b
}

// normalized trims every field and applies the v1 defaults: project memory and
// a quiet proactive level. It does not reject anything; Validate is the gate
// and runs on the normalized value.
func (b Bot) normalized() Bot {
	out := b.Clone()
	out.ID = strings.TrimSpace(b.ID)
	out.ProjectID = strings.TrimSpace(b.ProjectID)
	out.Name = strings.TrimSpace(strings.Join(strings.Fields(b.Name), " "))
	out.Instructions = strings.TrimSpace(b.Instructions)
	out.Model = strings.TrimSpace(b.Model)
	out.Effort = strings.ToLower(strings.TrimSpace(b.Effort))
	out.MemoryScope = normalizeBotMemoryScope(b.MemoryScope)
	out.ProactiveLevel = normalizeBotProactive(b.ProactiveLevel)
	out.Skills = normalizeBotSkills(b.Skills)
	return out
}

func normalizeBotMemoryScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "":
		return BotMemoryScopeProject
	case BotMemoryScopeGlobal:
		return BotMemoryScopeGlobal
	default:
		return strings.ToLower(strings.TrimSpace(scope))
	}
}

func normalizeBotProactive(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "":
		return BotProactiveQuiet
	case BotProactiveNormal:
		return BotProactiveNormal
	case BotProactiveActive:
		return BotProactiveActive
	default:
		return strings.ToLower(strings.TrimSpace(level))
	}
}

// normalizeBotSkills trims each skill, drops empty ones and removes repeats
// while keeping the person's order.
func normalizeBotSkills(skills []string) []string {
	if len(skills) == 0 {
		return nil
	}
	out := make([]string, 0, len(skills))
	seen := make(map[string]bool, len(skills))
	for _, skill := range skills {
		skill = strings.TrimSpace(skill)
		if skill == "" || seen[skill] {
			continue
		}
		seen[skill] = true
		out = append(out, skill)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// validateBotProjectID keeps a project id safe as one path element, because
// the bot's runtime directory and memory directory are named after it. It is
// the same rule the memory store applies, restated here to keep this layer
// free of that dependency.
func validateBotProjectID(projectID string) error {
	return validateBotPathElement("bot project id", projectID)
}

// validateBotID applies the same path-element rule to an explicit bot id: a
// new bot's id names its runtime and memory directories too.
func validateBotID(id string) error {
	return validateBotPathElement("bot id", id)
}

func validateBotPathElement(kind, value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("%s is empty", kind)
	}
	if value == "." || value == ".." {
		return fmt.Errorf("%s %q is not usable as a directory name", kind, value)
	}
	if strings.ContainsAny(value, `/\`) || strings.ContainsRune(value, 0) {
		return fmt.Errorf("%s %q contains a path separator", kind, value)
	}
	if len(value) > botProjectIDMaxLen {
		return fmt.Errorf("%s is %d bytes; limit is %d", kind, len(value), botProjectIDMaxLen)
	}
	return nil
}

// Validate reports why a bot record cannot be stored. Validation runs on the
// normalized value, so a whitespace-only name fails and a v1 record with no
// memory_scope or proactive_level is accepted with the defaults applied.
func (b Bot) Validate() error {
	n := b.normalized()
	if err := validateBotProjectID(n.ProjectID); err != nil {
		return err
	}
	// An explicit id is a directory name too. An empty id is the legacy
	// record, whose key is the project id validated above.
	if n.ID != "" {
		if err := validateBotID(n.ID); err != nil {
			return err
		}
	}
	if n.Name == "" {
		return errors.New("bot name is empty")
	}
	if len([]rune(n.Name)) > botNameMaxRunes {
		return fmt.Errorf("bot name is %d runes; limit is %d", len([]rune(n.Name)), botNameMaxRunes)
	}
	if len([]rune(n.Model)) > botModelMaxRunes {
		return fmt.Errorf("bot model is %d runes; limit is %d", len([]rune(n.Model)), botModelMaxRunes)
	}
	if !validEffort(n.Effort) {
		return fmt.Errorf("bot effort %q is not one of %s", n.Effort, strings.Join(effortChoices[1:], ", "))
	}
	switch n.MemoryScope {
	case BotMemoryScopeProject, BotMemoryScopeGlobal:
	default:
		return fmt.Errorf("bot memory scope %q is not %s or %s", b.MemoryScope,
			BotMemoryScopeProject, BotMemoryScopeGlobal)
	}
	switch n.ProactiveLevel {
	case BotProactiveQuiet, BotProactiveNormal, BotProactiveActive:
	default:
		return fmt.Errorf("bot proactive level %q is not %s, %s or %s", b.ProactiveLevel,
			BotProactiveQuiet, BotProactiveNormal, BotProactiveActive)
	}
	if len(n.Instructions) > botInstructionsMaxSize {
		return fmt.Errorf("bot instructions are %d bytes; limit is %d",
			len(n.Instructions), botInstructionsMaxSize)
	}
	if len(n.Skills) > botSkillsMax {
		return fmt.Errorf("bot has %d skills; limit is %d", len(n.Skills), botSkillsMax)
	}
	for _, skill := range n.Skills {
		if len([]rune(skill)) > botSkillMaxRunes {
			return fmt.Errorf("bot skill %q is %d runes; limit is %d",
				skill, len([]rune(skill)), botSkillMaxRunes)
		}
	}
	if n.Created < 0 {
		return errors.New("bot created time is negative")
	}
	return nil
}

// ValidateBotList checks a whole project bot list: every record validates and
// no two records share a Key. Reads dedupe by Key instead of rejecting, so a
// hand-edited document stays readable; write paths that build a list (a new
// bot, a rename) use this gate before storing it.
func ValidateBotList(projectID string, bots []Bot) error {
	projectID = strings.TrimSpace(projectID)
	seen := make(map[string]bool, len(bots))
	for i, bot := range bots {
		n := bot.normalized()
		if n.ProjectID == "" {
			n.ProjectID = projectID
		}
		if err := n.Validate(); err != nil {
			return fmt.Errorf("bot %d: %w", i, err)
		}
		key := n.Key()
		if seen[key] {
			return fmt.Errorf("bot id %q is duplicated in project %q", key, projectID)
		}
		seen[key] = true
	}
	return nil
}

// DefaultBot is the bot a project starts with: the default name, project
// memory and a quiet voice. Instructions and skills stay empty until the
// person (or a later setup step) fills them in. Its explicit id is the project
// id, so a written primary reads back without relying on the legacy fallback.
func DefaultBot(projectID string, now time.Time) Bot {
	projectID = strings.TrimSpace(projectID)
	return Bot{
		ID:             projectID,
		ProjectID:      projectID,
		Name:           BotDefaultName,
		MemoryScope:    BotMemoryScopeProject,
		ProactiveLevel: BotProactiveQuiet,
		Created:        now.Unix(),
	}
}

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
// by Key, primary first and capped at projectBotsMax. A project with no bot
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
	bot = bot.normalized()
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
	bots, _ := normalizeProjectBots(p.ID, p.Bots, p.Bot)
	return bots
}

// ProjectBot returns the project's primary record (Key() == p.ID), falling
// back to the legacy Bot alias. It is the compatibility entry point for code
// that predates per-bot routing.
func (p Project) ProjectBot() (Bot, bool) {
	key := strings.TrimSpace(p.ID)
	for _, bot := range ProjectBots(p) {
		if bot.Key() == key {
			return bot, true
		}
	}
	if p.Bot != nil {
		bot := p.Bot.normalized()
		if bot.ProjectID == "" {
			bot.ProjectID = key
		}
		return bot, true
	}
	return Bot{}, false
}

// BotByKey returns one record of the project by its Key, for a caller that
// already has the project in hand.
func (p Project) BotByKey(key string) (Bot, bool) {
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

// normalizeProjectBots applies the read rules to one project row, in order:
// synthesize the list from the legacy record when no list exists, fill an
// empty ProjectID from the row, apply the record defaults, dedupe by Key
// (first wins), sort the primary first and then by Created then Key, and cap
// the list at projectBotsMax. Diagnostics describe a divergent legacy record,
// a duplicate key or a list over the cap; they never change what is on disk.
func normalizeProjectBots(projectID string, bots []Bot, legacy *Bot) ([]Bot, []string) {
	projectID = strings.TrimSpace(projectID)
	var diags []string
	list := bots
	switch {
	case len(list) > 0 && legacy != nil:
		// Both shapes are present: the list is authoritative, but a legacy
		// record that disagrees with the list's primary is worth a
		// diagnostic because it is a hand edit or a merge remnant.
		normalizedLegacy := legacy.normalized()
		if normalizedLegacy.ProjectID == "" {
			normalizedLegacy.ProjectID = projectID
		}
		matched := false
		for _, bot := range list {
			n := bot.normalized()
			if n.ProjectID == "" {
				n.ProjectID = projectID
			}
			if n.Key() == projectID && sameBot(n, normalizedLegacy) {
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
		n := bot.normalized()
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
	if len(out) > projectBotsMax {
		diags = append(diags, fmt.Sprintf(
			"project %q has %d bots; keeping the first %d", projectID, len(out), projectBotsMax))
		out = out[:projectBotsMax]
	}
	return out, diags
}

// sameBot reports whether two records carry the same data. Order of Skills is
// part of the record, because a rewrite must not silently reorder them.
func sameBot(a, b Bot) bool {
	return sameBotRecord(&a, &b)
}

// sameBotList reports whether two bot lists hold the same records, ignoring
// order: the lists are matched by Key and each pair is compared by field, so a
// reorder alone is not a change.
func sameBotList(a, b []Bot) bool {
	if len(a) != len(b) {
		return false
	}
	byKey := make(map[string]Bot, len(a))
	for _, bot := range a {
		byKey[bot.Key()] = bot
	}
	for _, bot := range b {
		other, ok := byKey[bot.Key()]
		if !ok || !sameBot(other, bot) {
			return false
		}
	}
	return true
}
