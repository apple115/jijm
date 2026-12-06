package app

import (
	"encoding/json"
	"strings"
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

// mentions reports whether any delivered event carries marker. A stale event
// is identified by its payload, not by a delivery count: a push from the live
// connection can land at any moment, and counting would race it.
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

// remoteChatRunEventData is one pushed projection whose newest run is runID.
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

	// A real host push reaches the subscriber through the fan-out. The link
	// acknowledges the first projection, so the host may send the change as
	// a delta instead of the full snapshot.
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
		// An event queued by the generation before a reconnect.
		current.handleEvent(oldGen-1, remote.Event{
			Name: "chat", Data: chatEventData(t, f.chatID, 4, "stale-generation-marker"),
		})
	})
	if tap.mentions("stale-generation-marker") {
		t.Fatal("a stale-generation event reached the subscriber")
	}
}

// TestRemoteChatReconnectForgetsStaleRuns is the reconnection contract: a
// new connection claims nothing until the host pushes its first projection.
// The previous snapshot and the rows it left in the chat must not name a run,
// so neither the Terminal tab nor an interrupt can target a run the restarted
// host no longer has.
func TestRemoteChatReconnectForgetsStaleRuns(t *testing.T) {
	f := newRemotePanelTestFixture(t)
	const oldRun = "aaaa000000000001"
	const newRun = "bbbb000000000002"
	link := f.online()

	// The connection before the restart named the old run.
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

	// A new connection opens, and the host has not pushed a projection yet.
	f.ui.do(t, func() {
		link.postOpen(link.client.Load(), oldGen+1)
	})
	waitFor(t, "the new connection generation", 10*time.Second, func() bool {
		var gen int
		var state remoteChatState
		f.ui.do(t, func() { gen, state = link.gen, link.State() })
		return gen == oldGen+1 && state == remoteChatOnline
	})

	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorTerminal
		f.app.syncRemoteLivePanels()
	})
	// The window belongs to the old projection: no attachment may name its
	// run, and no run at all is claimed before the first projection arrives.
	time.Sleep(250 * time.Millisecond)
	var attachedRun string
	var attached bool
	f.ui.do(t, func() {
		attachedRun = f.app.terminal.remote.runID
		attached = f.app.terminal.remote.started
	})
	if attached || attachedRun != "" {
		t.Fatalf("the reconnected panel attached a run from the old projection: %q", attachedRun)
	}

	// Nor may an interrupt in that window reach the host: the chat link has
	// no projection for the new connection, so the stop control would be
	// asking about runs it cannot see.
	f.ui.do(t, func() { f.app.interruptRemoteChatTurn(f.app.chatByID(f.chatID)) })
	time.Sleep(150 * time.Millisecond)
	if calls := f.backend.chatInterruptCalls(); len(calls) != 0 {
		t.Fatalf("an interrupt before the first projection reached the host: %v", calls)
	}

	// The first pushed projection names the new run; the panel follows it and
	// an interrupt now asks the host to stop that chat's turn.
	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "chat", Data: remoteChatRunEventData(t, f.chatID, 1, newRun),
		})
	})
	f.ui.do(t, func() { f.app.syncRemoteLivePanels() })
	waitFor(t, "the terminal attachment for the new run", 10*time.Second, func() bool {
		var runID string
		f.ui.do(t, func() { runID = f.app.terminal.remote.runID })
		return runID == newRun
	})

	f.ui.do(t, func() { f.app.interruptRemoteChatTurn(f.app.chatByID(f.chatID)) })
	waitFor(t, "chat.interrupt for the new connection", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
	if got := f.backend.chatInterruptCalls()[0]; got != f.chatID {
		t.Fatalf("chat.interrupt = %q, want %q", got, f.chatID)
	}
}
