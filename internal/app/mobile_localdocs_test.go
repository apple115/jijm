package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/remote"
)

// startMobileTestApp builds a NewMobile app on a test UI loop and runs
// StartMobile against a sandbox gui-cache directory. Cleanup stops the app
// (and its sync workers) before the loop stops.
func startMobileTestApp(t *testing.T, cacheDir string) (*App, *testUILoop) {
	t.Helper()
	settingsFile(t)
	t.Setenv("JIJM_GUI_CACHE", cacheDir)
	t.Setenv("JIJM_HOSTS", filepath.Join(filepath.Dir(cacheDir), "hosts.json"))

	a := NewMobile()
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	t.Cleanup(func() { a.Stop() })
	loop.do(t, func() { a.StartMobile(context.Background()) })
	return a, loop
}

// TestMobileStartOpensLocalStoreAndLeavesOldProjectionUntouched pins step 2
// of spec 2026-12-24 §7: the phone's document library is a localstore
// Service in the gui-cache "docs" subdirectory, never the projection
// store, and a pre-existing projection.db is neither migrated nor written.
func TestMobileStartOpensLocalStoreAndLeavesOldProjectionUntouched(t *testing.T) {
	root := t.TempDir()
	cacheDir := filepath.Join(root, "gui-cache")

	old, err := openProjectionStore(cacheDir)
	if err != nil {
		t.Fatalf("openProjectionStore(old): %v", err)
	}
	if err := old.CreateChatRow(Chat{ID: "0badf00d", Title: "legacy", ProjectID: "legacy-proj", HostID: "fedcba9876543210"}); err != nil {
		t.Fatalf("seed old projection: %v", err)
	}
	if err := old.Close(); err != nil {
		t.Fatalf("close old projection: %v", err)
	}
	projectionPath := filepath.Join(cacheDir, "projection.db")
	before, err := os.ReadFile(projectionPath)
	if err != nil {
		t.Fatalf("read old projection.db: %v", err)
	}

	a, _ := startMobileTestApp(t, cacheDir)

	if a.localStore() == nil {
		t.Fatal("mobile a.localDocs is not a *localstore.Service after StartMobile")
	}
	if a.projection != nil {
		t.Fatal("mobile must not open the projection store as a datasource")
	}
	if got, want := a.localDocs.Dir(), filepath.Join(cacheDir, "docs"); got != want {
		t.Fatalf("mobile docs dir = %q, want %q", got, want)
	}
	if a.remoteHosts == nil || a.remoteHosts.cacheOnly || a.remoteHosts.PairedHostManager == nil {
		t.Fatal("mobile host manager must run sync sessions (not cacheOnly)")
	}

	// The legacy projection's chats are not migrated into the new library.
	if chats := a.localDocs.ChatList(); len(chats) != 0 {
		t.Fatalf("fresh mobile library inherited %d chats from the old projection: %+v", len(chats), chats)
	}

	// A document-level write lands in the library and reads back through
	// the DOC-level views the UI uses.
	const chatID = "5a6d2c91"
	if err := a.localDocs.CreateChatRow(Chat{ID: chatID, Title: "seeded", ProjectID: "proj-seed", HostID: "fedcba9876543210", Created: 1, Updated: 1}); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}
	if _, err := a.localDocs.AppendChatItem(chatID, ChatItem{
		DocID: "1111111111111111", Kind: ChatUser, Text: "seeded hello", Time: time.UnixMilli(1762764002000),
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	found := false
	for _, chat := range a.localDocs.ChatList() {
		if chat.ID == chatID {
			found = true
		}
	}
	if !found {
		t.Fatalf("ChatList does not contain the seeded chat: %+v", a.localDocs.ChatList())
	}
	items, err := a.localDocs.LoadChatItems(chatID)
	if err != nil || len(items) != 1 || items[0].Text != "seeded hello" {
		t.Fatalf("LoadChatItems = %+v, %v; want the seeded row", items, err)
	}

	// The old projection file was not touched by the new store.
	after, err := os.ReadFile(projectionPath)
	if err != nil {
		t.Fatalf("re-read old projection.db: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("StartMobile modified the legacy projection.db")
	}
}

// TestMobileSyncPullsWorkspaceAndChatDocsFromPairedHost proves the phone
// manager's sync session pulls the host's workspace and chat documents
// into the phone library: more than the live projection's 200-row window,
// adopted workspace included. It then stops the host and proves the view
// source (the phone library) still reads offline.
func TestMobileSyncPullsWorkspaceAndChatDocsFromPairedHost(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostID := hostSvc.DeviceID()
	const (
		projectID = "aa11bb22"
		chatID    = "5a6d2c91"
		itemCount = 205
	)
	writeLocalProjects(t, hostSvc, []Project{{
		ID: projectID, Name: "phone-proj", Path: "/tmp/phone-proj", HostID: hostID, Created: 1762764000,
	}})
	writeLocalChats(t, hostSvc, []Chat{{
		ID: chatID, Title: "phone full history", ProjectID: projectID, HostID: hostID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	base := time.UnixMilli(1762764002000)
	for i := 0; i < itemCount; i++ {
		kind := ChatAssistant
		if i%2 == 0 {
			kind = ChatUser
		}
		if _, err := hostSvc.AppendChatItem(chatID, ChatItem{
			DocID: fmt.Sprintf("%016x", i+1), Kind: kind,
			Text: fmt.Sprintf("item-%d", i), Time: base.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("AppendChatItem(%d): %v", i, err)
		}
	}
	flushLocalDocs(t, hostSvc)

	device, err := remote.NewDevice("phone test")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, _, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	a, loop := startMobileTestApp(t, filepath.Join(t.TempDir(), "gui-cache"))
	loop.do(t, func() { a.HandleIncomingPairingURL(uri) })
	var pairErr string
	loop.do(t, func() { pairErr = a.mobileUI.pairErr })
	if pairErr != "" {
		t.Fatalf("HandleIncomingPairingURL: %s", pairErr)
	}

	// The worker's first session completes against the phone library.
	waitFor(t, "the phone sync session to finish", 15*time.Second, func() bool {
		state := a.remoteHosts.stateFor(hostID)
		return state.Connected && !state.LastSync.IsZero()
	})
	waitFor(t, "the full chat document to land in the phone library", 15*time.Second, func() bool {
		items, err := a.localDocs.LoadChatItems(chatID)
		return err == nil && len(items) == itemCount
	})

	if got := a.localDocs.WorkspaceID(); got != hostSvc.WorkspaceID() {
		t.Fatalf("phone workspace = %q, want adopted host workspace %q", got, hostSvc.WorkspaceID())
	}
	foundProject := false
	for _, project := range a.localDocs.ProjectList() {
		if project.ID == projectID {
			foundProject = true
		}
	}
	if !foundProject {
		t.Fatalf("phone ProjectList lacks the synced project: %+v", a.localDocs.ProjectList())
	}
	var syncedChat *Chat
	chats := a.localDocs.ChatList()
	for i := range chats {
		if chats[i].ID == chatID {
			syncedChat = &chats[i]
		}
	}
	if syncedChat == nil || syncedChat.HostID != hostID {
		t.Fatalf("phone ChatList lacks the synced chat bound to the host: %+v", chats)
	}
	items, err := a.localDocs.LoadChatItems(chatID)
	if err != nil || len(items) != itemCount || items[0].Text != "item-0" || items[itemCount-1].Text != fmt.Sprintf("item-%d", itemCount-1) {
		t.Fatalf("phone LoadChatItems = %d items, %v; want the full %d-row document", len(items), err, itemCount)
	}

	// The document-change hook refreshed the view list from the library.
	waitFor(t, "the chat list view to show the synced chat", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() { ok = a.chatByID(chatID) != nil })
		return ok
	})

	// Host goes away: the phone library is the view source, so reads
	// keep working with no host reachable.
	srv.Stop()
	// Wake the worker so it attempts a session against the dead host now
	// instead of at the production 30 s reconcile.
	if err := a.remoteHosts.syncNow(hostID); err != nil {
		t.Fatalf("syncNow after host stop: %v", err)
	}
	waitFor(t, "the sync worker to notice the host is gone", 10*time.Second, func() bool {
		state := a.remoteHosts.stateFor(hostID)
		return !state.Connected && state.LastError != ""
	})
	items, err = a.localDocs.LoadChatItems(chatID)
	if err != nil || len(items) != itemCount {
		t.Fatalf("offline LoadChatItems = %d items, %v; want the local full document", len(items), err)
	}
	if chats := a.localDocs.ChatList(); len(chats) == 0 {
		t.Fatal("offline ChatList is empty; the phone library lost the synced chat")
	}
}

// TestMobileWritePathsPersistInLocalDocs exercises the existing App write
// paths (send, archive, delete) on a phone whose only store is the
// localstore library with no host reachable: the send lands as a document
// row awaiting the bound host, the archive persists without rolling back,
// and the delete leaves the chat out of the library list.
func TestMobileWritePathsPersistInLocalDocs(t *testing.T) {
	a, loop := startMobileTestApp(t, filepath.Join(t.TempDir(), "gui-cache"))
	if a.projection != nil {
		t.Fatal("fixture must run with no projection store")
	}
	const hostID = "fedcba9876543210"
	c := newChatState("mobile write chat", "proj-mobile")
	c.meta.HostID = hostID
	// Land the row in the library first, then refresh through the normal
	// load path so the save baseline includes it (a hand-appended chatState
	// would merge against an empty baseline and lose the archive diff).
	loop.do(t, func() {
		if err := a.localDocs.UpsertProject(Project{ID: "proj-mobile", Name: "MobileProj", Path: "/tmp/mp", HostID: hostID}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
		if err := a.localDocs.CreateChatRow(c.meta); err != nil {
			t.Fatalf("CreateChatRow: %v", err)
		}
		a.reloadChats()
	})
	waitFor(t, "the seeded chat to be adopted from the library", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() {
			if loaded := a.chatByID(c.meta.ID); loaded != nil {
				c = loaded
				a.activeChatID = c.meta.ID
				ok = true
			}
		})
		return ok
	})

	// Send while the bound host is unreachable: the row is queued in the
	// chat document (sync pushes it to the bound host later).
	loop.do(t, func() { a.sendRemoteTurn(c, "offline queued hello", nil, nil) })
	items, err := a.localDocs.LoadChatItems(c.meta.ID)
	if err != nil || len(items) == 0 {
		t.Fatalf("LoadChatItems after send = %+v, %v", items, err)
	}
	sent := false
	for _, item := range items {
		if item.Text == "offline queued hello" && item.DocID != "" {
			sent = true
		}
	}
	if !sent {
		t.Fatalf("sent row is not a queued document item: %+v", items)
	}

	// Archive while offline: persisted in the library, no rollback.
	loop.do(t, func() {
		changed, err := a.setChatArchived(c, true, time.Now())
		if err != nil || !changed {
			t.Fatalf("setChatArchived(true) = (%v, %v)", changed, err)
		}
	})
	var memStamp int64
	loop.do(t, func() { memStamp = c.meta.ArchivedAt })
	if memStamp == 0 {
		t.Fatal("archive was rolled back in memory; the offline presentation path must keep the local change")
	}
	// saveChats persists through the async document writer; poll briefly
	// for the archive stamp to land in the library view.
	waitFor(t, "the archive stamp to persist in the phone library", 10*time.Second, func() bool {
		meta, ok := a.localDocs.ChatMeta(c.meta.ID)
		return ok && meta.ArchivedAt > 0
	})
	meta, ok := a.localDocs.ChatMeta(c.meta.ID)
	if !ok || meta.ArchivedAt == 0 {
		t.Fatalf("archived chat in library = %+v, ok=%v; want a persisted archive stamp", meta, ok)
	}

	// Delete: the chat leaves the library list (workspace tombstone).
	loop.do(t, func() { a.deleteChat(c.meta.ID) })
	waitFor(t, "the deleted chat to leave the phone library", 10*time.Second, func() bool {
		_, ok := a.localDocs.ChatMeta(c.meta.ID)
		return !ok
	})
	if _, ok := a.localDocs.ChatMeta(c.meta.ID); ok {
		t.Fatal("deleted chat is still in the phone library")
	}
	for _, chat := range a.localDocs.ChatList() {
		if chat.ID == c.meta.ID {
			t.Fatalf("deleted chat still listed: %+v", a.localDocs.ChatList())
		}
	}
}
