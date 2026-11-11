package app

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"jijm/internal/blobstore"
	"jijm/internal/doc"
	"jijm/internal/remote"
)

// countingBlobBackend wraps a real backend and counts the blob RPCs the host
// answers. The embedded interface promotes every other method (sync included),
// so the server still talks to the App itself.
type countingBlobBackend struct {
	remote.Backend

	mu       sync.Mutex
	puts     map[string]int
	putBytes map[string]int
	gets     map[string]int
	checks   int
}

func newCountingBlobBackend(inner remote.Backend) *countingBlobBackend {
	return &countingBlobBackend{
		Backend:  inner,
		puts:     make(map[string]int),
		putBytes: make(map[string]int),
		gets:     make(map[string]int),
	}
}

func (b *countingBlobBackend) BlobCheck(ids []string) ([]string, error) {
	b.mu.Lock()
	b.checks++
	b.mu.Unlock()
	return b.Backend.BlobCheck(ids)
}

func (b *countingBlobBackend) BlobPut(id string, data []byte) error {
	b.mu.Lock()
	b.puts[id]++
	b.putBytes[id] = len(data)
	b.mu.Unlock()
	return b.Backend.BlobPut(id, data)
}

func (b *countingBlobBackend) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	b.mu.Lock()
	b.gets[id]++
	b.mu.Unlock()
	return b.Backend.BlobGet(id, offset, max)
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

// mustChatOpForTest builds one chat document op with a deterministic HLC.
func mustChatOpForTest(t *testing.T, chatID, device string, seq uint64, typ string, payload any) doc.Op {
	t.Helper()
	op, err := doc.NewOp("chat-"+chatID, device, seq, doc.HLC{MS: int64(1000 + seq)}, typ, payload)
	if err != nil {
		t.Fatalf("build chat %s %s op: %v", chatID, typ, err)
	}
	return op
}

// applyChatBlobRefForTest gives a service a chat row whose item references
// blobID without storing its bytes, as a synced peer row would.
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

// startRemoteBlobHostServer runs a real listener whose backend is the given
// host backend. Unlike startAppBlobServer it also returns the server and its
// certificate, because a blob.wanted test must push on the live connection and
// every manager test must build a pairing link.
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

// startRemoteBlobManager starts one worker for a real loopback host. It
// returns the manager so a test can read its live state.
func startRemoteBlobManager(t *testing.T, clientSvc *localDocsService, srv *remote.Server, certPEM []byte, workspaceID, hostID string, device remote.Device) *remoteHostManager {
	t.Helper()
	uri := remoteHostURIParts(t, srv, certPEM, workspaceID, hostID, device)
	mgr := newRemoteHostTestManager(t, clientSvc, &noticeCollector{}, remoteHostManagerConfig{})
	if err := mgr.start(context.Background()); err != nil {
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(mgr.stop)
	if _, err := mgr.addHost(uri); err != nil {
		t.Fatalf("addHost: %v", err)
	}
	return mgr
}

// waitForBlobStored polls one service's blob store without assuming how the
// bytes got there.
func waitForBlobStored(t *testing.T, what string, svc *localDocsService, id string) {
	t.Helper()
	waitForRemoteHost(t, what, func() bool {
		ok, err := svc.blobStored(id)
		return err == nil && ok
	})
}

// TestRemoteBlobFetchAfterSession is the download half of spec 8.2/8.4: a
// chat bound to the host references an attachment the client lacks, and the
// pass after one sync session pages it back, verifies its content address and
// stores it byte-identically. The blob spans more than one blob.get page.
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

	// Larger than one blob.get page so the fetch must follow Next to EOF.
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
	// The client holds the chat document and the reference, but not the bytes.
	applyChatBlobRefForTest(t, clientSvc, chatID, peerItem, blobID, "user", peerDev)

	backend := newCountingBlobBackend(hostApp)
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

// TestRemoteBlobWantedUploadsHeldBlob is the event half: the host asks for an
// id this client holds, the connection pump uploads it, and a duplicate event
// for an id already uploaded on this connection does not upload it again.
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
	firstID, err := clientSvc.putBlob(first)
	if err != nil {
		t.Fatalf("client stores the first blob: %v", err)
	}
	secondID, err := clientSvc.putBlob(second)
	if err != nil {
		t.Fatalf("client stores the second blob: %v", err)
	}

	backend := newCountingBlobBackend(hostApp)
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	mgr := startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)
	waitForRemoteHost(t, "the worker to connect", func() bool {
		return mgr.states()[0].Connected
	})

	// The pairing device id names this connection even before a sync.hello.
	srv.PushBlobWanted(device.ID, []string{firstID})
	waitForBlobStored(t, "the pilot wanted upload", hostSvc, firstID)

	// A duplicate event followed by a second id: events are consumed in
	// order, so the second blob landing proves the duplicate was handled.
	srv.PushBlobWanted(device.ID, []string{firstID, secondID})
	waitForBlobStored(t, "the second wanted upload", hostSvc, secondID)

	if got := backend.putCount(firstID); got != 1 {
		t.Fatalf("blob.put backend calls for the duplicated id = %d, want 1", got)
	}
	if got := backend.putSize(firstID); got != len(first) {
		t.Fatalf("first upload assembled %d bytes, want %d", got, len(first))
	}
	missing, err := hostApp.BlobCheck([]string{firstID, secondID})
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

// TestRemoteBlobCheckUploadsQueuedLocalItem is the proactive half: a user row
// this device wrote into a bound chat has no exec state yet, so after the
// session the client asks the host what it lacks and uploads the bytes. The
// payload spans two blob.put chunks, proving the host reassembles the exact
// bytes.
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
	if ok, err := hostSvc.blobStored(blobID); err != nil || ok {
		t.Fatalf("host holds the blob before the session: ok=%v err=%v", ok, err)
	}

	backend := newCountingBlobBackend(hostApp)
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
	missing, err := hostApp.BlobCheck([]string{blobID})
	if err != nil {
		t.Fatalf("host BlobCheck: %v", err)
	}
	if len(missing) != 0 {
		t.Fatalf("host still lacks %v after the proactive upload", missing)
	}
}

// TestRemoteBlobPassSkipsForeignChat pins the scope: only chats whose
// workspace row binds them to this host are scanned. A local chat and another
// host's chat may reference ids the host happens to hold; the pass must fetch
// the bound chat's blob and leave both foreign references alone.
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
	// The host holds all three; only the bound reference is in scope.
	for _, data := range [][]byte{boundData, localData, otherData} {
		if _, err := hostSvc.putBlob(data); err != nil {
			t.Fatalf("host stores %q: %v", data, err)
		}
	}

	// The local row must exist before the seeded rows: a DocSet replaces the
	// whole chat list and tombstones rows it does not receive.
	writeLocalChats(t, clientSvc, []Chat{{ID: localChat, Title: "local", Created: 1762764002, Updated: 1762764002000}})
	seedChatBoundToHost(t, clientSvc, "aaaaaaaaaaaaaaaa", hostSvc.DeviceID(), boundProject, boundChat)
	applyChatBlobRefForTest(t, clientSvc, boundChat, "1111111111111111", boundID, "user", "aaaaaaaaaaaaaaaa")
	applyChatBlobRefForTest(t, clientSvc, localChat, "2222222222222222", localID, "user", "cccccccccccccccc")
	seedChatBoundToHost(t, clientSvc, "dddddddddddddddd", otherHost, otherProject, otherChat)
	applyChatBlobRefForTest(t, clientSvc, otherChat, "3333333333333333", otherID, "user", "dddddddddddddddd")

	backend := newCountingBlobBackend(hostApp)
	srv, certPEM, device := startRemoteBlobHostServer(t, backend, hostApp, hostSvc.WorkspaceID(), hostSvc.DeviceID())
	startRemoteBlobManager(t, clientSvc, srv, certPEM, hostSvc.WorkspaceID(), hostSvc.DeviceID(), device)

	// The bound reference is the positive control: when it lands, the pass
	// has scanned its document set and finished before the session reports.
	waitForBlobStored(t, "the bound chat's attachment to be fetched", clientSvc, boundID)
	for _, foreign := range []struct {
		name string
		id   string
	}{
		{"local chat", localID},
		{"another host's chat", otherID},
	} {
		if ok, err := clientSvc.blobStored(foreign.id); err != nil || ok {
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
