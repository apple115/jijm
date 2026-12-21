package hostcore

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/engine"
	"jijm/internal/remote"
)

func activityByID(activities []remote.ChatActivity, id string) (remote.ChatActivity, bool) {
	for _, a := range activities {
		if a.ID == id {
			return a, true
		}
	}
	return remote.ChatActivity{}, false
}

func onlyKind(activities []remote.ChatActivity, kind string) []remote.ChatActivity {
	out := make([]remote.ChatActivity, 0, len(activities))
	for _, a := range activities {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

func TestRuntimeAgentStatusClaudeLoopsAndExpiry(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-1",
		ToolName: "CronCreate",
		Data:     json.RawMessage(`{"cron":"*/5 * * * *","prompt":"检查 CI 构建"}`),
	}, base)
	if !st.onEvent("claude", engine.Event{
		Kind:       engine.ToolEnd,
		ToolID:     "call-1",
		Status:     engine.Completed,
		Structured: json.RawMessage(`{"id":"cron_7f3a","humanSchedule":"每 5 分钟"}`),
	}, base) {
		t.Fatal("expected CronCreate ToolEnd to update status")
	}

	snap := st.snapshot("chat-1", base)
	loop, ok := activityByID(snap.Activities, "cron_7f3a")
	if !ok {
		t.Fatalf("unexpected loops after CronCreate: %+v", snap.Activities)
	}
	if loop.Kind != remote.ChatActivityLoop || loop.Schedule != "每 5 分钟" || !loop.Recurring {
		t.Fatalf("unexpected loop: %+v", loop)
	}
	if loop.Status != remote.ChatActivityPending || loop.Stop == nil || loop.Stop.Tool != "CronDelete" {
		t.Fatalf("a scheduled loop waits and knows how to be cancelled: %+v", loop)
	}
	if !st.hasActiveKeepAlive(base) {
		t.Fatal("expected active keep-alive while CronCreate loop is active")
	}

	// ScheduleWakeup adds a one-shot entry that expires after delay + 30s grace.
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-2",
		ToolName: "ScheduleWakeup",
		Data:     json.RawMessage(`{"delaySeconds":120,"reason":"观察发布"}`),
	}, base)
	st.onEvent("claude", engine.Event{Kind: engine.ToolEnd, ToolID: "call-2", Status: engine.Completed}, base)

	snap = st.snapshot("chat-1", base.Add(60*time.Second))
	if loops := onlyKind(snap.Activities, remote.ChatActivityLoop); len(loops) != 2 {
		t.Fatalf("expected 2 loops while wakeup is active, got %+v", loops)
	}
	snap = st.snapshot("chat-1", base.Add(160*time.Second))
	loops := onlyKind(snap.Activities, remote.ChatActivityLoop)
	if len(loops) != 1 || loops[0].ID != "cron_7f3a" {
		t.Fatalf("expected expired wakeup to be pruned, got %+v", loops)
	}

	// CronDelete removes the cron loop.
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-3",
		ToolName: "CronDelete",
		Data:     json.RawMessage(`{"id":"cron_7f3a"}`),
	}, base)
	if !st.onEvent("claude", engine.Event{Kind: engine.ToolEnd, ToolID: "call-3", Status: engine.Completed}, base) {
		t.Fatal("expected CronDelete ToolEnd to remove loop")
	}
	if len(onlyKind(st.snapshot("chat-1", base).Activities, remote.ChatActivityLoop)) != 0 {
		t.Fatal("expected loops to be empty after CronDelete")
	}
	if st.hasActiveKeepAlive(base) {
		t.Fatal("expected keep-alive false when no loops or background tasks remain")
	}
}

func TestRuntimeAgentStatusAgyScheduleAndSubagents(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	st.onEvent("agy", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "sched-1",
		ToolName: "schedule",
		Data:     json.RawMessage(`{"CronExpression":"0 */2 * * *","Prompt":"同步文档"}`),
	}, base)
	st.onEvent("agy", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "sched-1",
		Status: engine.Completed,
		Data:   json.RawMessage(`"Scheduled task id=task_99"`),
	}, base)

	loop, ok := activityByID(st.snapshot("chat-1", base).Activities, "task_99")
	if !ok || loop.Schedule != "每 2 小时" {
		t.Fatalf("unexpected AGY schedule loop: %+v", loop)
	}

	st.onEvent("agy", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "kill-1",
		ToolName: "manage_task",
		Data:     json.RawMessage(`{"Action":"kill","TaskId":"task_99"}`),
	}, base)
	st.onEvent("agy", engine.Event{Kind: engine.ToolEnd, ToolID: "kill-1", Status: engine.Completed}, base)
	if _, ok := activityByID(st.snapshot("chat-1", base).Activities, "task_99"); ok {
		t.Fatal("expected AGY loop removed after manage_task kill")
	}

	// A background subagent is a task, not a fourth kind.
	st.onEvent("agy", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "sub-1",
		ToolName: "invoke_subagent",
		Data:     json.RawMessage(`{"Role":"Codebase Researcher","TypeName":"research","Prompt":"查找协议定义"}`),
	}, base)
	st.onEvent("agy", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "sub-1",
		Status: engine.Completed,
		Data:   json.RawMessage(`{"conversationId":"conv_abc"}`),
	}, base)

	snap := st.snapshot("chat-1", base)
	sub, ok := activityByID(snap.Activities, "conv_abc")
	if !ok || sub.Status != remote.ChatActivityRunning || sub.Tool != "invoke_subagent" {
		t.Fatalf("unexpected AGY subagent: %+v", snap.Activities)
	}
	if sub.Stop == nil || sub.Stop.Tool != "manage_subagents" {
		t.Fatalf("a background subagent stops through its own tool: %+v", sub)
	}
	if !st.hasActiveKeepAlive(base) {
		t.Fatal("expected keep-alive true while AGY background subagent is running")
	}

	st.onEvent("agy", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "kill-sub",
		ToolName: "manage_subagents",
		Data:     json.RawMessage(`{"Action":"kill","ConversationIds":["conv_abc"]}`),
	}, base)
	st.onEvent("agy", engine.Event{Kind: engine.ToolEnd, ToolID: "kill-sub", Status: engine.Completed}, base)
	sub, _ = activityByID(st.snapshot("chat-1", base).Activities, "conv_abc")
	if sub.Status != remote.ChatActivityCancelled {
		t.Fatalf("expected AGY subagent cancelled after kill, got %+v", sub)
	}
}

func TestRuntimeAgentStatusTodosAndNewTurnPrune(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)

	// Codex update_plan
	if !st.onEvent("codex", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "codex-plan:1",
		ToolName: "update_plan",
		Data:     json.RawMessage(`{"plan":[{"step":"设计协议","status":"completed"},{"step":"写实现","status":"inProgress"}]}`),
	}, base) {
		t.Fatal("expected update_plan to update todos")
	}
	snap := st.snapshot("chat-1", base)
	todos := onlyKind(snap.Activities, remote.ChatActivityTodo)
	if len(todos) != 2 || todos[0].Status != remote.ChatActivityDone || todos[1].Status != remote.ChatActivityRunning {
		t.Fatalf("unexpected codex todos: %+v", todos)
	}

	// Complete all todos via TodoWrite, then verify onNewUserTurn clears them.
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "todo-2",
		ToolName: "TodoWrite",
		Data:     json.RawMessage(`{"todos":[{"content":"设计协议","status":"completed"},{"content":"写实现","status":"completed"}]}`),
	}, base)
	if !st.onNewUserTurn() {
		t.Fatal("expected onNewUserTurn to clear all-completed todos")
	}
	if len(onlyKind(st.snapshot("chat-1", base).Activities, remote.ChatActivityTodo)) != 0 {
		t.Fatal("expected todos cleared on new user turn")
	}
}

// A background command: the tool call returns immediately with the engine's
// task id, and the engine reports the ending much later in a task update.
func TestRuntimeAgentStatusBackgroundCommandLifecycle(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call_00_tmx3kea3op5gdo9hs8qg4894",
		ToolName: "Bash",
		Data:     json.RawMessage(`{"command":"gh run watch 48529409400 --exit-status","run_in_background":true}`),
	}, base)
	if !st.onEvent("claude", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "call_00_tmx3kea3op5gdo9hs8qg4894",
		Status: engine.Completed,
		Data:   json.RawMessage(`"Command running in background with ID: b81x3gxp3. Output is being written to: /tmp/tasks/b81x3gxp3.output"`),
	}, base) {
		t.Fatal("a background command did not start an activity")
	}

	snap := st.snapshot("chat-1", base)
	task, ok := activityByID(snap.Activities, "b81x3gxp3")
	if !ok {
		t.Fatalf("background task missing: %+v", snap.Activities)
	}
	if task.Status != remote.ChatActivityRunning || task.Tool != "Bash" || task.Source != remote.ChatActivitySourceEngine {
		t.Fatalf("unexpected background task: %+v", task)
	}
	if task.Stop == nil || task.Stop.Tool != "TaskStop" || task.Stop.ID != "b81x3gxp3" {
		t.Fatalf("a background task stops through TaskStop with its task id: %+v", task)
	}
	if !st.hasActiveKeepAlive(base) {
		t.Fatal("a running background task must keep the session alive")
	}
	// The chip reads running work first.
	if snap.Activities[0].ID != "b81x3gxp3" {
		t.Fatalf("running work must lead the list: %+v", snap.Activities)
	}

	if !st.onEvent("claude", engine.Event{
		Kind:   engine.TaskUpdate,
		ToolID: "call_00_tmx3kea3op5gdo9hs8qg4894",
		TaskID: "b81x3gxp3",
		Status: engine.Completed,
		Text:   `Background command "gh run watch" completed (exit code 0)`,
	}, base.Add(4*time.Minute)) {
		t.Fatal("the completion notice did not reach the activity")
	}

	snap = st.snapshot("chat-1", base.Add(4*time.Minute))
	if snap.Version < 2 {
		t.Fatalf("a task update must bump the version remote clients compare: %d", snap.Version)
	}
	task, ok = activityByID(snap.Activities, "b81x3gxp3")
	if !ok || task.Status != remote.ChatActivityDone {
		t.Fatalf("task did not finish: %+v", task)
	}
	if st.hasActiveKeepAlive(base.Add(4 * time.Minute)) {
		t.Fatal("a finished task no longer keeps the session alive")
	}

	// A finished task belongs to the turn that started it: the next user
	// question clears it, a running one survives.
	if !st.onNewUserTurn() {
		t.Fatal("the finished task was not dropped on the new turn")
	}
	if _, ok := activityByID(st.snapshot("chat-1", base).Activities, "b81x3gxp3"); ok {
		t.Fatal("a finished task stayed in the list")
	}
}

func TestRuntimeAgentStatusMonitorAndCancel(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-mon",
		ToolName: "Monitor",
		Data:     json.RawMessage(`{"description":"CI 步骤","command":"tail -f ci.log"}`),
	}, base)
	st.onEvent("claude", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "call-mon",
		Status: engine.Completed,
		Data:   json.RawMessage(`"Monitor started (task b196xjlr1, expires in 30m unless the source ends first; you get one notice at expiry — re-arm if you still need the watch)."`),
	}, base)

	task, ok := activityByID(st.snapshot("chat-1", base).Activities, "b196xjlr1")
	if !ok || task.Tool != "Monitor" || task.Status != remote.ChatActivityRunning {
		t.Fatalf("monitor not projected: %+v", task)
	}

	// TaskStop: the engine's own confirmation ends it.
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call-stop",
		ToolName: "TaskStop",
		Data:     json.RawMessage(`{"task_id":"b196xjlr1"}`),
	}, base)
	st.onEvent("claude", engine.Event{Kind: engine.ToolEnd, ToolID: "call-stop", Status: engine.Completed}, base)

	task, _ = activityByID(st.snapshot("chat-1", base).Activities, "b196xjlr1")
	if task.Status != remote.ChatActivityCancelled {
		t.Fatalf("TaskStop did not cancel the monitor: %+v", task)
	}
}

// A foreground command that finishes inside its own turn starts no activity,
// and one that failed starts none either.
func TestRuntimeAgentStatusForegroundBashStaysOut(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "bash-1",
		ToolName: "Bash",
		Data:     json.RawMessage(`{"command":"git status"}`),
	}, base)
	st.onEvent("claude", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "bash-1",
		Status: engine.Completed,
		Data:   json.RawMessage(`"clean"`),
	}, base)

	if len(st.snapshot("chat-1", base).Activities) != 0 {
		t.Fatalf("a foreground command produced an activity: %+v", st.snapshot("chat-1", base).Activities)
	}
}

// A task notification for a task this chat never started is not rendered.
func TestRuntimeAgentStatusUnknownTaskUpdateIsIgnored(t *testing.T) {
	var st runtimeAgentStatus
	if st.onEvent("claude", engine.Event{Kind: engine.TaskUpdate, TaskID: "nope", Status: engine.Completed}, time.Now()) {
		t.Fatal("an unknown task update changed the projection")
	}
}

func TestHostActivitiesProjectRuns(t *testing.T) {
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	runs := []core.Run{
		{ID: "run-done", Terminal: "t8", Kind: "codex", ChatID: "chat-1", Name: "done-worker", State: "finished", Status: "idle", CreatedMS: 20},
		{ID: "run-live", Terminal: "t7", Kind: "claude", ChatID: "chat-1", Name: "ci-watch", State: "live", Status: "working", StatusMsg: "watching run", CreatedMS: 10},
		{ID: "run-lost", Terminal: "t9", Kind: "pi", ChatID: "chat-1", Name: "gone", State: "lost", CreatedMS: 30},
		{ID: "run-other", Terminal: "t10", Kind: "claude", ChatID: "chat-2", Name: "other", State: "live"},
	}

	host := HostActivities(runs, "chat-1", now)
	if len(host) != 3 {
		t.Fatalf("host activities = %+v", host)
	}
	live, ok := activityByID(host, "run-live")
	if !ok || live.Status != remote.ChatActivityRunning || live.Source != remote.ChatActivitySourceHost || live.Stop == nil || live.Stop.ID != "t7" {
		t.Fatalf("live worker = %+v", live)
	}
	if host[0].ID != "run-live" {
		t.Fatalf("a running worker reads first: %+v", host)
	}
	done, _ := activityByID(host, "run-done")
	if done.Status != remote.ChatActivityDone || done.Stop != nil {
		t.Fatalf("finished worker = %+v", done)
	}
	lost, _ := activityByID(host, "run-lost")
	if lost.Status != remote.ChatActivityCancelled {
		t.Fatalf("lost worker = %+v", lost)
	}
}

func TestMergeActivitiesPutsRunningTogether(t *testing.T) {
	engineSide := []remote.ChatActivity{
		{ID: "bash", Kind: remote.ChatActivityTask, Status: remote.ChatActivityRunning},
		{ID: "loop", Kind: remote.ChatActivityLoop, Status: remote.ChatActivityPending},
		{ID: "todo", Kind: remote.ChatActivityTodo, Status: remote.ChatActivityPending},
		{ID: "bash-done", Kind: remote.ChatActivityTask, Status: remote.ChatActivityDone},
	}
	hostSide := []remote.ChatActivity{
		{ID: "worker", Kind: remote.ChatActivityTask, Status: remote.ChatActivityRunning, Source: remote.ChatActivitySourceHost},
	}
	merged := MergeActivities(engineSide, hostSide)
	want := []string{"bash", "worker", "loop", "todo", "bash-done"}
	if len(merged) != len(want) {
		t.Fatalf("merged = %+v", merged)
	}
	for i, id := range want {
		if merged[i].ID != id {
			t.Fatalf("merged[%d] = %s, want %s (%+v)", i, merged[i].ID, id, merged)
		}
	}
}

// The real Claude Code tool result carries the cron id, human schedule and
// maxAgeMs in tool_use_result, and a plain-text sentence in content. Both
// shapes must land on the same loop and expire with Claude's 30-day lifetime.
func TestRuntimeAgentStatusRealCronCreateShape(t *testing.T) {
	base := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	for _, structured := range []json.RawMessage{
		json.RawMessage(`{"id":"e525edd6","humanSchedule":"Every 20 minutes","recurring":true,"durable":false,"maxAgeMs":2592000000}`),
		nil,
	} {
		var st runtimeAgentStatus
		st.onEvent("claude", engine.Event{
			Kind:     engine.ToolStart,
			ToolID:   "call_bc6c3016d9fb492c8b37846a",
			ToolName: "CronCreate",
			Data:     json.RawMessage(`{"cron":"*/20 * * * *","prompt":"测试发送 你好","recurring":true}`),
		}, base)
		if !st.onEvent("claude", engine.Event{
			Kind:       engine.ToolEnd,
			ToolID:     "call_bc6c3016d9fb492c8b37846a",
			Status:     engine.Completed,
			Structured: structured,
			Data:       json.RawMessage(`"Scheduled recurring job e525edd6 (Every 20 minutes). Next run: Dec 9 5:29pm. Session-only (not written to disk, dies when Claude exits). Auto-expires after 30 days. Use CronDelete to cancel sooner."`),
		}, base) {
			t.Fatalf("CronCreate did not update status (structured=%s)", structured)
		}
		loop, ok := activityByID(st.snapshot("chat-1", base).Activities, "e525edd6")
		if !ok {
			t.Fatalf("cron id was not read from the real result (structured=%s): %+v", structured, st.loops)
		}
		if len(structured) > 0 && (loop.Schedule != "Every 20 minutes" || loop.ExpiresAtMs != base.Add(30*24*time.Hour).UnixMilli()) {
			t.Fatalf("loop = %+v", loop)
		}
		if !st.hasActiveKeepAlive(base) {
			t.Fatal("a live cron loop did not keep the session alive")
		}
		if st.hasActiveKeepAlive(base.Add(30*24*time.Hour + time.Minute)) {
			t.Fatal("a cron loop outlived Claude's own maxAgeMs")
		}
	}
}

// Claude Code rounds a wakeup to the next wall-clock minute and reports the
// exact scheduledFor. A delay-only expiry drops the loop before that fire.
func TestRuntimeAgentStatusWakeupUsesScheduledForAndStops(t *testing.T) {
	var st runtimeAgentStatus
	base := time.Date(2026, 12, 21, 0, 0, 1, 0, time.UTC)
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call_wake",
		ToolName: "ScheduleWakeup",
		Data:     json.RawMessage(`{"delaySeconds":60,"noop":false,"prompt":"/loop 1m 回复 LOOP_OK","reason":"每分钟"}`),
	}, base)
	st.onEvent("claude", engine.Event{
		Kind:       engine.ToolEnd,
		ToolID:     "call_wake",
		Status:     engine.Completed,
		Structured: json.RawMessage(`{"scheduledFor":1797822420000,"clampedDelaySeconds":60,"wasClamped":false}`),
	}, base)
	// The real fire is at base+119s; the old delay+30s grace expired at +90s.
	if loops := onlyKind(st.snapshot("chat-1", base.Add(110*time.Second)).Activities, remote.ChatActivityLoop); len(loops) != 1 {
		t.Fatalf("wakeup was pruned before scheduledFor: %+v", loops)
	}
	if !st.hasActiveKeepAlive(base.Add(110 * time.Second)) {
		t.Fatal("wakeup did not keep the session alive until scheduledFor")
	}

	// ScheduleWakeup with stop:true is Claude's normal way to end /loop.
	st.onEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "call_stop",
		ToolName: "ScheduleWakeup",
		Data:     json.RawMessage(`{"stop":true}`),
	}, base.Add(120*time.Second))
	if !st.onEvent("claude", engine.Event{
		Kind:   engine.ToolEnd,
		ToolID: "call_stop",
		Status: engine.Completed,
	}, base.Add(120*time.Second)) {
		t.Fatal("ScheduleWakeup stop:true did not clear the loop")
	}
	if len(onlyKind(st.snapshot("chat-1", base.Add(120*time.Second)).Activities, remote.ChatActivityLoop)) != 0 {
		t.Fatalf("stopped wakeup stayed visible: %+v", st.loops)
	}
	if st.hasActiveKeepAlive(base.Add(120 * time.Second)) {
		t.Fatal("a stopped wakeup kept the session alive")
	}
}
