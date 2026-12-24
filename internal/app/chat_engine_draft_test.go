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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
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
		if created := backend.createdChatCalls(); len(created) != 0 {
			t.Fatalf("chat.new calls before the first send = %+v", created)
		}
	})

	loop.do(t, func() {
		a.draft = "first message"
		a.send(a.draft)
	})
	loop.do(t, func() {
		if err := a.remoteHosts.syncNow(hostSvc.DeviceID()); err != nil {
			t.Fatalf("syncNow: %v", err)
		}
	})
	waitFor(t, "the first send to reach the host document", 10*time.Second, func() bool {
		items, err := hostSvc.LoadChatItems(chatID)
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
	loop.do(t, func() {
		meta, ok := hostSvc.ChatMeta(chatID)
		if !ok || meta.Engine != "codex" {
			t.Fatalf("host chat meta = %+v, want the draft engine carried by the synced document", meta)
		}
		localMeta, ok := guiSvc.ChatMeta(chatID)
		if !ok || localMeta.Engine != "codex" {
			t.Fatalf("local chat meta = %+v, want the draft engine persisted", localMeta)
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
	srv, _, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
		// No link yet: the choice stays in the local projection only.
		a.setChatModel(a.active(), "fixture/run")
	})
	waitFor(t, "the draft model choice to land in the local projection", 5*time.Second, func() bool {
		meta, ok := guiSvc.ChatMeta(chatID)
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
	loop.do(t, func() {
		if err := a.remoteHosts.syncNow(hostSvc.DeviceID()); err != nil {
			t.Fatalf("syncNow: %v", err)
		}
	})
	waitFor(t, "the first send to reach the host document", 10*time.Second, func() bool {
		items, err := hostSvc.LoadChatItems(chatID)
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

	meta, ok := hostSvc.ChatMeta(chatID)
	if !ok || meta.Model != "fixture/run" || meta.Effort != "high" {
		t.Fatalf("host chat meta = %+v, want the offline model choice carried by the synced document", meta)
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

	var chatID string
	loop.do(t, func() {
		a.applyLoadedChats(nil, 1)
		a.newChatWithHost("", hostSvc.DeviceID())
		chatID = a.active().meta.ID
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

	loop.do(t, func() { a.saveChats() })
	waitFor(t, "the draft engine choice to land in the local document", 10*time.Second, func() bool {
		meta, ok := guiSvc.ChatMeta(chatID)
		return ok && chatEngineID(meta) == chatengine.Claude
	})

	loop.do(t, func() {
		conflicts := 0
		for _, n := range a.notices {
			if strings.Contains(n.text, "冲突项以远端为准") {
				conflicts++
			}
		}
		if created := len(backend.createdChatCalls()); created != 0 || conflicts != 0 ||
			chatEngineID(a.chatByID(chatID).meta) != chatengine.Claude {
			t.Fatalf("draft engine switch: chat.new=%d conflictToasts=%d activeEngine=%q",
				created, conflicts, chatEngineID(a.chatByID(chatID).meta))
		}
	})

	loop.do(t, func() {
		a.draft = "first message"
		a.send(a.draft)
	})
	loop.do(t, func() {
		if err := a.remoteHosts.syncNow(hostSvc.DeviceID()); err != nil {
			t.Fatalf("syncNow: %v", err)
		}
	})
	waitFor(t, "the first send to reach the host document", 10*time.Second, func() bool {
		items, err := hostSvc.LoadChatItems(chatID)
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
	time.Sleep(200 * time.Millisecond)

	loop.do(t, func() {
		meta, ok := hostSvc.ChatMeta(chatID)
		if !ok || chatEngineID(meta) != chatengine.Claude {
			t.Fatalf("host chat meta = %+v, want the draft's Claude choice carried by the synced document", meta)
		}
		for _, n := range a.notices {
			if strings.Contains(n.text, "冲突项以远端为准") {
				t.Fatalf("unexpected merge conflict toast: %+v", a.notices)
			}
		}
	})
}
