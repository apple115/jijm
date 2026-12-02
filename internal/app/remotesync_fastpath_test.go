package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

func syncCalls(b *remoteHostTestBackend) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

func TestRemoteSyncFastPathSkipsUnchangedAndPullsConcurrentHostWrites(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	// Seed 10 chats on the host so the client has plenty of unchanged history.
	const numChats = 10
	for i := 0; i < numChats; i++ {
		id := fmt.Sprintf("c%02d", i)
		meta := Chat{ID: id, Title: "chat " + id, HostID: hostSvc.DeviceID(), Created: 1000, Updated: 1000}
		if err := hostSvc.CreateChatRow(meta); err != nil {
			t.Fatalf("host CreateChatRow %s: %v", id, err)
		}
		if _, err := hostSvc.AppendChatItem(id, ChatItem{Kind: ChatUser, Text: "seed " + id, Time: time.UnixMilli(1000)}); err != nil {
			t.Fatalf("host AppendChatItem %s: %v", id, err)
		}
	}

	device := remote.Device{
		ID:       "0d1e2f3a-4455-4678-9abc-def012345678",
		Name:     "Mac client",
		PSK:      testRemoteHostPSK(9),
		PairedAt: time.Now().UnixMilli(),
	}
	srv, backend, certPEM := startRemoteHostTestServer(t, hostSvc, device)
	addr := srv.Addr().String()
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}

	client, err := remote.Dial(context.Background(), remote.ClientConfig{
		Addrs:           []string{addr},
		CertFingerprint: fingerprint,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		PSK:             device.PSK,
	})
	if err != nil {
		t.Fatalf("remote.Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	clientStore := localstore.NewClientSyncStore(clientSvc, hostSvc.DeviceID(), nil, nil)
	clientEngine := localsync.New(clientStore, clientSvc.WorkspaceID(), clientSvc.DeviceID())
	knownHostVV := make(map[string]doc.VV)

	// Initial full sync brings all 10 chats + workspace to parity and populates knownHostVV.
	initSession := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	initSession.SetKnownHostVV(knownHostVV)
	if _, err := initSession.Run(context.Background()); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	// 1. Modify ONLY the last chat (c09) on the client, then run a full Run().
	// Unchanged chats c00..c08 and workspace should trigger 0 RPCs; c09 should
	// push directly without a pull -> total 2 RPCs (hello + push).
	targetChat := "c09"
	m1ID, err := clientSvc.AppendChatItem(targetChat, ChatItem{
		Kind: ChatUser, Text: "hello agent", Time: time.UnixMilli(2000),
	})
	if err != nil {
		t.Fatalf("client AppendChatItem m1: %v", err)
	}
	callsBefore := syncCalls(backend)
	fullSession := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	fullSession.SetKnownHostVV(knownHostVV)
	if _, err := fullSession.Run(context.Background()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := syncCalls(backend) - callsBefore; got != 2 {
		t.Fatalf("full Run with 1 modified chat out of %d made %d sync RPCs, want 2 (hello + push)", numChats, got)
	}

	// 2. Now use the PushDirty fast path when only c09 changes (no concurrent host writes):
	// should take exactly 1 RPC (direct push, no hello/plan).
	if _, err := clientSvc.AppendChatItem(targetChat, ChatItem{
		Kind: ChatUser, Text: "quick follow-up", Time: time.UnixMilli(2100),
	}); err != nil {
		t.Fatalf("client AppendChatItem quick: %v", err)
	}
	callsBefore = syncCalls(backend)
	dirtySession := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	dirtySession.SetKnownHostVV(knownHostVV)
	if _, err := dirtySession.PushDirty(context.Background(), []string{"chat-" + targetChat}); err != nil {
		t.Fatalf("PushDirty: %v", err)
	}
	if got := syncCalls(backend) - callsBefore; got != 1 {
		t.Fatalf("PushDirty for 1 dirty doc made %d sync RPCs, want 1", got)
	}

	// 3. Concurrent write scenario:
	// Host is actively executing m1 and writes a tool + reply with ReplyTo=m1,
	// while the client has NOT synced yet and sends another user message m2.
	if _, err := hostSvc.AppendChatItem(targetChat, ChatItem{
		Kind: ChatTool, ToolName: "Read", ReplyTo: m1ID, Time: time.UnixMilli(2200),
	}); err != nil {
		t.Fatalf("host AppendChatItem tool: %v", err)
	}
	if _, err := hostSvc.AppendChatItem(targetChat, ChatItem{
		Kind: ChatAssistant, Text: "answer to m1", ReplyTo: m1ID, Time: time.UnixMilli(2300),
	}); err != nil {
		t.Fatalf("host AppendChatItem reply: %v", err)
	}
	m2ID, err := clientSvc.AppendChatItem(targetChat, ChatItem{
		Kind: ChatUser, Text: "second question while host busy", Time: time.UnixMilli(2250),
	});
	if err != nil {
		t.Fatalf("client AppendChatItem m2: %v", err)
	}

	// PushDirty sends m2, sees host's ack VV is ahead of localVV, and immediately
	// pulls host's concurrent tool + reply without waiting for a periodic reconcile.
	concurrentSession := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	concurrentSession.SetKnownHostVV(knownHostVV)
	if _, err := concurrentSession.PushDirty(context.Background(), []string{"chat-" + targetChat}); err != nil {
		t.Fatalf("concurrent PushDirty: %v", err)
	}

	// Verify client received host's reply AND Turn ordering kept m1's tool+reply
	// grouped under m1 instead of letting m2 splice into the middle.
	items, err := clientSvc.LoadChatItems(targetChat)
	if err != nil {
		t.Fatalf("client LoadChatItems: %v", err)
	}
	var idxM1, idxTool, idxReply, idxM2 = -1, -1, -1, -1
	for i, it := range items {
		switch {
		case it.DocID == m1ID:
			idxM1 = i
		case it.Kind == ChatTool && it.ReplyTo == m1ID:
			idxTool = i
		case it.Kind == ChatAssistant && it.Text == "answer to m1":
			idxReply = i
		case it.DocID == m2ID:
			idxM2 = i
		}
	}
	if idxM1 < 0 || idxTool < 0 || idxReply < 0 || idxM2 < 0 {
		t.Fatalf("missing expected items after concurrent PushDirty: m1=%d tool=%d reply=%d m2=%d", idxM1, idxTool, idxReply, idxM2)
	}
	if !(idxM1 < idxTool && idxTool < idxReply && idxReply < idxM2) {
		t.Fatalf("turn ordering broken: m1=%d tool=%d reply=%d m2=%d (want m1 < tool < reply < m2)", idxM1, idxTool, idxReply, idxM2)
	}
}
