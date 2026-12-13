package memory

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// GoalStatus is the lifecycle state of a project goal.
type GoalStatus string

const (
	// GoalActive means the goal is still being pursued.
	GoalActive GoalStatus = "active"
	// GoalPaused means the goal is intentionally on hold.
	GoalPaused GoalStatus = "paused"
	// GoalDone means the goal is achieved.
	GoalDone GoalStatus = "done"
	// GoalDropped means the goal was abandoned on purpose.
	GoalDropped GoalStatus = "dropped"
)

// ParseGoalStatus parses a goal status.
func ParseGoalStatus(raw string) (GoalStatus, error) {
	switch GoalStatus(strings.ToLower(strings.TrimSpace(raw))) {
	case GoalActive:
		return GoalActive, nil
	case GoalPaused:
		return GoalPaused, nil
	case GoalDone:
		return GoalDone, nil
	case GoalDropped:
		return GoalDropped, nil
	default:
		return "", &ValidationError{Field: "status", Reason: fmt.Sprintf("unsupported goal status %q", raw)}
	}
}

// PlanStep is one step of a goal plan.
type PlanStep struct {
	Text string
	Done bool
}

// Progress is one conclusion recorded for a goal after a run. It carries the
// conclusion only: what was read or executed belongs to the transcript, not to
// memory.
type Progress struct {
	At         time.Time
	Conclusion string
}

// Goal is a first-class project goal with its plan and progress. It lives in
// projects/<project_id>/goals.md and answers "what is this project trying to
// achieve" without reading the chat history.
type Goal struct {
	ID        string
	ProjectID string
	// BotID names the bot inside the project. Empty is the primary bot, and
	// is also how a goal written before per-bot memory reads.
	BotID    string
	Title    string
	Status   GoalStatus
	Plan     []PlanStep
	Progress []Progress
	// Chats and Runs link the goal back to the chats and runs working on it.
	Chats []string
	Runs  []string
	// Source points at the transcript that created or last changed the goal.
	Source  string
	Created time.Time
	Updated time.Time
	// Extra keeps goal fields this package does not know about.
	Extra map[string]string
}

// IsActive reports whether the goal is still being pursued.
func (g Goal) IsActive() bool { return g.Status == GoalActive }

// OpenSteps returns the plan steps that are not done yet, in order.
func (g Goal) OpenSteps() []PlanStep {
	var out []PlanStep
	for _, step := range g.Plan {
		if !step.Done {
			out = append(out, step)
		}
	}
	return out
}

// LastConclusion returns the most recent progress conclusion, if any.
func (g Goal) LastConclusion() string {
	if len(g.Progress) == 0 {
		return ""
	}
	return g.Progress[len(g.Progress)-1].Conclusion
}

// Validate refuses a goal that must not be written. Like an entry, a goal needs
// a source: the point of a goal record is that it can be traced back.
func (g Goal) Validate() error {
	if err := validateProjectID(g.ProjectID); err != nil {
		return err
	}
	if err := validateBotID(normalizeBotID(g.ProjectID, g.BotID)); err != nil {
		return err
	}
	if strings.TrimSpace(g.Title) == "" {
		return &ValidationError{Field: "title", Reason: "a goal needs a title"}
	}
	switch g.Status {
	case GoalActive, GoalPaused, GoalDone, GoalDropped:
	default:
		return &ValidationError{Field: "status", Reason: fmt.Sprintf("unsupported goal status %q", g.Status)}
	}
	if strings.TrimSpace(g.Source) == "" {
		return &ValidationError{
			Field:  "source",
			Reason: "a goal must point back to the chat, turn or message it came from",
			Err:    ErrMissingSource,
		}
	}
	if err := validateID("id", g.ID); err != nil {
		return err
	}
	for _, step := range g.Plan {
		if strings.TrimSpace(step.Text) == "" {
			return &ValidationError{Field: "plan", Reason: "plan steps cannot be empty"}
		}
	}
	for _, progress := range g.Progress {
		if strings.TrimSpace(progress.Conclusion) == "" {
			return &ValidationError{Field: "progress", Reason: "progress records conclusions, so it cannot be empty"}
		}
	}
	return nil
}

func (g *Goal) normalize(now time.Time) {
	g.ProjectID = strings.TrimSpace(g.ProjectID)
	g.BotID = normalizeBotID(g.ProjectID, g.BotID)
	g.ID = strings.TrimSpace(g.ID)
	g.Title = collapse(g.Title)
	g.Status = GoalStatus(strings.ToLower(strings.TrimSpace(string(g.Status))))
	if g.Status == "" {
		g.Status = GoalActive
	}
	g.Source = collapse(g.Source)
	g.Chats = normalizeTags(g.Chats)
	g.Runs = normalizeTags(g.Runs)
	plan := make([]PlanStep, 0, len(g.Plan))
	for _, step := range g.Plan {
		text := collapse(step.Text)
		if text == "" {
			continue
		}
		plan = append(plan, PlanStep{Text: text, Done: step.Done})
	}
	g.Plan = plan
	progress := make([]Progress, 0, len(g.Progress))
	for _, entry := range g.Progress {
		conclusion := collapse(entry.Conclusion)
		if conclusion == "" {
			continue
		}
		at := entry.At.UTC()
		progress = append(progress, Progress{At: at, Conclusion: conclusion})
	}
	g.Progress = progress
	if !g.Created.IsZero() {
		g.Created = g.Created.UTC()
	}
	if !g.Updated.IsZero() {
		g.Updated = g.Updated.UTC()
	}
	if g.Created.IsZero() {
		g.Created = now
	}
	if g.Updated.IsZero() || g.Updated.Before(g.Created) {
		g.Updated = now
		if g.Updated.Before(g.Created) {
			g.Updated = g.Created
		}
	}
}

// Goals returns every goal of one bot, in file order.
func (s *Store) Goals(projectID, botID string) ([]Goal, error) {
	if err := validateProjectID(projectID); err != nil {
		return nil, err
	}
	botID = normalizeBotID(projectID, botID)
	if err := validateBotID(botID); err != nil {
		return nil, err
	}
	path := filepath.Join(s.projectDir(projectID, botID), goalsFileName)
	data, err := readFile(path)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("memory: read goals: %w", err)
	}
	return parseGoals(data, projectID, botID), nil
}

// ActiveGoals returns the goals that are still being pursued.
func (s *Store) ActiveGoals(projectID, botID string) ([]Goal, error) {
	goals, err := s.Goals(projectID, botID)
	if err != nil {
		return nil, err
	}
	out := goals[:0]
	for _, goal := range goals {
		if goal.IsActive() {
			out = append(out, goal)
		}
	}
	return out, nil
}

// GetGoal reads one goal of one bot.
func (s *Store) GetGoal(projectID, botID, goalID string) (Goal, error) {
	goals, err := s.Goals(projectID, botID)
	if err != nil {
		return Goal{}, err
	}
	for _, goal := range goals {
		if goal.ID == goalID {
			return goal, nil
		}
	}
	return Goal{}, fmt.Errorf("memory: goal %q: %w", goalID, ErrNotFound)
}

// SaveGoal creates or updates a goal and rewrites goals.md atomically. An empty
// id gets a generated one; everything else about the goal is taken as given.
func (s *Store) SaveGoal(goal Goal) (Goal, error) { return s.saveGoal(goal, true) }

func (s *Store) saveGoal(goal Goal, emit bool) (Goal, error) {
	if err := validateProjectID(goal.ProjectID); err != nil {
		return Goal{}, err
	}
	now := s.clock()
	goal.normalize(now)
	if err := s.ensureProjectLayout(goal.ProjectID, goal.BotID); err != nil {
		return Goal{}, err
	}
	goals, err := s.Goals(goal.ProjectID, goal.BotID)
	if err != nil {
		return Goal{}, err
	}
	if goal.ID == "" {
		taken := func(id string) (bool, error) {
			for _, existing := range goals {
				if existing.ID == id {
					return true, nil
				}
			}
			return s.idTaken(id)
		}
		id, err := newID("g", now, s.projectDir(goal.ProjectID, goal.BotID), taken)
		if err != nil {
			return Goal{}, err
		}
		goal.ID = id
	}
	if err := goal.Validate(); err != nil {
		return Goal{}, err
	}
	replaced := false
	for i := range goals {
		if goals[i].ID == goal.ID {
			goal.Created = goals[i].Created
			if goal.Updated.Before(goal.Created) {
				goal.Updated = now
			}
			if goal.Extra == nil {
				goal.Extra = goals[i].Extra
			}
			goals[i] = goal
			replaced = true
			break
		}
	}
	if !replaced {
		if tombstoned, err := s.tombstoneExists(goal.ID); err != nil {
			return Goal{}, err
		} else if tombstoned {
			return Goal{}, fmt.Errorf("memory: goal %q: %w", goal.ID, ErrTombstoned)
		}
		goals = append(goals, goal)
	}
	if err := s.writeGoals(goal.ProjectID, goal.BotID, goals); err != nil {
		return Goal{}, err
	}
	if emit {
		s.emitRow(goal.ID, Row{Type: "goal", Scope: ScopeProject, ProjectID: goal.ProjectID, BotID: goal.BotID, Goal: &goal}, false)
	}
	return goal, nil
}

// AddProgress appends one conclusion to a goal. The caller records what was
// decided or what remains, never the steps that led there.
func (s *Store) AddProgress(projectID, botID, goalID, conclusion string) (Goal, error) {
	goal, err := s.GetGoal(projectID, botID, goalID)
	if err != nil {
		return Goal{}, err
	}
	conclusion = collapse(conclusion)
	if conclusion == "" {
		return Goal{}, &ValidationError{Field: "conclusion", Reason: "progress records conclusions, so it cannot be empty"}
	}
	now := s.clock()
	goal.Progress = append(goal.Progress, Progress{At: now, Conclusion: conclusion})
	goal.Updated = now
	return s.SaveGoal(goal)
}

// SetGoalStatus moves a goal to a new status, e.g. done when every step is
// complete.
func (s *Store) SetGoalStatus(projectID, botID, goalID string, status GoalStatus) (Goal, error) {
	if _, err := ParseGoalStatus(string(status)); err != nil {
		return Goal{}, err
	}
	goal, err := s.GetGoal(projectID, botID, goalID)
	if err != nil {
		return Goal{}, err
	}
	goal.Status = status
	goal.Updated = s.clock()
	return s.SaveGoal(goal)
}

// DeleteGoal removes a goal from goals.md and records a tombstone.
func (s *Store) DeleteGoal(projectID, botID, goalID string) error {
	return s.deleteGoalQuiet(projectID, botID, goalID, true)
}

func (s *Store) deleteGoalQuiet(projectID, botID, goalID string, emit bool) error {
	if err := validateProjectID(projectID); err != nil {
		return err
	}
	botID = normalizeBotID(projectID, botID)
	if err := validateBotID(botID); err != nil {
		return err
	}
	goals, err := s.Goals(projectID, botID)
	if err != nil {
		return err
	}
	var removed *Goal
	kept := make([]Goal, 0, len(goals))
	for i := range goals {
		if goals[i].ID == goalID {
			removed = &goals[i]
			continue
		}
		kept = append(kept, goals[i])
	}
	if removed == nil {
		return fmt.Errorf("memory: goal %q: %w", goalID, ErrNotFound)
	}
	tomb := Tombstone{
		ID:        removed.ID,
		Scope:     ScopeProject,
		ProjectID: projectID,
		BotID:     normalizeBotID(projectID, removed.BotID),
		Kind:      KindGoal,
		Source:    removed.Source,
		DeletedAt: s.clock(),
		Reason:    "goal deleted",
	}
	if err := s.writeTombstone(tomb); err != nil {
		return err
	}
	if err := s.writeGoals(projectID, botID, kept); err != nil {
		return err
	}
	if emit {
		s.emitRow(removed.ID, Row{Type: "goal", Scope: ScopeProject, ProjectID: projectID, BotID: removed.BotID, Goal: removed}, true)
	}
	return nil
}

func (s *Store) writeGoals(projectID, botID string, goals []Goal) error {
	path := filepath.Join(s.projectDir(projectID, botID), goalsFileName)
	return writeFileAtomic(path, renderGoals(projectID, botID, goals))
}

// --- goals.md format -------------------------------------------------------

// A goal block is delimited by HTML comments so a stray "---" in a plan step
// cannot be mistaken for a frontmatter fence:
//
//	<!-- jijm:goal
//	id: g-2026-11-16-01
//	title: Ship bot v1
//	...
//	-->
//	## Plan
//	- [ ] step one
//
//	## Progress
//	- 2026-11-16T11:00:00Z — conclusion
const (
	goalBlockStart = "<!-- jijm:goal"
	goalBlockEnd   = "-->"
	goalPlanHead   = "## plan"
	goalProgHead   = "## progress"
)

func renderGoals(projectID, botID string, goals []Goal) []byte {
	var b strings.Builder
	b.WriteString("# Goals\n\n")
	botID = normalizeBotID(projectID, botID)
	if botID != "" {
		fmt.Fprintf(&b, "<!-- Project %s · bot %s. Managed by jijm/internal/memory: free text outside goal blocks is ignored. -->\n", projectID, botID)
	} else {
		fmt.Fprintf(&b, "<!-- Project %s. Managed by jijm/internal/memory: free text outside goal blocks is ignored. -->\n", projectID)
	}
	for _, goal := range goals {
		b.WriteString("\n")
		b.WriteString(goalBlockStart)
		b.WriteString("\n")
		writeField(&b, "id", encodeValue(goal.ID))
		writeField(&b, "project_id", encodeValue(goal.ProjectID))
		writeField(&b, "bot_id", encodeValue(normalizeBotID(goal.ProjectID, goal.BotID)))
		writeField(&b, "title", encodeValue(goal.Title))
		writeField(&b, "status", encodeValue(string(goal.Status)))
		writeField(&b, "source", encodeValue(goal.Source))
		writeField(&b, "created", formatTime(goal.Created))
		writeField(&b, "updated", formatTime(goal.Updated))
		writeField(&b, "chats", encodeList(goal.Chats))
		writeField(&b, "runs", encodeList(goal.Runs))
		for _, key := range sortedKeys(goal.Extra) {
			writeField(&b, key, encodeValue(goal.Extra[key]))
		}
		b.WriteString(goalBlockEnd)
		b.WriteString("\n")
		if len(goal.Plan) > 0 {
			b.WriteString("\n")
			b.WriteString(goalPlanHead)
			b.WriteString("\n")
			for _, step := range goal.Plan {
				box := "[ ]"
				if step.Done {
					box = "[x]"
				}
				fmt.Fprintf(&b, "- %s %s\n", box, collapse(step.Text))
			}
		}
		if len(goal.Progress) > 0 {
			b.WriteString("\n")
			b.WriteString(goalProgHead)
			b.WriteString("\n")
			for _, progress := range goal.Progress {
				if progress.At.IsZero() {
					fmt.Fprintf(&b, "- %s\n", collapse(progress.Conclusion))
					continue
				}
				fmt.Fprintf(&b, "- %s — %s\n", formatTime(progress.At), collapse(progress.Conclusion))
			}
		}
	}
	return []byte(b.String())
}

func parseGoals(data []byte, projectID, botID string) []Goal {
	botID = normalizeBotID(projectID, botID)
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var goals []Goal
	var block *Goal
	var body []string

	flush := func() {
		if block == nil {
			return
		}
		block.ProjectID = projectID
		block.BotID = botID
		block.Plan, block.Progress = parseGoalBody(body)
		goals = append(goals, *block)
		block = nil
		body = nil
	}

	inFields := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case !inFields && strings.HasPrefix(trimmed, goalBlockStart):
			flush()
			block = &Goal{}
			inFields = true
			continue
		case inFields:
			if trimmed == goalBlockEnd {
				inFields = false
				continue
			}
			key, value, ok := strings.Cut(trimmed, ":")
			if !ok {
				continue
			}
			key = strings.ToLower(strings.TrimSpace(key))
			value = strings.TrimSpace(value)
			if key == "" {
				continue
			}
			switch key {
			case "id":
				block.ID = decodeValue(value)
			case "project_id":
				// The directory is authoritative; ignore a stale field.
			case "title":
				block.Title = decodeValue(value)
			case "status":
				block.Status = GoalStatus(strings.ToLower(decodeValue(value)))
			case "source":
				block.Source = decodeValue(value)
			case "created":
				block.Created = parseTime(value)
			case "updated":
				block.Updated = parseTime(value)
			case "chats":
				block.Chats = decodeList(value)
			case "runs":
				block.Runs = decodeList(value)
			default:
				if block.Extra == nil {
					block.Extra = map[string]string{}
				}
				block.Extra[key] = value
			}
			continue
		case block != nil:
			body = append(body, line)
		}
	}
	flush()

	current := goals[:0]
	for _, goal := range goals {
		if !validExistingID(goal.ID) {
			continue
		}
		goal.ProjectID = projectID
		goal.BotID = botID
		if goal.Status == "" {
			goal.Status = GoalActive
		}
		if goal.Title == "" {
			goal.Title = goal.ID
		}
		current = append(current, goal)
	}
	return current
}

// parseGoalBody reads the Plan and Progress sections of one goal block. Unknown
// sections and free text are ignored, so a human can annotate the file.
func parseGoalBody(lines []string) ([]PlanStep, []Progress) {
	var plan []PlanStep
	var progress []Progress
	section := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			heading := strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, "#")))
			switch heading {
			case "plan":
				section = "plan"
			case "progress":
				section = "progress"
			default:
				section = ""
			}
			continue
		}
		if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
			continue
		}
		item := strings.TrimSpace(trimmed[2:])
		if item == "" {
			continue
		}
		switch section {
		case "plan":
			done := false
			switch {
			case strings.HasPrefix(item, "[x]"), strings.HasPrefix(item, "[X]"):
				done = true
				item = strings.TrimSpace(item[3:])
			case strings.HasPrefix(item, "[ ]"):
				item = strings.TrimSpace(item[3:])
			}
			if item != "" {
				plan = append(plan, PlanStep{Text: item, Done: done})
			}
		case "progress":
			progress = append(progress, parseProgressItem(item))
		}
	}
	return plan, progress
}

func parseProgressItem(item string) Progress {
	at := time.Time{}
	if idx := strings.IndexByte(item, ' '); idx > 0 {
		if parsed := parseTime(item[:idx]); !parsed.IsZero() {
			at = parsed
			item = strings.TrimSpace(item[idx+1:])
			item = strings.TrimSpace(strings.TrimLeft(item, "—-:"))
		}
	}
	if item == "" {
		item = "(no conclusion recorded)"
	}
	return Progress{At: at, Conclusion: item}
}

func (s *Store) writeTombstone(tomb Tombstone) error {
	raw, err := json.MarshalIndent(tomb, "", "  ")
	if err != nil {
		return fmt.Errorf("memory: encode tombstone: %w", err)
	}
	return writeFileAtomic(s.tombstonePath(tomb.ID), append(raw, '\n'))
}
