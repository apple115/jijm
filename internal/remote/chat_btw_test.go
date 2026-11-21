package remote

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

type chatBtwTestBackend struct {
	*fakeBackend

	btwMu      sync.Mutex
	states     map[string]ChatBtwState
	sends      []string
	interrupts []string
	closes     []string
}

func newChatBtwTestBackend() *chatBtwTestBackend {
	return &chatBtwTestBackend{
		fakeBackend: newFakeBackend(),
		states:      make(map[string]ChatBtwState),
	}
}

func (b *chatBtwTestBackend) ChatBtwSnapshot(chatID string) (ChatBtwState, error) {
	b.btwMu.Lock()
	defer b.btwMu.Unlock()
	st, ok := b.states[chatID]
	if !ok {
		return ChatBtwState{ChatID: chatID, Turns: []ChatBtwTurn{}}, nil
	}
	return st, nil
}

func (b *chatBtwTestBackend) SendChatBtw(chatID, text string) error {
	b.btwMu.Lock()
	defer b.btwMu.Unlock()
	b.sends = append(b.sends, chatID+":"+text)
	st := b.states[chatID]
	st.ChatID = chatID
	st.Open = true
	st.Working = true
	st.Version++
	st.Turns = append(st.Turns, ChatBtwTurn{
		ID:       "btw-1",
		Question: text,
		Working:  true,
	})
	b.states[chatID] = st
	return nil
}

func (b *chatBtwTestBackend) InterruptChatBtw(chatID string) error {
	b.btwMu.Lock()
	defer b.btwMu.Unlock()
	b.interrupts = append(b.interrupts, chatID)
	st := b.states[chatID]
	st.Working = false
	st.Version++
	b.states[chatID] = st
	return nil
}

func (b *chatBtwTestBackend) CloseChatBtw(chatID string) error {
	b.btwMu.Lock()
	defer b.btwMu.Unlock()
	b.closes = append(b.closes, chatID)
	st := b.states[chatID]
	st.Open = false
	st.Working = false
	st.Turns = nil
	st.Version++
	b.states[chatID] = st
	return nil
}

func TestServerChatBtwRPCsAndPush(t *testing.T) {
	backend := newChatBtwTestBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	if resp := client.request(t, "chat.btw.send", map[string]any{"chat_id": "chat-1", "text": "看看 git diff"}); !resp.OK {
		t.Fatalf("chat.btw.send failed: %+v", resp.Error)
	}
	srv.Publish()

	var got ChatBtwState
	ev := client.readEvent(t, "chat.btw", 2*time.Second)
	if err := json.Unmarshal(ev, &got); err != nil {
		t.Fatalf("unmarshal chat.btw: %v", err)
	}
	if !got.Open || !got.Working || len(got.Turns) != 1 || got.Turns[0].Question != "看看 git diff" {
		t.Fatalf("unexpected pushed btw state: %+v", got)
	}

	if resp := client.request(t, "chat.btw.interrupt", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.btw.interrupt failed: %+v", resp.Error)
	}
	srv.Publish()
	ev = client.readEvent(t, "chat.btw", 2*time.Second)
	if err := json.Unmarshal(ev, &got); err != nil {
		t.Fatalf("unmarshal chat.btw after interrupt: %v", err)
	}
	if !got.Open || got.Working {
		t.Fatalf("expected open=true working=false after interrupt: %+v", got)
	}

	if resp := client.request(t, "chat.btw.close", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.btw.close failed: %+v", resp.Error)
	}
	srv.Publish()
	ev = client.readEvent(t, "chat.btw", 2*time.Second)
	if err := json.Unmarshal(ev, &got); err != nil {
		t.Fatalf("unmarshal chat.btw after close: %v", err)
	}
	if got.Open || len(got.Turns) != 0 {
		t.Fatalf("expected closed empty state: %+v", got)
	}
}
