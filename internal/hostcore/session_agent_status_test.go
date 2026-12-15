package hostcore

import (
	"encoding/json"
	"testing"

	"jijm/internal/engine"
	"jijm/internal/remote"
)

// TestChatRuntimeTracksCronCreateForAgentStatus checks the live path the
// desktop and iOS loop UI depends on: a successful CronCreate tool call
// reaches the runtime's agent-status tracker with its job id and prompt.
func TestChatRuntimeTracksCronCreateForAgentStatus(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111111")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "schedule it", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to schedule it")
	})

	fake := (*fakes)[0]
	fake.events <- engine.Event{
		Kind: engine.ToolStart, ToolID: "call-cron", ToolName: "CronCreate",
		Data: json.RawMessage(`{"cron":"*/20 * * * *","prompt":"测试发送 你好","recurring":true,"durable":true}`),
	}
	fake.events <- engine.Event{
		Kind: engine.ToolEnd, ToolID: "call-cron", Status: engine.Completed,
		Data:       json.RawMessage(`"Scheduled recurring job e525edd6 (Every 20 minutes)."`),
		Structured: json.RawMessage(`{"id":"e525edd6","humanSchedule":"Every 20 minutes","recurring":true,"durable":true}`),
	}

	waitRuntime(t, loop, "tracked loop", func() bool {
		st, err := r.ChatAgentStatusSnapshot(meta.ID)
		if err != nil || len(st.Activities) != 1 {
			return false
		}
		act := st.Activities[0]
		return act.ID == "e525edd6" && act.Kind == remote.ChatActivityLoop &&
			act.Title == "测试发送 你好" && act.Schedule == "Every 20 minutes"
	})
}
