package remote

import (
	"testing"
	"time"
)

// ackChat sends one chat.ack and returns the server's answer.
func ackChat(t *testing.T, client *testClient, chatID string, version uint64) serverMessage {
	t.Helper()
	resp := client.request(t, "chat.ack", map[string]any{
		"chat_id": chatID,
		"version": version,
	})
	if !resp.OK {
		t.Fatalf("chat.ack failed: %+v", resp.Error)
	}
	return resp
}

func chatWithItems(version uint64, ids ...string) ChatSnapshot {
	items := make([]ChatItem, 0, len(ids))
	for i, id := range ids {
		kind := "assistant"
		if i%2 == 0 {
			kind = "user"
		}
		items = append(items, ChatItem{ID: id, Kind: kind, Text: id})
	}
	return ChatSnapshot{Version: version, Items: items}
}

// TestChatAckResumesFromTheAcknowledgedVersion pins the cursor's happy path:
// the device acks what it applied, reconnects, and the host diffs from the
// acknowledged version instead of trusting its own send watermark.
func TestChatAckResumesFromTheAcknowledgedVersion(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)

	first := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, first)
	openChatAsNewClient(t, first, "chat-1", epoch)
	if full := readChatEvent(t, first); full.Version != 4 {
		t.Fatalf("full chat version = %d, want 4", full.Version)
	}
	ackChat(t, first, "chat-1", 4)

	backend.setChat("chat-1", chatWithItems(5, "item-1", "item-2", "item-3"))
	srv.Publish()
	if delta := readChatDelta(t, first); delta.BaseVersion != 4 || delta.Version != 5 {
		t.Fatalf("delta versions = %d/%d, want 4/5", delta.BaseVersion, delta.Version)
	}
	ackChat(t, first, "chat-1", 5)

	first.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })

	backend.setChat("chat-1", chatWithItems(6, "item-1", "item-2", "item-3", "item-4"))
	second := dialTestClient(t, srv.Addr().String(), certPEM, device)
	if got := readHelloEpoch(t, second); got != epoch {
		t.Fatalf("epoch after reconnect = %q, want %q", got, epoch)
	}
	resp := second.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 5,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	delta := readChatDelta(t, second)
	if delta.BaseVersion != 5 || delta.Version != 6 {
		t.Fatalf("resume delta versions = %d/%d, want 5/6", delta.BaseVersion, delta.Version)
	}
	if len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-4" {
		t.Fatalf("resume delta upsert = %+v, want item-4", delta.Upsert)
	}
}

// TestChatAckBehindSentRepairsWithSnapshot covers a pushed delta that never
// reached the device. The device keeps acking the version it actually holds;
// the host answers with the stored full projection, so later deltas are
// anchored on a state the device has.
func TestChatAckBehindSentRepairsWithSnapshot(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	if full := readChatEvent(t, client); full.Version != 4 {
		t.Fatalf("full chat version = %d, want 4", full.Version)
	}
	ackChat(t, client, "chat-1", 4)

	// Two projections are pushed; the device receives neither, so it stays
	// at version 4 and says so.
	backend.setChat("chat-1", chatWithItems(5, "item-1", "item-2", "item-3"))
	srv.Publish()
	if delta := readChatDelta(t, client); delta.BaseVersion != 4 || delta.Version != 5 {
		t.Fatalf("first delta versions = %d/%d, want 4/5", delta.BaseVersion, delta.Version)
	}
	backend.setChat("chat-1", chatWithItems(6, "item-1", "item-2", "item-3", "item-4"))
	srv.Publish()
	if delta := readChatDelta(t, client); delta.BaseVersion != 5 || delta.Version != 6 {
		t.Fatalf("second delta versions = %d/%d, want 5/6", delta.BaseVersion, delta.Version)
	}

	ackChat(t, client, "chat-1", 4)
	repair := readChatEvent(t, client)
	if repair.Version != 6 {
		t.Fatalf("repair snapshot version = %d, want 6", repair.Version)
	}
	if len(repair.Items) != 4 {
		t.Fatalf("repair snapshot items = %+v, want the full four-item projection", repair.Items)
	}

	// Once the repair is acknowledged, the next projection is a delta again.
	ackChat(t, client, "chat-1", 6)
	backend.setChat("chat-1", chatWithItems(7, "item-1", "item-2", "item-3", "item-4", "item-5"))
	srv.Publish()
	delta := readChatDelta(t, client)
	if delta.BaseVersion != 6 || delta.Version != 7 {
		t.Fatalf("delta after repair versions = %d/%d, want 6/7", delta.BaseVersion, delta.Version)
	}
	if len(delta.Upsert) != 1 || delta.Upsert[0].ID != "item-5" {
		t.Fatalf("delta after repair upsert = %+v, want item-5", delta.Upsert)
	}
}

// TestChatOpenDoesNotTrustUnackedSendWatermark: a device that acks must have
// acknowledged the exact version it claims. A pushed projection whose ack was
// lost on the dropped connection is answered with the full snapshot.
func TestChatOpenDoesNotTrustUnackedSendWatermark(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)

	first := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, first)
	openChatAsNewClient(t, first, "chat-1", epoch)
	readChatEvent(t, first)
	ackChat(t, first, "chat-1", 4)

	backend.setChat("chat-1", chatWithItems(5, "item-1", "item-2", "item-3"))
	srv.Publish()
	if delta := readChatDelta(t, first); delta.Version != 5 {
		t.Fatalf("delta version = %d, want 5", delta.Version)
	}
	// The device applied version 5 but the connection died before its ack.
	first.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })

	second := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, second)
	resp := second.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 5,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	full := readChatEvent(t, second)
	if full.Version != 5 || len(full.Items) != 3 {
		t.Fatalf("unacked watermark resume = %+v, want the full version-5 snapshot", full)
	}

	// The ack of that snapshot restores delta resume for the next reconnect.
	ackChat(t, second, "chat-1", 5)
	second.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })
	backend.setChat("chat-1", chatWithItems(6, "item-1", "item-2", "item-3", "item-4"))
	third := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, third)
	resp = third.request(t, "chat.open", map[string]any{
		"chat_id":      "chat-1",
		"have_version": 5,
		"sync_epoch":   epoch,
	})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	delta := readChatDelta(t, third)
	if delta.BaseVersion != 5 || delta.Version != 6 {
		t.Fatalf("delta versions after acked repair = %d/%d, want 5/6", delta.BaseVersion, delta.Version)
	}
}

// TestChatAckClampsClaimsPastTheSendWatermark keeps a stale or hostile claim
// from making the cursor name a projection the server never pushed.
func TestChatAckClampsClaimsPastTheSendWatermark(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	epoch := readHelloEpoch(t, client)
	openChatAsNewClient(t, client, "chat-1", epoch)
	readChatEvent(t, client)

	ackChat(t, client, "chat-1", 99)
	backend.setChat("chat-1", chatWithItems(5, "item-1", "item-2", "item-3"))
	srv.Publish()
	delta := readChatDelta(t, client)
	if delta.BaseVersion != 4 || delta.Version != 5 {
		t.Fatalf("delta versions after clamped ack = %d/%d, want 4/5", delta.BaseVersion, delta.Version)
	}
}

func TestChatAckRequiresChatID(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	readHelloEpoch(t, client)

	resp := client.request(t, "chat.ack", map[string]any{"version": 4})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("chat.ack without chat_id = %+v, want bad_request", resp)
	}
}
