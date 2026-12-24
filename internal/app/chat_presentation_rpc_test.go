package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// TestDesktopArchiveAndRenameSyncThroughDocuments pins the doc-first
// presentation path: archive and rename are workspace field ops in
// the local document library, and sync carries them to the bound
// host. There is no chat.presentation RPC and no rollback — the
// bound host merges fields by LWW like every other device.
func TestDesktopArchiveAndRenameSyncThroughDocuments(t *testing.T) {
	settingsFile(t)

	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatal(err)
	}
	srv, _, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	guiSvc := mustOpenLocalDocs(t, t.TempDir())
	if err := guiSvc.AdoptWorkspace(hostSvc.WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	const chatID = "abcdef21"
	if err := guiSvc.UpsertProject(core.Project{ID: "proj-1", Name: "p", HostID: hostSvc.DeviceID()}); err != nil {
		t.Fatal(err)
	}
	meta := core.Chat{ID: chatID, Title: "Old Title", ProjectID: "proj-1", HostID: hostSvc.DeviceID(),
		Created: 1762764000, Updated: 1762764000000}
	if err := guiSvc.CreateChatRow(meta); err != nil {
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

	loop.do(t, func() { a.loadChats() })
	waitFor(t, "initial chat loaded", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() { ok = a.chatsLoaded && a.chatByID(chatID) != nil })
		return ok
	})

	syncNow := func() {
		loop.do(t, func() {
			if err := a.remoteHosts.syncNow(hostSvc.DeviceID()); err != nil {
				t.Fatalf("syncNow: %v", err)
			}
		})
	}

	// Archive on desktop: the stamp syncs to the bound host's document.
	loop.do(t, func() {
		c := a.chatByID(chatID)
		if changed, err := a.setChatArchived(c, true, time.Now()); err != nil || !changed {
			t.Fatalf("setChatArchived(true) = (%v, %v)", changed, err)
		}
	})
	syncNow()
	waitFor(t, "host received archive stamp", 10*time.Second, func() bool {
		_ = mgr.syncNow(hostSvc.DeviceID())
		m, ok := hostSvc.ChatMeta(chatID)
		return ok && m.ArchivedAt > 0
	})

	// Restore: the cleared stamp syncs back the same way.
	loop.do(t, func() {
		c := a.chatByID(chatID)
		if changed, err := a.setChatArchived(c, false, time.Now()); err != nil || !changed {
			t.Fatalf("setChatArchived(false) = (%v, %v)", changed, err)
		}
	})
	syncNow()
	time.Sleep(time.Second)
	waitFor(t, "host cleared archive stamp", 10*time.Second, func() bool {
		_ = mgr.syncNow(hostSvc.DeviceID())
		m, ok := hostSvc.ChatMeta(chatID)
		return ok && m.ArchivedAt == 0
	})

	// Rename: the title field syncs to the bound host.
	loop.do(t, func() {
		if ok := a.renameChat(chatID, "Renamed Title"); !ok {
			t.Fatal("renameChat returned false")
		}
	})
	syncNow()
	waitFor(t, "host received rename", 10*time.Second, func() bool {
		_ = mgr.syncNow(hostSvc.DeviceID())
		title, ok := hostSvc.ChatTitle(chatID)
		return ok && title == "Renamed Title"
	})
}
