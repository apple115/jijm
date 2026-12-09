package mobilehost

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/engine"
)

func TestRuntimeAgentStatusClaudeLoopsAndExpiry(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	st.onToolStart("claude", engine.Event{
		ToolID:   "call-1",
		ToolName: "CronCreate",
		Data:     json.RawMessage(`{"cron":"*/5 * * * *","prompt":"检查 CI 构建"}`),
	}, base)
	if !st.onToolEnd("claude", engine.Event{
		ToolID:     "call-1",
		Status:     engine.Completed,
		Structured: json.RawMessage(`{"id":"cron_7f3a","humanSchedule":"每 5 分钟"}`),
	}, base) {
		t.Fatal("expected CronCreate ToolEnd to update status")
	}

	snap := st.snapshot("chat-1", base)
	if len(snap.Loops) != 1 || snap.Loops[0].ID != "cron_7f3a" || snap.Loops[0].Schedule != "每 5 分钟" || !snap.Loops[0].Recurring {
		t.Fatalf("unexpected loops after CronCreate: %+v", snap.Loops)
	}
	if !st.hasActiveKeepAlive(base) {
		t.Fatal("expected active keep-alive while CronCreate loop is active")
	}

	// ScheduleWakeup adds a one-shot entry that expires after delay + 30s grace.
	st.onToolStart("claude", engine.Event{
		ToolID:   "call-2",
		ToolName: "ScheduleWakeup",
		Data:     json.RawMessage(`{"delaySeconds":120,"reason":"观察发布"}`),
	}, base)
	st.onToolEnd("claude", engine.Event{ToolID: "call-2", Status: engine.Completed}, base)

	snap = st.snapshot("chat-1", base.Add(60*time.Second))
	if len(snap.Loops) != 2 {
		t.Fatalf("expected 2 loops while wakeup is active, got %d", len(snap.Loops))
	}
	snap = st.snapshot("chat-1", base.Add(160*time.Second))
	if len(snap.Loops) != 1 || snap.Loops[0].ID != "cron_7f3a" {
		t.Fatalf("expected expired wakeup to be pruned, got %+v", snap.Loops)
	}

	// CronDelete removes the cron loop.
	st.onToolStart("claude", engine.Event{
		ToolID:   "call-3",
		ToolName: "CronDelete",
		Data:     json.RawMessage(`{"id":"cron_7f3a"}`),
	}, base)
	if !st.onToolEnd("claude", engine.Event{ToolID: "call-3", Status: engine.Completed}, base) {
		t.Fatal("expected CronDelete ToolEnd to remove loop")
	}
	if len(st.snapshot("chat-1", base).Loops) != 0 {
		t.Fatal("expected loops to be empty after CronDelete")
	}
	if st.hasActiveKeepAlive(base) {
		t.Fatal("expected keep-alive false when no loops or background agents remain")
	}
}

func TestRuntimeAgentStatusAgyScheduleAndSubagents(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	st.onToolStart("agy", engine.Event{
		ToolID:   "sched-1",
		ToolName: "schedule",
		Data:     json.RawMessage(`{"CronExpression":"0 */2 * * *","Prompt":"同步文档"}`),
	}, base)
	st.onToolEnd("agy", engine.Event{
		ToolID: "sched-1",
		Status: engine.Completed,
		Data:   json.RawMessage(`"Scheduled task id=task_99"`),
	}, base)

	snap := st.snapshot("chat-1", base)
	if len(snap.Loops) != 1 || snap.Loops[0].ID != "task_99" || snap.Loops[0].Schedule != "每 2 小时" {
		t.Fatalf("unexpected AGY schedule loop: %+v", snap.Loops)
	}

	st.onToolStart("agy", engine.Event{
		ToolID:   "kill-1",
		ToolName: "manage_task",
		Data:     json.RawMessage(`{"Action":"kill","TaskId":"task_99"}`),
	}, base)
	st.onToolEnd("agy", engine.Event{ToolID: "kill-1", Status: engine.Completed}, base)
	if len(st.snapshot("chat-1", base).Loops) != 0 {
		t.Fatal("expected AGY loop removed after manage_task kill")
	}

	// Subagent lifecycle
	st.onToolStart("agy", engine.Event{
		ToolID:   "sub-1",
		ToolName: "invoke_subagent",
		Data:     json.RawMessage(`{"Role":"Codebase Researcher","TypeName":"research","Prompt":"查找协议定义"}`),
	}, base)
	st.onToolEnd("agy", engine.Event{
		ToolID: "sub-1",
		Status: engine.Completed,
		Data:   json.RawMessage(`{"conversationId":"conv_abc"}`),
	}, base)

	snap = st.snapshot("chat-1", base)
	if len(snap.Subagents) != 1 || snap.Subagents[0].ID != "conv_abc" || snap.Subagents[0].Status != "running" || !snap.Subagents[0].Background {
		t.Fatalf("unexpected AGY subagent: %+v", snap.Subagents)
	}
	if !st.hasActiveKeepAlive(base) {
		t.Fatal("expected keep-alive true while AGY background subagent is running")
	}

	st.onToolStart("agy", engine.Event{
		ToolID:   "kill-sub",
		ToolName: "manage_subagents",
		Data:     json.RawMessage(`{"Action":"kill","ConversationIds":["conv_abc"]}`),
	}, base)
	st.onToolEnd("agy", engine.Event{ToolID: "kill-sub", Status: engine.Completed}, base)
	if st.snapshot("chat-1", base).Subagents[0].Status != "completed" {
		t.Fatal("expected AGY subagent marked completed after kill")
	}
}

func TestRuntimeAgentStatusTodosAndNewTurnPrune(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	// Codex update_plan
	if !st.onToolStart("codex", engine.Event{
		ToolID:   "codex-plan:1",
		ToolName: "update_plan",
		Data:     json.RawMessage(`{"plan":[{"step":"设计协议","status":"completed"},{"step":"写实现","status":"inProgress"}]}`),
	}, base) {
		t.Fatal("expected update_plan to update todos")
	}
	snap := st.snapshot("chat-1", base)
	if len(snap.Todos) != 2 || snap.Todos[0].Status != "completed" || snap.Todos[1].Status != "in_progress" {
		t.Fatalf("unexpected codex todos: %+v", snap.Todos)
	}

	// Complete all todos via TodoWrite, then verify onNewUserTurn clears completed todos.
	st.onToolStart("claude", engine.Event{
		ToolID:   "todo-2",
		ToolName: "TodoWrite",
		Data:     json.RawMessage(`{"todos":[{"content":"设计协议","status":"completed"},{"content":"写实现","status":"completed"}]}`),
	}, base)
	if !st.onNewUserTurn() {
		t.Fatal("expected onNewUserTurn to clear all-completed todos")
	}
	if len(st.snapshot("chat-1", base).Todos) != 0 {
		t.Fatal("expected todos cleared on new user turn")
	}
}
