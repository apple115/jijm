package remote

import (
	"encoding/json"
	"sync"
	"testing"
	"time"
)

// chatCommandsTestBackend is a Backend that also serves chat.commands. It
// keeps its state behind its own lock because the command handler polls it
// from a connection goroutine while a test writes it.
type chatCommandsTestBackend struct {
	*fakeBackend

	cmdsMu    sync.Mutex
	commands  map[string]ChatCommandsResult
	refreshes []string
	onRefresh func(chatID string)
}

func newChatCommandsTestBackend() *chatCommandsTestBackend {
	return &chatCommandsTestBackend{
		fakeBackend: newFakeBackend(),
		commands:    make(map[string]ChatCommandsResult),
	}
}

func (b *chatCommandsTestBackend) ChatCommandsSnapshot(chatID string) (ChatCommandsResult, error) {
	b.cmdsMu.Lock()
	result, ok := b.commands[chatID]
	b.cmdsMu.Unlock()
	if !ok {
		return ChatCommandsResult{}, ErrUnknownChat
	}
	return result, nil
}

func (b *chatCommandsTestBackend) RefreshChatCommands(chatID string) error {
	b.cmdsMu.Lock()
	b.refreshes = append(b.refreshes, chatID)
	onRefresh := b.onRefresh
	b.cmdsMu.Unlock()
	if onRefresh != nil {
		onRefresh(chatID)
	}
	return nil
}

func (b *chatCommandsTestBackend) setCommands(chatID string, result ChatCommandsResult) {
	b.cmdsMu.Lock()
	b.commands[chatID] = result
	b.cmdsMu.Unlock()
}

func (b *chatCommandsTestBackend) refreshCalls() []string {
	b.cmdsMu.Lock()
	defer b.cmdsMu.Unlock()
	return append([]string(nil), b.refreshes...)
}

func TestServerChatCommandsReturnsSnapshot(t *testing.T) {
	backend := newChatCommandsTestBackend()
	backend.setCommands("chat-1", ChatCommandsResult{
		Commands: []ChatCommand{
			{Name: "compact", Description: "Compact", ArgumentHint: "[instructions]", Aliases: []string{"summarize"}},
			{Name: "review", Builtin: true},
		},
		Loaded:   true,
		Revision: 7,
	})
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.commands", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.commands failed: %+v", resp.Error)
	}
	var result ChatCommandsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Loaded || result.Revision != 7 || len(result.Commands) != 2 {
		t.Fatalf("result = %+v", result)
	}
	if got := result.Commands[0]; got.Name != "compact" || got.ArgumentHint != "[instructions]" ||
		len(got.Aliases) != 1 || got.Aliases[0] != "summarize" {
		t.Fatalf("command fields = %+v", got)
	}
	if !result.Commands[1].Builtin || result.Commands[1].Description != "" {
		t.Fatalf("builtin command = %+v", result.Commands[1])
	}
	// A loaded projection needs no refresh.
	if calls := backend.refreshCalls(); len(calls) != 0 {
		t.Fatalf("loaded state was refreshed: %v", calls)
	}
}

func TestServerChatCommandsRefreshesAndPolls(t *testing.T) {
	backend := newChatCommandsTestBackend()
	backend.setCommands("chat-1", ChatCommandsResult{
		Commands: []ChatCommand{{Name: "compact"}},
		Loaded:   false,
		Revision: 2,
	})
	backend.onRefresh = func(chatID string) {
		// The host's sidecar answers asynchronously, exactly like a real
		// commands frame landing after the refresh returned.
		go func() {
			time.Sleep(10 * time.Millisecond)
			backend.setCommands(chatID, ChatCommandsResult{
				Commands: []ChatCommand{{Name: "compact"}, {Name: "review"}},
				Loaded:   true,
				Revision: 3,
			})
		}()
	}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.commands", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.commands failed: %+v", resp.Error)
	}
	var result ChatCommandsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Loaded || result.Revision != 3 || len(result.Commands) != 2 {
		t.Fatalf("result = %+v, want the polled answer", result)
	}
	if calls := backend.refreshCalls(); len(calls) != 1 || calls[0] != "chat-1" {
		t.Fatalf("refresh calls = %v, want one", calls)
	}
	// The connection stayed usable while the call was in flight.
	if ping := client.request(t, "ping", nil); !ping.OK {
		t.Fatalf("ping after discovery = %+v", ping.Error)
	}
}

func TestServerChatCommandsTimesOutAsAResult(t *testing.T) {
	oldPoll, oldWait := chatCommandsPollEvery, chatCommandsWait
	chatCommandsPollEvery, chatCommandsWait = 5*time.Millisecond, 40*time.Millisecond
	t.Cleanup(func() { chatCommandsPollEvery, chatCommandsWait = oldPoll, oldWait })

	backend := newChatCommandsTestBackend()
	backend.setCommands("chat-1", ChatCommandsResult{
		Commands: []ChatCommand{{Name: "compact"}},
		Loaded:   false,
		Revision: 2,
	})
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.commands", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("a timeout must be a result, not %+v", resp.Error)
	}
	var result ChatCommandsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Loaded || result.Error != "命令加载超时" || len(result.Commands) != 1 || result.Revision != 2 {
		t.Fatalf("timeout result = %+v, want the cache plus a readable error", result)
	}
	if calls := backend.refreshCalls(); len(calls) != 1 {
		t.Fatalf("refresh calls = %v, want one", calls)
	}
}

func TestServerChatCommandsUnknownChat(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newChatCommandsTestBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.commands", map[string]any{"chat_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("response = %+v, want unknown_chat", resp)
	}
	resp = client.request(t, "chat.commands", map[string]any{})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("empty chat_id response = %+v, want bad_request", resp)
	}
}

// TestServerChatCommandsUnsupportedWithoutBackend keeps the optional-interface
// contract: a backend that does not implement it answers unsupported, which an
// older client already reads as "this host cannot ask for commands".
func TestServerChatCommandsUnsupportedWithoutBackend(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.commands", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("response = %+v, want unsupported", resp)
	}
}

func TestServerUnknownMethodStillBadRequest(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "chat.nope", nil)
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" || resp.Error.Message != "unknown method" {
		t.Fatalf("response = %+v, want bad_request unknown method", resp)
	}
}

// drainFrames consumes the frames already queued for this client until the
// connection goes quiet, so a later "nothing was pushed" assertion is about
// that tick and not an earlier event.
func drainFrames(t *testing.T, client *testClient) {
	t.Helper()
	for {
		if _, err := client.readFrame(150 * time.Millisecond); err != nil {
			return
		}
	}
}

// TestServerPublishChatCommands covers the pushed projection: a watched
// chat's commands travel once per change, a chat.open clears the signature so
// the next tick resends them, and chat.close stops them.
func TestServerPublishChatCommands(t *testing.T) {
	backend := newChatCommandsTestBackend()
	backend.setCommands("chat-1", ChatCommandsResult{
		Commands: []ChatCommand{{Name: "compact", Description: "Compact"}},
		Loaded:   true,
		Revision: 1,
	})
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}

	srv.Publish()
	var event struct {
		ChatID   string        `json:"chat_id"`
		Commands []ChatCommand `json:"commands"`
		Loaded   bool          `json:"loaded"`
		Revision uint64        `json:"revision"`
	}
	if err := json.Unmarshal(client.readEvent(t, "chat.commands", 2*time.Second), &event); err != nil {
		t.Fatal(err)
	}
	if event.ChatID != "chat-1" || !event.Loaded || event.Revision != 1 ||
		len(event.Commands) != 1 || event.Commands[0].Name != "compact" {
		t.Fatalf("pushed event = %+v", event)
	}
	drainFrames(t, client)

	srv.Publish()
	if raw, err := client.readFrame(150 * time.Millisecond); err == nil {
		t.Fatalf("an unchanged command list was pushed again: %s", raw)
	}

	backend.setCommands("chat-1", ChatCommandsResult{
		Commands: []ChatCommand{{Name: "compact"}, {Name: "review"}},
		Loaded:   true,
		Revision: 2,
	})
	srv.Publish()
	if err := json.Unmarshal(client.readEvent(t, "chat.commands", 2*time.Second), &event); err != nil {
		t.Fatal(err)
	}
	if event.Revision != 2 || len(event.Commands) != 2 {
		t.Fatalf("changed event = %+v", event)
	}

	// chat.open drops the remembered projection, so the client that just
	// opened the chat hears the full state even when nothing changed.
	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("second chat.open failed: %+v", resp.Error)
	}
	srv.Publish()
	if err := json.Unmarshal(client.readEvent(t, "chat.commands", 2*time.Second), &event); err != nil {
		t.Fatal(err)
	}
	if event.Revision != 2 || len(event.Commands) != 2 {
		t.Fatalf("re-open event = %+v", event)
	}
	drainFrames(t, client)

	if resp := client.request(t, "chat.close", nil); !resp.OK {
		t.Fatalf("chat.close failed: %+v", resp.Error)
	}
	srv.Publish()
	if raw, err := client.readFrame(150 * time.Millisecond); err == nil {
		t.Fatalf("a closed chat still pushed commands: %s", raw)
	}
}

// TestConnPushChatCommandsForce covers the resync branch directly: an
// unchanged projection is skipped, and a forced push resends it.
func TestConnPushChatCommandsForce(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, newChatCommandsTestBackend())
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	srv.mu.Lock()
	var c *conn
	for candidate := range srv.conns {
		c = candidate
	}
	srv.mu.Unlock()
	if c == nil {
		t.Fatal("the connection is missing")
	}
	result := ChatCommandsResult{Commands: []ChatCommand{{Name: "compact"}}, Loaded: true, Revision: 9}
	c.pushChatCommands("chat-1", result, false)
	client.readEvent(t, "chat.commands", 2*time.Second)
	c.pushChatCommands("chat-1", result, false)
	if raw, err := client.readFrame(150 * time.Millisecond); err == nil {
		t.Fatalf("an unchanged projection was pushed: %s", raw)
	}
	c.pushChatCommands("chat-1", result, true)
	var forced struct {
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(client.readEvent(t, "chat.commands", 2*time.Second), &forced); err != nil {
		t.Fatal(err)
	}
	if forced.Revision != 9 {
		t.Fatalf("forced push revision = %d, want 9", forced.Revision)
	}
}
