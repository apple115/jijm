package app

import (
	"bytes"
	"context"
	"testing"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/claude"
	"jijm/internal/doc"
	"jijm/internal/localsync"
	"jijm/internal/remote"
)

// waitFor polls cond until it holds or the deadline passes. Steps with an
// existing helper (waitChatExecState, expectTurn) use that instead; this one
// covers everything else with a bounded deadline instead of a fixed sleep.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitHostExecAccepted waits until the host executor's claimed turn has been
// accepted by the sidecar. Injecting turn_end before that point would race
// the flush goroutine and leave the item running forever.
func waitHostExecAccepted(t *testing.T, ui *testUILoop, a *App, chatID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var turn *chatExecTurn
		ui.do(t, func() { turn = a.chatExec.active[chatID] })
		if turn != nil && turn.accepted.Load() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host executor never accepted a turn for chat %s", chatID)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// finishHostExecTurn feeds the fake sidecar's turn_end for the accepted turn.
func finishHostExecTurn(t *testing.T, ui *testUILoop, a *App, chatID string) {
	t.Helper()
	var c *chatState
	ui.do(t, func() { c = a.chatByID(chatID) })
	if c == nil {
		t.Fatalf("the executor chat %s is gone", chatID)
	}
	ui.do(t, func() { a.onClaudeFor(c, claude.Message{Type: "turn_end"}) })
}

// TestMultiHostE2E is the design's acceptance path at the document level
// (spec 14): a phone writes while no host is connected, the host applies the
// workspace and chat documents when a session finally runs, the executor waits
// for the attachment, runs the queued item exactly once, and the result syncs
// back. It then covers a host restart mid-turn and duplicate delivery.
func TestMultiHostE2E(t *testing.T) {
	// The blob-missing deadline is a real 30 s timer in production. The bytes
	// arrive long before that here, and a fake timer keeps the test free of a
	// background callback that could fire after the assertions.
	installFakeBlobTimer(t)

	const (
		projectID   = "1a2b3c4d"
		chatID      = "9f8e7d6c"
		itemID      = "1111111111111111"
		crashItemID = "2222222222222222"
		// seedDevice is the device that wrote the workspace rows a phone would
		// have received before it went offline.
		seedDevice = "aaaaaaaaaaaaaaaa"
	)

	hostDir := t.TempDir()
	hostSvc := mustOpenLocalDocs(t, hostDir)
	// The host owns the project; the phone's offline chat binds to it.
	writeLocalProjects(t, hostSvc, []Project{{
		ID: projectID, Name: "project " + projectID, Path: "/src/" + projectID, Created: 1762764000,
	}})
	hostDeviceID := hostSvc.DeviceID()
	hostWorkspaceID := hostSvc.WorkspaceID()

	// The host App is real except for the sidecar: the fake orchestrator
	// records every turn the executor starts.
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.runCtx = context.Background()
	hostApp.localDocs = hostSvc

	orch := &fakeOrch{turns: make(chan string, 16)}
	oldStartSidecar := startSidecar
	t.Cleanup(func() { startSidecar = oldStartSidecar })
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) { return orch, nil }

	hostApp.installChatExecutor(hostSvc)
	addr, fingerprint, device := startAppBlobServer(t, hostApp)
	client := dialAppBlobClient(t, addr, fingerprint, device)

	// The phone has its own document directory and the host's workspace id.
	// Its chat row and message are written offline: no session runs before
	// the offline writes below.
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostWorkspaceID)
	clientDeviceID := clientSvc.DeviceID()
	if clientDeviceID == hostDeviceID {
		t.Fatal("the fixture needs distinct client and host device ids")
	}
	seedChatBoundToHost(t, clientSvc, seedDevice, hostDeviceID, projectID, chatID)

	// One attachment just over the 512 KiB blob.put chunk ceiling, so the
	// upload below is a genuine two-chunk transfer. (The existing test's
	// first chunk is 300 KiB; this one pins the exact boundary.) Its id is
	// the client-computed SHA-256.
	blobData := make([]byte, remote.MaxBlobPutChunkBytes+37)
	for i := range blobData {
		blobData[i] = byte(i%251) ^ 0x89
	}
	blobID := blobstore.ID(blobData)
	if _, err := clientSvc.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "offline picture",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: blobData}},
	}); err != nil {
		t.Fatalf("client appends the offline item: %v", err)
	}
	offlineItem := chatDocItemForTest(t, clientSvc, chatID, itemID)
	if len(offlineItem.Blobs) != 1 || offlineItem.Blobs[0].BlobID != blobID {
		t.Fatalf("offline item blobs = %+v, want the client-computed %s", offlineItem.Blobs, blobID)
	}

	// reopened is the host service after the restart subtest; the duplicate
	// subtest keeps settling its state. It is opened without a subtest
	// cleanup, because it must outlive the subtest that opens it.
	var reopened *localDocsService
	defer func() {
		if reopened != nil {
			_ = reopened.Close()
		}
	}()

	clientStore := &clientSyncStore{svc: clientSvc, hostID: hostDeviceID}
	clientEngine := localsync.New(clientStore, clientSvc.WorkspaceID(), clientDeviceID)
	// runClientSync is one reconnect session: hello/plan/pull/push to
	// quiescence with the same durable client engine.
	runClientSync := func(t *testing.T) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		session := newRemoteSyncSession(nil, client, clientEngine, clientStore)
		if _, err := session.run(ctx); err != nil {
			t.Fatalf("client sync session: %v", err)
		}
	}

	if !t.Run("offline writes reach the host only after a session", func(t *testing.T) {
		if chats := hostSvc.ChatList(); len(chats) != 0 {
			t.Fatalf("host chats before sync = %+v, want none", chats)
		}
		if _, exists, err := hostSvc.ChatItemExec(chatID, itemID); err != nil || exists {
			t.Fatalf("host item before sync exists=%v err=%v, want absent", exists, err)
		}
		if hostSvc.hasBlob(blobID) {
			t.Fatal("the host already has the attachment before its upload")
		}

		runClientSync(t)

		chats := hostSvc.ChatList()
		if len(chats) != 1 || chats[0].ID != chatID {
			t.Fatalf("host chats after sync = %+v, want the bound chat", chats)
		}
		if !chatHasText(t, hostSvc, chatID, "offline picture") {
			t.Fatal("the host document does not carry the offline item")
		}
		// The executor sees the item but no bytes: it parks instead of
		// running a turn without the picture.
		waitChatExecState(t, hostSvc, chatID, itemID, "waiting_blob")
		expectNoTurn(t, orch)
	}) {
		t.FailNow()
	}

	if !t.Run("missing blob waits then one upload runs one turn", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var check remote.BlobCheckResult
		if err := client.Call(ctx, "blob.check", map[string]any{"ids": []string{blobID}}, &check); err != nil {
			t.Fatalf("blob.check: %v", err)
		}
		if len(check.Missing) != 1 || check.Missing[0] != blobID {
			t.Fatalf("missing before upload = %v, want [%s]", check.Missing, blobID)
		}

		chunks := [][]byte{
			blobData[:remote.MaxBlobPutChunkBytes],
			blobData[remote.MaxBlobPutChunkBytes:],
		}
		for i, chunk := range chunks {
			var ack remote.BlobPutResult
			if err := client.Call(ctx, "blob.put", map[string]any{
				"id": blobID, "transfer_id": "multihost-e2e", "seq": i,
				"final": i == len(chunks)-1, "data": chunk,
			}, &ack); err != nil {
				t.Fatalf("blob.put chunk %d: %v", i, err)
			}
			if ack.Received != uint64(i) {
				t.Fatalf("blob.put chunk %d ack = %d", i, ack.Received)
			}
		}
		stored, err := hostSvc.Blob(blobID)
		if err != nil || !bytes.Equal(stored, blobData) {
			t.Fatalf("host stored %d bytes err=%v, want the uploaded attachment", len(stored), err)
		}
		var after remote.BlobCheckResult
		if err := client.Call(ctx, "blob.check", map[string]any{"ids": []string{blobID}}, &after); err != nil {
			t.Fatalf("blob.check after upload: %v", err)
		}
		if len(after.Missing) != 0 {
			t.Fatalf("missing after upload = %v", after.Missing)
		}

		// The stored bytes re-trigger the queue: exactly one turn.
		expectTurn(t, orch, "offline picture")
		waitHostExecAccepted(t, hostUI, hostApp, chatID)
		waitChatExecState(t, hostSvc, chatID, itemID, "running")
		finishHostExecTurn(t, hostUI, hostApp, chatID)
		waitChatExecState(t, hostSvc, chatID, itemID, "done")
		state, attempt, errText := chatItemExecForTest(t, hostSvc, chatID, itemID)
		if state != "done" || attempt != 1 || errText != "" {
			t.Fatalf("exec after the turn = %q attempt=%d error=%q, want done/1", state, attempt, errText)
		}
		hostItem := chatDocItemForTest(t, hostSvc, chatID, itemID)
		if hostItem.Exec == nil || hostItem.Exec.HostID != hostDeviceID {
			t.Fatalf("done exec = %+v, want host %q", hostItem.Exec, hostDeviceID)
		}
		expectNoTurn(t, orch)
	}) {
		t.FailNow()
	}

	if !t.Run("result syncs back and the attachment pages back", func(t *testing.T) {
		runClientSync(t)

		state, attempt, errText := chatItemExecForTest(t, clientSvc, chatID, itemID)
		if state != "done" || attempt != 1 || errText != "" {
			t.Fatalf("client exec = %q attempt=%d error=%q, want done/1", state, attempt, errText)
		}
		clientItem := chatDocItemForTest(t, clientSvc, chatID, itemID)
		if clientItem.Exec == nil || clientItem.Exec.HostID != hostDeviceID {
			t.Fatalf("client exec = %+v, want host %q", clientItem.Exec, hostDeviceID)
		}
		if !chatHasText(t, clientSvc, chatID, "offline picture") {
			t.Fatal("the client lost the item after the round trip")
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var got []byte
		var offset int64
		for pages := 0; ; pages++ {
			if pages > 8 {
				t.Fatal("blob.get paging did not reach EOF")
			}
			var page remote.BlobGetResult
			if err := client.Call(ctx, "blob.get", map[string]any{
				"id": blobID, "offset": offset, "max": remote.MaxBlobGetBytes,
			}, &page); err != nil {
				t.Fatalf("blob.get offset %d: %v", offset, err)
			}
			got = append(got, page.Data...)
			if page.EOF {
				break
			}
			if len(page.Data) == 0 || page.Next <= offset {
				t.Fatalf("blob.get page at %d made no progress (next=%d)", offset, page.Next)
			}
			offset = page.Next
		}
		if !bytes.Equal(got, blobData) {
			t.Fatalf("blob.get returned %d bytes, want the uploaded %d", len(got), len(blobData))
		}
	}) {
		t.FailNow()
	}

	if !t.Run("restart interrupts a running item and retry runs it once", func(t *testing.T) {
		if _, err := clientSvc.AppendChatItem(chatID, ChatItem{
			DocID: crashItemID, Kind: ChatUser, Text: "crashed turn",
		}); err != nil {
			t.Fatalf("client appends the crash item: %v", err)
		}
		runClientSync(t)

		expectTurn(t, orch, "crashed turn")
		waitHostExecAccepted(t, hostUI, hostApp, chatID)
		waitChatExecState(t, hostSvc, chatID, crashItemID, "running")
		// Let the delivery callback finish before the service closes, so no
		// flush callback from the old process lands on the reopened one.
		waitFor(t, "the host flush to finish", 5*time.Second, func() bool {
			var idle bool
			hostUI.do(t, func() {
				c := hostApp.chatByID(chatID)
				idle = c != nil && !c.sending && !c.flushing
			})
			return idle
		})

		// Crash simulation: close the document service mid-turn, then reopen
		// the same directory and run the startup recovery openLocalDocuments
		// runs.
		if err := hostSvc.Close(); err != nil {
			t.Fatalf("close the host documents: %v", err)
		}
		var err error
		reopened, err = openLocalDocs(hostDir)
		if err != nil {
			t.Fatalf("reopen the host documents: %v", err)
		}
		if err := reopened.MarkRunningItemsInterrupted(); err != nil {
			t.Fatalf("startup recovery: %v", err)
		}
		waitChatExecState(t, reopened, chatID, crashItemID, "interrupted")
		if state, _, _ := chatItemExecForTest(t, reopened, chatID, itemID); state != "done" {
			t.Fatalf("the finished item after restart = %q, want done", state)
		}

		hostUI.do(t, func() {
			hostApp.localDocs = reopened
			hostApp.chatExec = newChatExecState()
			hostApp.chats = nil
			hostApp.activeChatID = ""
			hostApp.syncHost.mu.Lock()
			hostApp.syncHost.engines = nil
			hostApp.syncHost.mu.Unlock()
			hostApp.installChatExecutor(reopened)
		})

		// The phone retries the interrupted row with attempt+1.
		if err := clientSvc.appendChatOpLockedRetry(chatID, crashItemID, 2); err != nil {
			t.Fatalf("client retry: %v", err)
		}
		runClientSync(t)

		expectTurn(t, orch, "crashed turn")
		waitHostExecAccepted(t, hostUI, hostApp, chatID)
		finishHostExecTurn(t, hostUI, hostApp, chatID)
		waitChatExecState(t, reopened, chatID, crashItemID, "done")
		state, attempt, errText := chatItemExecForTest(t, reopened, chatID, crashItemID)
		if state != "done" || attempt != 2 || errText != "" {
			t.Fatalf("retried exec = %q attempt=%d error=%q, want done/2", state, attempt, errText)
		}
		expectNoTurn(t, orch)
	}) {
		t.FailNow()
	}

	if !t.Run("duplicate push and duplicate retry do not rerun", func(t *testing.T) {
		if reopened == nil {
			t.Skip("this ordered subtest needs the restart fixture that runs before it")
		}
		// Replay every client chat op the host already has. The host drops
		// them at the version vector but still rescans the queue.
		ops, complete, err := clientSvc.SyncOpsSince("chat-"+chatID, doc.VV{})
		if err != nil || !complete {
			t.Fatalf("client chat ops: complete=%v err=%v", complete, err)
		}
		push, err := localsync.NewMessage(localsync.TypePush, localsync.Push{
			Doc: "chat-" + chatID, Ops: ops,
		})
		if err != nil {
			t.Fatalf("build duplicate push: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		session := newRemoteSyncSession(nil, client, clientEngine, clientStore)
		if _, err := session.call(ctx, []localsync.Message{push}); err != nil {
			t.Fatalf("duplicate sync push: %v", err)
		}
		hostUI.do(t, func() {}) // the push's rescan has run
		expectNoTurn(t, orch)

		// A second item.retry for the same attempt is a fresh op; the
		// executor must rewrite the settled row, not claim another turn.
		if err := clientSvc.appendChatOpLockedRetry(chatID, crashItemID, 2); err != nil {
			t.Fatalf("duplicate retry: %v", err)
		}
		runClientSync(t)
		hostUI.do(t, func() {})
		expectNoTurn(t, orch)
		if state, attempt, _ := chatItemExecForTest(t, reopened, chatID, crashItemID); state != "done" || attempt != 2 {
			t.Fatalf("exec after duplicate retry = %q attempt=%d, want done/2", state, attempt)
		}
	}) {
		t.FailNow()
	}
}
