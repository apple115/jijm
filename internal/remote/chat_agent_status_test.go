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
		Loops: []ChatLoop{{
			ID:        "cron-1",
			Engine:    "claude",
			Tool:      "CronCreate",
			Prompt:    "检查 CI",
			Schedule:  "每 5 分钟",
			Recurring: true,
		}},
		Todos: []ChatTodo{{
			ID:      "t-1",
			Content: "写协议",
			Status:  "in_progress",
		}},
		Subagents: []ChatSubagent{{
			ID:     "ag-1",
			Engine: "claude",
			Tool:   "Agent",
			Role:   "Researcher",
			Status: "running",
		}},
	})
	srv.Publish()

	ev := client.readEvent(t, "chat.agent_status", 2*time.Second)
	var got ChatAgentStatus
	if err := json.Unmarshal(ev, &got); err != nil {
		t.Fatalf("decode chat.agent_status: %v", err)
	}
	if got.ChatID != "chat-1" || len(got.Loops) != 1 || got.Loops[0].ID != "cron-1" {
		t.Fatalf("unexpected loops: %+v", got)
	}
	if len(got.Todos) != 1 || got.Todos[0].Status != "in_progress" {
		t.Fatalf("unexpected todos: %+v", got)
	}
	if len(got.Subagents) != 1 || got.Subagents[0].Status != "running" {
		t.Fatalf("unexpected subagents: %+v", got)
	}

	// Clearing all sections pushes an empty non-nil snapshot so the client hides the pill.
	backend.setStatus("chat-1", ChatAgentStatus{Version: 2})
	srv.Publish()

	ev = client.readEvent(t, "chat.agent_status", 2*time.Second)
	var cleared ChatAgentStatus
	if err := json.Unmarshal(ev, &cleared); err != nil {
		t.Fatalf("decode cleared chat.agent_status: %v", err)
	}
	if cleared.Loops == nil || cleared.Todos == nil || cleared.Subagents == nil {
		t.Fatalf("expected non-nil empty slices, got %+v", cleared)
	}
	if len(cleared.Loops) != 0 || len(cleared.Todos) != 0 || len(cleared.Subagents) != 0 {
		t.Fatalf("expected empty status after clear, got %+v", cleared)
	}
}
