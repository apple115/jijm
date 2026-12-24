package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/blobstore"
	"jijm/internal/core"
	"jijm/internal/remote"
)

func TestProjectionStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store.SetHostIdentity("fedcba9876543210", "0123456789abcdef")
	ctx := context.Background()
	if _, _, err := store.DocGet(ctx, core.ChatsDoc); err != nil {
		t.Fatalf("empty chats doc: %v", err)
	}
	if err := store.UpsertProject(Project{ID: "p1", Name: "Project", Path: "/p"}); err != nil {
		t.Fatal(err)
	}
	chat := Chat{ID: "abcdef21", Title: "hello", ProjectID: "p1", HostID: "0123456789abcdef"}
	if err := store.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendChatItem(chat.ID, ChatItem{ID: "msg:1", Kind: ChatUser, Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	store.QueueChatItems(chat.ID, []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "hello"}})
	seedLegacyOutboxRow(t, store, projectionOutboxEntry{
		ID: "9999888877776666", ChatID: chat.ID, HostID: "0123456789abcdef", ProjectID: "p1",
		ItemID: outboxItemPrefix + "9999888877776666", Text: "hello",
		CreatedMS: 1762764001000, State: outboxQueued,
	})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.ProjectHostBinding("p1"); got != "0123456789abcdef" {
		t.Fatalf("project host = %q", got)
	}
	meta, ok := reopened.ChatMeta(chat.ID)
	if !ok || meta.Title != "hello" || meta.ProjectID != "p1" {
		t.Fatalf("chat meta = %+v, found=%v", meta, ok)
	}
	items, err := reopened.LoadChatItems(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("chat items = %+v", items)
	}
	entries := reopened.LegacyOutboxEntries()
	if len(entries) != 1 || entries[0].Text != "hello" || entries[0].ItemID != outboxItemPrefix+"9999888877776666" {
		t.Fatalf("legacy outbox entries = %+v", entries)
	}
}

func TestProjectionAppendStoresImageBlobRef(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.CreateChatRow(Chat{ID: "abcdef22", HostID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	data := []byte("image bytes kept in the blob store")
	sum := sha256.Sum256(data)
	wantID := hex.EncodeToString(sum[:])
	if _, err := store.AppendChatItem("abcdef22", ChatItem{
		Kind: ChatUser,
		Text: "look",
		Images: []ChatImage{{
			Name: "shot.jpg", MediaType: "image/jpeg", Data: data,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if entries := store.LegacyOutboxEntries(); len(entries) != 0 {
		t.Fatalf("append created legacy outbox entries: %+v", entries)
	}
	got, _, eof, err := store.BlobRange(wantID, 0, int64(len(data)+1))
	if err != nil || !eof || string(got) != string(data) {
		t.Fatalf("projection image blob = %q eof=%v err=%v", got, eof, err)
	}
}

func TestProjectionChatVersionPersistsWithItsRows(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	store.QueueChatItems("abcdef21", []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "hello"}})
	store.QueueChatVersion("abcdef21", 7)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.ChatVersion("abcdef21"); got != 7 {
		t.Fatalf("chat version after restart = %d, want 7", got)
	}
	if got := reopened.ChatVersion("missing"); got != 0 {
		t.Fatalf("unknown chat version = %d, want 0", got)
	}
	items, err := reopened.LoadChatItems("abcdef21")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("rows written with the version = %+v", items)
	}
}

func TestProjectionOutboxSurvivesRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateChatRow(Chat{ID: "abcdef21", HostID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	seedLegacyOutboxRow(t, store, projectionOutboxEntry{
		ID: "5555444433332222", ChatID: "abcdef21", HostID: "0123456789abcdef",
		ItemID: outboxItemPrefix + "5555444433332222", Text: "queued",
		CreatedMS: 1762764001000, State: outboxSending,
	})
	seedLegacyOutboxRow(t, store, projectionOutboxEntry{
		ID: "1111222233334444", ChatID: "abcdef21", HostID: "0123456789abcdef",
		ItemID: outboxItemPrefix + "1111222233334444", Text: "sent",
		// Recent: sent rows older than a week are GC'd at open.
		CreatedMS: time.Now().UnixMilli(), State: outboxSent,
	})
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	entries := reopened.LegacyOutboxEntries()
	if len(entries) != 2 || entries[0].ID != "5555444433332222" || entries[0].Text != "queued" {
		t.Fatalf("reopened legacy entries = %+v", entries)
	}
	if entries[0].State != outboxQueued {
		t.Fatalf("sending entry after reopen = %q, want queued (reset on open)", entries[0].State)
	}
	if sent := reopened.OutboxForChat("abcdef21"); len(sent) != 2 {
		t.Fatalf("outbox entries for chat = %+v, want queued+sent", sent)
	}
	reopened.DeleteOutbox(entries[0].ID)
	if left := reopened.OutboxForChat("abcdef21"); len(left) != 1 || left[0].State != outboxSent {
		t.Fatalf("outbox after delete = %+v", left)
	}
}

func TestProjectionHostIngestDerivesBots(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	store.UpdateHostProjects("0123456789abcdef", []remote.ProjectSummary{{ID: "p1", Name: "Project", Path: "/p"}})
	store.UpdateHostChats("0123456789abcdef", []remote.ChatSummary{
		{ID: "abcdef21", Title: "Bot", ProjectID: "p1", Role: core.ChatRoleBot, BotID: "b1"},
		{ID: "abcdef22", Title: "Work", ProjectID: "p1"},
	})
	projects := store.ProjectList()
	if len(projects) != 1 {
		t.Fatalf("projects = %+v", projects)
	}
	bots := ProjectBots(projects[0])
	if len(bots) != 1 || bots[0].Key() != "b1" || bots[0].Name != "Bot" {
		t.Fatalf("derived bots = %+v", bots)
	}
	chats := store.ChatList()
	if len(chats) != 2 {
		t.Fatalf("chats = %+v", chats)
	}
	for _, chat := range chats {
		if chat.HostID != "0123456789abcdef" {
			t.Fatalf("chat host = %q", chat.HostID)
		}
	}

	ctx := context.Background()
	_, version, err := store.DocGet(ctx, core.ChatsDoc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DocSet(ctx, core.ChatsDoc, core.ChatsDocValue{Chats: []Chat{{ID: "abcdef21", Title: "Bot"}}}, version); err != nil {
		t.Fatal(err)
	}
	// The chat tombstone table retired (§7.3 step 3):
	// staging membership is the slice itself, so the DocSet above is
	// the delete — abcdef22 is gone from ChatList without a tombstone
	// lookup. (A later host summary can re-land a row in staging; the
	// document service, not this staging slice, is the list truth.)
	chats = store.ChatList()
	if len(chats) != 1 || chats[0].ID != "abcdef21" {
		t.Fatalf("chats after DocSet delete = %+v, want only abcdef21", chats)
	}
}

func TestReconcileOutboxEchoRemovesLocalRow(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := New("")
	a.projection = store
	chat := Chat{ID: "abcdef21", HostID: "0123456789abcdef"}
	if err := store.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	seedLegacyOutboxRow(t, store, projectionOutboxEntry{
		ID: "abcd1234abcd1234", ChatID: chat.ID, HostID: chat.HostID,
		ItemID: outboxItemPrefix + "abcd1234abcd1234", Text: "hello",
		CreatedMS: 1762764001000, State: outboxSent,
	})
	c := &chatState{meta: chat}
	c.items = []ChatItem{{ID: "msg:1", DocID: outboxItemPrefix + "abcd1234abcd1234", Kind: ChatUser, Text: "hello"}}
	a.chats = []*chatState{c}

	a.reconcileOutboxEcho(chat.ID, []remote.ChatItem{{ID: "1111111111111111", Kind: "user", Text: "hello"}})
	if len(c.items) != 0 {
		t.Fatalf("local rows after echo = %+v", c.items)
	}
	if entries := store.OutboxForChat(chat.ID); len(entries) != 0 {
		t.Fatalf("outbox after echo = %+v", entries)
	}
}

func TestProjectionStoreNoOpDoesNotBumpVersionAndRenameDeduplicates(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	chat := Chat{ID: "aaaa1111", Title: "hello", HostID: "0123456789abcdef", Created: 100, Updated: 1000, AutoTitle: true}
	if err := store.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	v1 := store.version(projectionChatsVer)
	if err := store.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	if got := store.version(projectionChatsVer); got != v1 {
		t.Fatalf("no-op CreateChatRow bumped chatsVersion: %d -> %d", v1, got)
	}

	if chatsChanged, _ := store.UpdateHostChats("0123456789abcdef", []remote.ChatSummary{{
		ID:        chat.ID,
		Title:     "hello",
		UpdatedMS: 1000,
		HostID:    "0123456789abcdef",
	}}); chatsChanged {
		t.Fatal("unchanged UpdateHostChats reported chatsChanged=true")
	}
	if got := store.version(projectionChatsVer); got != v1 {
		t.Fatalf("no-op UpdateHostChats bumped chatsVersion: %d -> %d", v1, got)
	}

	store.QueueChatItems("bbbb2222", []ChatItem{{ID: "msg:1", Kind: ChatUser, Text: "keep"}})
	waitFor(t, "items flushed to sqlite", 2*time.Second, func() bool {
		var count int
		_ = store.db.QueryRow(`SELECT COUNT(*) FROM chat_items WHERE chat_id = ?`, "bbbb2222").Scan(&count)
		return count == 1
	})
	vBeforeRename := store.version(projectionChatsVer)
	store.RenameChat("missing01", "bbbb2222")
	if got := store.version(projectionChatsVer); got != vBeforeRename {
		t.Fatalf("missing RenameChat bumped chatsVersion: %d -> %d", vBeforeRename, got)
	}
	var countAfter int
	_ = store.db.QueryRow(`SELECT COUNT(*) FROM chat_items WHERE chat_id = ?`, "bbbb2222").Scan(&countAfter)
	if countAfter != 1 {
		t.Fatalf("redundant RenameChat wiped sqlite items: count=%d", countAfter)
	}

	if err := store.CreateChatRow(Chat{ID: "bbbb2222", Title: "remote placeholder", HostID: "0123456789abcdef", Created: 100, Updated: 500}); err != nil {
		t.Fatal(err)
	}
	store.RenameChat("aaaa1111", "bbbb2222")
	list := store.ChatList()
	if len(list) != 1 || list[0].ID != "bbbb2222" || list[0].Title != "hello" {
		t.Fatalf("deduplicated ChatList = %+v", list)
	}
}

func TestGUINewChatFirstSendKeepsIDNoConflictAndStreams(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	t.Cleanup(waitSettings)

	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	cache, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	guiSvc := mustOpenLocalDocs(t, t.TempDir())
	if err := guiSvc.AdoptWorkspace(hostSvc.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.localDocs = guiSvc
	a.projection = cache
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	a.runCtx = ctx

	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatal(err)
	}
	mgr := newRemoteHostManager(reg, guiSvc, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
	})
	if err := mgr.start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.stop)
	if _, err := mgr.addHost(uri); err != nil {
		t.Fatal(err)
	}
	a.remoteHosts = mgr

	var createdID, createdTitle string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		createdID = a.active().meta.ID
		createdTitle = a.active().meta.Title
		a.syncRemoteChatLink()
	})
	waitFor(t, "the host link to open", 10*time.Second, func() bool {
		var online bool
		loop.do(t, func() {
			link := a.remoteChatLinkForHost(hostSvc.DeviceID())
			online = link != nil && link.State() == remoteChatOnline
		})
		return online
	})

	loop.do(t, func() {
		a.draft = "first message"
		a.send(a.draft)
	})
	backend.setChatSnapshotFor(createdID, remote.ChatSnapshot{Version: 1})
	backend.setSnapshot(remote.Snapshot{
		Version: 1,
		Chats: []remote.ChatSummary{{
			ID:        createdID,
			Title:     createdTitle,
			UpdatedMS: time.Now().UnixMilli(),
			HostID:    hostSvc.DeviceID(),
		}},
	})
	srv.Publish()
	waitFor(t, "host to adopt client chat_id and receive send", 10*time.Second, func() bool {
		items, err := hostSvc.LoadChatItems(createdID)
		if err != nil {
			return false
		}
		for _, item := range items {
			if item.Kind == ChatUser && item.Text == "first message" {
				return true
			}
		}
		return false
	})
	waitFor(t, "host watch to project newly created chat", 10*time.Second, func() bool {
		var projected bool
		loop.do(t, func() {
			link := a.remoteChatLinkForHost(hostSvc.DeviceID())
			projected = link != nil && link.projected() && link.ChatID() == createdID
		})
		return projected
	})

	backend.setChatSnapshotFor(createdID, remote.ChatSnapshot{
		Version: 3,
		Items: []remote.ChatItem{
			{ID: "0000000000000001", Kind: "user", Text: "first message"},
			{ID: "as:m1:0", Kind: "assistant", Text: "Hello stream"},
		},
	})
	srv.Publish()
	waitFor(t, "streaming delta to appear in active chat", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() {
			if a.activeChatID != createdID {
				return
			}
			for _, it := range a.active().items {
				if it.Kind == ChatAssistant && it.Text == "Hello stream" {
					ok = true
				}
			}
		})
		return ok
	})

	backend.setChatSnapshotFor(createdID, remote.ChatSnapshot{
		Version: 4,
		Items: []remote.ChatItem{
			{ID: "0000000000000001", Kind: "user", Text: "first message"},
			{ID: "0000000000000002", Kind: "assistant", Text: "Hello stream complete"},
		},
	})
	srv.Publish()
	waitFor(t, "final assistant message to appear in active chat", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() {
			for _, it := range a.active().items {
				if it.Kind == ChatAssistant && it.Text == "Hello stream complete" {
					ok = true
				}
			}
		})
		return ok
	})

	loop.do(t, func() {
		if a.activeChatID != createdID {
			t.Fatalf("activeChatID changed from %q to %q", createdID, a.activeChatID)
		}
		for _, n := range a.notices {
			if strings.Contains(n.text, "冲突项以远端为准") {
				t.Fatalf("unexpected conflict toast on new chat first send: %+v", a.notices)
			}
		}
	})
}

func TestProjectionStoreTruncatedStreamRetiresWithoutDuplicate(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	t.Cleanup(waitSettings)

	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	cache, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cache.Close() })

	a := New("")
	a.localDocs = cache
	a.projection = cache
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	loop := newTestUILoop(a)
	t.Cleanup(loop.stop)
	a.runCtx = ctx

	reg := newRemoteHostRegistry(filepath.Join(t.TempDir(), "hosts.json"))
	if err := reg.load(); err != nil {
		t.Fatal(err)
	}
	mgr := newRemoteHostManager(reg, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
	})
	if err := mgr.start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.stop)
	if _, err := mgr.addHost(uri); err != nil {
		t.Fatal(err)
	}
	a.remoteHosts = mgr

	const chatID = "abcd1234"
	backend.setChatSnapshotFor(chatID, remote.ChatSnapshot{
		Version: 3,
		Items: []remote.ChatItem{
			{ID: "0000000000000000", Kind: "assistant", Text: "older reply"},
			{ID: "0000000000000001", Kind: "user", Text: "first message"},
			{ID: "as:m1:0", Kind: "assistant", Text: "Hello stream"},
		},
		Truncated: true,
	})
	backend.setSnapshot(remote.Snapshot{
		Version: 1,
		Chats: []remote.ChatSummary{{
			ID:        chatID,
			Title:     "truncated stream",
			UpdatedMS: time.Now().UnixMilli(),
			HostID:    hostSvc.DeviceID(),
		}},
	})

	loop.do(t, func() {
		a.applyLoadedChats([]Chat{{ID: chatID, Title: "truncated stream", HostID: hostSvc.DeviceID()}}, 1)
		a.selectChat(chatID)
		a.syncRemoteChatLink()
	})
	waitFor(t, "truncated streaming snapshot to appear in active chat", 10*time.Second, func() bool {
		var hasOld, hasStream bool
		loop.do(t, func() {
			if a.activeChatID != chatID {
				return
			}
			for _, it := range a.active().items {
				if it.DocID == "0000000000000000" {
					hasOld = true
				}
				if it.ID == "as:m1:0" && it.Text == "Hello stream" {
					hasStream = true
				}
			}
		})
		return hasOld && hasStream
	})

	backend.setChatSnapshotFor(chatID, remote.ChatSnapshot{
		Version: 4,
		Items: []remote.ChatItem{
			{ID: "0000000000000001", Kind: "user", Text: "first message"},
			{ID: "0000000000000002", Kind: "assistant", Text: "Hello stream complete"},
		},
		Truncated: true,
	})
	srv.Publish()
	waitFor(t, "truncated delta to retire stream row without duplicate", 10*time.Second, func() bool {
		var hasFinal, hasStream bool
		loop.do(t, func() {
			for _, it := range a.active().items {
				if it.ID == "as:m1:0" {
					hasStream = true
				}
				if it.DocID == "0000000000000002" && it.Text == "Hello stream complete" {
					hasFinal = true
				}
			}
		})
		return hasFinal && !hasStream
	})

	loop.do(t, func() {
		var assistantIDs []string
		var hasOld bool
		for _, it := range a.active().items {
			if it.DocID == "0000000000000000" {
				hasOld = true
			}
			if it.Kind == ChatAssistant {
				assistantIDs = append(assistantIDs, it.ID)
			}
		}
		if !hasOld {
			t.Fatalf("older doc row outside truncated window was lost: %+v", a.active().items)
		}
		if len(assistantIDs) != 2 || assistantIDs[0] != remoteRowPrefix+"0000000000000000" || assistantIDs[1] != remoteRowPrefix+"0000000000000002" {
			t.Fatalf("assistant rows = %v, want only older + final persisted doc rows", assistantIDs)
		}
	})

	waitFor(t, "cache to drop retired stream row", 10*time.Second, func() bool {
		items, err := cache.LoadChatItems(chatID)
		if err != nil {
			return false
		}
		var hasFinal, hasStream bool
		for _, it := range items {
			if it.ID == "as:m1:0" {
				hasStream = true
			}
			if it.DocID == "0000000000000002" {
				hasFinal = true
			}
		}
		return hasFinal && !hasStream
	})
}

func TestProjectionAppendStoresAttachmentBlob(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	store, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateChatRow(Chat{ID: "abcdef23", HostID: "0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	data := []byte("%PDF-1.4 stored in projection blob cache")
	wantID := blobstore.ID(data)
	if _, err := store.AppendChatItem("abcdef23", ChatItem{
		Kind: core.ChatUser,
		Text: "read this",
		Attachments: []ChatAttachment{{
			Name: "report.pdf", MediaType: "application/pdf", Size: int64(len(data)), Data: data,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if entries := store.LegacyOutboxEntries(); len(entries) != 0 {
		t.Fatalf("append created legacy outbox entries: %+v", entries)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, _, eof, err := reopened.BlobRange(wantID, 0, int64(len(data)+1))
	if err != nil || !eof || string(got) != string(data) {
		t.Fatalf("projection blob after reopen = %q eof=%v err=%v", got, eof, err)
	}
}
