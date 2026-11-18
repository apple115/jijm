package app

import (
	"context"
	"errors"
	"fmt"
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

// Bot is one project's bot record. It is plain data stored on the project row
// (Project.Bot) so a bot is persisted with its project, not in a store of its
// own. v1 has one bot per project; the record already carries the fields
// multi-bot needs, so adding roles later changes defaults, not the shape.
//
// ProjectID is the bot's identity. One bot per project means the project id
// names it unambiguously; Chat.BotID carries that value.
type Bot struct {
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

// ID is the value a chat's bot_id holds for this bot. With one bot per project
// the project id is the bot's identity; multi-bot adds an explicit id.
func (b Bot) ID() string { return b.ProjectID }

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
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return errors.New("bot project id is empty")
	}
	if projectID == "." || projectID == ".." {
		return fmt.Errorf("bot project id %q is not usable as a directory name", projectID)
	}
	if strings.ContainsAny(projectID, `/\`) || strings.ContainsRune(projectID, 0) {
		return fmt.Errorf("bot project id %q contains a path separator", projectID)
	}
	if len(projectID) > botProjectIDMaxLen {
		return fmt.Errorf("bot project id is %d bytes; limit is %d", len(projectID), botProjectIDMaxLen)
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

// DefaultBot is the bot a project starts with: the default name, project
// memory and a quiet voice. Instructions and skills stay empty until the
// person (or a later setup step) fills them in.
func DefaultBot(projectID string, now time.Time) Bot {
	return Bot{
		ProjectID:      strings.TrimSpace(projectID),
		Name:           BotDefaultName,
		MemoryScope:    BotMemoryScopeProject,
		ProactiveLevel: BotProactiveQuiet,
		Created:        now.Unix(),
	}
}

// projectBotStore is implemented by localDocsService so bot reads and writes
// operate directly on the single project row and emit field-level workspace
// ops without full-table LoadProjects/SaveProjects round-trips.
type projectBotStore interface {
	ProjectBot(projectID string) (Bot, bool, error)
	EnsureProjectBot(projectID string, now time.Time) (Bot, bool, error)
	UpdateProjectBot(bot Bot) (Bot, error)
}

// LoadBot reads a project's bot record and reports whether it exists. A
// project without a bot (or an unknown project id) is not an error: the caller
// decides whether to create one. A stored record is normalized on the way out,
// so a hand edit that drops memory_scope still reads as the v1 default.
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
	projects, _, err := LoadProjects(ctx, docs)
	if err != nil {
		return Bot{}, false, err
	}
	for _, p := range projects {
		if p.ID != projectID || p.Bot == nil {
			continue
		}
		bot := p.Bot.normalized()
		if bot.ProjectID == "" {
			// The project row is the authority for the id, so a record
			// written without one still belongs to this project.
			bot.ProjectID = p.ID
		}
		return bot, true, nil
	}
	return Bot{}, false, nil
}

// ListBots is the project's bot list. v1 stores one bot per project, so the
// list holds zero or one record; the shape is what multi-bot will read.
func ListBots(ctx context.Context, docs DocStore, projectID string) ([]Bot, error) {
	bot, ok, err := LoadBot(ctx, docs, projectID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return []Bot{bot}, nil
}

// EnsureProjectBot returns the project's bot, creating it with the v1 defaults
// when the project has none. created reports whether this call wrote the
// record, so the caller can tell a first visit from a later one.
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
	bot, ok, err := LoadBot(ctx, docs, projectID)
	if err != nil {
		return Bot{}, false, err
	}
	if ok {
		return bot, false, nil
	}

	projects, version, err := LoadProjects(ctx, docs)
	if err != nil {
		return Bot{}, false, err
	}
	for i := range projects {
		if projects[i].ID != projectID {
			continue
		}
		if projects[i].Bot != nil {
			// Another instance created it between the read and this loop;
			// its record wins.
			return projects[i].Bot.normalized(), false, nil
		}
		bot = DefaultBot(projectID, now)
		if err := bot.Validate(); err != nil {
			return Bot{}, false, err
		}
		stored := bot.Clone()
		projects[i].Bot = &stored
		if _, err := SaveProjects(ctx, docs, projects, version, projects); err != nil {
			return Bot{}, false, err
		}
		return bot, true, nil
	}
	return Bot{}, false, ErrBotProjectMissing
}

// UpdateBot validates a changed record and writes it back to its project row.
// The identity and creation time are the stored ones: project_id is the key
// the update matched, and created never moves. The record must already exist,
// so an update cannot silently create a second bot for a project.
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
		existing := projects[i].Bot
		if existing == nil {
			return Bot{}, ErrProjectBotMissing
		}
		if existing.Created != 0 {
			bot.Created = existing.Created
		}
		bot.ProjectID = projects[i].ID
		stored := bot.Clone()
		projects[i].Bot = &stored
		if _, err := SaveProjects(ctx, docs, projects, version, projects); err != nil {
			return Bot{}, err
		}
		return bot, nil
	}
	return Bot{}, ErrBotProjectMissing
}

// ProjectBot returns the project's stored record without a document read, for
// a caller that already has the project in hand.
func (p Project) ProjectBot() (Bot, bool) {
	if p.Bot == nil {
		return Bot{}, false
	}
	bot := p.Bot.normalized()
	if bot.ProjectID == "" {
		bot.ProjectID = p.ID
	}
	return bot, true
}
