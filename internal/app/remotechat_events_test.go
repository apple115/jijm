package app

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

// eventTap records the events a link fan-out delivers.
type eventTap struct {
	mu     sync.Mutex
	events []remote.Event
}

func (t *eventTap) add(ev remote.Event) {
	t.mu.Lock()
	t.events = append(t.events, ev)
	t.mu.Unlock()
}

func (t *eventTap) names() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.events))
	for _, ev := range t.events {
		out = append(out, ev.Name)
	}
	return out
}

func (t *eventTap) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.events)
}

func chatEventData(t *testing.T, chatID string, version uint64, text string) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"chat_id": chatID,
		"version": version,
		"items":   []remote.ChatItem{{ID: "aaaabbbbccccdddd", Kind: "assistant", Text: text}},
	})
	if err != nil {
		t.Fatalf("marshal chat event: %v", err)
	}
	return data
}

// TestRemoteChatEventFanout is the subscription contract: every pushed event
// reaches a subscriber registered on the link, an unsubscribed tap stops
// receiving, and a replaced link or a stale connection generation delivers
// nothing.
func TestRemoteChatEventFanout(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "one"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()

	tap := &eventTap{}
	var stop func()
	f.ui.do(t, func() {
		stop = link.onEvent(tap.add)
	})

	// A real host push reaches the subscriber through the fan-out.
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 2,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "two"}},
	})
	f.server.Publish()
	waitFor(t, "the pushed chat event to reach the subscriber", 10*time.Second, func() bool {
		for _, name := range tap.names() {
			if name == "chat" {
				return true
			}
		}
		return false
	})

	// Unsubscribing stops delivery.
	f.ui.do(t, func() { stop() })
	before := tap.count()
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 3,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "three"}},
	})
	f.server.Publish()
	time.Sleep(150 * time.Millisecond)
	if got := tap.count(); got != before {
		t.Fatalf("an unsubscribed tap received %d more events", got-before)
	}

	// A replaced link is closed and delivers nothing.
	f.ui.do(t, func() { f.app.stopRemoteChatLink() })
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	current := f.waitOnline()
	if current == link {
		t.Fatal("the link was not replaced")
	}
	oldGen := 0
	f.ui.do(t, func() {
		oldGen = current.gen
		current.onEvent(tap.add)
	})
	if oldGen == 0 {
		t.Fatal("the current link has no connection generation")
	}
	before = tap.count()
	f.ui.do(t, func() {
		// An event queued by the generation before a reconnect.
		current.handleEvent(oldGen-1, remote.Event{
			Name: "chat", Data: chatEventData(t, f.chatID, 4, "stale"),
		})
	})
	if got := tap.count(); got != before {
		t.Fatalf("a stale-generation event reached the subscriber (%d deliveries)", got-before)
	}
}
