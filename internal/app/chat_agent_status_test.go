package app

import (
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/engine"
	"jijm/internal/remote"
)

func TestChatAgentStatusLocalAndRemoteProjection(t *testing.T) {
	a := New("")
	c := &chatState{}
	c.meta.ID = "chat-local"
	base := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)

	c.agentStatus.tracker.OnToolStart("claude", engine.Event{
		ToolID:   "cron-call-1",
		ToolName: "CronCreate",
		Data:     json.RawMessage(`{"cron":"*/5 * * * *","prompt":"检查 CI"}`),
	}, base)
	c.agentStatus.tracker.OnToolEnd("claude", engine.Event{
		ToolID:     "cron-call-1",
		Status:     engine.Completed,
		Structured: json.RawMessage(`{"id":"cron_1","humanSchedule":"每 5 分钟"}`),
	}, base)

	st := a.activeChatAgentStatus(c, base)
	if len(st.Loops) != 1 || st.Loops[0].ID != "cron_1" {
		t.Fatalf("unexpected local agent status: %+v", st)
	}
	if a.chatIdleDue(c, base.Add(2*time.Hour)) {
		t.Fatal("chatIdleDue should be false while native loop is active")
	}

	// Remote chat projection
	rc := &chatState{}
	rc.meta.ID = "chat-remote"
	rc.meta.HostID = "host-1"
	rc.agentStatus.remote = &remote.ChatAgentStatus{
		ChatID:  "chat-remote",
		Version: 1,
		Todos: []remote.ChatTodo{
			{ID: "t1", Content: "步骤一", Status: "completed"},
			{ID: "t2", Content: "步骤二", Status: "in_progress"},
		},
	}
	if agentCompletedTodos(rc.agentStatus.remote.Todos) != 1 {
		t.Fatalf("expected 1 completed todo")
	}
}
