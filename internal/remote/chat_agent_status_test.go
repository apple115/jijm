package remote

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type chatAgentStatusTestBackend struct {
	*fakeBackend

	mu     sync.Mutex
	states map[string]ChatAgentStatus
}

func newChatAgentStatusTestBackend() *chatAgentStatusTestBackend {
	return &chatAgentStatusTestBackend{
		fakeBackend: newFakeBackend(),
		states:      make(map[string]ChatAgentStatus),
	}
}

func (b *chatAgentStatusTestBackend) ChatAgentStatusSnapshot(chatID string) (ChatAgentStatus, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.states[chatID]
	if !ok {
		return ChatAgentStatus{ChatID: chatID}, nil
	}
	return st, nil
}

func (b *chatAgentStatusTestBackend) setStatus(chatID string, st ChatAgentStatus) {
	b.mu.Lock()
	st.ChatID = chatID
	b.states[chatID] = st
	b.mu.Unlock()
}

func TestServerChatAgentStatusPushAndClear(t *testing.T) {
	backend := newChatAgentStatusTestBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}

	backend.setStatus("chat-1", ChatAgentStatus{
		Version: 1,
		Activities: []ChatActivity{
			{
				ID: "b81x3gxp3", Kind: ChatActivityTask, Tool: "Bash", Status: ChatActivityRunning,
				Source: ChatActivitySourceEngine, Engine: "claude", Title: "gh run watch",
				Stop: &ChatStop{Tool: "TaskStop", ID: "b81x3gxp3"},
			},
			{
				ID: "cron-1", Kind: ChatActivityLoop, Tool: "CronCreate", Status: ChatActivityPending,
				Source: ChatActivitySourceEngine, Engine: "claude", Title: "检查 CI",
				Schedule: "每 5 分钟", Recurring: true,
			},
			{
				ID: "t-1", Kind: ChatActivityTodo, Tool: "todo", Status: ChatActivityRunning,
				Source: ChatActivitySourceEngine, Engine: "claude", Title: "写协议",
			},
			{
				ID: "run-1", Kind: ChatActivityTask, Tool: "hc", Status: ChatActivityRunning,
				Source: ChatActivitySourceHost, Title: "ci-watch", Detail: "claude · t7",
				Stop: &ChatStop{Tool: "hc", ID: "t7"},
			},
		},
	})
	srv.Publish()

	ev := client.readEvent(t, "chat.agent_status", 2*time.Second)
	var got ChatAgentStatus
	if err := json.Unmarshal(ev, &got); err != nil {
		t.Fatalf("decode chat.agent_status: %v", err)
	}
	if got.ChatID != "chat-1" || len(got.Activities) != 4 {
		t.Fatalf("unexpected activities: %+v", got)
	}
	byID := map[string]ChatActivity{}
	for _, a := range got.Activities {
		byID[a.ID] = a
	}
	if byID["b81x3gxp3"].Stop == nil || byID["b81x3gxp3"].Stop.Tool != "TaskStop" {
		t.Fatalf("engine task stop descriptor lost: %+v", byID["b81x3gxp3"])
	}
	if byID["run-1"].Source != ChatActivitySourceHost || byID["run-1"].Stop.ID != "t7" {
		t.Fatalf("host row lost: %+v", byID["run-1"])
	}
	if byID["cron-1"].Schedule != "每 5 分钟" || !byID["cron-1"].Recurring {
		t.Fatalf("loop lost: %+v", byID["cron-1"])
	}

	// Clearing everything pushes one empty non-nil snapshot so the client hides the chip.
	backend.setStatus("chat-1", ChatAgentStatus{Version: 2})
	srv.Publish()

	ev = client.readEvent(t, "chat.agent_status", 2*time.Second)
	var cleared ChatAgentStatus
	if err := json.Unmarshal(ev, &cleared); err != nil {
		t.Fatalf("decode cleared chat.agent_status: %v", err)
	}
	if cleared.Activities == nil {
		t.Fatalf("expected a non-nil empty slice, got %+v", cleared)
	}
	if len(cleared.Activities) != 0 {
		t.Fatalf("expected empty status after clear, got %+v", cleared)
	}
}
