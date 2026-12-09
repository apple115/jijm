package mobilehost

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"jijm/internal/engine"
	"jijm/internal/remote"
)

const oneShotLoopGraceMs = 30_000

type pendingAgentTool struct {
	engine    string
	name      string
	data      json.RawMessage
	startedAt time.Time
}

type AgentStatusTracker struct {
	version   uint64
	pending   map[string]pendingAgentTool
	loops     []remote.ChatLoop
	todos     []remote.ChatTodo
	subagents []remote.ChatSubagent
}

type runtimeAgentStatus = AgentStatusTracker

func (s *AgentStatusTracker) Clear() bool                           { return s.clear() }
func (s *AgentStatusTracker) OnNewUserTurn() bool                   { return s.onNewUserTurn() }
func (s *AgentStatusTracker) HasActiveKeepAlive(now time.Time) bool { return s.hasActiveKeepAlive(now) }
func (s *AgentStatusTracker) Snapshot(chatID string, now time.Time) remote.ChatAgentStatus {
	return s.snapshot(chatID, now)
}
func (s *AgentStatusTracker) OnToolStart(engineID string, ev engine.Event, now time.Time) bool {
	return s.onToolStart(engineID, ev, now)
}
func (s *AgentStatusTracker) OnToolEnd(engineID string, ev engine.Event, now time.Time) bool {
	return s.onToolEnd(engineID, ev, now)
}

func (s *runtimeAgentStatus) clear() bool {
	had := len(s.loops) > 0 || len(s.todos) > 0 || len(s.subagents) > 0
	s.pending = nil
	s.loops = nil
	s.todos = nil
	s.subagents = nil
	if had {
		s.version++
	}
	return had
}

func (s *runtimeAgentStatus) onNewUserTurn() bool {
	changed := false
	if len(s.subagents) > 0 {
		kept := s.subagents[:0]
		for _, ag := range s.subagents {
			if ag.Status == "running" {
				kept = append(kept, ag)
			} else {
				changed = true
			}
		}
		if len(kept) == 0 {
			s.subagents = nil
		} else {
			s.subagents = kept
		}
	}
	if len(s.todos) > 0 && allTodosCompleted(s.todos) {
		s.todos = nil
		changed = true
	}
	if changed {
		s.version++
	}
	return changed
}

func (s *runtimeAgentStatus) pruneExpired(now time.Time) bool {
	if len(s.loops) == 0 {
		return false
	}
	nowMs := now.UnixMilli()
	kept := s.loops[:0]
	changed := false
	for _, loop := range s.loops {
		if loop.ExpiresAtMs > 0 && nowMs > loop.ExpiresAtMs+oneShotLoopGraceMs {
			changed = true
			continue
		}
		kept = append(kept, loop)
	}
	if changed {
		if len(kept) == 0 {
			s.loops = nil
		} else {
			s.loops = kept
		}
		s.version++
	}
	return changed
}

func (s *runtimeAgentStatus) hasActiveKeepAlive(now time.Time) bool {
	s.pruneExpired(now)
	if len(s.loops) > 0 {
		return true
	}
	for _, ag := range s.subagents {
		if ag.Status == "running" && ag.Background {
			return true
		}
	}
	return false
}

func (s *runtimeAgentStatus) snapshot(chatID string, now time.Time) remote.ChatAgentStatus {
	s.pruneExpired(now)
	loops := make([]remote.ChatLoop, len(s.loops))
	copy(loops, s.loops)
	todos := make([]remote.ChatTodo, len(s.todos))
	copy(todos, s.todos)
	subagents := make([]remote.ChatSubagent, len(s.subagents))
	copy(subagents, s.subagents)
	return remote.ChatAgentStatus{
		ChatID:    chatID,
		Version:   s.version,
		Loops:     loops,
		Todos:     todos,
		Subagents: subagents,
	}
}

func (s *runtimeAgentStatus) onToolStart(engineID string, ev engine.Event, now time.Time) bool {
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
		if ag, ok := parseClaudeSubagentStart(engineID, name, ev.ToolID, ev.Data, now); ok {
			s.upsertSubagent(ag)
			changed = true
		}
	case "invoke_subagent":
		if ag, ok := parseAgySubagentStart(engineID, name, ev.ToolID, ev.Data, now); ok {
			s.upsertSubagent(ag)
			changed = true
		}
	case "swarm":
		if ag, ok := parseAgySwarmAdd(engineID, ev.ToolID, ev.Data, now); ok {
			s.upsertSubagent(ag)
			changed = true
		}
	}
	if changed {
		s.version++
	}
	return changed
}

func (s *runtimeAgentStatus) onToolEnd(engineID string, ev engine.Event, now time.Time) bool {
	if ev.ToolID == "" || s.pending == nil {
		return false
	}
	pend, ok := s.pending[ev.ToolID]
	if !ok {
		return false
	}
	delete(s.pending, ev.ToolID)

	failed := ev.Status == engine.Failed
	changed := false
	switch pend.name {
	case "CronCreate":
		if !failed {
			if loop, ok := parseClaudeCronCreate(pend.engine, ev.ToolID, pend.data, ev.Structured, ev.Data, now); ok {
				s.upsertLoop(loop)
				changed = true
			}
		}
	case "CronDelete":
		if !failed {
			if id := extractJSONField(pend.data, "id", "job_id", "jobId"); id != "" {
				changed = s.removeLoop(id)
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
			if loop, ok := parseClaudeWakeup(pend.engine, ev.ToolID, pend.data, now); ok {
				s.replaceWakeupLoop(loop)
				changed = true
			}
		}
	case "schedule":
		if !failed {
			if loop, ok := parseAgySchedule(pend.engine, ev.ToolID, pend.data, ev.Structured, ev.Data, now); ok {
				s.upsertLoop(loop)
				changed = true
			}
		}
	case "manage_task":
		if !failed {
			action := strings.ToLower(extractJSONField(pend.data, "Action", "action"))
			taskID := extractJSONField(pend.data, "TaskId", "task_id", "taskId")
			if action == "kill" && taskID != "" {
				changed = s.removeLoop(taskID)
			}
		}
	case "TaskCreate":
		if !failed {
			if todo, ok := parseClaudeTaskCreate(ev.ToolID, pend.data, ev.Structured, ev.Data); ok {
				s.upsertTodo(todo)
				changed = true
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
				changed = s.markSubagentStatus(id, "completed")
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
				changed = s.markSubagentStatus(name, "completed")
			}
		}
	}
	if changed {
		s.version++
	}
	return changed
}

func isTrackedAgentTool(name string) bool {
	switch name {
	case "CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
		"schedule", "manage_task",
		"TodoWrite", "todo_write", "update_plan", "TaskCreate", "TaskUpdate", "TaskList",
		"Agent", "Task", "TaskStop",
		"invoke_subagent", "manage_subagents", "swarm":
		return true
	}
	return false
}

func (s *runtimeAgentStatus) upsertLoop(loop remote.ChatLoop) {
	for i := range s.loops {
		if s.loops[i].ID == loop.ID {
			s.loops[i] = loop
			return
		}
	}
	s.loops = append(s.loops, loop)
}

func (s *runtimeAgentStatus) replaceWakeupLoop(loop remote.ChatLoop) {
	kept := s.loops[:0]
	for _, existing := range s.loops {
		if existing.Tool == "ScheduleWakeup" {
			continue
		}
		kept = append(kept, existing)
	}
	s.loops = append(kept, loop)
}

func (s *runtimeAgentStatus) removeLoop(id string) bool {
	i := slices.IndexFunc(s.loops, func(l remote.ChatLoop) bool { return l.ID == id })
	if i < 0 {
		return false
	}
	s.loops = slices.Delete(s.loops, i, i+1)
	if len(s.loops) == 0 {
		s.loops = nil
	}
	return true
}

func (s *runtimeAgentStatus) reconcileCronLoops(jobs []remote.ChatLoop) bool {
	var next []remote.ChatLoop
	for _, existing := range s.loops {
		if existing.Tool == "ScheduleWakeup" {
			next = append(next, existing)
		}
	}
	next = append(next, jobs...)
	if slices.Equal(s.loops, next) {
		return false
	}
	s.loops = next
	return true
}

func (s *runtimeAgentStatus) upsertTodo(todo remote.ChatTodo) {
	for i := range s.todos {
		if s.todos[i].ID == todo.ID {
			s.todos[i] = todo
			return
		}
	}
	s.todos = append(s.todos, todo)
}

func (s *runtimeAgentStatus) upsertSubagent(ag remote.ChatSubagent) {
	for i := range s.subagents {
		if s.subagents[i].ID == ag.ID {
			s.subagents[i] = ag
			return
		}
	}
	s.subagents = append(s.subagents, ag)
}

func (s *runtimeAgentStatus) markSubagentStatus(id, status string) bool {
	for i := range s.subagents {
		if s.subagents[i].ID == id || strings.EqualFold(s.subagents[i].Role, id) {
			if s.subagents[i].Status == status {
				return false
			}
			s.subagents[i].Status = status
			return true
		}
	}
	return false
}

func (s *runtimeAgentStatus) finishClaudeSubagent(toolID string, input, structured, output json.RawMessage, failed bool) bool {
	idx := slices.IndexFunc(s.subagents, func(a remote.ChatSubagent) bool { return a.ID == toolID })
	if idx < 0 {
		return false
	}
	var in struct {
		RunInBackground bool `json:"run_in_background"`
	}
	_ = json.Unmarshal(input, &in)
	if failed {
		s.subagents[idx].Status = "failed"
		return true
	}
	if in.RunInBackground {
		if newID := extractIDFromOutput(structured, output, "agentId", "agent_id", "taskId", "task_id", "id"); newID != "" {
			s.subagents[idx].ID = newID
		}
		s.subagents[idx].Background = true
		s.subagents[idx].Status = "running"
		return true
	}
	s.subagents[idx].Status = "completed"
	return true
}

func (s *runtimeAgentStatus) finishAgySubagent(toolID string, structured, output json.RawMessage, failed bool) bool {
	idx := slices.IndexFunc(s.subagents, func(a remote.ChatSubagent) bool { return a.ID == toolID })
	if idx < 0 {
		return false
	}
	if failed {
		s.subagents[idx].Status = "failed"
		return true
	}
	if newID := extractIDFromOutput(structured, output, "conversationId", "conversation_id", "id"); newID != "" {
		s.subagents[idx].ID = newID
	}
	s.subagents[idx].Background = true
	s.subagents[idx].Status = "running"
	return true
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
		for i := range s.subagents {
			if s.subagents[i].Status == "running" {
				s.subagents[i].Status = "completed"
				changed = true
			}
		}
	case "kill":
		for _, id := range in.ConversationIds {
			if s.markSubagentStatus(id, "completed") {
				changed = true
			}
		}
	}
	return changed
}

func parseClaudeCronCreate(engineID, toolID string, input, structured, output json.RawMessage, now time.Time) (remote.ChatLoop, bool) {
	var in struct {
		Cron      string `json:"cron"`
		Prompt    string `json:"prompt"`
		Recurring *bool  `json:"recurring"`
	}
	if json.Unmarshal(input, &in) != nil {
		return remote.ChatLoop{}, false
	}
	prompt := strings.TrimSpace(in.Prompt)
	cronExpr := strings.TrimSpace(in.Cron)
	if prompt == "" && cronExpr == "" {
		return remote.ChatLoop{}, false
	}
	recurring := true
	if in.Recurring != nil {
		recurring = *in.Recurring
	}
	id := extractIDFromOutput(structured, output, "id", "jobId", "job_id")
	if id == "" {
		id = toolID
	}
	human := extractIDFromOutput(structured, output, "humanSchedule", "human_schedule", "schedule")
	if human == "" {
		human = formatCronSchedule(cronExpr, recurring)
	}
	return remote.ChatLoop{
		ID:          id,
		Engine:      engineID,
		Tool:        "CronCreate",
		Prompt:      prompt,
		Schedule:    human,
		Expression:  cronExpr,
		Recurring:   recurring,
		CreatedAtMs: now.UnixMilli(),
	}, true
}

func parseClaudeCronList(engineID string, structured, output json.RawMessage, now time.Time) ([]remote.ChatLoop, bool) {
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
			} `json:"jobs"`
		}
		if json.Unmarshal(raw, &payload) == nil && payload.Jobs != nil {
			out := make([]remote.ChatLoop, 0, len(payload.Jobs))
			for _, job := range payload.Jobs {
				recurring := true
				if job.Recurring != nil {
					recurring = *job.Recurring
				}
				sched := strings.TrimSpace(job.HumanSchedule)
				if sched == "" {
					sched = formatCronSchedule(job.Cron, recurring)
				}
				out = append(out, remote.ChatLoop{
					ID:          job.ID,
					Engine:      engineID,
					Tool:        "CronCreate",
					Prompt:      strings.TrimSpace(job.Prompt),
					Schedule:    sched,
					Expression:  strings.TrimSpace(job.Cron),
					Recurring:   recurring,
					CreatedAtMs: now.UnixMilli(),
				})
			}
			return out, true
		}
	}
	return nil, false
}

func parseClaudeWakeup(engineID, toolID string, input json.RawMessage, now time.Time) (remote.ChatLoop, bool) {
	var in struct {
		DelaySeconds int    `json:"delaySeconds"`
		Reason       string `json:"reason"`
		Prompt       string `json:"prompt"`
	}
	if json.Unmarshal(input, &in) != nil || in.DelaySeconds <= 0 {
		return remote.ChatLoop{}, false
	}
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		prompt = strings.TrimSpace(in.Reason)
	}
	if prompt == "" {
		prompt = "定时唤醒检查"
	}
	return remote.ChatLoop{
		ID:          toolID,
		Engine:      engineID,
		Tool:        "ScheduleWakeup",
		Prompt:      prompt,
		Schedule:    formatDurationSchedule(in.DelaySeconds),
		Expression:  fmt.Sprintf("%ds", in.DelaySeconds),
		Recurring:   false,
		CreatedAtMs: now.UnixMilli(),
		ExpiresAtMs: now.Add(time.Duration(in.DelaySeconds) * time.Second).UnixMilli(),
	}, true
}

func parseAgySchedule(engineID, toolID string, input, structured, output json.RawMessage, now time.Time) (remote.ChatLoop, bool) {
	var in struct {
		CronExpression  string `json:"CronExpression"`
		DurationSeconds int    `json:"DurationSeconds"`
		Prompt          string `json:"Prompt"`
	}
	if json.Unmarshal(input, &in) != nil {
		return remote.ChatLoop{}, false
	}
	cronExpr := strings.TrimSpace(in.CronExpression)
	prompt := strings.TrimSpace(in.Prompt)
	if cronExpr == "" && in.DurationSeconds <= 0 {
		return remote.ChatLoop{}, false
	}
	id := extractIDFromOutput(structured, output, "TaskId", "taskId", "task_id", "id")
	if id == "" {
		id = toolID
	}
	if cronExpr != "" {
		return remote.ChatLoop{
			ID:          id,
			Engine:      engineID,
			Tool:        "schedule",
			Prompt:      prompt,
			Schedule:    formatCronSchedule(cronExpr, true),
			Expression:  cronExpr,
			Recurring:   true,
			CreatedAtMs: now.UnixMilli(),
		}, true
	}
	return remote.ChatLoop{
		ID:          id,
		Engine:      engineID,
		Tool:        "schedule",
		Prompt:      prompt,
		Schedule:    formatDurationSchedule(in.DurationSeconds),
		Expression:  fmt.Sprintf("%ds", in.DurationSeconds),
		Recurring:   false,
		CreatedAtMs: now.UnixMilli(),
		ExpiresAtMs: now.Add(time.Duration(in.DurationSeconds) * time.Second).UnixMilli(),
	}, true
}

func parseTodoWriteInput(input json.RawMessage) ([]remote.ChatTodo, bool) {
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
	out := make([]remote.ChatTodo, 0, len(in.Todos))
	for i, item := range in.Todos {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = fmt.Sprintf("todo-%d", i+1)
		}
		out = append(out, remote.ChatTodo{
			ID:         id,
			Content:    content,
			Status:     normalizeTodoStatus(item.Status),
			ActiveForm: strings.TrimSpace(item.ActiveForm),
		})
	}
	return out, true
}

func parseUpdatePlanInput(input json.RawMessage) ([]remote.ChatTodo, bool) {
	var in struct {
		Plan []struct {
			Step   string `json:"step"`
			Status string `json:"status"`
		} `json:"plan"`
	}
	if json.Unmarshal(input, &in) != nil || in.Plan == nil {
		return nil, false
	}
	out := make([]remote.ChatTodo, 0, len(in.Plan))
	for i, item := range in.Plan {
		step := strings.TrimSpace(item.Step)
		if step == "" {
			continue
		}
		out = append(out, remote.ChatTodo{
			ID:      fmt.Sprintf("plan-%d", i+1),
			Content: step,
			Status:  normalizeTodoStatus(item.Status),
		})
	}
	return out, true
}

func parseClaudeTaskCreate(toolID string, input, structured, output json.RawMessage) (remote.ChatTodo, bool) {
	var in struct {
		Subject    string `json:"subject"`
		ActiveForm string `json:"activeForm"`
	}
	if json.Unmarshal(input, &in) != nil || strings.TrimSpace(in.Subject) == "" {
		return remote.ChatTodo{}, false
	}
	id := extractIDFromOutput(structured, output, "taskId", "task_id", "id")
	if id == "" {
		id = toolID
	}
	return remote.ChatTodo{
		ID:         id,
		Content:    strings.TrimSpace(in.Subject),
		Status:     "pending",
		ActiveForm: strings.TrimSpace(in.ActiveForm),
	}, true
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
	idx := slices.IndexFunc(s.todos, func(t remote.ChatTodo) bool { return t.ID == id })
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
		s.todos = append(s.todos, remote.ChatTodo{
			ID:         id,
			Content:    strings.TrimSpace(in.Subject),
			Status:     normalizeTodoStatus(in.Status),
			ActiveForm: strings.TrimSpace(in.ActiveForm),
		})
		return true
	}
	if subj := strings.TrimSpace(in.Subject); subj != "" {
		s.todos[idx].Content = subj
	}
	if st := strings.TrimSpace(in.Status); st != "" {
		s.todos[idx].Status = normalizeTodoStatus(st)
	}
	if af := strings.TrimSpace(in.ActiveForm); af != "" {
		s.todos[idx].ActiveForm = af
	}
	return true
}

func parseClaudeTaskList(structured, output json.RawMessage) ([]remote.ChatTodo, bool) {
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
			out := make([]remote.ChatTodo, 0, len(payload.Tasks))
			for _, t := range payload.Tasks {
				if strings.EqualFold(t.Status, "deleted") || strings.TrimSpace(t.Subject) == "" {
					continue
				}
				out = append(out, remote.ChatTodo{
					ID:         t.ID,
					Content:    strings.TrimSpace(t.Subject),
					Status:     normalizeTodoStatus(t.Status),
					ActiveForm: strings.TrimSpace(t.ActiveForm),
				})
			}
			return out, true
		}
	}
	return nil, false
}

func parseClaudeSubagentStart(engineID, tool, toolID string, input json.RawMessage, now time.Time) (remote.ChatSubagent, bool) {
	if toolID == "" {
		return remote.ChatSubagent{}, false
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
	return remote.ChatSubagent{
		ID:          toolID,
		Engine:      engineID,
		Tool:        tool,
		Role:        role,
		Prompt:      truncateAgentSummary(prompt, 160),
		Status:      "running",
		Background:  in.RunInBackground,
		StartedAtMs: now.UnixMilli(),
	}, true
}

func parseAgySubagentStart(engineID, tool, toolID string, input json.RawMessage, now time.Time) (remote.ChatSubagent, bool) {
	if toolID == "" {
		return remote.ChatSubagent{}, false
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
	return remote.ChatSubagent{
		ID:          toolID,
		Engine:      engineID,
		Tool:        tool,
		Role:        role,
		Prompt:      truncateAgentSummary(strings.TrimSpace(in.Prompt), 160),
		Status:      "running",
		Background:  true,
		StartedAtMs: now.UnixMilli(),
	}, true
}

func parseAgySwarmAdd(engineID, toolID string, input json.RawMessage, now time.Time) (remote.ChatSubagent, bool) {
	var in struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		Brief  string `json:"brief"`
	}
	if json.Unmarshal(input, &in) != nil || !strings.EqualFold(strings.TrimSpace(in.Action), "add") {
		return remote.ChatSubagent{}, false
	}
	id := strings.TrimSpace(in.Name)
	if id == "" {
		id = toolID
	}
	return remote.ChatSubagent{
		ID:          id,
		Engine:      engineID,
		Tool:        "swarm",
		Role:        id,
		Prompt:      truncateAgentSummary(strings.TrimSpace(in.Brief), 160),
		Status:      "running",
		Background:  true,
		StartedAtMs: now.UnixMilli(),
	}, true
}

func normalizeTodoStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done":
		return "completed"
	case "in_progress", "inprogress", "running":
		return "in_progress"
	default:
		return "pending"
	}
}

func allTodosCompleted(todos []remote.ChatTodo) bool {
	if len(todos) == 0 {
		return false
	}
	for _, t := range todos {
		if t.Status != "completed" {
			return false
		}
	}
	return true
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
	if dom == "*" && mon == "*" && dow == "*" {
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

var idTokenRe = regexp.MustCompile(`(?i)\b(?:id|job_id|task_id|conversation_id)\s*[:=]\s*["']?([a-zA-Z0-9_-]{3,})["']?`)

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
		}
	}
	return ""
}
