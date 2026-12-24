package hostcore

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/model"
	"jijm/internal/remote"
)

const oneShotLoopGraceMs = 30_000

// A chat's engine-side activities: what it will do on its own, what it plans
// to do, and what it is running right now. The tracker is the single writer
// for the engine's half of the chip; the app merges the host's half (hc
// workers) at snapshot time. See docs/ryugi/specs/2026-12-10-chat-activity-design.md.
type pendingAgentTool struct {
	engine    string
	name      string
	data      json.RawMessage
	startedAt time.Time
}

type AgentStatusTracker struct {
	version uint64
	pending map[string]pendingAgentTool
	// Grouped by kind on purpose: a todo list's order is the plan's order,
	// so todos must not be sorted with the rest.
	loops []remote.ChatActivity
	todos []remote.ChatActivity
	tasks []remote.ChatActivity
	// taskByTool maps the tool call that started a background task to the
	// activity, so the engine's later notification reaches it.
	taskByTool map[string]string
}

type runtimeAgentStatus = AgentStatusTracker

func (s *AgentStatusTracker) Clear() bool                           { return s.clear() }
func (s *AgentStatusTracker) OnNewUserTurn() bool                   { return s.onNewUserTurn() }
func (s *AgentStatusTracker) HasActiveKeepAlive(now time.Time) bool { return s.hasActiveKeepAlive(now) }
func (s *AgentStatusTracker) OnEvent(engineID string, ev model.TurnEvent, now time.Time) bool {
	return s.onEvent(engineID, ev, now)
}
func (s *AgentStatusTracker) Snapshot(chatID string, now time.Time) remote.ChatAgentStatus {
	return s.snapshot(chatID, now)
}

// bumpVersion advances the status version monotonically, seeding from the
// wall clock so a restarted host never rolls back below a connected client's
// cached version and gets its updates silently dropped.
func (s *runtimeAgentStatus) bumpVersion() {
	now := uint64(time.Now().UnixMilli())
	if s.version < now {
		s.version = now
		return
	}
	s.version++
}

// SeedLoops installs loop activities recovered from the host's own store,
// before the resumed engine has had a chance to call a tool again.
func (s *AgentStatusTracker) SeedLoops(loops []remote.ChatActivity) {
	if len(loops) == 0 {
		return
	}
	s.loops = append([]remote.ChatActivity(nil), loops...)
	s.bumpVersion()
}

// Loops returns the active loops after dropping expired one-shot wakeups.
// The persisted store compares against this to keep only what still exists.
func (s *AgentStatusTracker) Loops(now time.Time) []remote.ChatActivity {
	s.pruneExpired(now)
	if len(s.loops) == 0 {
		return nil
	}
	return append([]remote.ChatActivity(nil), s.loops...)
}

// ClearLoops drops every scheduled loop without touching tasks or the plan.
func (s *AgentStatusTracker) ClearLoops() bool {
	if len(s.loops) == 0 {
		return false
	}
	s.loops = nil
	s.bumpVersion()
	return true
}

func (s *runtimeAgentStatus) clear() bool {
	had := len(s.loops) > 0 || len(s.todos) > 0 || len(s.tasks) > 0
	s.pending = nil
	s.loops = nil
	s.todos = nil
	s.tasks = nil
	s.taskByTool = nil
	if had {
		s.bumpVersion()
	}
	return had
}

// onNewUserTurn drops what the last turn left finished and keeps what is
// still the person's business: running work, scheduled loops and an open plan.
func (s *runtimeAgentStatus) onNewUserTurn() bool {
	changed := false
	if len(s.tasks) > 0 {
		if kept := filterActivities(s.tasks, func(a remote.ChatActivity) bool {
			return a.Status == remote.ChatActivityRunning
		}); len(kept) != len(s.tasks) {
			changed = true
			if len(kept) == 0 {
				s.tasks = nil
			} else {
				s.tasks = kept
			}
		}
	}
	if len(s.todos) > 0 && allTodosDone(s.todos) {
		s.todos = nil
		changed = true
	}
	if changed {
		s.bumpVersion()
	}
	return changed
}

func filterExpiredLoops(loops []remote.ChatActivity, now time.Time) []remote.ChatActivity {
	return filterActivities(loops, func(a remote.ChatActivity) bool {
		return a.ExpiresAtMs == 0 || now.UnixMilli() <= a.ExpiresAtMs+oneShotLoopGraceMs
	})
}

func (s *runtimeAgentStatus) pruneExpired(now time.Time) bool {
	if len(s.loops) == 0 {
		return false
	}
	kept := filterExpiredLoops(s.loops, now)
	if len(kept) == len(s.loops) {
		return false
	}
	s.loops = nil
	if len(kept) > 0 {
		s.loops = kept
	}
	s.bumpVersion()
	return true
}

// hasActiveKeepAlive keeps an idle session from being collected while its own
// work can still report back.
func (s *runtimeAgentStatus) hasActiveKeepAlive(now time.Time) bool {
	s.pruneExpired(now)
	if len(s.loops) > 0 {
		return true
	}
	for _, task := range s.tasks {
		if task.Status == remote.ChatActivityRunning {
			return true
		}
	}
	return false
}

func (s *runtimeAgentStatus) snapshot(chatID string, now time.Time) remote.ChatAgentStatus {
	s.pruneExpired(now)
	activities := make([]remote.ChatActivity, 0, len(s.loops)+len(s.todos)+len(s.tasks))
	// Running work answers "what is happening now", so it reads first; loops
	// and the plan follow; finished work sinks.
	activities = append(activities, filterActivities(s.tasks, func(a remote.ChatActivity) bool {
		return a.Status == remote.ChatActivityRunning
	})...)
	activities = append(activities, s.loops...)
	activities = append(activities, s.todos...)
	activities = append(activities, filterActivities(s.tasks, func(a remote.ChatActivity) bool {
		return a.Status != remote.ChatActivityRunning
	})...)
	return remote.ChatAgentStatus{
		ChatID:     chatID,
		Version:    s.version,
		Activities: activities,
	}
}

// onEvent is the tracker's only entry point: tool starts, tool ends and the
// engine's own task lifecycle notices all arrive here, so a new kind never
// needs a new call site.
func (s *runtimeAgentStatus) onEvent(engineID string, ev model.TurnEvent, now time.Time) bool {
	switch ev.Kind {
	case model.TurnToolStart:
		return s.onToolStart(engineID, ev, now)
	case model.TurnToolEnd:
		return s.onToolEnd(engineID, ev, now)
	case model.TaskUpdate:
		if s.onTaskUpdate(ev) {
			s.bumpVersion()
			return true
		}
		return false
	}
	return false
}

func (s *runtimeAgentStatus) onToolStart(engineID string, ev model.TurnEvent, now time.Time) bool {
	name := strings.TrimSpace(ev.ToolName)
	if name == "" {
		return false
	}
	if !isTrackedAgentTool(name) {
		return false
	}
	if s.pending == nil {
		s.pending = make(map[string]pendingAgentTool)
	}
	if ev.ToolID != "" {
		s.pending[ev.ToolID] = pendingAgentTool{
			engine:    engineID,
			name:      name,
			data:      append(json.RawMessage(nil), ev.Data...),
			startedAt: now,
		}
	}

	changed := false
	switch name {
	case "TodoWrite", "todo_write":
		if todos, ok := parseTodoWriteInput(ev.Data); ok {
			s.todos = todos
			changed = true
		}
	case "update_plan":
		if todos, ok := parseUpdatePlanInput(ev.Data); ok {
			s.todos = todos
			changed = true
		}
	case "Agent", "Task":
		if task, ok := parseClaudeSubagentStart(engineID, name, ev.ToolID, ev.Data, now); ok {
			changed = s.upsertTask(task)
			s.linkTask(ev.ToolID, task.ID)
		}
	case "invoke_subagent":
		if task, ok := parseAgySubagentStart(engineID, name, ev.ToolID, ev.Data, now); ok {
			changed = s.upsertTask(task)
			s.linkTask(ev.ToolID, task.ID)
		}
	case "swarm":
		if task, ok := parseAgySwarmAdd(engineID, ev.ToolID, ev.Data, now); ok {
			changed = s.upsertTask(task)
			s.linkTask(ev.ToolID, task.ID)
		}
	}
	if changed {
		s.bumpVersion()
	}
	return changed
}

func (s *runtimeAgentStatus) onToolEnd(engineID string, ev model.TurnEvent, now time.Time) bool {
	if ev.ToolID == "" || s.pending == nil {
		return false
	}
	pend, ok := s.pending[ev.ToolID]
	if !ok {
		return false
	}
	delete(s.pending, ev.ToolID)

	failed := ev.Status == model.Failed
	changed := false
	switch pend.name {
	case "CronCreate":
		if !failed {
			if loop, ok := parseClaudeCronCreate(pend.engine, ev.ToolID, pend.data, ev.Structured, ev.Data, now); ok {
				changed = s.upsertLoop(loop)
			}
		}
	case "CronDelete":
		if !failed {
			if id := extractJSONField(pend.data, "id", "job_id", "jobId"); id != "" {
				changed = s.removeActivity(&s.loops, id)
			}
		}
	case "CronList":
		if !failed {
			if jobs, ok := parseClaudeCronList(pend.engine, ev.Structured, ev.Data, now); ok {
				changed = s.reconcileCronLoops(jobs)
			}
		}
	case "ScheduleWakeup":
		if !failed {
			if wakeupStop(pend.data) {
				changed = s.clearWakeupLoops()
			} else if loop, ok := parseClaudeWakeup(pend.engine, ev.ToolID, pend.data, ev.Structured, now); ok {
				changed = s.replaceWakeupLoop(loop)
			}
		}
	case "schedule":
		if !failed {
			if loop, ok := parseAgySchedule(pend.engine, ev.ToolID, pend.data, ev.Structured, ev.Data, now); ok {
				changed = s.upsertLoop(loop)
			}
		}
	case "manage_task":
		if !failed {
			action := strings.ToLower(extractJSONField(pend.data, "Action", "action"))
			taskID := extractJSONField(pend.data, "TaskId", "task_id", "taskId")
			if action == "kill" && taskID != "" {
				changed = s.removeActivity(&s.loops, taskID)
			}
		}
	case "TaskCreate":
		if !failed {
			if todo, ok := parseClaudeTaskCreate(ev.ToolID, pend.data, ev.Structured, ev.Data); ok {
				changed = s.upsertTodo(todo)
			}
		}
	case "TaskUpdate":
		if !failed {
			changed = s.applyClaudeTaskUpdate(pend.data)
		}
	case "TaskList":
		if !failed {
			if todos, ok := parseClaudeTaskList(ev.Structured, ev.Data); ok {
				s.todos = todos
				changed = true
			}
		}
	case "Agent", "Task":
		changed = s.finishClaudeSubagent(ev.ToolID, pend.data, ev.Structured, ev.Data, failed)
	case "TaskStop":
		if !failed {
			if id := extractJSONField(pend.data, "task_id", "taskId", "id"); id != "" {
				changed = s.setTaskStatus(id, remote.ChatActivityCancelled)
			}
		}
	case "invoke_subagent":
		changed = s.finishAgySubagent(ev.ToolID, ev.Structured, ev.Data, failed)
	case "manage_subagents":
		if !failed {
			changed = s.applyAgyManageSubagents(pend.data)
		}
	case "swarm":
		if !failed {
			action := strings.ToLower(extractJSONField(pend.data, "action"))
			name := extractJSONField(pend.data, "name")
			if action == "kill" && name != "" {
				changed = s.setTaskStatus(name, remote.ChatActivityCancelled)
			}
		}
	case "Bash", "Monitor":
		changed = s.startBackgroundTask(ev.ToolID, pend, ev, now)
	}
	if changed {
		s.bumpVersion()
	}
	return changed
}

// startBackgroundTask reads the engine's own words out of a tool result to
// learn that a command kept running after the call returned. A Bash call that
// finished inside the turn says nothing of the sort and starts no activity.
func (s *runtimeAgentStatus) startBackgroundTask(toolID string, pend pendingAgentTool, ev model.TurnEvent, now time.Time) bool {
	if ev.Status == model.Failed {
		return false
	}
	started, ok := parseBackgroundStart(pend.name, ev.Structured, ev.Data)
	if !ok {
		return false
	}
	command := truncateAgentSummary(extractJSONField(pend.data, "command", "Command"), 240)
	title := truncateAgentSummary(extractJSONField(pend.data, "description", "Description", "command", "Command"), 80)
	detail := command
	if started.expiresIn != "" {
		detail = command
		if detail == "" {
			detail = "事件流"
		}
		detail += " · " + started.expiresIn
	}
	task := remote.ChatActivity{
		ID:          started.id,
		Kind:        remote.ChatActivityTask,
		Tool:        pend.name,
		Status:      remote.ChatActivityRunning,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      pend.engine,
		Title:       title,
		Detail:      detail,
		CreatedAtMs: now.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "TaskStop", ID: started.id},
	}
	s.linkTask(toolID, task.ID)
	return s.upsertTask(task)
}

// onTaskUpdate applies a lifecycle notice to the activity the tool call
// started, and to nothing else: an id it has never seen is not rendered.
func (s *runtimeAgentStatus) onTaskUpdate(ev model.TurnEvent) bool {
	id := s.taskIDForTool(ev.ToolID)
	if id == "" {
		id = strings.TrimSpace(ev.TaskID)
	}
	if id == "" {
		return false
	}
	status := remote.ChatActivityDone
	switch ev.Status {
	case model.Failed:
		status = remote.ChatActivityFailed
	case model.Canceled:
		status = remote.ChatActivityCancelled
	}
	changed := s.setTaskStatus(id, status)
	if s.taskByTool != nil && ev.ToolID != "" {
		delete(s.taskByTool, ev.ToolID)
	}
	return changed
}

func (s *runtimeAgentStatus) taskIDForTool(toolID string) string {
	if s.taskByTool == nil || toolID == "" {
		return ""
	}
	return s.taskByTool[toolID]
}

func (s *runtimeAgentStatus) linkTask(toolID, taskID string) {
	if toolID == "" || taskID == "" {
		return
	}
	if s.taskByTool == nil {
		s.taskByTool = make(map[string]string)
	}
	s.taskByTool[toolID] = taskID
}

func (s *runtimeAgentStatus) relinkTask(fromID, toID string) {
	if fromID == "" || toID == "" || fromID == toID {
		return
	}
	idx := slices.IndexFunc(s.tasks, func(a remote.ChatActivity) bool { return a.ID == fromID })
	if idx < 0 {
		return
	}
	s.tasks[idx].ID = toID
	if stop := s.tasks[idx].Stop; stop != nil {
		stop.ID = toID
	}
	for tool, id := range s.taskByTool {
		if id == fromID {
			s.taskByTool[tool] = toID
		}
	}
}

func (s *runtimeAgentStatus) upsertTask(task remote.ChatActivity) bool {
	for i := range s.tasks {
		if s.tasks[i].ID != task.ID {
			continue
		}
		// The tool call's own first row carries the role and prompt; the
		// engine's later id (agent id, task id) carries only the lifecycle.
		next := s.tasks[i]
		next.Status = task.Status
		if task.Title != "" {
			next.Title = task.Title
		}
		if task.Detail != "" {
			next.Detail = task.Detail
		}
		if task.Stop != nil {
			next.Stop = task.Stop
		}
		if next == s.tasks[i] {
			return false
		}
		s.tasks[i] = next
		return true
	}
	s.tasks = append(s.tasks, task)
	return true
}

func (s *runtimeAgentStatus) setTaskStatus(id string, status string) bool {
	for i := range s.tasks {
		if s.tasks[i].ID != id && !strings.EqualFold(s.tasks[i].Title, id) {
			continue
		}
		if s.tasks[i].Status == status {
			return false
		}
		s.tasks[i].Status = status
		return true
	}
	return false
}

func (s *runtimeAgentStatus) upsertLoop(loop remote.ChatActivity) bool {
	for i := range s.loops {
		if s.loops[i].ID == loop.ID {
			if sameLoopActivity(s.loops[i], loop) {
				return false
			}
			s.loops[i] = loop
			return true
		}
	}
	s.loops = append(s.loops, loop)
	return true
}

func (s *runtimeAgentStatus) replaceWakeupLoop(loop remote.ChatActivity) bool {
	kept := filterActivities(s.loops, func(a remote.ChatActivity) bool { return a.Tool != "ScheduleWakeup" })
	before := slices.Clone(s.loops)
	if len(kept) == 0 {
		s.loops = []remote.ChatActivity{loop}
	} else {
		s.loops = append(kept, loop)
	}
	return !sameLoopActivities(before, s.loops)
}

func (s *runtimeAgentStatus) clearWakeupLoops() bool {
	kept := filterActivities(s.loops, func(a remote.ChatActivity) bool { return a.Tool != "ScheduleWakeup" })
	if len(kept) == len(s.loops) {
		return false
	}
	if len(kept) == 0 {
		s.loops = nil
	} else {
		s.loops = kept
	}
	return true
}

func wakeupStop(input json.RawMessage) bool {
	var in struct {
		Stop bool `json:"stop"`
	}
	return json.Unmarshal(input, &in) == nil && in.Stop
}

func (s *runtimeAgentStatus) reconcileCronLoops(jobs []remote.ChatActivity) bool {
	next := filterActivities(s.loops, func(a remote.ChatActivity) bool { return a.Tool == "ScheduleWakeup" })
	next = append(next, jobs...)
	if sameLoopActivities(s.loops, next) {
		return false
	}
	if len(next) == 0 {
		s.loops = nil
	} else {
		s.loops = next
	}
	return true
}

func (s *runtimeAgentStatus) upsertTodo(todo remote.ChatActivity) bool {
	for i := range s.todos {
		if s.todos[i].ID == todo.ID {
			if s.todos[i] == todo {
				return false
			}
			s.todos[i] = todo
			return true
		}
	}
	s.todos = append(s.todos, todo)
	return true
}

func (s *runtimeAgentStatus) removeActivity(list *[]remote.ChatActivity, id string) bool {
	i := slices.IndexFunc(*list, func(a remote.ChatActivity) bool { return a.ID == id })
	if i < 0 {
		return false
	}
	*list = slices.Delete(*list, i, i+1)
	if len(*list) == 0 {
		*list = nil
	}
	return true
}

func (s *runtimeAgentStatus) finishClaudeSubagent(toolID string, input, structured, output json.RawMessage, failed bool) bool {
	idx := slices.IndexFunc(s.tasks, func(a remote.ChatActivity) bool { return a.ID == toolID })
	if idx < 0 {
		return false
	}
	if failed {
		return s.setTaskStatus(toolID, remote.ChatActivityFailed)
	}
	var in struct {
		RunInBackground bool `json:"run_in_background"`
	}
	_ = json.Unmarshal(input, &in)
	if !in.RunInBackground {
		return s.setTaskStatus(toolID, remote.ChatActivityDone)
	}
	if newID := extractIDFromOutput(structured, output, "agentId", "agent_id", "taskId", "task_id", "id"); newID != "" {
		s.relinkTask(toolID, newID)
		return true
	}
	return false
}

func (s *runtimeAgentStatus) finishAgySubagent(toolID string, structured, output json.RawMessage, failed bool) bool {
	idx := slices.IndexFunc(s.tasks, func(a remote.ChatActivity) bool { return a.ID == toolID })
	if idx < 0 {
		return false
	}
	if failed {
		return s.setTaskStatus(toolID, remote.ChatActivityFailed)
	}
	if newID := extractIDFromOutput(structured, output, "conversationId", "conversation_id", "id"); newID != "" {
		s.relinkTask(toolID, newID)
		return true
	}
	return false
}

func (s *runtimeAgentStatus) applyAgyManageSubagents(input json.RawMessage) bool {
	var in struct {
		Action          string   `json:"Action"`
		ConversationIds []string `json:"ConversationIds"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	changed := false
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "kill_all":
		for i := range s.tasks {
			if s.tasks[i].Status == remote.ChatActivityRunning {
				s.tasks[i].Status = remote.ChatActivityCancelled
				changed = true
			}
		}
	case "kill":
		for _, id := range in.ConversationIds {
			if s.setTaskStatus(id, remote.ChatActivityCancelled) {
				changed = true
			}
		}
	}
	return changed
}

// backgroundStart is what a tool result says about work that outlived the
// call: its engine task id, and how long a monitor stream will live.
type backgroundStart struct {
	id        string
	expiresIn string
}

var (
	backgroundIDRe = regexp.MustCompile(`(?i)running in background with ID:\s*([A-Za-z0-9_-]+)`)
	monitorRe      = regexp.MustCompile(`(?i)Monitor started \(task ([A-Za-z0-9_-]+)(?:,\s*expires in ([^,)]+))?`)
)

func parseBackgroundStart(tool string, structured, output json.RawMessage) (backgroundStart, bool) {
	for _, raw := range []json.RawMessage{structured, output} {
		if len(raw) == 0 {
			continue
		}
		text := string(raw)
		var decoded string
		if json.Unmarshal(raw, &decoded) == nil && decoded != "" {
			text = decoded
		}
		var decodedList []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &decodedList) == nil {
			for _, block := range decodedList {
				if block.Text != "" {
					text = block.Text
				}
			}
		}
		if strings.EqualFold(tool, "Monitor") {
			if m := monitorRe.FindStringSubmatch(text); len(m) >= 2 {
				expires := ""
				if len(m) > 2 {
					expires = strings.TrimSpace(m[2])
				}
				return backgroundStart{id: m[1], expiresIn: expires}, true
			}
		}
		if m := backgroundIDRe.FindStringSubmatch(text); len(m) == 2 {
			return backgroundStart{id: m[1]}, true
		}
	}
	return backgroundStart{}, false
}

func parseClaudeCronCreate(engineID, toolID string, input, structured, output json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	var in struct {
		Cron      string `json:"cron"`
		Prompt    string `json:"prompt"`
		Recurring *bool  `json:"recurring"`
		Durable   bool   `json:"durable"`
	}
	if json.Unmarshal(input, &in) != nil {
		return remote.ChatActivity{}, false
	}
	var meta struct {
		MaxAgeMs int64 `json:"maxAgeMs"`
		Durable  *bool `json:"durable"`
	}
	if len(structured) > 0 {
		_ = json.Unmarshal(structured, &meta)
	}
	prompt := strings.TrimSpace(in.Prompt)
	cronExpr := strings.TrimSpace(in.Cron)
	if prompt == "" && cronExpr == "" {
		return remote.ChatActivity{}, false
	}
	recurring := true
	if in.Recurring != nil {
		recurring = *in.Recurring
	}
	durable := in.Durable
	if meta.Durable != nil {
		durable = *meta.Durable
	} else if !durable && strings.Contains(runtimeContentText(output), "Persisted to .claude/scheduled_tasks.json") {
		durable = true
	}
	id := extractIDFromOutput(structured, output, "id", "jobId", "job_id")
	if id == "" {
		id = toolID
	}
	human := extractIDFromOutput(structured, output, "humanSchedule", "human_schedule", "schedule")
	if human == "" {
		human = formatCronSchedule(cronExpr, recurring)
	}
	expiresAt := int64(0)
	if meta.MaxAgeMs > 0 {
		expiresAt = now.Add(time.Duration(meta.MaxAgeMs) * time.Millisecond).UnixMilli()
	} else if m := cronExpireRe.FindStringSubmatch(runtimeContentText(output)); len(m) == 2 {
		if days, err := strconv.Atoi(m[1]); err == nil && days > 0 {
			expiresAt = now.Add(time.Duration(days) * 24 * time.Hour).UnixMilli()
		}
	}
	return remote.ChatActivity{
		ID:          id,
		Kind:        remote.ChatActivityLoop,
		Tool:        "CronCreate",
		Status:      remote.ChatActivityPending,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       truncateAgentSummary(prompt, 160),
		Detail:      cronExpr,
		Schedule:    human,
		Recurring:   recurring,
		Durable:     durable,
		CreatedAtMs: now.UnixMilli(),
		ExpiresAtMs: expiresAt,
		Stop:        &remote.ChatStop{Tool: "CronDelete", ID: id},
	}, true
}

func parseClaudeCronList(engineID string, structured, output json.RawMessage, now time.Time) ([]remote.ChatActivity, bool) {
	for _, raw := range []json.RawMessage{structured, output} {
		if len(raw) == 0 {
			continue
		}
		var payload struct {
			Jobs []struct {
				ID            string `json:"id"`
				Cron          string `json:"cron"`
				Prompt        string `json:"prompt"`
				HumanSchedule string `json:"humanSchedule"`
				Recurring     *bool  `json:"recurring"`
				Durable       bool   `json:"durable"`
			} `json:"jobs"`
		}
		if json.Unmarshal(raw, &payload) == nil && payload.Jobs != nil {
			out := make([]remote.ChatActivity, 0, len(payload.Jobs))
			for _, job := range payload.Jobs {
				recurring := true
				if job.Recurring != nil {
					recurring = *job.Recurring
				}
				sched := strings.TrimSpace(job.HumanSchedule)
				if sched == "" {
					sched = formatCronSchedule(job.Cron, recurring)
				}
				out = append(out, remote.ChatActivity{
					ID:          job.ID,
					Kind:        remote.ChatActivityLoop,
					Tool:        "CronCreate",
					Status:      remote.ChatActivityPending,
					Source:      remote.ChatActivitySourceEngine,
					Engine:      engineID,
					Title:       truncateAgentSummary(job.Prompt, 160),
					Detail:      strings.TrimSpace(job.Cron),
					Schedule:    sched,
					Recurring:   recurring,
					Durable:     job.Durable,
					CreatedAtMs: now.UnixMilli(),
					Stop:        &remote.ChatStop{Tool: "CronDelete", ID: job.ID},
				})
			}
			return out, true
		}
	}
	return nil, false
}

func parseClaudeWakeup(engineID, toolID string, input, structured json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	var in struct {
		DelaySeconds int    `json:"delaySeconds"`
		Reason       string `json:"reason"`
		Prompt       string `json:"prompt"`
	}
	if json.Unmarshal(input, &in) != nil || in.DelaySeconds <= 0 {
		return remote.ChatActivity{}, false
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(in.Reason)
	}
	if prompt == "" {
		prompt = "定时唤醒检查"
	}
	// Claude Code rounds the wakeup up to the next wall-clock minute and
	// returns the exact scheduledFor. Deriving expiry from the requested
	// delay alone drops the loop up to a minute before it actually fires.
	fireAt := now.Add(time.Duration(in.DelaySeconds) * time.Second)
	var meta struct {
		ScheduledFor int64 `json:"scheduledFor"`
	}
	if len(structured) > 0 && json.Unmarshal(structured, &meta) == nil && meta.ScheduledFor > 0 {
		fireAt = time.UnixMilli(meta.ScheduledFor)
	}
	return remote.ChatActivity{
		ID:          toolID,
		Kind:        remote.ChatActivityLoop,
		Tool:        "ScheduleWakeup",
		Status:      remote.ChatActivityPending,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       truncateAgentSummary(prompt, 160),
		Detail:      fmt.Sprintf("%ds", in.DelaySeconds),
		Schedule:    formatDurationSchedule(in.DelaySeconds),
		CreatedAtMs: now.UnixMilli(),
		ExpiresAtMs: fireAt.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "ScheduleWakeup", ID: toolID},
	}, true
}

func parseAgySchedule(engineID, toolID string, input, structured, output json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	var in struct {
		CronExpression  string `json:"CronExpression"`
		DurationSeconds int    `json:"DurationSeconds"`
		Prompt          string `json:"Prompt"`
	}
	if json.Unmarshal(input, &in) != nil {
		return remote.ChatActivity{}, false
	}
	cronExpr := strings.TrimSpace(in.CronExpression)
	prompt := strings.TrimSpace(in.Prompt)
	if cronExpr == "" && in.DurationSeconds <= 0 {
		return remote.ChatActivity{}, false
	}
	id := extractIDFromOutput(structured, output, "TaskId", "taskId", "task_id", "id")
	if id == "" {
		id = toolID
	}
	loop := remote.ChatActivity{
		ID:          id,
		Kind:        remote.ChatActivityLoop,
		Tool:        "schedule",
		Status:      remote.ChatActivityPending,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       truncateAgentSummary(prompt, 160),
		CreatedAtMs: now.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "manage_task", ID: id},
	}
	if cronExpr != "" {
		loop.Recurring = true
		loop.Detail = cronExpr
		loop.Schedule = formatCronSchedule(cronExpr, true)
		return loop, true
	}
	loop.Detail = fmt.Sprintf("%ds", in.DurationSeconds)
	loop.Schedule = formatDurationSchedule(in.DurationSeconds)
	loop.ExpiresAtMs = now.Add(time.Duration(in.DurationSeconds) * time.Second).UnixMilli()
	return loop, true
}

func parseTodoWriteInput(input json.RawMessage) ([]remote.ChatActivity, bool) {
	var in struct {
		Todos []struct {
			ID         string `json:"id"`
			Content    string `json:"content"`
			Status     string `json:"status"`
			ActiveForm string `json:"activeForm"`
		} `json:"todos"`
	}
	if json.Unmarshal(input, &in) != nil || in.Todos == nil {
		return nil, false
	}
	out := make([]remote.ChatActivity, 0, len(in.Todos))
	for i, item := range in.Todos {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = fmt.Sprintf("todo-%d", i+1)
		}
		out = append(out, todoActivity(id, content, item.ActiveForm, item.Status))
	}
	return out, true
}

func parseUpdatePlanInput(input json.RawMessage) ([]remote.ChatActivity, bool) {
	var in struct {
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
	}
	if json.Unmarshal(input, &in) != nil || in.Plan == nil {
		return nil, false
	}
	out := make([]remote.ChatActivity, 0, len(in.Plan))
	for i, item := range in.Plan {
		step := strings.TrimSpace(item.Step)
		if step == "" {
			continue
		}
		out = append(out, todoActivity(fmt.Sprintf("plan-%d", i+1), step, "", item.Status))
	}
	return out, true
}

func todoActivity(id, content, activeForm, status string) remote.ChatActivity {
	detail := strings.TrimSpace(activeForm)
	return remote.ChatActivity{
		ID:     id,
		Kind:   remote.ChatActivityTodo,
		Tool:   "todo",
		Status: normalizeTodoStatus(status),
		Source: remote.ChatActivitySourceEngine,
		Title:  truncateAgentSummary(content, 200),
		Detail: truncateAgentSummary(detail, 200),
	}
}

func parseClaudeTaskCreate(toolID string, input, structured, output json.RawMessage) (remote.ChatActivity, bool) {
	var in struct {
		Subject    string `json:"subject"`
		ActiveForm string `json:"activeForm"`
	}
	if json.Unmarshal(input, &in) != nil || strings.TrimSpace(in.Subject) == "" {
		return remote.ChatActivity{}, false
	}
	id := extractIDFromOutput(structured, output, "taskId", "task_id", "id")
	if id == "" {
		id = toolID
	}
	return todoActivity(id, in.Subject, in.ActiveForm, "pending"), true
}

func (s *runtimeAgentStatus) applyClaudeTaskUpdate(input json.RawMessage) bool {
	var in struct {
		TaskID     string `json:"taskId"`
		ID         string `json:"id"`
		Subject    string `json:"subject"`
		Status     string `json:"status"`
		ActiveForm string `json:"activeForm"`
	}
	if json.Unmarshal(input, &in) != nil {
		return false
	}
	id := strings.TrimSpace(in.TaskID)
	if id == "" {
		id = strings.TrimSpace(in.ID)
	}
	if id == "" {
		return false
	}
	idx := slices.IndexFunc(s.todos, func(t remote.ChatActivity) bool { return t.ID == id })
	if strings.EqualFold(strings.TrimSpace(in.Status), "deleted") {
		if idx < 0 {
			return false
		}
		s.todos = slices.Delete(s.todos, idx, idx+1)
		if len(s.todos) == 0 {
			s.todos = nil
		}
		return true
	}
	if idx < 0 {
		if strings.TrimSpace(in.Subject) == "" {
			return false
		}
		s.todos = append(s.todos, todoActivity(id, in.Subject, in.ActiveForm, in.Status))
		return true
	}
	if subj := strings.TrimSpace(in.Subject); subj != "" {
		s.todos[idx].Title = truncateAgentSummary(subj, 200)
	}
	if st := strings.TrimSpace(in.Status); st != "" {
		s.todos[idx].Status = normalizeTodoStatus(st)
	}
	if af := strings.TrimSpace(in.ActiveForm); af != "" {
		s.todos[idx].Detail = truncateAgentSummary(af, 200)
	}
	return true
}

func parseClaudeTaskList(structured, output json.RawMessage) ([]remote.ChatActivity, bool) {
	for _, raw := range []json.RawMessage{structured, output} {
		if len(raw) == 0 {
			continue
		}
		var payload struct {
			Tasks []struct {
				ID         string `json:"id"`
				Subject    string `json:"subject"`
				Status     string `json:"status"`
				ActiveForm string `json:"activeForm"`
			} `json:"tasks"`
		}
		if json.Unmarshal(raw, &payload) == nil && payload.Tasks != nil {
			out := make([]remote.ChatActivity, 0, len(payload.Tasks))
			for _, t := range payload.Tasks {
				if strings.EqualFold(t.Status, "deleted") || strings.TrimSpace(t.Subject) == "" {
					continue
				}
				out = append(out, todoActivity(t.ID, t.Subject, t.ActiveForm, t.Status))
			}
			return out, true
		}
	}
	return nil, false
}

func parseClaudeSubagentStart(engineID, tool, toolID string, input json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	if toolID == "" {
		return remote.ChatActivity{}, false
	}
	var in struct {
		Description     string `json:"description"`
		SubagentType    string `json:"subagent_type"`
		Prompt          string `json:"prompt"`
		RunInBackground bool   `json:"run_in_background"`
	}
	_ = json.Unmarshal(input, &in)
	role := strings.TrimSpace(in.SubagentType)
	if role == "" {
		role = strings.TrimSpace(in.Description)
	}
	if role == "" {
		role = "Subagent"
	}
	prompt := strings.TrimSpace(in.Description)
	if prompt == "" {
		prompt = strings.TrimSpace(in.Prompt)
	}
	return remote.ChatActivity{
		ID:          toolID,
		Kind:        remote.ChatActivityTask,
		Tool:        tool,
		Status:      remote.ChatActivityRunning,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       truncateAgentSummary(role, 80),
		Detail:      truncateAgentSummary(prompt, 200),
		CreatedAtMs: now.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "TaskStop", ID: toolID},
	}, true
}

func parseAgySubagentStart(engineID, tool, toolID string, input json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	if toolID == "" {
		return remote.ChatActivity{}, false
	}
	var in struct {
		Role     string `json:"Role"`
		TypeName string `json:"TypeName"`
		Prompt   string `json:"Prompt"`
	}
	_ = json.Unmarshal(input, &in)
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = strings.TrimSpace(in.TypeName)
	}
	if role == "" {
		role = "Subagent"
	}
	return remote.ChatActivity{
		ID:          toolID,
		Kind:        remote.ChatActivityTask,
		Tool:        tool,
		Status:      remote.ChatActivityRunning,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       truncateAgentSummary(role, 80),
		Detail:      truncateAgentSummary(strings.TrimSpace(in.Prompt), 200),
		CreatedAtMs: now.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "manage_subagents", ID: toolID},
	}, true
}

func parseAgySwarmAdd(engineID, toolID string, input json.RawMessage, now time.Time) (remote.ChatActivity, bool) {
	var in struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		Brief  string `json:"brief"`
	}
	if json.Unmarshal(input, &in) != nil || !strings.EqualFold(strings.TrimSpace(in.Action), "add") {
		return remote.ChatActivity{}, false
	}
	id := strings.TrimSpace(in.Name)
	if id == "" {
		id = toolID
	}
	return remote.ChatActivity{
		ID:          id,
		Kind:        remote.ChatActivityTask,
		Tool:        "swarm",
		Status:      remote.ChatActivityRunning,
		Source:      remote.ChatActivitySourceEngine,
		Engine:      engineID,
		Title:       id,
		Detail:      truncateAgentSummary(strings.TrimSpace(in.Brief), 200),
		CreatedAtMs: now.UnixMilli(),
		Stop:        &remote.ChatStop{Tool: "swarm", ID: id},
	}, true
}

// normalizeTodoStatus keeps the engine's plan words but lands them on the one
// lifecycle every activity shares.
func normalizeTodoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done":
		return remote.ChatActivityDone
	case "in_progress", "inprogress", "running":
		return remote.ChatActivityRunning
	default:
		return remote.ChatActivityPending
	}
}

func allTodosDone(todos []remote.ChatActivity) bool {
	if len(todos) == 0 {
		return false
	}
	for _, t := range todos {
		if t.Status != remote.ChatActivityDone {
			return false
		}
	}
	return true
}

func filterActivities(in []remote.ChatActivity, keep func(remote.ChatActivity) bool) []remote.ChatActivity {
	if len(in) == 0 {
		return nil
	}
	out := make([]remote.ChatActivity, 0, len(in))
	for _, a := range in {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
}

func formatCronSchedule(expr string, recurring bool) string {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		if expr == "" {
			return "定时任务"
		}
		return expr
	}
	min, hour, dom, mon, dow := fields[0], fields[1], fields[2], fields[3], fields[4]
	if (dom == "*" || dom == "*/1") && mon == "*" && dow == "*" {
		if strings.HasPrefix(min, "*/") && hour == "*" {
			if n, err := strconv.Atoi(strings.TrimPrefix(min, "*/")); err == nil && n > 0 {
				return fmt.Sprintf("每 %d 分钟", n)
			}
		}
		if min == "0" && strings.HasPrefix(hour, "*/") {
			if n, err := strconv.Atoi(strings.TrimPrefix(hour, "*/")); err == nil && n > 0 {
				return fmt.Sprintf("每 %d 小时", n)
			}
		}
		if m, err1 := strconv.Atoi(min); err1 == nil {
			if h, err2 := strconv.Atoi(hour); err2 == nil {
				if recurring {
					return fmt.Sprintf("每天 %02d:%02d", h, m)
				}
				return fmt.Sprintf("%02d:%02d（单次）", h, m)
			}
		}
	}
	return expr
}

func formatDurationSchedule(seconds int) string {
	if seconds <= 0 {
		return "单次定时"
	}
	if seconds < 60 {
		return fmt.Sprintf("%d 秒后（单次）", seconds)
	}
	if seconds%3600 == 0 {
		return fmt.Sprintf("%d 小时后（单次）", seconds/3600)
	}
	if seconds%60 == 0 {
		return fmt.Sprintf("%d 分钟后（单次）", seconds/60)
	}
	return fmt.Sprintf("%d 分 %d 秒后（单次）", seconds/60, seconds%60)
}

func truncateAgentSummary(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}

func extractJSONField(raw json.RawMessage, keys ...string) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	for _, key := range keys {
		if v, ok := obj[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

var (
	idTokenRe    = regexp.MustCompile(`(?i)\b(?:id|job_id|task_id|conversation_id)\s*[:=]\s*["']?([a-zA-Z0-9_-]{3,})["']?`)
	cronJobRe    = regexp.MustCompile(`(?i)\b(?:recurring|one-shot)\s+job\s+([a-zA-Z0-9_-]{3,})`)
	cronExpireRe = regexp.MustCompile(`(?i)auto-expires after\s+(\d+)\s+days?`)
)

func extractIDFromOutput(structured, output json.RawMessage, keys ...string) string {
	for _, raw := range []json.RawMessage{structured, output} {
		if s := extractJSONField(raw, keys...); s != "" {
			return s
		}
		var text string
		if json.Unmarshal(raw, &text) == nil && text != "" {
			// Try JSON encoded inside text string.
			if s := extractJSONField(json.RawMessage(text), keys...); s != "" {
				return s
			}
			if m := idTokenRe.FindStringSubmatch(text); len(m) == 2 {
				return m[1]
			}
			if m := cronJobRe.FindStringSubmatch(text); len(m) == 2 {
				return m[1]
			}
		}
	}
	return ""
}

func isTrackedAgentTool(name string) bool {
	switch name {
	case "CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
		"schedule", "manage_task",
		"TodoWrite", "todo_write", "update_plan", "TaskCreate", "TaskUpdate", "TaskList",
		"Agent", "Task", "TaskStop",
		"invoke_subagent", "manage_subagents", "swarm",
		"Bash", "Monitor":
		return true
	}
	return false
}
