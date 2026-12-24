package app

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/remote"
)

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

func (t *eventTap) mentions(marker string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ev := range t.events {
		if strings.Contains(string(ev.Data), marker) {
			return true
		}
	}
	return false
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

func remoteChatRunEventData(t *testing.T, chatID string, version uint64, runID string) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"chat_id": chatID,
		"version": version,
		"items": []remote.ChatItem{
			{ID: "aaaabbbbccccdddd", Kind: "user", Text: "run it"},
			{ID: "run:" + runID, Kind: "run", RunID: runID},
		},
	})
	if err != nil {
		t.Fatalf("marshal run chat event: %v", err)
	}
	return data
}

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

	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 2,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "two"}},
	})
	f.server.Publish()
	waitFor(t, "the pushed chat event to reach the subscriber", 10*time.Second, func() bool {
		for _, name := range tap.names() {
			if name == "chat" || name == "chat.delta" {
				return true
			}
		}
		return false
	})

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

	f.ui.do(t, func() { f.app.stopRemoteChatLinks() })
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
	f.ui.do(t, func() {

		current.handleEvent(oldGen-1, remote.Event{
			Name: "chat", Data: chatEventData(t, f.chatID, 4, "stale-generation-marker"),
		})
	})
	if tap.mentions("stale-generation-marker") {
		t.Fatal("a stale-generation event reached the subscriber")
	}
}

func TestRemoteChatReconnectForgetsStaleRuns(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const oldRun = "aaaa000000000001"
	const newRun = "bbbb000000000002"
	link := f.online()

	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "chat", Data: remoteChatRunEventData(t, f.chatID, 2, oldRun),
		})
	})
	var oldGen int
	f.ui.do(t, func() { oldGen = link.gen })
	if oldGen == 0 {
		t.Fatal("the link has no connection generation")
	}

	f.ui.do(t, func() {
		link.postOpen(link.storedClient(), oldGen+1)
	})
	waitFor(t, "the new connection generation", 10*time.Second, func() bool {
		var gen int
		var state remoteChatState
		f.ui.do(t, func() { gen, state = link.gen, link.State() })
		return gen == oldGen+1 && state == remoteChatOnline
	})

	f.ui.do(t, func() { f.app.interruptRemoteChatTurn(f.app.chatByID(f.chatID)) })
	time.Sleep(150 * time.Millisecond)
	if calls := f.backend.chatInterruptCalls(); len(calls) != 0 {
		t.Fatalf("an interrupt before the first projection reached the host: %v", calls)
	}

	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "chat", Data: remoteChatRunEventData(t, f.chatID, 1, newRun),
		})
	})

	f.ui.do(t, func() { f.app.interruptRemoteChatTurn(f.app.chatByID(f.chatID)) })
	waitFor(t, "chat.interrupt for the new connection", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
	if got := f.backend.chatInterruptCalls()[0]; got != f.chatID {
		t.Fatalf("chat.interrupt = %q, want %q", got, f.chatID)
	}
}
