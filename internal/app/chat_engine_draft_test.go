package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/chatengine"
	"jijm/internal/remote"
)

func TestGUIDraftEngineSwitchRidesChatNew(t *testing.T) {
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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
		backend.setUnknownChat(chatID, true)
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
		if err := a.switchChatEngine(a.active(), chatengine.Codex, true); err != nil {
			t.Fatalf("switchChatEngine: %v", err)
		}
	})
	waitFor(t, "the draft engine choice to settle", 10*time.Second, func() bool {
		var settled bool
		loop.do(t, func() {
			c := a.chatByID(chatID)
			settled = c != nil && !c.enginePending && c.engineError == "" && c.meta.Engine == "codex"
		})
		return settled
	})
	loop.do(t, func() {
		for _, n := range a.notices {
			if strings.Contains(n.text, "切换引擎失败") {
				t.Fatalf("switching engine on a draft reported %q", n.text)
			}
		}
		if got := backend.engineCalls(); len(got) != 0 {
			t.Fatalf("host engine calls = %v, want none before the draft reaches the host", got)
		}
		if created := backend.createdChatCalls(); len(created) != 0 {
			t.Fatalf("chat.new calls before the first send = %+v", created)
		}
	})

	loop.do(t, func() {
		a.draft = "first message"
		a.send(a.draft)
	})
	waitFor(t, "the first send to reach the created host chat", 10*time.Second, func() bool {
		return len(backend.sentTexts()) == 1
	})
	loop.do(t, func() {
		created := backend.createdChatCalls()
		if len(created) != 1 || created[0].ChatID != chatID {
			t.Fatalf("chat.new calls = %+v", created)
		}
		if s := created[0].Settings; s == nil || s.Engine == nil || *s.Engine != "codex" {
			t.Fatalf("chat.new did not carry the draft engine: %+v", s)
		}
	})
}

// A model chosen on a local draft while its host link is not up yet must not
// be replaced by the row defaults when the first send materializes the chat.
func TestGUIFirstSendAfterOfflineModelChoiceCarriesSettings(t *testing.T) {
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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
		backend.setUnknownChat(chatID, true)
		// No link yet: the choice stays in the local projection only.
		a.setChatModel(a.active(), "fixture/run")
	})
	waitFor(t, "the draft model choice to land in the local projection", 5*time.Second, func() bool {
		meta, ok := cache.ChatMeta(chatID)
		return ok && meta.Model == "fixture/run"
	})

	loop.do(t, func() {
		a.remoteHosts = mgr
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
	waitFor(t, "the first send to reach the created host chat", 10*time.Second, func() bool {
		return len(backend.sentTexts()) == 1
	})

	created := backend.createdChatCalls()
	if len(created) != 1 || created[0].ChatID != chatID {
		t.Fatalf("chat.new calls = %+v", created)
	}
	s := created[0].Settings
	if s == nil || s.Model == nil || *s.Model != "fixture/run" {
		t.Fatalf("chat.new did not carry the draft model: %+v", s)
	}
	// TestMain runs new chats on Claude Code; the row's engine is stored as
	// the empty string, so the settings must carry that explicit choice too.
	if s.Engine == nil || *s.Engine != "" || s.Effort == nil || *s.Effort != "high" {
		t.Fatalf("chat.new settings = engine %q effort %q, want \"\"/high", *s.Engine, *s.Effort)
	}
}

func TestGUIDraftEngineSwitchStaysLocalUntilFirstSend(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	t.Cleanup(waitSettings)
	old := newChatEngine
	newChatEngine = defaultChatEngine
	t.Cleanup(func() { newChatEngine = old })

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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
		backend.setUnknownChat(chatID, true)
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

	backend.setOnCreateChat(func(params remote.NewChatParams) {
		title := params.Title
		if title == "" {
			title = "chat 501"
		}
		backend.setChatSnapshotFor(params.ChatID, remote.ChatSnapshot{Version: 1})
		backend.setSnapshot(remote.Snapshot{
			Version: 1,
			Chats: []remote.ChatSummary{{
				ID:        params.ChatID,
				Title:     title,
				UpdatedMS: time.Now().Add(time.Second).UnixMilli(),
				HostID:    hostSvc.DeviceID(),
			}},
		})
		go func() {
			time.Sleep(80 * time.Millisecond)
			srv.Publish()
		}()
	})

	loop.do(t, func() {
		if got := chatEngineID(a.active().meta); got != chatengine.Pi {
			t.Fatalf("new chat engine = %q, want pi", got)
		}
		if err := a.switchChatEngine(a.active(), chatengine.Claude, true); err != nil {
			t.Fatalf("switchChatEngine: %v", err)
		}
	})
	waitFor(t, "the draft engine choice to settle", 10*time.Second, func() bool {
		var settled bool
		loop.do(t, func() {
			c := a.chatByID(chatID)
			settled = c != nil && !c.enginePending && c.engineError == "" && chatEngineID(c.meta) == chatengine.Claude
		})
		return settled
	})
	time.Sleep(200 * time.Millisecond)

	loop.do(t, func() {
		conflicts := 0
		for _, n := range a.notices {
			if strings.Contains(n.text, "冲突项以远端为准") {
				conflicts++
			}
		}
		meta, _ := cache.ChatMeta(chatID)
		if created := len(backend.createdChatCalls()); created != 0 || conflicts != 0 ||
			chatEngineID(a.chatByID(chatID).meta) != chatengine.Claude || chatEngineID(meta) != chatengine.Claude {
			t.Fatalf("draft engine switch: chat.new=%d conflictToasts=%d activeEngine=%q projectionEngine=%q",
				created, conflicts, chatEngineID(a.chatByID(chatID).meta), chatEngineID(meta))
		}
	})

	loop.do(t, func() {
		a.draft = "first message"
		a.send(a.draft)
	})
	waitFor(t, "the first send to reach the created host chat", 10*time.Second, func() bool {
		return len(backend.sentTexts()) == 1
	})
	time.Sleep(200 * time.Millisecond)

	loop.do(t, func() {
		created := backend.createdChatCalls()
		if len(created) != 1 || created[0].ChatID != chatID {
			t.Fatalf("chat.new calls = %+v", created)
		}
		if s := created[0].Settings; s == nil || s.Engine == nil || *s.Engine != "" {
			t.Fatalf("chat.new did not carry the draft's Claude choice: %+v", s)
		}
		for _, n := range a.notices {
			if strings.Contains(n.text, "冲突项以远端为准") {
				t.Fatalf("unexpected merge conflict toast: %+v", a.notices)
			}
		}
	})
}
