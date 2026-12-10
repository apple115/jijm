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

	c.agentStatus.tracker.OnEvent("claude", engine.Event{
		Kind:     engine.ToolStart,
		ToolID:   "cron-call-1",
		ToolName: "CronCreate",
		Data:     json.RawMessage(`{"cron":"*/5 * * * *","prompt":"检查 CI"}`),
	}, base)
	c.agentStatus.tracker.OnEvent("claude", engine.Event{
		Kind:       engine.ToolEnd,
		ToolID:     "cron-call-1",
		Status:     engine.Completed,
		Structured: json.RawMessage(`{"id":"cron_1","humanSchedule":"每 5 分钟"}`),
	}, base)

	st := a.activeChatAgentStatus(c, base)
	if len(st.Activities) != 1 || st.Activities[0].ID != "cron_1" {
		t.Fatalf("unexpected local agent status: %+v", st)
	}
	if a.chatIdleDue(c, base.Add(2*time.Hour)) {
		t.Fatal("chatIdleDue should be false while a native loop is active")
	}

	counts := countActivities(st)
	if counts.loops != 1 || counts.running != 0 {
		t.Fatalf("counts = %+v", counts)
	}
	if preview := agentStatusPreview(st); preview != "每 5 分钟 · 检查 CI" {
		t.Fatalf("preview = %q", preview)
	}

	// Remote chat projection: the host already merged its own workers.
	rc := &chatState{}
	rc.meta.ID = "chat-remote"
	rc.meta.HostID = "host-1"
	rc.agentStatus.remote = &remote.ChatAgentStatus{
		ChatID:  "chat-remote",
		Version: 1,
		Activities: []remote.ChatActivity{
			{ID: "t1", Kind: remote.ChatActivityTodo, Status: remote.ChatActivityDone, Title: "步骤一"},
			{ID: "t2", Kind: remote.ChatActivityTodo, Status: remote.ChatActivityRunning, Title: "步骤二"},
			{ID: "run-1", Kind: remote.ChatActivityTask, Tool: "hc", Source: remote.ChatActivitySourceHost, Status: remote.ChatActivityRunning, Title: "ci-watch"},
		},
	}
	remoteCounts := countActivities(a.activeChatAgentStatus(rc, base))
	if remoteCounts.todos != 2 || remoteCounts.todosDone != 1 || remoteCounts.running != 1 {
		t.Fatalf("remote counts = %+v", remoteCounts)
	}
	if preview := agentStatusPreview(a.activeChatAgentStatus(rc, base)); preview != "ci-watch" {
		t.Fatalf("remote preview = %q", preview)
	}
}

// A one-shot wake that has already fired is over, whatever the last push said.
func TestChatAgentStatusRemotePrunesExpiredWake(t *testing.T) {
	a := New("")
	base := time.Date(2026, 12, 9, 16, 0, 0, 0, time.UTC)
	rc := &chatState{}
	rc.meta.ID = "chat-remote"
	rc.meta.HostID = "host-1"
	rc.agentStatus.remote = &remote.ChatAgentStatus{
		ChatID: "chat-remote",
		Activities: []remote.ChatActivity{{
			ID: "wake-1", Kind: remote.ChatActivityLoop, Tool: "ScheduleWakeup",
			Status: remote.ChatActivityPending, ExpiresAtMs: base.Add(2 * time.Minute).UnixMilli(),
		}},
	}
	if got := a.activeChatAgentStatus(rc, base.Add(4*time.Minute)); len(got.Activities) != 0 {
		t.Fatalf("expired wake survived: %+v", got.Activities)
	}
}

func TestActivityStopInstructionNamesTheEngineTool(t *testing.T) {
	cases := []struct {
		activity remote.ChatActivity
		want     string
	}{
		{
			activity: remote.ChatActivity{ID: "b81x3gxp3", Title: "gh run watch", Stop: &remote.ChatStop{Tool: "TaskStop", ID: "b81x3gxp3"}},
			want:     "请调用 TaskStop 停止后台任务 b81x3gxp3（gh run watch）。",
		},
		{
			activity: remote.ChatActivity{ID: "cron_1", Stop: &remote.ChatStop{Tool: "CronDelete", ID: "cron_1"}},
			want:     "请调用 CronDelete 取消定时循环 cron_1。",
		},
		{
			activity: remote.ChatActivity{ID: "task_99", Stop: &remote.ChatStop{Tool: "manage_task", ID: "task_99"}},
			want:     "请调用 manage_task 取消任务 task_99。",
		},
	}
	for _, tc := range cases {
		if got := activityStopInstruction(tc.activity); got != tc.want {
			t.Fatalf("instruction = %q, want %q", got, tc.want)
		}
	}
}
