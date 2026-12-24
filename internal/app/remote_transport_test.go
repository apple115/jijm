package app

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

// countingTransport records how many logical connections ride one transport,
// so a test can tell "one transport, two Clients" from "two transports".
type countingTransport struct {
	inner remote.Transport

	opens  atomic.Int32
	closes atomic.Int32
	cfgs   []remote.ClientConfig
	mu     sync.Mutex
}

func (t *countingTransport) OpenClient(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	t.opens.Add(1)
	t.mu.Lock()
	t.cfgs = append(t.cfgs, cfg)
	t.mu.Unlock()
	return t.inner.OpenClient(ctx, cfg)
}

func (t *countingTransport) Close() error {
	t.closes.Add(1)
	return t.inner.Close()
}

func (t *countingTransport) configs() []remote.ClientConfig {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]remote.ClientConfig(nil), t.cfgs...)
}

type testDialTransport struct {
	open func(context.Context, core.ClientConfig) (core.PairedClient, error)
}

func (t testDialTransport) OpenClient(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
	return t.open(ctx, cfg)
}

func (testDialTransport) Close() error { return nil }

// TestRemoteHostTransportSharedWithChatLink is the contract this transport
// seam exists for: one paired host opens ONE transport and puts both logical
// connections on it — the sync worker's and the live chat link's. Each keeps
// its own request budget (10s sync, 120s panels), so the sharing never merges
// the two timeout ladders.
func TestRemoteHostTransportSharedWithChatLink(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	var transports []*countingTransport
	var mu sync.Mutex
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		Transport: func(_ context.Context, _ remoteHostRecord) (remote.Transport, error) {
			transport := &countingTransport{inner: testDialTransport{open: transportFactoryAdapter{}.Dial}}
			mu.Lock()
			transports = append(transports, transport)
			mu.Unlock()
			return transport, nil
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		mgr.stop()
	})
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		t.Fatalf("addHost: %v", err)
	}

	// The sync worker opens the host's one transport and its own connection.
	waitFor(t, "the sync worker to connect", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(transports) == 1 && transports[0].opens.Load() == 1
	})

	chatID := "abcdef21"
	backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "one"}},
	})
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{ID: chatID, Title: "remote", HostID: hostSvc.DeviceID(), Host: "host"}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	t.Cleanup(func() {
		loop.do(t, func() { a.stopRemoteChatLinks() })
		loop.stop()
	})
	loop.do(t, func() { a.syncRemoteChatLink() })

	// The link rides the same transport: still one transport, now two clients.
	waitFor(t, "the chat link to open on the host's transport", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(transports) == 1 && transports[0].opens.Load() == 2
	})
	waitFor(t, "the chat link to come online", 10*time.Second, func() bool {
		var state remoteChatState
		loop.do(t, func() {
			if l := a.remoteChatLink(); l != nil {
				state = l.State()
			}
		})
		return state == remoteChatOnline
	})

	// Both budgets are intact: the sync client keeps the 10s default and the
	// link's carries 120s, even though they share a transport.
	cfgs := transports[0].configs()
	if len(cfgs) != 2 {
		t.Fatalf("transport opened %d clients, want 2", len(cfgs))
	}
	if cfgs[0].RequestTimeout >= remoteChatRequestTimeout || cfgs[1].RequestTimeout != remoteChatRequestTimeout {
		t.Fatalf("request budgets = %v/%v, want the default then %v",
			cfgs[0].RequestTimeout, cfgs[1].RequestTimeout, remoteChatRequestTimeout)
	}
	// Same device and pairing secret: one host, one pairing.
	if string(cfgs[0].PSK) != string(cfgs[1].PSK) || cfgs[0].DeviceID != cfgs[1].DeviceID {
		t.Fatal("the two logical connections do not share the pairing identity")
	}

	// A pushed chat event and a panel RPC both work on the shared transport.
	var seen atomic.Int32
	loop.do(t, func() {
		if l := a.remoteChatLink(); l != nil {
			l.onEvent(func(ev remote.Event) {
				// The link acks its first projection, so the host may send
				// the change incrementally.
				if ev.Name == "chat" || ev.Name == "chat.delta" {
					seen.Add(1)
				}
			})
		}
	})
	backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 2,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "two"}},
	})
	srv.Publish()
	waitFor(t, "a pushed chat event on the shared transport", 10*time.Second, func() bool {
		return seen.Load() > 0
	})

	rpcErr := make(chan error, 1)
	loop.do(t, func() {
		l := a.remoteChatLink()
		if l == nil {
			rpcErr <- errNoLink
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var out remote.ChatSnapshot
			rpcErr <- l.Call(ctx, "chat.open", map[string]any{"chat_id": chatID}, &out)
		}()
	})
	select {
	case err := <-rpcErr:
		if err != nil {
			t.Fatalf("panel RPC on the shared transport: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("panel RPC on the shared transport never returned")
	}

	// No second transport was ever built for this host.
	mu.Lock()
	got := len(transports)
	mu.Unlock()
	if got != 1 {
		t.Fatalf("the host built %d transports, want 1", got)
	}
	if closes := transports[0].closes.Load(); closes != 0 {
		t.Fatalf("the live transport was closed %d times", closes)
	}
}

// errNoLink reports a link that does not exist, which no real call can see.
var errNoLink = errors.New("test: no link")

// TestRemoteHostWorkerRetiresTransport pins the lifetime rule: a failed
// connection retires the transport with it, and the next attempt builds a
// fresh one, so a host never keeps accumulating transports or relay sockets.
func TestRemoteHostWorkerRetiresTransport(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	rec := testRemoteHostRecord("0123456789abcdef", "host")
	adoptWorkspaceID(t, svc, rec.WorkspaceID)

	var built []*countingTransport
	var mu sync.Mutex
	dial := func(_ context.Context, _ core.ClientConfig) (core.PairedClient, error) {
		return nil, errors.New("test: host unreachable")
	}
	mgr := newRemoteHostTestManager(t, svc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Second,
		Dial:           dial,
		Transport: func(_ context.Context, _ remoteHostRecord) (remote.Transport, error) {
			transport := &countingTransport{inner: testDialTransport{open: dial}}
			mu.Lock()
			built = append(built, transport)
			mu.Unlock()
			return transport, nil
		},
	})
	if err := mgr.registry.upsert(rec); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() {
		cancel()
		mgr.stop()
	})
	if err := mgr.start(ctx); err != nil {
		t.Fatal(err)
	}

	waitFor(t, "three failed dial attempts", 10*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		used := 0
		for _, transport := range built {
			if transport.opens.Load() >= 1 {
				used++
			}
		}
		return used >= 3
	})
	mgr.stop()

	mu.Lock()
	defer mu.Unlock()
	for i, transport := range built {
		if transport.closes.Load() != 1 {
			t.Fatalf("transport %d was closed %d times, want exactly 1", i, transport.closes.Load())
		}
		if opens := transport.opens.Load(); opens > 1 {
			t.Fatalf("transport %d opened %d clients, want at most 1 after its dial failed", i, opens)
		}
	}
	if transportFor := mgr.transportFor(rec.HostID); transportFor != nil {
		t.Fatal("a stopped worker still reports a live transport")
	}
}

// TestRemoteDirectRecordSharesOneQUICConnection is the production wiring: a
// direct record with no injected dial seam uses the built-in transport, so the
// sync worker and the live chat link ride ONE QUIC connection as two streams.
// An older host would instead get one connection each; that fallback is pinned
// in internal/remote's transport tests.
func TestRemoteDirectRecordSharesOneQUICConnection(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	// No dial and no transport seam: this is what production builds.
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		mgr.stop()
	})
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		t.Fatalf("addHost: %v", err)
	}
	waitFor(t, "the sync worker to connect", 10*time.Second, func() bool {
		connected, _, _, _, _ := func() (bool, string, time.Time, time.Time, int) {
			return mgr.stateFor(hostSvc.DeviceID()).Connected, "", time.Time{}, time.Time{}, 0
		}()
		return connected
	})

	chatID := "abcdef21"
	backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "one"}},
	})
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{ID: chatID, Title: "remote", HostID: hostSvc.DeviceID(), Host: "host"}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	t.Cleanup(func() {
		loop.do(t, func() { a.stopRemoteChatLinks() })
		loop.stop()
	})
	loop.do(t, func() { a.syncRemoteChatLink() })
	waitFor(t, "the chat link to come online", 10*time.Second, func() bool {
		var state remoteChatState
		loop.do(t, func() {
			if l := a.remoteChatLink(); l != nil {
				state = l.State()
			}
		})
		return state == remoteChatOnline
	})

	// One QUIC connection carries both logical connections, and the host sees
	// them as two independent connections.
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d, want 1 shared connection", got)
	}
	if got := srv.Connected(); got != 2 {
		t.Fatalf("connections = %d, want 2 streams", got)
	}

	// Closing the chat side leaves the sync connection in place: the two
	// logical connections close independently on one transport.
	loop.do(t, func() { a.stopRemoteChatLinks() })
	waitFor(t, "the host to keep only the sync stream", 10*time.Second, func() bool {
		return srv.Connected() == 1 && srv.QUICConnections() == 1
	})
}

// TestRemoteSyncSessionErrorKeepsChatLink is the bug the transport lifetime
// rule fixes: a failed sync session must not tear down the host's transport.
// The worker closes only its own sync Client and reopens one on the same
// transport, so the chat link's stream on that transport (one QUIC connection
// in direct mode) stays online and callable, and the next session recovers
// without redialing.
func TestRemoteSyncSessionErrorKeepsChatLink(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	// No transport seam: production wiring, so the worker and the link share
	// one QUIC connection.
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		mgr.stop()
	})
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		t.Fatalf("addHost: %v", err)
	}
	hostID := hostSvc.DeviceID()
	waitFor(t, "the sync worker to finish its first session", 10*time.Second, func() bool {
		state := mgr.stateFor(hostID)
		return state.Connected && !state.LastSync.IsZero()
	})

	chatID := "abcdef21"
	backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "1111111111111111", Kind: "assistant", Text: "one"}},
	})
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{ID: chatID, Title: "remote", HostID: hostID, Host: "host"}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	t.Cleanup(func() {
		loop.do(t, func() { a.stopRemoteChatLinks() })
		loop.stop()
	})
	loop.do(t, func() { a.syncRemoteChatLink() })
	waitFor(t, "the chat link to come online", 10*time.Second, func() bool {
		return chatLinkState(t, loop, a) == remoteChatOnline
	})
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d, want 1 shared connection", got)
	}

	// Fail the session while the connection stays healthy. The worker reports
	// the error and disconnects its sync half only.
	backend.setSyncError(errors.New("test: sync session failed"))
	if err := mgr.syncNow(hostID); err != nil {
		t.Fatalf("syncNow: %v", err)
	}
	waitFor(t, "the worker to report the session error", 10*time.Second, func() bool {
		state := mgr.stateFor(hostID)
		return !state.Connected && state.LastError != ""
	})

	// The chat link still rides the same QUIC connection and its stream is
	// alive: a panel call on it answers.
	if state := chatLinkState(t, loop, a); state != remoteChatOnline {
		t.Fatalf("chat link state = %q while only the sync session failed, want online", state)
	}
	var out remote.ChatSnapshot
	callErr := make(chan error, 1)
	loop.do(t, func() {
		l := a.remoteChatLink()
		if l == nil {
			callErr <- errNoLink
			return
		}
		go func() {
			callCtx, callCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer callCancel()
			callErr <- l.Call(callCtx, "chat.open", map[string]any{"chat_id": chatID}, &out)
		}()
	})
	select {
	case err := <-callErr:
		if err != nil {
			t.Fatalf("the chat stream died with the failed sync session: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the panel call on the surviving stream never returned")
	}
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after a failed sync session, want 1", got)
	}

	// Clear the error: the next session recovers on the same connection.
	backend.setSyncError(nil)
	mark := time.Now()
	if err := mgr.syncNow(hostID); err != nil {
		t.Fatalf("syncNow: %v", err)
	}
	waitFor(t, "the sync worker to recover on the same connection", 10*time.Second, func() bool {
		state := mgr.stateFor(hostID)
		return state.Connected && state.LastError == "" && state.LastSync.After(mark)
	})
	if got := srv.QUICConnections(); got != 1 {
		t.Fatalf("QUIC connections = %d after recovery, want the same 1", got)
	}
	if state := chatLinkState(t, loop, a); state != remoteChatOnline {
		t.Fatalf("chat link state = %q after the sync session recovered, want online", state)
	}
}

// chatLinkState reads the active chat link's state on the UI loop.
func chatLinkState(t *testing.T, loop *testUILoop, a *App) remoteChatState {
	t.Helper()
	var state remoteChatState
	loop.do(t, func() {
		if l := a.remoteChatLink(); l != nil {
			state = l.State()
		}
	})
	if state == "" {
		return remoteChatOffline
	}
	return state
}

// TestRemoteChatLinkSharesWorkerTransportDuringFirstDial is the launch race:
// the chat link is created while the worker's first OpenClient is still parked
// on the gate. It must open on the worker's already-published transport — one
// transport, two OpenClient calls — instead of dialing a connection of its own
// that would never merge with the worker's.
func TestRemoteChatLinkSharesWorkerTransportDuringFirstDial(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, _, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	// The gate parks every underlying dial until released, so both logical
	// connections are observably on the same transport before either dials.
	gate := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(gate) }) }
	t.Cleanup(release)
	gatedDial := func(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			// A cancelled caller (worker stop, link close) must not park here
			// forever: the real dialer honours its context too.
			return nil, ctx.Err()
		}
		return remote.Dial(ctx, cfg)
	}

	var transports []*countingTransport
	var mu sync.Mutex
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		Dial:           gatedDial,
		Transport: func(_ context.Context, _ remoteHostRecord) (remote.Transport, error) {
			transport := &countingTransport{inner: testDialTransport{open: gatedDial}}
			mu.Lock()
			transports = append(transports, transport)
			mu.Unlock()
			return transport, nil
		},
	})
	opened := func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		if len(transports) == 0 {
			return 0, 0
		}
		return len(transports), int(transports[0].opens.Load())
	}

	ctx, cancel := context.WithCancel(context.Background())
	if err := mgr.start(ctx); err != nil {
		cancel()
		t.Fatalf("manager start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		mgr.stop()
	})
	if _, err := mgr.addHost(uri); err != nil {
		cancel()
		t.Fatalf("addHost: %v", err)
	}
	hostID := hostSvc.DeviceID()

	// The worker publishes the transport, then blocks in its first OpenClient.
	waitFor(t, "the worker's first dial to block", 10*time.Second, func() bool {
		count, opens := opened()
		return count == 1 && opens == 1
	})
	if mgr.stateFor(hostID).Connected {
		t.Fatal("the worker connected before the gated dial was released")
	}

	// The link is created now, while the worker is still handshaking.
	chatID := "abcdef21"
	a := New("")
	loop := newTestUILoop(a)
	a.runCtx = ctx
	a.localDocs = clientSvc
	a.remoteHosts = mgr
	c := &chatState{meta: Chat{ID: chatID, Title: "remote", HostID: hostID, Host: "host"}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.chat = c.items
	t.Cleanup(func() {
		loop.do(t, func() { a.stopRemoteChatLinks() })
		loop.stop()
	})
	loop.do(t, func() { a.syncRemoteChatLink() })

	waitFor(t, "the chat link to open on the worker's transport", 10*time.Second, func() bool {
		count, opens := opened()
		return count == 1 && opens == 2
	})
	if mgr.stateFor(hostID).Connected {
		t.Fatal("the worker connected before the gated dial was released")
	}
	if state := chatLinkState(t, loop, a); state == remoteChatOnline {
		t.Fatal("the chat link came online before the gated dial was released")
	}

	release()
	waitFor(t, "the sync worker to connect", 10*time.Second, func() bool {
		return mgr.stateFor(hostID).Connected
	})
	waitFor(t, "the chat link to come online", 10*time.Second, func() bool {
		return chatLinkState(t, loop, a) == remoteChatOnline
	})
	count, opens := opened()
	if count != 1 || opens != 2 {
		t.Fatalf("transports/opens = %d/%d after both connected, want 1/2", count, opens)
	}
}

// TestIsProductionDial pins the rule that decides which transport a direct
// record gets: only the built-in dialer hands out a QUIC connection the shared
// transport can open a second stream on.
func TestIsProductionDial(t *testing.T) {
	if !isProductionDial(nil) {
		t.Fatal("a nil dial must read as the built-in one")
	}
	svc := mustOpenLocalDocs(t, t.TempDir())
	mgr := newRemoteHostTestManager(t, svc, nil, remoteHostManagerConfig{})
	if !isProductionDial(mgr.Config().Dial) {
		t.Fatal("the default dial must read as the built-in one")
	}
	wrapped := func(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
		return remote.Dial(ctx, cfg)
	}
	if isProductionDial(wrapped) {
		t.Fatal("an injected dial must not read as the built-in one")
	}
}
