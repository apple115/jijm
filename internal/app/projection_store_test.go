package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/remote"
)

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

	guiSvc := mustOpenLocalDocs(t, t.TempDir())
	if err := guiSvc.AdoptWorkspace(hostSvc.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	a := New("")
	a.localDocs = guiSvc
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

func TestTruncatedStreamRetiresWithoutDuplicate(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	t.Cleanup(waitSettings)

	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	guiSvc := mustOpenLocalDocs(t, t.TempDir())
	if err := guiSvc.AdoptWorkspace(hostSvc.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	const chatID = "abcd1234"
	if err := guiSvc.CreateChatRow(Chat{ID: chatID, Title: "truncated stream", HostID: hostSvc.DeviceID()}); err != nil {
		t.Fatal(err)
	}
	for _, seeded := range []ChatItem{
		{DocID: "0000000000000000", Kind: ChatAssistant, Text: "older reply", Time: time.UnixMilli(1762764001000)},
		{DocID: "0000000000000001", Kind: ChatUser, Text: "first message", Time: time.UnixMilli(1762764002000)},
	} {
		if _, err := guiSvc.AppendChatItem(chatID, seeded); err != nil {
			t.Fatal(err)
		}
	}

	a := New("")
	a.localDocs = guiSvc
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

	// The retired stream row never lands in the document library;
	// the persisted older row stays.
	items, err := guiSvc.LoadChatItems(chatID)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == "as:m1:0" {
			t.Fatalf("stream row reached the document library: %+v", items)
		}
	}
	if len(items) != 2 || items[0].DocID != "0000000000000000" {
		t.Fatalf("document rows = %+v, want the seeded older + user rows", items)
	}
}
