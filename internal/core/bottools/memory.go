package bottools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
)

// DefaultMemoryScope is the scope remember and memory_search use when the call
// omits one. A project bot writes project memory by default; a bot whose record
// says global writes global memory.
func DefaultMemoryScope(memoryScope string) memory.Scope {
	if core.NormalizeBotMemoryScope(memoryScope) == core.BotMemoryScopeGlobal {
		return memory.ScopeGlobal
	}
	return memory.ScopeProject
}

// MayWriteMemoryScope is the remember boundary. A bot may always write its own
// project's memory; global memory is cross-project, so only a bot whose record
// grants global memory may write it. Project memory is never promoted to
// global by a tool call.
func MayWriteMemoryScope(memoryScope string, scope memory.Scope) bool {
	switch scope {
	case memory.ScopeProject, memory.ScopeProjectShared, memory.ScopeBot:
		return true
	case memory.ScopeGlobal:
		return core.NormalizeBotMemoryScope(memoryScope) == core.BotMemoryScopeGlobal
	}
	return false
}

// RememberStoresState reports whether a proposed memory is a snapshot the board
// or chat_read can answer. The rule is deliberately narrow: a chat or run
// reference together with a status word, or a raw jijm label. A decision that
// mentions a chat without claiming its status stays writable.
func RememberStoresState(text string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if lower == "" {
		return false
	}
	if strings.Contains(lower, "jijm.chat=") || strings.Contains(lower, "jijm.run=") {
		return true
	}
	statusWord := false
	for _, word := range []string{"状态", "status", "进行中", "等你", "已完成", "running", "blocked", "waiting", "done", "error", "异常"} {
		if strings.Contains(lower, word) {
			statusWord = true
			break
		}
	}
	if !statusWord {
		return false
	}
	// A chat reference is "chat <id>", "chat/<id>", "会话 <id>" or a run
	// reference; require an 8-hex-looking id so ordinary prose about "the
	// chat" does not trip the rule.
	for _, prefix := range []string{"chat", "会话", "run", "worker", "chat/", "聊天"} {
		at := strings.Index(lower, prefix)
		for at >= 0 {
			rest := strings.TrimLeft(lower[at+len(prefix):], " :：/-")
			if len(rest) >= 8 && isHexPrefix(rest[:8]) {
				return true
			}
			next := strings.Index(lower[at+len(prefix):], prefix)
			if next < 0 {
				break
			}
			at += len(prefix) + next
		}
	}
	return false
}

// isHexPrefix reports whether s is exactly 8 lowercase hex characters.
func isHexPrefix(s string) bool {
	if len(s) != 8 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// RememberEntry turns a remember call into the entry to write. Go stamps
// created, updated, confidence=explicit and the source pointer; the memory
// store stamps the id (and keeps it when it folds the text into a
// near-identical current entry).
func RememberEntry(scope Scope, args RememberArgs, now time.Time) (memory.Entry, error) {
	entryScope := DefaultMemoryScope(scope.Bot.MemoryScope)
	if args.Scope != "" {
		parsed, err := memory.ParseScope(args.Scope)
		if err != nil {
			return memory.Entry{}, err
		}
		entryScope = parsed
	}
	if !MayWriteMemoryScope(scope.Bot.MemoryScope, entryScope) {
		return memory.Entry{}, fmt.Errorf("%w: this bot may not write %s memory", ErrPolicy, entryScope)
	}
	kind, err := memory.ParseKind(args.Kind)
	if err != nil {
		return memory.Entry{}, err
	}
	if RememberStoresState(args.Text) {
		return memory.Entry{}, fmt.Errorf("%w: remember keeps conclusions, not queryable state; use project_board or chat_read", ErrPolicy)
	}
	entry := memory.Entry{
		Scope:      entryScope,
		Kind:       kind,
		Body:       args.Text,
		Tags:       args.Tags,
		Source:     MemorySource(scope.BotChatID, scope.Turn),
		Confidence: memory.ConfidenceExplicit,
		Created:    now.UTC(),
		Updated:    now.UTC(),
	}
	switch entryScope {
	case memory.ScopeProject:
		entry.ProjectID = scope.ProjectID
		entry.BotID = scope.BotID
	case memory.ScopeProjectShared:
		entry.ProjectID = scope.ProjectID
		entry.BotID = ""
	case memory.ScopeBot:
		entry.ProjectID = scope.HomeID
		entry.BotID = scope.BotID
	}
	if err := entry.Validate(); err != nil {
		return memory.Entry{}, err
	}
	return entry, nil
}

// Remember writes one explicit curated memory.
func Remember(r Reader, scope Scope, raw json.RawMessage, now time.Time) (RememberResult, error) {
	args, err := ParseRememberArgs(raw)
	if err != nil {
		return RememberResult{}, err
	}
	entry, err := RememberEntry(scope, args, now)
	if err != nil {
		return RememberResult{}, err
	}
	store, err := r.MemoryStore()
	if err != nil {
		return RememberResult{}, err
	}
	result, err := store.Remember(entry)
	if err != nil {
		return RememberResult{}, err
	}
	written := result.Entry
	return RememberResult{
		ID:         written.ID,
		Scope:      string(written.Scope),
		ProjectID:  written.ProjectID,
		Kind:       string(written.Kind),
		Body:       written.Body,
		Tags:       written.Tags,
		Source:     written.Source,
		Confidence: string(written.Confidence),
		Created:    Time(written.Created),
		Updated:    Time(written.Updated),
		CreatedNew: result.Created,
	}, nil
}

// MemorySearchOptions applies the memory_search scope rule: project by
// default, project scope stays in this project, and global scope is the only
// cross-project read.
func MemorySearchOptions(scope Scope, args MemoryArgs) (memory.SearchOptions, error) {
	searchScope := DefaultMemoryScope(scope.Bot.MemoryScope)
	if args.Scope != "" {
		parsed, err := memory.ParseScope(args.Scope)
		if err != nil {
			return memory.SearchOptions{}, err
		}
		searchScope = parsed
	}
	opts := memory.SearchOptions{
		Scope: searchScope,
		Query: strings.TrimSpace(args.Query),
		Limit: NormalizeLimit(args.Limit, MemoryDefaultLimit, MemoryMaxLimit),
	}
	if opts.Query == "" {
		return memory.SearchOptions{}, fmt.Errorf("%w: query is required", ErrPolicy)
	}
	switch searchScope {
	case memory.ScopeProject:
		opts.ProjectID = scope.ProjectID
		opts.BotID = scope.BotID
	case memory.ScopeProjectShared:
		opts.ProjectID = scope.ProjectID
		opts.BotID = ""
	case memory.ScopeBot:
		opts.ProjectID = scope.HomeID
		opts.BotID = scope.BotID
	}
	return opts, nil
}

// MemorySearch searches curated memory. It is read-only; global scope is the
// only search that may see another project's context.
func MemorySearch(r Reader, scope Scope, raw json.RawMessage) (MemoryResult, error) {
	args, err := ParseMemoryArgs(raw)
	if err != nil {
		return MemoryResult{}, err
	}
	opts, err := MemorySearchOptions(scope, args)
	if err != nil {
		return MemoryResult{}, err
	}
	store, err := r.MemoryStore()
	if err != nil {
		return MemoryResult{}, err
	}
	entries, err := store.Search(opts)
	if err != nil {
		return MemoryResult{}, err
	}
	out := MemoryResult{
		Scope:   string(opts.Scope),
		Query:   opts.Query,
		Count:   len(entries),
		Entries: make([]MemoryHit, 0, len(entries)),
	}
	for _, entry := range entries {
		out.Entries = append(out.Entries, MemoryHit{
			ID:           entry.ID,
			Scope:        string(entry.Scope),
			ProjectID:    entry.ProjectID,
			Kind:         string(entry.Kind),
			Body:         entry.Body,
			Summary:      entry.Summary(160),
			Tags:         entry.Tags,
			Source:       entry.Source,
			Confidence:   string(entry.Confidence),
			Created:      Time(entry.Created),
			Updated:      Time(entry.Updated),
			Active:       entry.Active(),
			ValidTo:      TimePtr(entry.ValidTo),
			SupersededBy: entry.SupersededBy,
		})
	}
	return out, nil
}

// ApplyGoal is the goal_update policy and merge in one pure step. A new goal
// needs a title; an update changes only the fields the call names. Marking a
// goal done needs a new progress conclusion in the same call: that conclusion
// is the report the completion rests on (docs/project-bot.md 6).
func ApplyGoal(goal memory.Goal, args GoalArgs, projectID, source string, now time.Time) (memory.Goal, error) {
	goal.ProjectID = strings.TrimSpace(projectID)
	// A goal's source points at the transcript that created or last changed
	// it, so an update moves it to this call's bot-chat turn.
	goal.Source = source
	if args.Title != nil {
		title := CleanName(*args.Title)
		if title == "" {
			return memory.Goal{}, fmt.Errorf("%w: title cannot be empty", ErrPolicy)
		}
		goal.Title = title
	}
	if args.Status != nil {
		status, err := memory.ParseGoalStatus(*args.Status)
		if err != nil {
			return memory.Goal{}, err
		}
		if status == memory.GoalDone {
			if args.Progress == nil || strings.TrimSpace(*args.Progress) == "" {
				return memory.Goal{}, fmt.Errorf("%w: marking a goal done needs a progress report as evidence", ErrPolicy)
			}
		}
		goal.Status = status
	}
	if goal.Status == "" {
		goal.Status = memory.GoalActive
	}
	if args.Plan != nil {
		plan := make([]memory.PlanStep, 0, len(*args.Plan))
		for _, step := range *args.Plan {
			text := CleanName(step.Text)
			if text == "" {
				return memory.Goal{}, fmt.Errorf("%w: plan steps cannot be empty", ErrPolicy)
			}
			plan = append(plan, memory.PlanStep{Text: text, Done: step.Done})
		}
		goal.Plan = plan
	}
	if args.Progress != nil {
		conclusion := strings.TrimSpace(*args.Progress)
		if conclusion == "" {
			return memory.Goal{}, fmt.Errorf("%w: progress records a conclusion, so it cannot be empty", ErrPolicy)
		}
		goal.Progress = append(goal.Progress, memory.Progress{At: now.UTC(), Conclusion: conclusion})
	}
	if args.LinkedChats != nil {
		goal.Chats = NormalizeRefs(*args.LinkedChats)
	}
	if args.LinkedRuns != nil {
		goal.Runs = NormalizeRefs(*args.LinkedRuns)
	}
	if strings.TrimSpace(goal.Title) == "" {
		return memory.Goal{}, fmt.Errorf("%w: a new goal needs a title", ErrPolicy)
	}
	return goal, nil
}

// SyncGoalCheck is the host hook that keeps a goal's follow-up timer in step
// with its state. The GUI shell schedules it on the bot runtime's engine; the
// headless host forwards it to its timer callbacks.
type SyncGoalCheck func(scope Scope, goal memory.Goal, now time.Time) (time.Time, error)

// GoalUpdate creates or updates one project goal.
func GoalUpdate(r Reader, scope Scope, raw json.RawMessage, now time.Time, sync SyncGoalCheck) (GoalResult, error) {
	args, err := ParseGoalArgs(raw)
	if err != nil {
		return GoalResult{}, err
	}
	if err := validateGoalLinks(r, scope, args); err != nil {
		return GoalResult{}, err
	}
	store, err := r.MemoryStore()
	if err != nil {
		return GoalResult{}, err
	}
	goal := memory.Goal{ProjectID: scope.ProjectID, BotID: scope.BotID, Status: memory.GoalActive}
	created := true
	if args.GoalID != "" {
		existing, err := store.GetGoal(scope.ProjectID, scope.BotID, args.GoalID)
		if err != nil {
			return GoalResult{}, err
		}
		goal = existing
		created = false
	}
	goal, err = ApplyGoal(goal, args, scope.ProjectID, MemorySource(scope.BotChatID, scope.Turn), now)
	if err != nil {
		return GoalResult{}, err
	}
	saved, err := store.SaveGoal(goal)
	if err != nil {
		return GoalResult{}, err
	}
	var nextCheck time.Time
	if sync != nil {
		nextCheck, _ = sync(scope, saved, now)
	}
	out := GoalResult{
		GoalID:      saved.ID,
		ProjectID:   saved.ProjectID,
		Title:       saved.Title,
		Status:      string(saved.Status),
		Plan:        make([]GoalStep, 0, len(saved.Plan)),
		Progress:    make([]string, 0, len(saved.Progress)),
		LinkedChats: saved.Chats,
		LinkedRuns:  saved.Runs,
		Source:      saved.Source,
		Created:     Time(saved.Created),
		Updated:     Time(saved.Updated),
		CreatedNew:  created,
	}
	for _, step := range saved.Plan {
		out.Plan = append(out.Plan, GoalStep{Text: step.Text, Done: step.Done})
	}
	for _, progress := range saved.Progress {
		out.Progress = append(out.Progress, progress.Conclusion)
	}
	if !nextCheck.IsZero() {
		out.NextCheck = Time(nextCheck)
	}
	return out, nil
}

// validateGoalLinks checks that linked chats and runs belong to this project.
// A goal may only point at work this project owns.
func validateGoalLinks(r Reader, scope Scope, args GoalArgs) error {
	if args.LinkedChats != nil {
		for _, id := range *args.LinkedChats {
			if _, err := ChatInScope(r, scope, id); err != nil {
				return err
			}
		}
	}
	if args.LinkedRuns != nil {
		runs := r.Runs()
		for _, id := range *args.LinkedRuns {
			id = strings.TrimSpace(id)
			if id == "" {
				return fmt.Errorf("%w: linked run id is empty", ErrPolicy)
			}
			var found *core.Run
			for i := range runs {
				if runs[i].ID == id {
					found = &runs[i]
					break
				}
			}
			if found == nil {
				return fmt.Errorf("%w: run %q is not loaded", ErrScope, id)
			}
			project := strings.TrimSpace(found.Project)
			if project != "" && project != scope.ProjectID {
				return fmt.Errorf("%w: run %q belongs to project %q", ErrScope, id, project)
			}
			if project == "" && strings.TrimSpace(found.ChatID) != "" {
				if _, err := ChatInScope(r, scope, found.ChatID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
