package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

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
	docID, err := store.AppendChatItem(chat.ID, ChatItem{ID: "msg:1", Kind: ChatUser, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if docID == "" {
		t.Fatal("append did not return a local item id")
	}
	store.QueueChatItems(chat.ID, []ChatItem{{ID: "msg:1", DocID: docID, Kind: ChatUser, Text: "hello"}})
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
	if len(items) != 1 || items[0].Text != "hello" || items[0].DocID != docID {
		t.Fatalf("chat items = %+v", items)
	}
	entry, ok := reopened.NextOutbox("0123456789abcdef")
	if !ok || entry.Text != "hello" || entry.ItemID != docID {
		t.Fatalf("outbox entry = %+v, found=%v", entry, ok)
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
	if _, err := store.AppendChatItem("abcdef21", ChatItem{ID: "msg:1", Kind: ChatUser, Text: "queued"}); err != nil {
		t.Fatal(err)
	}
	entry, ok := store.NextOutbox("0123456789abcdef")
	if !ok {
		t.Fatal("no outbox entry")
	}
	store.MarkOutboxSending(entry.ID)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := openProjectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	again, ok := reopened.NextOutbox("0123456789abcdef")
	if !ok || again.ID != entry.ID || again.Text != "queued" {
		t.Fatalf("reopened outbox = %+v, found=%v", again, ok)
	}
	reopened.MarkOutboxSent(again.ID)
	if entries := reopened.OutboxForChat("abcdef21"); len(entries) != 1 || entries[0].State != outboxSent {
		t.Fatalf("sent entries = %+v", entries)
	}
	reopened.DeleteOutbox(again.ID)
	if entries := reopened.OutboxForChat("abcdef21"); len(entries) != 0 {
		t.Fatalf("outbox not cleared: %+v", entries)
	}
}

func TestProjectionHostIngestDerivesBotsAndKeepsLocalDeletes(t *testing.T) {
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
	store.UpdateHostChats("0123456789abcdef", []remote.ChatSummary{
		{ID: "abcdef21", Title: "Bot", ProjectID: "p1", Role: core.ChatRoleBot, BotID: "b1"},
		{ID: "abcdef22", Title: "Work back", ProjectID: "p1"},
	})
	for _, chat := range store.ChatList() {
		if chat.ID == "abcdef22" {
			t.Fatal("a locally deleted chat came back from a host list")
		}
	}
}

func TestReconcileOutboxEchoRemovesLocalRow(t *testing.T) {
	store, err := openProjectionStore(filepath.Join(t.TempDir(), "cache"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	a := New("")
	a.guiClient = true
	a.projection = store
	chat := Chat{ID: "abcdef21", HostID: "0123456789abcdef"}
	if err := store.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	docID, err := store.AppendChatItem(chat.ID, ChatItem{ID: "msg:1", Kind: ChatUser, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	c := &chatState{meta: chat}
	c.items = []ChatItem{{ID: "msg:1", DocID: docID, Kind: ChatUser, Text: "hello"}}
	a.chats = []*chatState{c}
	entry, ok := store.NextOutbox(chat.HostID)
	if !ok {
		t.Fatal("no outbox entry")
	}
	store.MarkOutboxSent(entry.ID)

	a.reconcileOutboxEcho(chat.ID, []remote.ChatItem{{ID: "1111111111111111", Kind: "user", Text: "hello"}})
	if len(c.items) != 0 {
		t.Fatalf("local rows after echo = %+v", c.items)
	}
	if entries := store.OutboxForChat(chat.ID); len(entries) != 0 {
		t.Fatalf("outbox after echo = %+v", entries)
	}
}

func TestProjectionOutboxSendsThroughHostLink(t *testing.T) {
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
	a.guiClient = true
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

	chat := Chat{ID: "abcdef21", Title: "remote", HostID: hostSvc.DeviceID()}
	if err := cache.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	c := &chatState{meta: chat}
	a.chats = []*chatState{c}
	a.activeChatID = chat.ID
	a.chat = c.items

	loop.do(t, func() { a.syncRemoteChatLink() })
	waitFor(t, "the host link to open", 10*time.Second, func() bool {
		var online bool
		loop.do(t, func() {
			link := a.remoteChatLinkForHost(chat.HostID)
			online = link != nil && link.State() == remoteChatOnline
		})
		return online
	})

	loop.do(t, func() { a.appendUserDocFor(c, "hello", nil, "") })
	waitFor(t, "the host to receive chat.send", 10*time.Second, func() bool {
		return len(backend.sentTexts()) == 1
	})
	srv.Publish()
	waitFor(t, "the echo to clear the outbox", 10*time.Second, func() bool {
		return len(cache.OutboxForChat(chat.ID)) == 0
	})

	var rows []ChatItem
	loop.do(t, func() { rows = append([]ChatItem(nil), c.items...) })
	if len(rows) != 1 || rows[0].Text != "hello" || rows[0].DocID == "" {
		t.Fatalf("projected rows = %+v", rows)
	}
	if rows[0].DocID == "" || rows[0].DocID[:len(outboxItemPrefix)] == outboxItemPrefix {
		t.Fatalf("row still points at the local outbox: %+v", rows[0])
	}
	if got := backend.sentTexts(); len(got) != 1 || got[0] != "hello" {
		t.Fatalf("host sends = %+v", got)
	}
}

func TestOutboxSendParamsIncludesClientMsgID(t *testing.T) {
	params := outboxSendParams(projectionOutboxEntry{
		ID:     "outbox-123",
		ChatID: "c1",
		Text:   "hi",
	})
	if got := params["client_msg_id"]; got != "outbox-123" {
		t.Fatalf("client_msg_id = %v, want outbox-123", got)
	}
	emptyParams := outboxSendParams(projectionOutboxEntry{
		ChatID: "c1",
		Text:   "hi",
	})
	if _, exists := emptyParams["client_msg_id"]; exists {
		t.Fatalf("unexpected client_msg_id for empty entry ID: %+v", emptyParams)
	}
}
