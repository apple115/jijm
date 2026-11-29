package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// chatsSnapshotBackend adds the host chat list to the live-chat test backend,
// whose Snapshot is always empty. Server.Publish turns this list into the
// chats event every ready connection receives, with or without a watch.
type chatsSnapshotBackend struct {
	*remoteHostTestBackend

	mu    sync.Mutex
	chats []remote.ChatSummary
}

func newChatsSnapshotBackend(svc *localDocsService) *chatsSnapshotBackend {
	return &chatsSnapshotBackend{remoteHostTestBackend: newRemoteHostTestBackend(svc)}
}

// setChats installs the summaries the next Publish broadcasts.
func (b *chatsSnapshotBackend) setChats(chats ...remote.ChatSummary) {
	b.mu.Lock()
	b.chats = append([]remote.ChatSummary(nil), chats...)
	b.mu.Unlock()
}

func (b *chatsSnapshotBackend) Snapshot() remote.Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return remote.Snapshot{Chats: append([]remote.ChatSummary(nil), b.chats...)}
}

// newHostChatsTestFixture is the remote-chat fixture over a host whose
// Snapshot publishes chat summaries. The shared fixture's backend answers an
// empty snapshot, so the same desktop-client wiring is built here around the
// chats-aware backend.
func newHostChatsTestFixture(t *testing.T) (*remoteChatTestFixture, *chatsSnapshotBackend) {
	t.Helper()
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	backend := newChatsSnapshotBackend(hostSvc)
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		mgr.stop()
		t.Fatalf("addHost: %v", err)
	}

	const chatID = "abcdef21"
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{
		ID: chatID, Title: "remote", HostID: hostSvc.DeviceID(), Host: "host",
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items

	f := &remoteChatTestFixture{
		t: t, app: a, ui: loop,
		manager: mgr, server: srv, backend: backend.remoteHostTestBackend,
		hostSvc: hostSvc, clientSvc: clientSvc,
		chatID: chatID, hostID: hostSvc.DeviceID(), cancel: cancel,
	}
	t.Cleanup(func() {
		f.ui.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f, backend
}

// TestRemoteChatUnopenedChatSpinsFromHostChats pins the sidebar signal for a
// chat the app never opens. The host projects only the watched chat, but it
// broadcasts its chat list to every ready connection, so a running summary
// spins the unopened row — and only then. An idle summary clears it, and a
// dead link never spins from the list it saw last.
func TestRemoteChatUnopenedChatSpinsFromHostChats(t *testing.T) {
	f, backend := newHostChatsTestFixture(t)
	const secondID = "abcdef22"
	second := &chatState{meta: Chat{
		ID: secondID, Title: "background", HostID: f.hostID, Host: "host",
	}}
	second.list.FollowEnd = true
	f.ui.do(t, func() { f.app.chats = append(f.app.chats, second) })

	working := func(chatID string) bool {
		var got bool
		f.ui.do(t, func() { got = f.app.remoteChatWorking(f.app.chatByID(chatID)) })
		return got
	}
	summaryStatus := func(chatID string) string {
		var status string
		f.ui.do(t, func() {
			if l := f.app.remoteChatLink(); l != nil {
				status = l.hostChats[chatID].Status
			}
		})
		return status
	}

	backend.setChats(
		remote.ChatSummary{ID: f.chatID, Status: "idle"},
		remote.ChatSummary{ID: secondID, Status: "running"},
	)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.server.Publish()
	waitFor(t, "the unopened chat's running summary", 10*time.Second, func() bool {
		return working(secondID)
	})

	// The link watches the first chat only; the summary is the whole
	// evidence for the second, and the host was never asked to open it.
	waitFor(t, "the link to open the first chat", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) == 1 && opens[0] == f.chatID
	})
	if working(f.chatID) {
		t.Fatal("the watched chat's empty projection was upgraded to working")
	}

	// The row spins the same glyph as a local working chat and names the host.
	label := "chat working " + second.meta.Title
	tt := ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()
	status, ok := tt.Find(label)
	if !ok {
		t.Fatalf("the unopened running chat has no working glyph: %q", tt.Texts())
	}
	if status.W != sidebarIconCell || status.H != sidebarIconCell {
		t.Fatalf("working glyph = %vx%v, want %vx%v", status.W, status.H,
			sidebarIconCell, sidebarIconCell)
	}
	hoverTip(t, tt, label)
	if texts := strings.Join(tt.Texts(), "\n"); !strings.Contains(texts, "host 正在运行") {
		t.Fatalf("the unopened working glyph does not name the host: %q", texts)
	}

	// The watched chat keeps reading its own projection: a running summary in
	// the host list never outranks what the host projected.
	backend.setChats(
		remote.ChatSummary{ID: f.chatID, Status: "running"},
		remote.ChatSummary{ID: secondID, Status: "running"},
	)
	f.server.Publish()
	waitFor(t, "the watched chat's running summary", 10*time.Second, func() bool {
		return summaryStatus(f.chatID) == "running"
	})
	if working(f.chatID) {
		t.Fatal("the host list upgraded the watched chat's empty projection")
	}

	// Idle is not running: the next list clears the row.
	backend.setChats(
		remote.ChatSummary{ID: f.chatID, Status: "idle"},
		remote.ChatSummary{ID: secondID, Status: "idle"},
	)
	f.server.Publish()
	waitFor(t, "the idle summary to clear the unopened chat", 10*time.Second, func() bool {
		return !working(secondID)
	})
	tt = ui.NewTester(f.app.View, 1100, 720)
	tt.Frame()
	if _, ok := tt.Find(label); ok {
		t.Fatalf("an idle summary still spins the unopened chat: %q", tt.Texts())
	}
	for _, prefix := range []string{"chat working ", "chat needs answer ", "chat needs approval ", "chat error ", "chat blocked "} {
		if _, ok := tt.Find(prefix + second.meta.Title); ok {
			t.Fatalf("the idle row still draws %q: %q", prefix, tt.Texts())
		}
	}

	// A running list again, then the connection dies: the last summaries said
	// running, but an offline link makes no claim about the host at all.
	backend.setChats(
		remote.ChatSummary{ID: f.chatID, Status: "idle"},
		remote.ChatSummary{ID: secondID, Status: "running"},
	)
	f.server.Publish()
	waitFor(t, "the running summary again", 10*time.Second, func() bool {
		return working(secondID)
	})
	if opens := f.backend.chatOpens(); len(opens) != 1 || opens[0] != f.chatID {
		t.Fatalf("chat.open calls = %v, want only %q", opens, f.chatID)
	}
	f.server.Stop()
	waitFor(t, "the link to leave online", 10*time.Second, func() bool {
		return f.linkState(f.link()) != remoteChatOnline
	})
	if working(secondID) {
		t.Fatal("an offline link still spun the unopened chat from its last summary")
	}
	var kept int
	f.ui.do(t, func() {
		if l := f.app.remoteChatLink(); l != nil {
			kept = len(l.hostChats)
		}
	})
	if kept != 0 {
		t.Fatalf("the offline link kept %d chat summaries", kept)
	}
}
