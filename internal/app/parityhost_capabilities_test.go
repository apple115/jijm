package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

type parityCapabilityBackend struct {
	*remoteHostTestBackend
	mu         sync.Mutex
	snapshot   remote.CapabilitySnapshot
	saves      []remote.CapabilitySave
	imports    []string
	mcpActions []string
	restarts   []string
}

func newParityCapabilityBackend(svc *localDocsService) *parityCapabilityBackend {
	return &parityCapabilityBackend{
		remoteHostTestBackend: newRemoteHostTestBackend(svc),
		snapshot: remote.CapabilitySnapshot{
			Revision: "rev-1", ScopeLabel: "jijm", ScopePath: "/work/jijm",
			Skills: []remote.ManagedSkill{{ID: "s1", Name: "deploy", Enabled: true, Document: "---\nname: deploy\n---\n"}},
			MCP:    []remote.ManagedMCP{{Name: "search", Enabled: true, Config: remote.MCPConfig{Type: "http", URL: "https://mcp.example"}}},
			MCPStatus: []remote.MCPStatus{
				{Name: "search", Status: "connected"},
			},
			MCPLoaded: true,
		},
	}
}

func (b *parityCapabilityBackend) ChatCapabilities(chatID string) (remote.CapabilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	snapshot := b.snapshot
	snapshot.ChatID = chatID
	return snapshot, nil
}

func (b *parityCapabilityBackend) SaveChatCapabilities(chatID string, save remote.CapabilitySave) (remote.CapabilitySnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.saves = append(b.saves, save)
	b.snapshot.Revision = "rev-2"
	b.snapshot.Skills = save.Skills
	b.snapshot.MCP = save.MCP
	snapshot := b.snapshot
	snapshot.ChatID = chatID
	return snapshot, nil
}

func (b *parityCapabilityBackend) ImportChatSkill(chatID, dir string) (remote.ManagedSkill, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.imports = append(b.imports, chatID+"\x00"+dir)
	return remote.ManagedSkill{ID: "s2", Name: "review", Source: dir, Document: "---\nname: review\n---\n"}, nil
}

func (b *parityCapabilityBackend) ChatMCPAction(chatID, action, name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.mcpActions = append(b.mcpActions, chatID+"\x00"+action+"\x00"+name)
	return nil
}

func (b *parityCapabilityBackend) RestartChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.restarts = append(b.restarts, chatID)
	return nil
}

func (b *parityCapabilityBackend) saved() []remote.CapabilitySave {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]remote.CapabilitySave(nil), b.saves...)
}

func (b *parityCapabilityBackend) restarted() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.restarts...)
}

func (b *parityCapabilityBackend) imported() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.imports...)
}

func (b *parityCapabilityBackend) mcpCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.mcpActions...)
}

type parityRemoteFixture struct {
	t       *testing.T
	app     *App
	ui      *testUILoop
	backend *parityCapabilityBackend
	server  *remote.Server
	manager *remoteHostManager
	chatID  string
	hostID  string
	cancel  context.CancelFunc
	dials   *atomic.Int64
}

func newParityRemoteFixture(t *testing.T, hostAPI int) *parityRemoteFixture {
	t.Helper()
	settings := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", settings)
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	backend := newParityCapabilityBackend(hostSvc)
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
		HostAPI:     hostAPI,
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		reconcileEvery: time.Hour,
		dialTimeout:    250 * time.Millisecond,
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

	f := &parityRemoteFixture{
		t: t, app: a, ui: loop, backend: backend, server: srv, manager: mgr,
		chatID: chatID, hostID: hostSvc.DeviceID(), cancel: cancel, dials: new(atomic.Int64),
	}
	t.Cleanup(func() {
		loop.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f
}

func (f *parityRemoteFixture) waitOnline() *remoteChatLink {
	f.t.Helper()
	var online *remoteChatLink
	waitFor(f.t, "the parity link to come online", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		var hello bool
		f.ui.do(f.t, func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
				hello = l.HelloSeen()
			}
		})
		if l != nil && state == remoteChatOnline && hello {
			online = l
			return true
		}
		return false
	})
	return online
}

type capabilityState struct {
	config      capabilityConfig
	revision    string
	err         string
	loading     bool
	saving      bool
	remote      bool
	unsupported bool
	runtime     capabilityRuntime
}

func (f *parityRemoteFixture) capabilityState() capabilityState {
	var state capabilityState
	f.ui.do(f.t, func() {
		m := &f.app.capabilities
		state = capabilityState{
			config: m.config, revision: m.revision, err: m.err,
			loading: m.loading, saving: m.saving, remote: m.remote,
			unsupported: m.unsupported,
		}
		if c := f.app.chatByID(f.chatID); c != nil {
			state.runtime = *f.app.capabilityRuntimeFor(c)
		}
	})
	return state
}

func (f *parityRemoteFixture) loadCapabilities() {
	f.ui.do(f.t, func() {
		f.app.syncRemoteChatLink()
		loadCapabilitiesForChat(f.app, f.app.chatByID(f.chatID))
	})
}

func TestRemoteCapabilitiesReadAndWriteTheHost(t *testing.T) {
	f := newParityRemoteFixture(t, 0)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.loadCapabilities()

	waitFor(t, "the host's capability snapshot", 10*time.Second, func() bool {
		state := f.capabilityState()
		return !state.loading && state.revision == "rev-1"
	})
	state := f.capabilityState()
	if !state.remote || state.unsupported || state.err != "" {
		t.Fatalf("state = %+v", state)
	}
	if state.config.Skills[0].Name != "deploy" || state.config.MCP[0].Name != "search" ||
		state.config.MCP[0].Config.URL != "https://mcp.example" {
		t.Fatalf("config = %+v", state.config)
	}
	if !state.runtime.loaded || len(state.runtime.servers) != 1 || state.runtime.servers[0].Status != "connected" {
		t.Fatalf("runtime = %+v", state.runtime)
	}

	if runtime := f.app.capabilityRuntimeFor(f.app.chatByID(f.chatID)); runtime.config.Skills[0].Name != "deploy" {
		t.Fatalf("runtime skills = %+v", runtime.config.Skills)
	}

	f.ui.do(t, func() { f.app.toggleManagedSkill("s1") })
	waitFor(t, "one host capability save", 10*time.Second, func() bool {
		return len(f.backend.saved()) == 1
	})
	saves := f.backend.saved()
	if len(saves[0].Skills) != 1 || saves[0].Skills[0].Enabled || saves[0].Revision != "rev-1" {
		t.Fatalf("host save = %+v", saves[0])
	}
	waitFor(t, "the saved revision", 10*time.Second, func() bool {
		state := f.capabilityState()
		return !state.saving && state.revision == "rev-2" && len(state.config.Skills) == 1 && !state.config.Skills[0].Enabled
	})

	store := filepath.Join(filepath.Dir(settingsPath()), "capabilities")
	if entries, err := os.ReadDir(store); err == nil && len(entries) > 0 {
		t.Fatalf("client wrote %d local capability file(s) for a remote chat", len(entries))
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read local capability store: %v", err)
	}
}

func TestRemoteCapabilitiesMCPAndImportUseHost(t *testing.T) {
	f := newParityRemoteFixture(t, 0)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.loadCapabilities()
	waitFor(t, "the host's capability snapshot", 10*time.Second, func() bool {
		state := f.capabilityState()
		return !state.loading && state.revision == "rev-1"
	})

	f.ui.do(t, func() { f.app.requestMCP(f.app.chatByID(f.chatID), "reconnect", "search") })
	waitFor(t, "one host MCP action", 10*time.Second, func() bool {
		return len(f.backend.mcpCalls()) == 1
	})
	if calls := f.backend.mcpCalls(); calls[0] != f.chatID+"\x00reconnect\x00search" {
		t.Fatalf("host MCP calls = %v", calls)
	}

	f.ui.do(t, func() { f.app.browseRemoteSkill(f.app.chatByID(f.chatID), "/work/jijm/skills/deploy") })
	waitFor(t, "the host skill import and save", 10*time.Second, func() bool {
		return len(f.backend.imported()) == 1 && len(f.backend.saved()) == 1
	})
	if imports := f.backend.imported(); imports[0] != f.chatID+"\x00/work/jijm/skills/deploy" {
		t.Fatalf("host imports = %v", imports)
	}
	waitFor(t, "the imported skill in the panel", 10*time.Second, func() bool {
		state := f.capabilityState()
		if state.loading || state.saving {
			return false
		}
		for _, skill := range state.config.Skills {
			if skill.ID == "s2" {
				return true
			}
		}
		return false
	})
}

func TestRemoteChatRestartCrossesTheHost(t *testing.T) {
	f := newParityRemoteFixture(t, 0)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	f.ui.do(t, func() { f.app.forceRestartOrchestrator() })
	waitFor(t, "one host chat.restart", 10*time.Second, func() bool {
		return len(f.backend.restarted()) == 1
	})
	if restarts := f.backend.restarted(); restarts[0] != f.chatID {
		t.Fatalf("host restarts = %v", restarts)
	}
	f.ui.do(t, func() {
		if c := f.app.chatByID(f.chatID); c != nil && c.orch != nil {
			t.Fatalf("a remote chat started a local sidecar: %v", c.orch)
		}
	})
}

func TestRemoteCapabilitiesAndRestartDegradeOnOldHost(t *testing.T) {
	f := newParityRemoteFixture(t, host.HostCapabilitiesAPIVersion-1)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.loadCapabilities()

	waitFor(t, "the old host's upgrade message", 10*time.Second, func() bool {
		state := f.capabilityState()
		return !state.loading && state.unsupported
	})
	state := f.capabilityState()
	if state.err != remoteCapabilitiesUnsupported || state.remote != true {
		t.Fatalf("old host state = %+v", state)
	}
	if len(f.backend.saved()) != 0 {
		t.Fatal("an old host received a capability save")
	}

	f.ui.do(t, func() { f.app.forceRestartOrchestrator() })
	waitFor(t, "the restart upgrade notice", 10*time.Second, func() bool {
		f.ui.do(t, func() {})
		for _, notice := range f.app.notices {
			if strings.Contains(notice.text, remoteChatRestartUnsupported) {
				return true
			}
		}
		return false
	})
	if len(f.backend.restarted()) != 0 {
		t.Fatal("an old host was asked to restart its sidecar")
	}
}

func TestRemoteCapabilitiesOfflineSaysSo(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	loop := newTestUILoop(a)
	defer loop.stop()
	const chatID = "offline1"
	c := &chatState{meta: Chat{ID: chatID, Title: "remote", HostID: "host-1", Host: "host"}}
	a.chats = []*chatState{c}
	a.activeChatID = chatID
	a.runCtx = context.Background()
	loop.do(t, func() {
		loadCapabilitiesForChat(a, c)
		a.forceRestartOrchestrator()
	})
	state := a.capabilities
	if state.loading || state.err == "" || state.unsupported {
		t.Fatalf("offline capability state = %+v", state)
	}
	if state.revision != "" || len(state.config.Skills) != 0 || len(state.config.MCP) != 0 {
		t.Fatalf("offline capability read a local store: %+v", state.config)
	}
	notified := false
	for _, notice := range a.notices {
		if strings.Contains(notice.text, "无法重启远端编排器：host 未连接") && notice.isErr {
			notified = true
		}
	}
	if !notified {
		t.Fatalf("offline restart notices = %+v", a.notices)
	}
}
