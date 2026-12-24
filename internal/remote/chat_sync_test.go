package remote

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// readHelloEpoch consumes the post-auth hello and returns its sync epoch.
func readHelloEpoch(t *testing.T, client *testClient) string {
	t.Helper()
	var hello struct {
		SyncEpoch string `json:"sync_epoch"`
	}
	if err := json.Unmarshal(client.readEvent(t, "hello", 2*time.Second), &hello); err != nil {
		t.Fatal(err)
	}
	return hello.SyncEpoch
}

type chatEventBody struct {
	ChatID    string     `json:"chat_id"`
	Version   uint64     `json:"version"`
	Items     []ChatItem `json:"items"`
	Truncated bool       `json:"truncated"`
}

type chatDeltaBody struct {
	ChatID      string     `json:"chat_id"`
	BaseVersion uint64     `json:"base_version"`
	Version     uint64     `json:"version"`
	Upsert      []ChatItem `json:"upsert"`
	Remove      []string   `json:"remove"`
	Reset       bool       `json:"reset"`
}

func (b *fakeBackend) setChat(chatID string, chat ChatSnapshot) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chats[chatID] = chat
}

// openChatAsNewClient sends chat.open the way the mobile app does: it always
// reports the sync epoch it learned from hello.
func openChatAsNewClient(t *testing.T, client *testClient, chatID, epoch string) {
	t.Helper()
	params := map[string]any{"chat_id": chatID}
	if epoch != "" {
		params["sync_epoch"] = epoch
	}
	resp := client.request(t, "chat.open", params)
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
}

func readChatEvent(t *testing.T, client *testClient) chatEventBody {
	t.Helper()
	var event chatEventBody
	if err := json.Unmarshal(client.readEvent(t, "chat", 2*time.Second), &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func readChatDelta(t *testing.T, client *testClient) chatDeltaBody {
	t.Helper()
	var delta chatDeltaBody
	if err := json.Unmarshal(client.readEvent(t, "chat.delta", 2*time.Second), &delta); err != nil {
		t.Fatal(err)
	}
	return delta
}

// TestChatPublishSendsOnlyTheChangedItem pins the streaming path: after a full
// open, a one-item mutation must cost one item, not the whole thread.
func TestChatPublishSendsOnlyTheChangedItem(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	if epoch == "" {
		t.Fatal("hello carried no sync_epoch")
	}

	openChatAsNewClient(t, client, "chat-1", epoch)
	if full := readChatEvent(t, client); full.Version != 4 || len(full.Items) != 2 {
		t.Fatalf("full chat = %+v", full)
	}

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})
	srv.Publish()

	delta := readChatDelta(t, client)
	if delta.ChatID != "chat-1" || delta.BaseVersion != 4 || delta.Version != 5 {
		t.Fatalf("delta = %+v", delta)
	}
	if len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-3" {
		t.Fatalf("delta upsert = %+v, want only item-3", delta.Upsert)
	}
	if len(delta.Remove) != 0 || delta.Reset {
		t.Fatalf("delta remove/reset = %v/%v, want none", delta.Remove, delta.Reset)
	}
}

func TestChatOpenAndPublishKeepNewestItemsWithinFrameBudget(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, client)

	text := strings.Repeat("<", 16<<10)
	items := make([]ChatItem, 16)
	for i := range items {
		items[i] = ChatItem{ID: string(rune('a' + i)), Kind: "assistant", Text: text}
	}
	backend.setChat("chat-1", ChatSnapshot{Version: 5, Items: items})
	openChatAsNewClient(t, client, "chat-1", "")
	assertTail := func(version uint64, newestID string) {
		t.Helper()
		event := readChatEvent(t, client)
		if event.Version != version || !event.Truncated || len(event.Items) == 0 || len(event.Items) >= len(items) {
			t.Fatalf("chat version %d, truncated %v, items %d", event.Version, event.Truncated, len(event.Items))
		}
		for i, item := range event.Items {
			want := len(items) - len(event.Items) + i
			if item.ID != items[want].ID || item.Text != text {
				t.Fatalf("chat item %d = %q (%d bytes), want %q (%d bytes)", i, item.ID, len(item.Text), items[want].ID, len(text))
			}
		}
		if last := event.Items[len(event.Items)-1].ID; last != newestID {
			t.Fatalf("newest item = %q, want %q", last, newestID)
		}
	}
	assertTail(5, "p")

	items = append(items, ChatItem{ID: "q", Kind: "assistant", Text: text})
	backend.setChat("chat-1", ChatSnapshot{Version: 6, Items: items})
	srv.Publish()
	assertTail(6, "q")
	if count := srv.SealFailures(); count != 0 {
		t.Fatalf("oversize frames dropped = %d", count)
	}
}

func TestCollectedPublishDoesNotReopenClosedChat(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)

	backend.setChat("chat-1", ChatSnapshot{Version: 5, Items: []ChatItem{{ID: "next", Text: "update"}}})
	batch, _ := srv.CollectPublish().(*PublishBatch)
	if batch == nil || len(batch.targets) != 1 {
		t.Fatal("publish did not collect the open chat")
	}
	if result := client.request(t, "chat.close", nil); !result.OK {
		t.Fatalf("chat.close failed: %+v", result.Error)
	}
	srv.FlushPublish(batch)
	if watch := batch.targets[0].conn.chatState(); watch.id != "" {
		t.Fatalf("flushing a collected update reopened %q", watch.id)
	}
}

// TestChatPublishSendsRemoval checks that an item dropped from an untruncated
// snapshot is removed on the client.
func TestChatPublishSendsRemoval(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items:   []ChatItem{{ID: "item-1", Kind: "user", Text: "hello"}},
	})
	srv.Publish()

	delta := readChatDelta(t, client)
	if !reflect.DeepEqual(delta.Remove, []string{"item-2"}) {
		t.Fatalf("delta remove = %v, want [item-2]", delta.Remove)
	}
	if len(delta.Upsert) != 0 {
		t.Fatalf("delta upsert = %+v, want none", delta.Upsert)
	}
}

// TestChatPublishSkipsRemovalWhenTruncated pins the window rule: a missing ID
// in a truncated snapshot is outside the tail window, not deleted.
func TestChatPublishSkipsRemovalWhenTruncated(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)

	backend.setChat("chat-1", ChatSnapshot{
		Version:   5,
		Items:     []ChatItem{{ID: "item-1", Kind: "user", Text: "hello"}},
		Truncated: true,
	})
	srv.Publish()

	delta := readChatDelta(t, client)
	if len(delta.Remove) != 0 {
		t.Fatalf("delta remove = %v, want none for a truncated snapshot", delta.Remove)
	}
	if len(delta.Upsert) != 0 {
		t.Fatalf("delta upsert = %+v, want none", delta.Upsert)
	}
}

// TestChatPublishRemovesRetiredStreamRowWhenTruncated checks that an ephemeral
// stream reply row (as:…) dropped from a truncated snapshot is explicitly
// removed in the delta while older persisted rows that fell off the head are
// not.
func TestChatPublishRemovesRetiredStreamRowWhenTruncated(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	backend.setChat("chat-1", ChatSnapshot{
		Version: 4,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "as:m1:0", Kind: "assistant", Text: "streaming"},
		},
		Truncated: true,
	})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	if full := readChatEvent(t, client); full.Version != 4 || !full.Truncated || len(full.Items) != 3 {
		t.Fatalf("initial truncated snapshot = %+v", full)
	}

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "1111111111111111", Kind: "assistant", Text: "streaming done"},
		},
		Truncated: true,
	})
	srv.Publish()

	delta := readChatDelta(t, client)
	if delta.Reset {
		t.Fatalf("delta unexpectedly reset on truncated stream retirement: %+v", delta)
	}
	if !reflect.DeepEqual(delta.Remove, []string{"as:m1:0"}) {
		t.Fatalf("delta remove = %v, want [as:m1:0] without removing item-1", delta.Remove)
	}
	if len(delta.Upsert) != 1 || delta.Upsert[0].ID != "1111111111111111" {
		t.Fatalf("delta upsert = %+v, want only 1111111111111111", delta.Upsert)
	}
}

// TestChatPublishResetsOnHistoryReload covers a jump to an unrelated tail: the
// client cannot merge, so the server sends a reset with the whole snapshot.
func TestChatPublishResetsOnHistoryReload(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)

	backend.setChat("chat-1", ChatSnapshot{
		Version: 9,
		Items: []ChatItem{
			{ID: "item-7", Kind: "user", Text: "new"},
			{ID: "item-8", Kind: "assistant", Text: "tail"},
		},
	})
	srv.Publish()

	delta := readChatDelta(t, client)
	if !delta.Reset {
		t.Fatal("delta did not request a reset for a low-overlap snapshot")
	}
	if delta.BaseVersion != 4 || delta.Version != 9 {
		t.Fatalf("delta versions = %d/%d, want 4/9", delta.BaseVersion, delta.Version)
	}
	if got := []string{delta.Upsert[0].ID, delta.Upsert[1].ID}; !reflect.DeepEqual(got, []string{"item-7", "item-8"}) {
		t.Fatalf("reset upsert = %v", got)
	}
	if !reflect.DeepEqual(delta.Remove, []string{"item-1", "item-2"}) {
		t.Fatalf("reset remove = %v", delta.Remove)
	}
}

// TestChatResumeAfterReconnect checks that a reconnecting device with the
// matching epoch and version gets a delta instead of the full thread.
func TestChatResumeAfterReconnect(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)

	first := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, first)
	openChatAsNewClient(t, first, "chat-1", epoch)
	if full := readChatEvent(t, first); full.Version != 4 {
		t.Fatalf("full chat version = %d, want 4", full.Version)
	}
	first.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})

	second := dialTestClient(t, srv.Addr().String(), certPEM, device)
	if got := readHelloEpoch(t, second); got != epoch {
		t.Fatalf("epoch after reconnect = %q, want %q", got, epoch)
	}
	resp := second.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 4,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	delta := readChatDelta(t, second)
	if delta.BaseVersion != 4 || delta.Version != 5 || len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-3" {
		t.Fatalf("resume delta = %+v", delta)
	}
}

// TestChatResumeAfterSwitchingChats pins the path the phone takes every time
// someone taps back into a chat: visiting another chat in between must not
// cost the full thread when the first chat is opened again.
func TestChatResumeAfterSwitchingChats(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	backend.setChat("chat-2", ChatSnapshot{
		Version: 4,
		Items:   []ChatItem{{ID: "other-1", Kind: "user", Text: "elsewhere"}},
	})

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)

	openChatAsNewClient(t, client, "chat-1", epoch)
	if full := readChatEvent(t, client); full.ChatID != "chat-1" || full.Version != 4 {
		t.Fatalf("chat-1 full = %+v", full)
	}
	openChatAsNewClient(t, client, "chat-2", epoch)
	if full := readChatEvent(t, client); full.ChatID != "chat-2" || full.Version != 4 {
		t.Fatalf("chat-2 full = %+v", full)
	}

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})
	resp := client.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 4,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}

	delta := readChatDelta(t, client)
	if delta.BaseVersion != 4 || delta.Version != 5 {
		t.Fatalf("delta versions = %d/%d, want 4/5", delta.BaseVersion, delta.Version)
	}
	if len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-3" {
		t.Fatalf("delta upsert = %+v, want only item-3", delta.Upsert)
	}
}

// TestChatResumeMismatchFallsBackToFull covers a new desktop process (fresh
// epoch) and a stale cached version: both must get the full thread.
func TestChatResumeMismatchFallsBackToFull(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)

	first := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, first)
	openChatAsNewClient(t, first, "chat-1", epoch)
	readChatEvent(t, first)
	first.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })

	// Different epoch (the desktop restarted) must not resume.
	second := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, second)
	resp := second.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 4,
		"sync_epoch":   "stale-epoch",
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	if full := readChatEvent(t, second); full.Version != 4 || len(full.Items) != 2 {
		t.Fatalf("mismatched epoch full chat = %+v", full)
	}
	second.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })

	// Correct epoch but the wrong version must not resume either.
	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})
	third := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, third)
	resp = third.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 3,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	if full := readChatEvent(t, third); full.Version != 5 || len(full.Items) != 3 {
		t.Fatalf("mismatched version full chat = %+v", full)
	}
}

// TestChatPublishKeepsFullForOldClients protects clients that never send a
// sync epoch: after their full open they must keep receiving full snapshots,
// because they do not understand chat.delta.
func TestChatPublishKeepsFullForOldClients(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, client)

	resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	readChatEvent(t, client)

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})
	srv.Publish()

	if full := readChatEvent(t, client); full.Version != 5 || len(full.Items) != 3 {
		t.Fatalf("old-client publish = %+v, want the full thread", full)
	}
	if _, err := client.readFrame(200 * time.Millisecond); err == nil {
		t.Fatal("old client received a chat.delta it cannot apply")
	}
}

func TestChatPublishSkipsProjectionWhileTheVersionIsUnchanged(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)
	srv.Publish()
	if idle := readChatDelta(t, client); idle.Version != 4 {
		t.Fatalf("resync delta = %+v", idle)
	}

	projections := backend.chatCallCount()
	srv.Publish()
	if calls := backend.chatCallCount(); calls != projections {
		t.Fatalf("Publish projected the unchanged chat %d times", calls-projections)
	}

	backend.setChat("chat-1", ChatSnapshot{
		Version: 5,
		Items: []ChatItem{
			{ID: "item-1", Kind: "user", Text: "hello"},
			{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
			{ID: "item-3", Kind: "assistant", Text: "done"},
		},
	})
	srv.Publish()
	delta := readChatDelta(t, client)
	if delta.Version != 5 || len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-3" {
		t.Fatalf("delta after a version bump = %+v", delta)
	}
	if calls := backend.chatCallCount(); calls != projections+1 {
		t.Fatalf("chat projections after a version bump = %d, want %d", calls, projections+1)
	}
}

// TestHelloCarriesConfiguredSyncEpoch verifies the test override and the
// per-process default.
func TestHelloCarriesConfiguredSyncEpoch(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:      "127.0.0.1:0",
		Port:      DefaultPort,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
		Devices:   []Device{device},
		SyncEpoch: "epoch-test",
	}, newFakeBackend(), func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	if got := readHelloEpoch(t, client); got != "epoch-test" {
		t.Fatalf("sync_epoch = %q, want epoch-test", got)
	}

	other, _, otherDevice, otherCert := newTestServer(t)
	otherClient := dialTestClient(t, other.Addr().String(), otherCert, otherDevice)
	if got := readHelloEpoch(t, otherClient); got == "" {
		t.Fatal("default sync epoch is empty")
	}
}
