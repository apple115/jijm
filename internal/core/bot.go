package core

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	BotMemoryScopeProject = "project"
	BotMemoryScopeGlobal  = "global"

	BotProactiveQuiet  = "quiet"
	BotProactiveNormal = "normal"
	BotProactiveActive = "active"

	BotPresenceActiveWindow = 1 * time.Minute
	BotPresenceAwayWindow   = 30 * time.Minute
	BotQuietWakeDelay       = 60 * time.Second

	BotDefaultName = "Bot"

	BotNameMaxRunes        = 60
	BotModelMaxRunes       = 128
	BotProjectIDMaxLen     = 128
	BotInstructionsMaxSize = 16 << 10
	BotSkillMaxRunes       = 40
	BotSkillsMax           = 32
)

var EffortChoices = []string{"", "low", "medium", "high", "xhigh", "max"}

const DefaultEffort = "high"

func ValidEffort(value string) bool {
	for _, choice := range EffortChoices {
		if value == choice {
			return true
		}
	}
	return false
}

type Bot struct {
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

func (b Bot) Key() string {
	if id := strings.TrimSpace(b.ID); id != "" {
		return id
	}
	return strings.TrimSpace(b.ProjectID)
}

func (b Bot) Clone() Bot {
	if b.Skills != nil {
		b.Skills = append([]string(nil), b.Skills...)
	}
	return b
}

func (b Bot) Normalized() Bot {
	out := b.Clone()
	out.ID = strings.TrimSpace(b.ID)
	out.ProjectID = strings.TrimSpace(b.ProjectID)
	out.Name = strings.TrimSpace(strings.Join(strings.Fields(b.Name), " "))
	out.Instructions = strings.TrimSpace(b.Instructions)
	out.Model = strings.TrimSpace(b.Model)
	out.Effort = strings.ToLower(strings.TrimSpace(b.Effort))
	out.MemoryScope = NormalizeBotMemoryScope(b.MemoryScope)
	out.ProactiveLevel = NormalizeBotProactive(b.ProactiveLevel)
	out.Skills = NormalizeBotSkills(b.Skills)
	return out
}

func NormalizeBotMemoryScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "":
		return BotMemoryScopeProject
	case BotMemoryScopeGlobal:
		return BotMemoryScopeGlobal
	default:
		return strings.ToLower(strings.TrimSpace(scope))
	}
}

func NormalizeBotProactive(level string) string {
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

func NormalizeBotSkills(skills []string) []string {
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

func ValidateBotProjectID(projectID string) error {
	return validateBotPathElement("bot project id", projectID)
}

func ValidateBotID(id string) error {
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
	if len(value) > BotProjectIDMaxLen {
		return fmt.Errorf("%s is %d bytes; limit is %d", kind, len(value), BotProjectIDMaxLen)
	}
	return nil
}

func (b Bot) Validate() error {
	n := b.Normalized()
	if err := ValidateBotProjectID(n.ProjectID); err != nil {
		return err
	}

	if n.ID != "" {
		if err := ValidateBotID(n.ID); err != nil {
			return err
		}
	}
	if n.Name == "" {
		return errors.New("bot name is empty")
	}
	if len([]rune(n.Name)) > BotNameMaxRunes {
		return fmt.Errorf("bot name is %d runes; limit is %d", len([]rune(n.Name)), BotNameMaxRunes)
	}
	if len([]rune(n.Model)) > BotModelMaxRunes {
		return fmt.Errorf("bot model is %d runes; limit is %d", len([]rune(n.Model)), BotModelMaxRunes)
	}
	if !ValidEffort(n.Effort) {
		return fmt.Errorf("bot effort %q is not one of %s", n.Effort, strings.Join(EffortChoices[1:], ", "))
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
	if len(n.Instructions) > BotInstructionsMaxSize {
		return fmt.Errorf("bot instructions are %d bytes; limit is %d",
			len(n.Instructions), BotInstructionsMaxSize)
	}
	if len(n.Skills) > BotSkillsMax {
		return fmt.Errorf("bot has %d skills; limit is %d", len(n.Skills), BotSkillsMax)
	}
	for _, skill := range n.Skills {
		if len([]rune(skill)) > BotSkillMaxRunes {
			return fmt.Errorf("bot skill %q is %d runes; limit is %d",
				skill, len([]rune(skill)), BotSkillMaxRunes)
		}
	}
	if n.Created < 0 {
		return errors.New("bot created time is negative")
	}
	return nil
}

func ValidateBotList(projectID string, bots []Bot) error {
	projectID = strings.TrimSpace(projectID)
	seen := make(map[string]bool, len(bots))
	for i, bot := range bots {
		n := bot.Normalized()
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
