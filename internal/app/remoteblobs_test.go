package app

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/doc"
	"jijm/internal/hostcore"
	"jijm/internal/remote"
)

type countingBlobBackend struct {
	remote.Backend

	mu       sync.Mutex
	puts     map[string]int
	putBytes map[string]int
	gets     map[string]int
	checks   int
	checkIDs []string

	failPut map[string]error
	failGet map[string]error

	tamperGet map[string][]byte
}

type blobHostBackend struct {
	*remoteHostTestBackend
	store hostcore.StoreBackend
}

func newBlobHostBackend(svc *localDocsService) *blobHostBackend {
	b := &blobHostBackend{remoteHostTestBackend: newRemoteHostTestBackend(svc)}
	b.store.Configure(func() core.DocService { return svc }, nil)
	return b
}

func (b *blobHostBackend) BlobCheck(ids []string) ([]string, error) {
	return b.store.BlobCheck(ids)
}

func (b *blobHostBackend) BlobPut(id string, data []byte) error {
	return b.store.BlobPut(id, data)
}

func (b *blobHostBackend) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	return b.store.BlobGet(id, offset, max)
}

func newCountingBlobBackend(inner remote.Backend) *countingBlobBackend {
	return &countingBlobBackend{
		Backend:   inner,
		puts:      make(map[string]int),
		putBytes:  make(map[string]int),
		gets:      make(map[string]int),
		failPut:   make(map[string]error),
		failGet:   make(map[string]error),
		tamperGet: make(map[string][]byte),
	}
}

func (b *countingBlobBackend) refuseNextPut(id string, err error) {
	b.mu.Lock()
	b.failPut[id] = err
	b.mu.Unlock()
}

func (b *countingBlobBackend) refuseGet(id string, err error) {
	b.mu.Lock()
	b.failGet[id] = err
	b.mu.Unlock()
}

func (b *countingBlobBackend) serveTampered(id string, data []byte) {
	b.mu.Lock()
	b.tamperGet[id] = append([]byte(nil), data...)
	b.mu.Unlock()
}

func (b *countingBlobBackend) BlobCheck(ids []string) ([]string, error) {
	b.mu.Lock()
	b.checks++
	b.checkIDs = append(b.checkIDs, ids...)
	b.mu.Unlock()
	return b.Backend.BlobCheck(ids)
}

func (b *countingBlobBackend) BlobPut(id string, data []byte) error {
	b.mu.Lock()
	b.puts[id]++
	b.putBytes[id] = len(data)
	refusal := b.failPut[id]
	delete(b.failPut, id)
	b.mu.Unlock()
	if refusal != nil {
		return refusal
	}
	return b.Backend.BlobPut(id, data)
}

func (b *countingBlobBackend) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	b.mu.Lock()
	b.gets[id]++
	refusal := b.failGet[id]
	tampered, tamper := b.tamperGet[id]
	b.mu.Unlock()
	if refusal != nil {
		return remote.BlobGetResult{}, refusal
	}
	if !tamper {
		return b.Backend.BlobGet(id, offset, max)
	}
	start := int(offset)
	if start > len(tampered) {
		start = len(tampered)
	}
	data := append([]byte(nil), tampered[start:]...)
	if len(data) > max {
		data = data[:max]
	}
	next := offset + int64(len(data))
	return remote.BlobGetResult{Data: data, Next: next, EOF: next >= int64(len(tampered))}, nil
}

func (b *countingBlobBackend) putCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.puts[id]
}

func (b *countingBlobBackend) putSize(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.putBytes[id]
}

func (b *countingBlobBackend) getCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gets[id]
}

func (b *countingBlobBackend) checkIDCount(id string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	for _, got := range b.checkIDs {
		if got == id {
			count++
		}
	}
	return count
}

func mustChatOpForTest(t *testing.T, chatID, device string, seq uint64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
	if err != nil {
		t.Fatalf("build chat %s %s op: %v", chatID, typ, err)
	}
	return op
}

func applyChatBlobRefForTest(t *testing.T, svc *localDocsService, chatID, itemID, blobID, kind, author string) {
	t.Helper()
	ops := []doc.Op{
		mustChatOpForTest(t, chatID, author, 1, "item.add", map[string]any{
			"id": itemID, "kind": kind, "author": author,
			"created_ms": int64(1762764000000),
		}),
		mustChatOpForTest(t, chatID, author, 2, "item.blob", map[string]any{
			"id": itemID, "blob_id": blobID, "name": "shot.png", "media_type": "image/png",
		}),
	}
	if err := svc.SyncApply("chat-"+chatID, ops); err != nil {
		t.Fatalf("apply chat %s item %s: %v", chatID, itemID, err)
	}
}

func startRemoteBlobHostServer(t *testing.T, backend remote.Backend, a *App, workspaceID, hostID string) (*remote.Server, []byte, remote.Device) {
	t.Helper()
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: workspaceID,
		HostID:      hostID,
		HostKind:    "macos",
	}, backend, a.submit)
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	return srv, certPEM, device
}

func startRemoteBlobManager(t *testing.T, clientSvc *localDocsService, srv *remote.Server, certPEM []byte, workspaceID, hostID string, device remote.Device) (*remoteHostManager, *noticeCollector) {
	t.Helper()
	uri := remoteHostURIParts(t, srv, certPEM, workspaceID, hostID, device)
	notices := &noticeCollector{}
	mgr := newRemoteHostTestManager(t, clientSvc, notices, remoteHostManagerConfig{})
	if err := mgr.start(context.Background()); err != nil {
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(mgr.stop)
	if _, err := mgr.addHost(uri); err != nil {
		t.Fatalf("addHost: %v", err)
	}
	return mgr, notices
}

func waitForBlobStored(t *testing.T, what string, svc *localDocsService, id string) {
	t.Helper()
	waitForRemoteHost(t, what, func() bool {
		ok, err := svc.BlobStored(id)
		return err == nil && ok
	})
}

func TestRemoteBlobFetchAfterSession(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		projectID = "1a2b3c4d"
		chatID    = "9f8e7d6c"
		hostItem  = "1111111111111111"
		peerItem  = "2222222222222222"
		peerDev   = "bbbbbbbbbbbbbbbb"
	)
	writeLocalProjects(t, hostSvc, []Project{{
		ID: projectID, Name: "project " + projectID, Path: "/src/" + projectID, Created: 1762764000,
	}})
	writeLocalChats(t, hostSvc, []Chat{{
		ID: chatID, Title: "shared", ProjectID: projectID,
		Created: 1762764001, Updated: 1762764001000,
	}})

	data := make([]byte, remote.MaxBlobGetBytes+4321)
	for i := range data {
		data[i] = byte(i%251) ^ 0x5a
	}
	blobID := blobstore.ID(data)
	if _, err := hostSvc.AppendChatItem(chatID, ChatItem{
		DocID: hostItem, Kind: ChatUser, Text: "host picture",
		Images: []ChatImage{{Name: "big.png", MediaType: "image/png", Data: data}},
	}); err != nil {
		t.Fatalf("host appends its picture row: %v", err)
	}

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), projectID, chatID)

	applyChatBlobRefForTest(t, clientSvc, chatID, peerItem, blobID, "user", peerDev)

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	waitForBlobStored(t, "the bound chat's attachment to be fetched", clientSvc, blobID)
	got, err := clientSvc.Blob(blobID)
	if err != nil {
		t.Fatalf("read fetched blob: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("fetched %d bytes, want the host's %d", len(got), len(data))
	}
	if pages := backend.getCount(blobID); pages < 2 {
		t.Fatalf("blob.get calls = %d, want at least two pages", pages)
	}
}

func TestRemoteBlobWantedUploadsHeldBlob(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	first := append([]byte("wanted picture "), bytes.Repeat([]byte("a"), 2048)...)
	second := append([]byte("second picture "), bytes.Repeat([]byte("b"), 2048)...)
	firstID, err := clientSvc.PutBlob(first)
	if err != nil {
		t.Fatalf("client stores the first blob: %v", err)
	}
	secondID, err := clientSvc.PutBlob(second)
	if err != nil {
		t.Fatalf("client stores the second blob: %v", err)
	}

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	mgr, _ := startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)
	waitForRemoteHost(t, "the worker to connect", func() bool {
		return mgr.states()[0].Connected
	})

	unheld := blobstore.ID([]byte("never uploaded by this client"))
	srv.PushBlobWanted(device.ID, []string{unheld, "not-a-blob", firstID})
	waitForBlobStored(t, "the pilot wanted upload", hostSvc, firstID)
	if got := backend.putCount(unheld); got != 0 {
		t.Fatalf("unheld id uploads = %d, want 0", got)
	}

	srv.PushBlobWanted(device.ID, []string{firstID, secondID})
	waitForBlobStored(t, "the second wanted upload", hostSvc, secondID)

	if got := backend.putCount(firstID); got != 1 {
		t.Fatalf("blob.put backend calls for the duplicated id = %d, want 1", got)
	}
	if got := backend.putSize(firstID); got != len(first) {
		t.Fatalf("first upload assembled %d bytes, want %d", got, len(first))
	}
	missing, err := backend.BlobCheck([]string{firstID, secondID})
	if err != nil {
		t.Fatalf("host BlobCheck: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("host still lacks %v after the wanted uploads", missing)
	}
	gotFirst, err := hostSvc.Blob(firstID)
	if err != nil || !bytes.Equal(gotFirst, first) {
		t.Fatalf("host first blob = %d bytes, %v; want %d", len(gotFirst), err, len(first))
	}
	gotSecond, err := hostSvc.Blob(secondID)
	if err != nil || !bytes.Equal(gotSecond, second) {
		t.Fatalf("host second blob = %d bytes, %v; want %d", len(gotSecond), err, len(second))
	}
}

func TestRemoteBlobCheckUploadsQueuedLocalItem(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		projectID = "1a2b3c4d"
		chatID    = "9f8e7d6c"
		itemID    = "1111111111111111"
	)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), projectID, chatID)

	data := make([]byte, remote.MaxBlobPutChunkBytes+37)
	for i := range data {
		data[i] = byte(i%251) ^ 0x89
	}
	blobID := blobstore.ID(data)
	if _, err := clientSvc.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "offline picture",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: data}},
	}); err != nil {
		t.Fatalf("client appends the queued row: %v", err)
	}
	if ok, err := hostSvc.BlobStored(blobID); err != nil || ok {
		t.Fatalf("host holds the blob before the session: ok=%v err=%v", ok, err)
	}

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	waitForBlobStored(t, "the queued row's attachment to reach the host", hostSvc, blobID)
	got, err := hostSvc.Blob(blobID)
	if err != nil {
		t.Fatalf("read uploaded blob: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("host assembled %d bytes, want the client's %d", len(got), len(data))
	}
	if got := backend.putSize(blobID); got != len(data) {
		t.Fatalf("backend BlobPut size = %d, want %d", got, len(data))
	}
	missing, err := backend.BlobCheck([]string{blobID})
	if err != nil {
		t.Fatalf("host BlobCheck: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("host still lacks %v after the proactive upload", missing)
	}
}

func TestRemoteBlobPassSkipsForeignChat(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		boundProject = "1a2b3c4d"
		boundChat    = "9f8e7d6c"
		localChat    = "7d6c5b4a"
		otherProject = "2b3c4d5e"
		otherChat    = "8e7d6c5b"
		otherHost    = "2222222222222222"
	)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	boundData := []byte("bound attachment")
	localData := []byte("local attachment")
	otherData := []byte("other host attachment")
	boundID := blobstore.ID(boundData)
	localID := blobstore.ID(localData)
	otherID := blobstore.ID(otherData)

	for _, data := range [][]byte{boundData, localData, otherData} {
		if _, err := hostSvc.PutBlob(data); err != nil {
			t.Fatalf("host stores %q: %v", data, err)
		}
	}

	writeLocalChats(t, clientSvc, []Chat{{ID: localChat, Title: "local", Created: 1762764002, Updated: 1762764002000}})
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), boundProject, boundChat)
	applyChatBlobRefForTest(t, clientSvc, boundChat, "1111111111111111", boundID, "user", "aaaaaaaaaaaaaaaa")
	applyChatBlobRefForTest(t, clientSvc, localChat, "2222222222222222", localID, "user", "cccccccccccccccc")
	seedChatBoundToHost(t, clientSvc, "dddddddddddddddd", otherHost, otherProject, otherChat)
	applyChatBlobRefForTest(t, clientSvc, otherChat, "3333333333333333", otherID, "user", "dddddddddddddddd")

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	waitForBlobStored(t, "the bound chat's attachment to be fetched", clientSvc, boundID)
	for _, foreign := range []struct {
		name string
		id   string
	}{
		{"local chat", localID},
		{"another host's chat", otherID},
	} {
		if ok, err := clientSvc.BlobStored(foreign.id); err != nil || ok {
			t.Fatalf("%s blob was fetched: ok=%v err=%v", foreign.name, ok, err)
		}
		if got := backend.getCount(foreign.id); got != 0 {
			t.Fatalf("%s blob.get calls = %d, want 0", foreign.name, got)
		}
	}
	if got := backend.getCount(boundID); got == 0 {
		t.Fatal("the bound chat's blob was never requested from the host")
	}
}

func TestRemoteBlobUploadRestartsOnceOnStorageFull(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	data := []byte("a picture the host first refuses")
	id, err := clientSvc.PutBlob(data)
	if err != nil {
		t.Fatalf("client stores the blob: %v", err)
	}

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	backend.refuseNextPut(id, remote.ErrStorageFull)
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	mgr, notices := startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)
	waitForRemoteHost(t, "the worker to connect", func() bool {
		return mgr.states()[0].Connected
	})

	srv.PushBlobWanted(device.ID, []string{id})
	waitForBlobStored(t, "the restarted upload", hostSvc, id)
	if got := backend.putCount(id); got != 2 {
		t.Fatalf("backend BlobPut calls = %d, want the refused attempt plus one restart", got)
	}
	got, err := hostSvc.Blob(id)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("host blob = %d bytes, %v; want %d", len(got), err, len(data))
	}
	state := mgr.states()[0]
	if !state.Connected || state.LastError != "" {
		t.Fatalf("host state after a refused-then-retried blob = %+v, want connected and no error", state)
	}
	if got := notices.snapshot(); len(got) != 0 {
		t.Fatalf("attachment refusal produced notices: %v", got)
	}
}

func TestRemoteBlobFetchDropsTamperedBytesAndKeepsGoing(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		projectID = "1a2b3c4d"
		chatID    = "9f8e7d6c"
		badItem   = "1111111111111111"
		goodItem  = "2222222222222222"
	)
	badData := []byte("the bytes the id names")
	goodData := []byte("a sibling attachment")
	badID := blobstore.ID(badData)
	goodID := blobstore.ID(goodData)
	for _, data := range [][]byte{badData, goodData} {
		if _, err := hostSvc.PutBlob(data); err != nil {
			t.Fatalf("host stores %q: %v", data, err)
		}
	}
	tampered := append([]byte(nil), badData...)
	tampered[0] ^= 0xff

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), projectID, chatID)
	applyChatBlobRefForTest(t, clientSvc, chatID, badItem, badID, "user", "aaaaaaaaaaaaaaaa")
	applyChatBlobRefForTest(t, clientSvc, chatID, goodItem, goodID, "user", "bbbbbbbbbbbbbbbb")

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	backend.serveTampered(badID, tampered)
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	fingerprint, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	client := dialAppBlobClient(t, srv.Addr().String(), fingerprint, device)

	transfer := hostcore.NewBlobTransfer(clientSvc, hostSvc.DeviceID())
	transfer.RunPass(context.Background(), client)

	if ok, err := clientSvc.BlobStored(badID); err != nil || ok {
		t.Fatalf("tampered blob was stored: ok=%v err=%v", ok, err)
	}
	if transfer.LastError() == nil {
		t.Fatal("the hash mismatch was not recorded")
	}
	if ok, err := clientSvc.BlobStored(goodID); err != nil || !ok {
		t.Fatalf("sibling blob after the mismatch: ok=%v err=%v, want stored", ok, err)
	}
	got, err := clientSvc.Blob(goodID)
	if err != nil || !bytes.Equal(got, goodData) {
		t.Fatalf("sibling bytes = %d, %v; want %d", len(got), err, len(goodData))
	}
}

func TestRemoteBlobCheckSkipsForeignQueuedItem(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		boundProject = "1a2b3c4d"
		boundChat    = "9f8e7d6c"
		foreignChat  = "8e7d6c5b"
		otherProject = "2b3c4d5e"
		otherHost    = "2222222222222222"
	)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), boundProject, boundChat)
	seedChatBoundToHost(t, clientSvc, "bbbbbbbbbbbbbbbb", otherHost, otherProject, foreignChat)

	boundData := []byte("bound queued picture")
	foreignData := []byte("foreign queued picture")
	boundID := blobstore.ID(boundData)
	foreignID := blobstore.ID(foreignData)
	if _, err := clientSvc.AppendChatItem(boundChat, ChatItem{
		DocID: "1111111111111111", Kind: ChatUser, Text: "queued here",
		Images: []ChatImage{{Name: "bound.png", MediaType: "image/png", Data: boundData}},
	}); err != nil {
		t.Fatalf("client appends the bound queued row: %v", err)
	}
	if _, err := clientSvc.AppendChatItem(foreignChat, ChatItem{
		DocID: "2222222222222222", Kind: ChatUser, Text: "queued elsewhere",
		Images: []ChatImage{{Name: "foreign.png", MediaType: "image/png", Data: foreignData}},
	}); err != nil {
		t.Fatalf("client appends the foreign queued row: %v", err)
	}

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	waitForBlobStored(t, "the bound queued attachment to reach the host", hostSvc, boundID)
	if got := backend.checkIDCount(boundID); got == 0 {
		t.Fatal("the bound queued blob was never named in blob.check")
	}
	if ok, err := hostSvc.BlobStored(foreignID); err != nil || ok {
		t.Fatalf("foreign queued blob reached the host: ok=%v err=%v", ok, err)
	}
	if got := backend.checkIDCount(foreignID); got != 0 {
		t.Fatalf("foreign queued blob was named in blob.check %d times, want 0", got)
	}
	if got := backend.putCount(foreignID); got != 0 {
		t.Fatalf("foreign queued blob uploads = %d, want 0", got)
	}
}

func TestRemoteBlobFailureKeepsSessionConnected(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostApp := New("")
	hostUI := newTestUILoop(hostApp)
	t.Cleanup(hostUI.stop)
	hostApp.localDocs = hostSvc

	const (
		projectID = "1a2b3c4d"
		chatID    = "9f8e7d6c"
	)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), projectID, chatID)
	missing := []byte("the host cannot serve this")
	missingID := blobstore.ID(missing)
	applyChatBlobRefForTest(t, clientSvc, chatID, "1111111111111111", missingID, "user", "aaaaaaaaaaaaaaaa")

	backend := newCountingBlobBackend(newBlobHostBackend(hostSvc))
	backend.refuseGet(missingID, errors.New("host disk failure"))
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	mgr, notices := startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	waitForRemoteHost(t, "the failed fetch to be retried", func() bool {
		return backend.getCount(missingID) >= 2
	})
	state := mgr.states()[0]
	if !state.Connected {
		t.Fatalf("host state after repeated blob failures = %+v, want connected", state)
	}
	if state.LastError != "" {
		t.Fatalf("blob failure leaked into LastError: %q", state.LastError)
	}
	if got := notices.snapshot(); len(got) != 0 {
		t.Fatalf("blob failure produced notices: %v", got)
	}
	if ok, err := clientSvc.BlobStored(missingID); err != nil || ok {
		t.Fatalf("failed blob was stored: ok=%v err=%v", ok, err)
	}
}
