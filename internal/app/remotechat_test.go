package app

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/remote"
)

type remoteChatTestFixture struct {
	t         *testing.T
	app       *App
	ui        *testUILoop
	manager   *remoteHostManager
	server    *remote.Server
	backend   *remoteHostTestBackend
	hostSvc   *localDocsService
	clientSvc *localDocsService
	chatID    string
	hostID    string
	cancel    context.CancelFunc

	dials *atomic.Int64
	mu    sync.Mutex
	gate  chan struct{}
	began chan struct{}

	configs []remote.ClientConfig
}

func newRemoteChatTestFixture(t *testing.T, addr string) *remoteChatTestFixture {
	t.Helper()
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, backend, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, addr)
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	f := &remoteChatTestFixture{dials: new(atomic.Int64)}
	dial := func(ctx context.Context, cfg core.ClientConfig) (core.PairedClient, error) {
		f.dials.Add(1)
		f.mu.Lock()
		f.configs = append(f.configs, cfg)
		gate, began := f.gate, f.began
		f.gate, f.began = nil, nil
		f.mu.Unlock()
		if began != nil {
			began <- struct{}{}
		}
		if gate != nil {
			<-gate
		}
		return remote.Dial(ctx, cfg)
	}
	mgr := newRemoteHostTestManager(t, clientSvc, nil, remoteHostManagerConfig{
		ReconcileEvery: time.Hour,
		DialTimeout:    250 * time.Millisecond,
		Dial:           dial,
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

	f.t, f.app, f.ui = t, a, loop
	f.manager, f.server, f.backend = mgr, srv, backend
	f.hostSvc, f.clientSvc = hostSvc, clientSvc
	f.chatID, f.hostID, f.cancel = chatID, hostSvc.DeviceID(), cancel
	t.Cleanup(func() {
		f.ui.do(t, func() { a.stopRemoteChatLinks() })
		cancel()
		mgr.stop()
		loop.stop()
	})
	return f
}

func (f *remoteChatTestFixture) link() *remoteChatLink {
	var l *remoteChatLink
	f.ui.do(f.t, func() { l = f.app.remoteChatLink() })
	return l
}

func (f *remoteChatTestFixture) dialCount() int64 {
	return f.dials.Load()
}

func (f *remoteChatTestFixture) holdNextDial() (began <-chan struct{}, release func()) {
	f.mu.Lock()
	gate := make(chan struct{})
	beganCh := make(chan struct{}, 1)
	f.gate, f.began = gate, beganCh
	f.mu.Unlock()
	return beganCh, func() { close(gate) }
}

func (f *remoteChatTestFixture) dialConfigs() []remote.ClientConfig {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]remote.ClientConfig(nil), f.configs...)
}

func TestRemoteChatLinkRequestTimeoutCoversHostReads(t *testing.T) {
	if remoteChatRequestTimeout <= githubLoadTimeout {
		t.Fatalf("remoteChatRequestTimeout = %v, want more than githubLoadTimeout = %v",
			remoteChatRequestTimeout, githubLoadTimeout)
	}
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	linkDialed := false
	for _, cfg := range f.dialConfigs() {
		if cfg.RequestTimeout == remoteChatRequestTimeout {
			linkDialed = true
		}
	}
	if !linkDialed {
		t.Fatalf("dial configs = %+v, want the live link's %v request timeout",
			f.dialConfigs(), remoteChatRequestTimeout)
	}

	record, ok := f.manager.registry.get(f.hostID)
	if !ok {
		t.Fatal("the paired host record disappeared")
	}
	workerCfg, err := remoteClientConfig(record, 0)
	if err != nil {
		t.Fatal(err)
	}
	if workerCfg.RequestTimeout != 0 {
		t.Fatalf("sync worker request timeout = %v, want the 10s default untouched",
			workerCfg.RequestTimeout)
	}
}

func (f *remoteChatTestFixture) addSecondHost(t *testing.T) (string, *remoteHostTestBackend) {
	t.Helper()
	svc := mustOpenLocalDocs(t, t.TempDir())
	device, err := remote.NewDevice("Mac client 2")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	backend := newRemoteHostTestBackend(svc)
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: f.hostSvc.WorkspaceID(),
		HostID:      svc.DeviceID(),
		HostKind:    "macos",
	}, backend, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("second host start: %v", err)
	}
	t.Cleanup(srv.Stop)
	uri := remoteHostURIParts(t, srv, certPEM, f.hostSvc.WorkspaceID(), svc.DeviceID(), device)
	record, err := f.manager.addHost(uri)
	if err != nil {
		t.Fatalf("pair the second host: %v", err)
	}
	return record.HostID, backend
}

func (f *remoteChatTestFixture) waitChatText(chatID, text string) {
	f.t.Helper()
	waitFor(f.t, "the live row "+text+" in "+chatID, 10*time.Second, func() bool {
		var found bool
		f.ui.do(f.t, func() {
			c := f.app.chatByID(chatID)
			if c == nil {
				return
			}
			for _, item := range c.items {
				if item.Text == text {
					found = true
					return
				}
			}
		})
		return found
	})
}

func (f *remoteChatTestFixture) activeItems() []ChatItem {
	var items []ChatItem
	f.ui.do(f.t, func() {
		if c := f.app.active(); c != nil {
			items = append([]ChatItem(nil), c.items...)
		}
	})
	return items
}

func (f *remoteChatTestFixture) items() []ChatItem {
	var items []ChatItem
	f.ui.do(f.t, func() {
		if c := f.app.chatByID(f.chatID); c != nil {
			items = append([]ChatItem(nil), c.items...)
		}
	})
	return items
}

func (f *remoteChatTestFixture) linkState(l *remoteChatLink) remoteChatState {
	var state remoteChatState
	f.ui.do(f.t, func() {
		if l != nil {
			state = l.State()
		}
	})
	return state
}

func (f *remoteChatTestFixture) waitOnline() *remoteChatLink {
	f.t.Helper()
	var online *remoteChatLink
	waitFor(f.t, "the remote chat link to come online", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		f.ui.do(f.t, func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
			}
		})
		if l != nil && state == remoteChatOnline {
			online = l
			return true
		}
		return false
	})
	return online
}

func (f *remoteChatTestFixture) waitPermission(permissionID int) ChatItem {
	f.t.Helper()
	var found ChatItem
	waitFor(f.t, "the live permission card", 10*time.Second, func() bool {
		for _, item := range f.items() {
			if item.Kind == ChatPermission && item.PermissionID == permissionID {
				found = item
				return true
			}
		}
		return false
	})
	return found
}

func (f *remoteChatTestFixture) waitText(text string) {
	f.t.Helper()
	f.waitChatText(f.chatID, text)
}

func (f *remoteChatTestFixture) permissionCard(permissionID int) (ChatItem, bool) {
	var found ChatItem
	var ok bool
	f.ui.do(f.t, func() {
		c := f.app.chatByID(f.chatID)
		if c == nil {
			return
		}
		for _, item := range c.items {
			if item.Kind == ChatPermission && item.PermissionID == permissionID {
				found, ok = item, true
				return
			}
		}
	})
	return found, ok
}

func TestRemoteChatLinkOpensLiveChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 3,
		Items: []remote.ChatItem{{
			ID: "1111111111111111", Kind: "permission", ToolName: "Bash",
			ToolDetail: "rm -rf build", PermissionID: 7,
			PermissionState: "pending", PermissionNote: "requests approval",
		}},
	})

	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	l := f.waitOnline()

	if l.ChatID() != f.chatID {
		t.Fatalf("link chat id = %q, want %q", l.ChatID(), f.chatID)
	}
	waitFor(t, "the host to open the active chat", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) > 0 && opens[0] == f.chatID
	})
	var version uint64
	waitFor(t, "the chat's first projection", 10*time.Second, func() bool {
		f.ui.do(t, func() { version = l.Snapshot().Version })
		return version == 3
	})

	card := f.waitPermission(7)
	if card.PermissionState != permissionPending {
		t.Fatalf("card state = %q, want pending", card.PermissionState)
	}
	if card.ToolName != "Bash" || card.ToolDetail != "rm -rf build" {
		t.Fatalf("card = %+v, want the snapshot's tool and input", card)
	}
	if card.DocID != "1111111111111111" {
		t.Fatalf("card doc id = %q, want the wire id", card.DocID)
	}
}

func TestRemoteChatLiveApprovalResolve(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{{
			ID: "2222222222222222", Kind: "permission", ToolName: "Bash",
			PermissionID: 9, PermissionState: "pending",
		}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.waitPermission(9)

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		for _, item := range c.items {
			if item.PermissionID == 9 {
				f.app.decidePermission(c, item, true)
				return
			}
		}
		t.Fatal("the approval card disappeared")
	})

	waitFor(t, "the host to receive approval.resolve", 10*time.Second, func() bool {
		return len(f.backend.approvalCalls()) == 1
	})
	call := f.backend.approvalCalls()[0]
	if call.ChatID != f.chatID || call.PermissionID != 9 || !call.Allow {
		t.Fatalf("approval.resolve = %+v, want chat %s permission 9 allow", call, f.chatID)
	}
	if card, ok := f.permissionCard(9); !ok || card.PermissionState != permissionAllowed {
		t.Fatalf("card after allow = %+v, want the optimistic allowed state", card)
	}
}

func TestRemoteChatLiveApprovalFailureKeepsCardPending(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{{
			ID: "3333333333333333", Kind: "permission", ToolName: "Bash",
			PermissionID: 10, PermissionState: "pending",
		}},
	})
	f.backend.setApprovalError(errors.New("host refused the decision"))
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.waitPermission(10)

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		for _, item := range c.items {
			if item.PermissionID == 10 {
				f.app.decidePermission(c, item, false)
				return
			}
		}
		t.Fatal("the approval card disappeared")
	})

	waitFor(t, "the failure notice", 10*time.Second, func() bool {
		for _, item := range f.items() {
			if item.Kind == ChatNotice && strings.Contains(item.Text, "发送权限决定失败") {
				return true
			}
		}
		return false
	})
	if card, ok := f.permissionCard(10); !ok || card.PermissionState != permissionPending {
		t.Fatalf("card after failure = %+v, want pending so the person can retry", card)
	}
}

func TestRemoteChatLiveQuestionAnswer(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{{
			ID: "4444444444444444", Kind: "permission", ToolName: "AskUserQuestion",
			PermissionID: 11, PermissionState: "pending",
			Questions: []remote.ChatQuestion{{
				Header: "Color", Question: "Which color?",
				Options: []remote.ChatQuestionOption{{Label: "red"}, {Label: "blue"}},
			}},
		}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.waitPermission(11)

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		for i := range c.items {
			if c.items[i].PermissionID != 11 {
				continue
			}
			c.items[i].QuestionDraft.Other[0] = "blue"
			f.app.submitQuestionAnswer(c, c.items[i])
			return
		}
		t.Fatal("the question card disappeared")
	})

	waitFor(t, "the host to receive chat.answer_question", 10*time.Second, func() bool {
		return len(f.backend.questionCalls()) == 1
	})
	call := f.backend.questionCalls()[0]
	if call.ChatID != f.chatID || call.PermissionID != 11 {
		t.Fatalf("chat.answer_question = %+v, want chat %s permission 11", call, f.chatID)
	}
	if got := call.Answers["Which color?"]; got != "blue" {
		t.Fatalf("answers = %v, want the draft answer", call.Answers)
	}
}

func TestRemoteChatLiveInterrupt(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const runID = "0123456789abcdef"
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{
			{ID: "5555555555555555", Kind: "user", Text: "run it", ExecState: "running"},
			{ID: "run:" + runID, Kind: "run", RunID: runID, Text: "worker"},
		},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "the live run card", 10*time.Second, func() bool {
		for _, item := range f.items() {
			if item.Kind == ChatRun && item.RunID == runID {
				return true
			}
		}
		return false
	})

	f.ui.do(t, func() { f.app.stopActiveChatTurn() })

	waitFor(t, "the host to receive chat.interrupt", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
	if got := f.backend.chatInterruptCalls()[0]; got != f.chatID {
		t.Fatalf("chat.interrupt = %q, want %q", got, f.chatID)
	}
	if calls := f.backend.interruptCalls(); len(calls) != 0 {
		t.Fatalf("stopping a remote chat interrupted a worker run: %v", calls)
	}
}

func TestRemoteChatComposerStopReady(t *testing.T) {
	a, c, l := remoteStatusFixture(t)
	l.state = remoteChatOffline
	if ready, tip := a.composerStopReady(c); ready || !strings.Contains(tip, "Host not connected") {
		t.Fatalf("offline remote stop reported %v %q", ready, tip)
	}
	l.state = remoteChatOnline
	if ready, tip := a.composerStopReady(c); ready || !strings.Contains(tip, "Waiting for host sync") {
		t.Fatalf("an unprojected remote stop reported %v %q", ready, tip)
	}
	pushRemoteExec(t, l, 1, "running")
	if ready, tip := a.composerStopReady(c); !ready || !strings.Contains(tip, "Interrupt the task") {
		t.Fatalf("a projected remote stop reported %v %q", ready, tip)
	}
	l.state = remoteChatOffline
	if ready, _ := a.composerStopReady(c); ready {
		t.Fatal("an offline link offered to interrupt the host")
	}
}

func TestRemoteChatComposerDrawsStop(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{{
			ID: "5555555555555555", Kind: "user", Text: "run it", ExecState: "running",
		}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "the host to report a running row", 10*time.Second, func() bool {
		var working bool
		f.ui.do(t, func() { working = f.app.remoteChatWorking(f.app.chatByID(f.chatID)) })
		return working
	})

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if _, ok := tt.Find("stop"); !ok {
		t.Fatalf("a running remote chat has no stop control: %q", tt.Texts())
	}
	var ready bool
	f.ui.do(t, func() { ready, _ = f.app.composerStopReady(f.app.chatByID(f.chatID)) })
	if !ready {
		t.Fatal("the drawn remote stop control is disabled")
	}
	if err := tt.Click("stop"); err != nil {
		t.Fatalf("clicking the remote stop control: %v", err)
	}
	waitFor(t, "the host to receive chat.interrupt", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
	if got := f.backend.chatInterruptCalls()[0]; got != f.chatID {
		t.Fatalf("chat.interrupt = %q, want %q", got, f.chatID)
	}

	_, _, localTT := composerFixture(t)
	localTT.Frame()
	if _, ok := localTT.Find("stop"); ok {
		t.Fatalf("a local chat with no sidecar drew a stop control: %q", localTT.Texts())
	}
}

func TestRemoteChatLocalChatNeverOpensLink(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.meta.HostID = f.clientSvc.DeviceID()
		c.meta.Host = ""
		f.app.syncRemoteChatLink()
	})
	if l := f.link(); l != nil {
		t.Fatalf("a local chat opened a live link: %+v", l)
	}
	var hostLink *remoteChatLink
	f.ui.do(t, func() { hostLink = f.app.remoteChatLinkForHost(f.hostID) })
	if hostLink == nil {
		t.Fatal("the paired host lost its idle connection when the active chat became local")
	}
	waitFor(t, "the idle host link online", 10*time.Second, func() bool {
		var state remoteChatState
		f.ui.do(t, func() { state = hostLink.State() })
		return state == remoteChatOnline
	})
	if got := hostLink.ChatID(); got != "" {
		t.Fatalf("the idle host link watches %q, want no chat", got)
	}
	time.Sleep(150 * time.Millisecond)
	if opens := f.backend.chatOpens(); len(opens) != 0 {
		t.Fatalf("the host saw chat.open for a local chat: %v", opens)
	}
}

func TestRemoteChatLiveReconnectsAfterHostRestart(t *testing.T) {
	addr := reserveUDPAddr(t)
	f := newRemoteChatTestFixture(t, addr)
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "6666666666666666", Kind: "assistant", Text: "first"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.waitText("first")

	f.server.Stop()
	waitFor(t, "the link to read offline", 10*time.Second, func() bool {
		var l *remoteChatLink
		var state remoteChatState
		f.ui.do(t, func() {
			l = f.app.remoteChatLink()
			if l != nil {
				state = l.State()
			}
		})
		return l == nil || state == remoteChatOffline
	})
	var online, blocked bool
	f.ui.do(t, func() {
		_, online, blocked = f.app.inspectorHostUnavailableForActive(inspectorGit)
	})
	if !blocked || online {
		t.Fatalf("inspector online=%v blocked=%v, want the unavailable state while offline", online, blocked)
	}

	found := false
	for _, item := range f.items() {
		if item.Text == "first" {
			found = true
		}
	}
	if !found {
		t.Fatal("the last live rows disappeared while offline")
	}

	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 2,
		Items: []remote.ChatItem{
			{ID: "6666666666666666", Kind: "assistant", Text: "first"},
			{ID: "7777777777777777", Kind: "assistant", Text: "back online"},
		},
	})

	restartDeadline := time.Now().Add(3 * time.Second)
	for {
		err := f.server.Start()
		if err == nil {
			break
		}
		if time.Now().After(restartDeadline) {
			t.Fatalf("restart host: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	f.waitOnline()
	f.waitText("back online")
	waitFor(t, "the second chat.open after reconnecting", 10*time.Second, func() bool {
		return len(f.backend.chatOpens()) >= 2
	})
	f.ui.do(t, func() {
		_, online, blocked = f.app.inspectorHostUnavailableForActive(inspectorGit)
	})
	if blocked || !online {
		t.Fatalf("inspector online=%v blocked=%v, want the reconnected link to admit the Git tab", online, blocked)
	}
}

func TestRemoteChatReconnectReopensWatchAndResetsProjection(t *testing.T) {
	addr := reserveUDPAddr(t)
	f := newRemoteChatTestFixture(t, addr)
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "first"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	f.waitText("first")

	f.server.Stop()
	waitFor(t, "the link to read offline", 10*time.Second, func() bool {
		var state remoteChatState
		f.ui.do(t, func() { state = link.State() })
		return state == remoteChatOffline
	})

	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 2,
		Items:   []remote.ChatItem{{ID: "7777777777777777", Kind: "assistant", Text: "back online"}},
	})
	release := f.backend.holdChat()
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(release) }
	defer unblock()
	restartDeadline := time.Now().Add(3 * time.Second)
	for {
		err := f.server.Start()
		if err == nil {
			break
		}
		if time.Now().After(restartDeadline) {
			t.Fatalf("restart host: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	f.waitOnline()
	var version uint64
	var projected bool
	f.ui.do(t, func() {
		version, projected = link.Snapshot().Version, link.projected()
	})
	if version != 0 || projected {
		t.Fatalf("the reconnected link kept projection version %d, want a clean slate", version)
	}
	unblock()
	f.waitText("back online")
	waitFor(t, "chat.open on the reconnected connection", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) >= 2 && opens[1] == f.chatID
	})
}

func TestRemoteChatSwitchReusesHostConnection(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const otherID = "abcdef22"
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "first chat"}},
	})
	f.backend.setChatSnapshotFor(otherID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "9999999999999999", Kind: "assistant", Text: "second chat"}},
	})
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: otherID, Title: "other", HostID: f.hostID, Host: "host",
		}})
		f.app.syncRemoteChatLink()
	})
	link := f.waitOnline()
	f.waitText("first chat")
	waitFor(t, "the host sync session", 10*time.Second, func() bool {
		return f.manager.stateFor(f.hostID).Connected
	})
	dials := f.dialCount()
	client := link.storedClient()

	f.ui.do(t, func() { f.app.selectChat(otherID) })
	waitFor(t, "chat.open for the second chat", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) == 2 && opens[1] == otherID
	})
	var state remoteChatState
	var sameLink, sameClient bool
	f.ui.do(t, func() {
		sameLink = f.app.remoteChatLink() == link
		sameClient = link.storedClient() == client
		state = link.State()
	})
	if !sameLink || !sameClient {
		t.Fatalf("switching replaced the link (sameLink=%v) or its connection (sameClient=%v)",
			sameLink, sameClient)
	}
	if state != remoteChatOnline {
		t.Fatalf("link state after switching = %q, want online", state)
	}
	f.waitChatText(otherID, "second chat")
	for _, item := range f.activeItems() {
		if item.Text == "first chat" {
			t.Fatal("the previous chat's projection leaked into the new chat")
		}
	}

	f.ui.do(t, func() { f.app.selectChat(f.chatID) })
	waitFor(t, "chat.open for the first chat again", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) == 3 && opens[2] == f.chatID
	})
	f.ui.do(t, func() { state = link.State() })
	if state != remoteChatOnline {
		t.Fatalf("link state after switching back = %q, want online", state)
	}
	f.waitText("first chat")
	if got := f.dialCount(); got != dials {
		t.Fatalf("chat switches dialed %d more times, want none", got-dials)
	}
}

func TestRemoteChatProjectionBelongsToItsWatch(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 2,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "kept"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	f.waitText("kept")

	f.ui.do(t, func() {
		link.watch("abcdef77")
		if link.projected() {
			t.Fatal("the previous chat's projection still reads as current")
		}
		link.watch(f.chatID)
		if !link.projected() {
			t.Fatal("an away-and-back switch dropped a still-live projection")
		}
	})
}

func TestRemoteChatSwitchWhileDialingWaitsForOpen(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const otherID = "abcdef23"
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "first chat"}},
	})
	f.backend.setChatSnapshotFor(otherID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "9999999999999999", Kind: "assistant", Text: "second chat"}},
	})
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: otherID, Title: "other", HostID: f.hostID, Host: "host",
		}})
	})

	waitFor(t, "the host sync session", 10*time.Second, func() bool {
		return f.manager.stateFor(f.hostID).Connected
	})
	before := f.dialCount()
	began, release := f.holdNextDial()

	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	select {
	case <-began:
	case <-time.After(10 * time.Second):
		t.Fatal("the link never started its dial")
	}
	f.ui.do(t, func() { f.app.selectChat(otherID) })
	if got := f.dialCount(); got != before+1 {
		t.Fatalf("the switch while dialing started %d dials, want one", got-before)
	}
	release()

	f.waitOnline()
	f.waitChatText(otherID, "second chat")
	if opens := f.backend.chatOpens(); len(opens) != 1 || opens[0] != otherID {
		t.Fatalf("chat.open calls = %v, want only the newest chat", opens)
	}
	if got := f.dialCount(); got != before+1 {
		t.Fatalf("dial count = %d, want one for the whole switch", got-before)
	}
}

func TestRemoteChatSwitchBetweenHostsKeepsBothLinks(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	hostB, backendB := f.addSecondHost(t)
	const chatB = "abcdef33"
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "host one"}},
	})
	backendB.setChatSnapshotFor(chatB, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "9999999999999999", Kind: "assistant", Text: "host two"}},
	})
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: chatB, Title: "second", HostID: hostB, Host: "studio-b",
		}})
		f.app.syncRemoteChatLink()
	})
	linkA := f.waitOnline()
	f.waitText("host one")

	f.ui.do(t, func() { f.app.selectChat(chatB) })
	var linkB *remoteChatLink
	waitFor(t, "the second host's link online", 10*time.Second, func() bool {
		var state remoteChatState
		f.ui.do(t, func() {
			linkB = f.app.remoteChatLinkForHost(hostB)
			if linkB != nil {
				state = linkB.State()
			}
		})
		return linkB != nil && state == remoteChatOnline
	})
	f.waitChatText(chatB, "host two")
	var aState remoteChatState
	var aChat string
	f.ui.do(t, func() {
		aState, aChat = linkA.State(), linkA.ChatID()
	})
	if aState != remoteChatOnline {
		t.Fatalf("the first host's link state = %q, want online while its chat is backgrounded", aState)
	}
	if aChat != "" {
		t.Fatalf("the first host's link still watches %q", aChat)
	}
	if opens := f.backend.chatOpens(); len(opens) != 1 || opens[0] != f.chatID {
		t.Fatalf("first host chat.open calls = %v, want only its own chat", opens)
	}
	if opens := backendB.chatOpens(); len(opens) != 1 || opens[0] != chatB {
		t.Fatalf("second host chat.open calls = %v, want only its own chat", opens)
	}
	clientA, clientB := linkA.storedClient(), linkB.storedClient()

	f.ui.do(t, func() { f.app.selectChat(f.chatID) })
	waitFor(t, "chat.open for the first host again", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) == 2 && opens[1] == f.chatID
	})
	f.waitText("host one")
	var bState remoteChatState
	var bChat string
	f.ui.do(t, func() {
		aState = linkA.State()
		bState, bChat = linkB.State(), linkB.ChatID()
	})
	if aState != remoteChatOnline || bState != remoteChatOnline {
		t.Fatalf("link states = %q/%q, want both online", aState, bState)
	}
	if bChat != "" {
		t.Fatalf("the second host's link still watches %q", bChat)
	}
	if gets := []bool{linkA.storedClient() == clientA, linkB.storedClient() == clientB}; !gets[0] || !gets[1] {
		t.Fatalf("a host switch redialed a kept link (first=%v second=%v)", gets[0], gets[1])
	}
	if opens := backendB.chatOpens(); len(opens) != 1 || opens[0] != chatB {
		t.Fatalf("second host chat.open calls after switching back = %v, want unchanged", opens)
	}
}

func TestRemoteChatSwitchToLocalKeepsHostConnected(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const localID = "abcdef99"
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{ID: localID, Title: "local"}})
	})
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "remote"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()
	f.waitText("remote")
	client := link.storedClient()

	f.ui.do(t, func() { f.app.selectChat(localID) })
	if l := f.link(); l != nil {
		t.Fatalf("switching to a local chat kept the chat linked to %+v", l)
	}
	var state remoteChatState
	var chatID string
	f.ui.do(t, func() { state, chatID = link.State(), link.ChatID() })
	if state != remoteChatOnline {
		t.Fatalf("the host link state = %q, want online while no chat is active", state)
	}
	if chatID != "" {
		t.Fatalf("the host link still watches %q", chatID)
	}
	time.Sleep(100 * time.Millisecond)
	if opens := f.backend.chatOpens(); len(opens) != 1 {
		t.Fatalf("chat.open calls after leaving = %v, want only the first", opens)
	}

	f.ui.do(t, func() { f.app.selectChat(f.chatID) })
	f.waitOnline()
	waitFor(t, "the reopened chat", 10*time.Second, func() bool {
		opens := f.backend.chatOpens()
		return len(opens) == 2 && opens[1] == f.chatID
	})
	f.ui.do(t, func() { state = link.State() })
	if state != remoteChatOnline {
		t.Fatalf("link state on return = %q, want online", state)
	}
	if link.storedClient() != client {
		t.Fatal("returning to the remote chat dialed a new connection")
	}
}

func TestRemoteChatHostRemovalClosesLink(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()

	if err := f.app.RemoveRemoteHost(f.hostID); err != nil {
		t.Fatalf("RemoveRemoteHost: %v", err)
	}
	waitFor(t, "the removed host's link to close", 10*time.Second, func() bool {
		var kept *remoteChatLink
		var state remoteChatState
		f.ui.do(t, func() {
			kept = f.app.remoteChatLinkForHost(f.hostID)
			state = link.State()
		})
		return kept == nil && state == remoteChatOffline
	})
	if l := f.link(); l != nil {
		t.Fatalf("the removed host's chat still has a link: %+v", l)
	}
}

func TestRemoteChatStopClosesAllLinks(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	hostB, backendB := f.addSecondHost(t)
	const chatB = "abcdef44"
	backendB.setChatSnapshot(remote.ChatSnapshot{})
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: chatB, Title: "second", HostID: hostB, Host: "studio-b",
		}})
		f.app.syncRemoteChatLink()
	})
	linkA := f.waitOnline()
	f.ui.do(t, func() { f.app.selectChat(chatB) })
	var linkB *remoteChatLink
	waitFor(t, "the second host's link online", 10*time.Second, func() bool {
		var state remoteChatState
		f.ui.do(t, func() {
			linkB = f.app.remoteChatLinkForHost(hostB)
			if linkB != nil {
				state = linkB.State()
			}
		})
		return linkB != nil && state == remoteChatOnline
	})

	f.ui.do(t, func() { f.app.stopRemoteChatLinks() })
	var remaining int
	var stateA, stateB remoteChatState
	f.ui.do(t, func() {
		remaining = len(f.app.remoteChats)
		stateA, stateB = linkA.State(), linkB.State()
	})
	if remaining != 0 {
		t.Fatalf("%d links survived the app stop", remaining)
	}
	if stateA != remoteChatOffline || stateB != remoteChatOffline {
		t.Fatalf("link states after stop = %q/%q, want both offline", stateA, stateB)
	}
}

func TestRemoteChatStaleWatchEventNeverTouchesTheActiveProjection(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	const otherID = "abcdef24"
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "8888888888888888", Kind: "assistant", Text: "first"}},
	})
	f.backend.setChatSnapshotFor(otherID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "9999999999999999", Kind: "assistant", Text: "second"}},
	})
	f.ui.do(t, func() {
		f.app.chats = append(f.app.chats, &chatState{meta: Chat{
			ID: otherID, Title: "other", HostID: f.hostID, Host: "host",
		}})
		f.app.syncRemoteChatLink()
	})
	link := f.waitOnline()
	f.waitText("first")
	f.ui.do(t, func() { f.app.selectChat(otherID) })
	f.waitChatText(otherID, "second")

	f.ui.do(t, func() {
		link.handleEvent(link.gen, remote.Event{
			Name: "chat", Data: chatEventData(t, f.chatID, 9, "stale first chat"),
		})
	})
	for _, item := range f.activeItems() {
		if item.Text == "stale first chat" {
			t.Fatal("a stale event from the previous watch reached the active projection")
		}
	}
	if items := f.items(); len(items) == 0 || items[0].Text != "first" {
		t.Fatalf("the background chat's projection = %+v, want its own rows untouched", items)
	}
}

func TestRemoteChatIgnoresOtherChatsAndStaleEvents(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	link := f.waitOnline()

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.items = []ChatItem{
			{ID: docRowPrefix + "aaaaaaaaaaaaaaaa", DocID: "aaaaaaaaaaaaaaaa", Kind: ChatUser, Text: "one"},
			{ID: docRowPrefix + "bbbbbbbbbbbbbbbb", DocID: "bbbbbbbbbbbbbbbb", Kind: ChatAssistant, Text: "old"},
		}
		c.touchItems()
		f.app.mirrorActive(c)
	})

	f.ui.do(t, func() {
		link.applyChatData("differentchat", 9, []remote.ChatItem{
			{ID: "cccccccccccccccc", Kind: "assistant", Text: "wrong chat"},
		}, false)
	})
	for _, item := range f.items() {
		if item.Text == "wrong chat" {
			t.Fatal("an event for another chat id reached the projection")
		}
	}

	f.ui.do(t, func() {
		link.applyChatData(f.chatID, 5, []remote.ChatItem{
			{ID: "bbbbbbbbbbbbbbbb", Kind: "assistant", Text: "new"},
			{ID: "dddddddddddddddd", Kind: "assistant", Text: "added"},
		}, false)
	})
	items := f.items()
	if len(items) != 3 || items[0].Text != "one" || items[1].Text != "new" || items[2].Text != "added" {
		t.Fatalf("projection = %+v, want the document order with the live update in place", items)
	}
	if items[1].DocID != "bbbbbbbbbbbbbbbb" || items[1].ID != docRowPrefix+"bbbbbbbbbbbbbbbb" {
		t.Fatalf("updated row = %+v, want canonical doc row identity preserved on live update", items[1])
	}
	if items[2].DocID != "dddddddddddddddd" || items[2].ID != remoteRowPrefix+"dddddddddddddddd" {
		t.Fatalf("added row = %+v, want remote projection row for newly added item", items[2])
	}

	f.ui.do(t, func() {
		link.applyChatData(f.chatID, 4, []remote.ChatItem{
			{ID: "bbbbbbbbbbbbbbbb", Kind: "assistant", Text: "stale"},
		}, false)
	})
	if got := f.items()[1].Text; got != "new" {
		t.Fatalf("row text after a stale event = %q, want the newer text", got)
	}

	f.ui.do(t, func() {
		link.applyChatData(f.chatID, 6, []remote.ChatItem{
			{ID: "bbbbbbbbbbbbbbbb", Kind: "assistant", Text: "newest"},
		}, true)
	})
	if len(f.items()) != 3 {
		t.Fatalf("truncated event dropped rows: %+v", f.items())
	}

	f.ui.do(t, func() {
		link.applyChatData(f.chatID, 7, []remote.ChatItem{
			{ID: "bbbbbbbbbbbbbbbb", Kind: "assistant", Text: "newest"},
		}, false)
	})
	final := f.items()
	if len(final) != 2 || final[1].Text != "newest" {
		t.Fatalf("projection after the full event = %+v, want the vanished live row dropped", final)
	}
}

func TestRemoteChatPermissionModeReachesTheHostLiveLink(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.mu.Lock()
	f.backend.chatSettings.Mode = "auto"
	f.backend.mu.Unlock()

	var mode string
	var pending bool
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.setChatPermissionMode(c, "bypassPermissions")
		mode, pending = c.meta.Mode, c.modePending
	})
	if mode != "bypassPermissions" || !pending {
		t.Fatalf("mode=%q pending=%v, want bypassPermissions and a pending write", mode, pending)
	}
	waitFor(t, "chat.set_permission at the host", 10*time.Second, func() bool {
		return len(f.backend.permissionCalls()) == 1
	})
	if got := f.backend.permissionCalls()[0]; got != "bypassPermissions" {
		t.Fatalf("chat.set_permission = %q, want bypassPermissions", got)
	}
	waitFor(t, "the pending marker to clear", 10*time.Second, func() bool {
		var pendingNow bool
		f.ui.do(t, func() { pendingNow = f.app.chatByID(f.chatID).modePending })
		return !pendingNow
	})
}

func TestRemoteChatPermissionSwitchCreatesTheUnknownChat(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setUnknownChat(f.chatID, true)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	f.ui.do(t, func() {
		f.app.setChatPermissionMode(f.app.chatByID(f.chatID), "bypassPermissions")
	})

	waitFor(t, "the host to create the chat", 10*time.Second, func() bool {
		created := f.backend.createdChatCalls()
		return len(created) == 1 && created[0].ChatID == f.chatID
	})
	waitFor(t, "the retried permission choice", 10*time.Second, func() bool {
		calls := f.backend.permissionCalls()
		return len(calls) == 1 && calls[0] == "bypassPermissions"
	})
	waitFor(t, "the pending marker to clear", 10*time.Second, func() bool {
		var pendingNow bool
		f.ui.do(t, func() { pendingNow = f.app.chatByID(f.chatID).modePending })
		return !pendingNow
	})
}

func TestRemoteChatUnknownChatKeepsHostOnline(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setUnknownChat(f.chatID, true)
	f.backend.setChatSnapshotFor(f.chatID, remote.ChatSnapshot{
		Version: 1,
		Items:   []remote.ChatItem{{ID: "aaaa1111bbbb2222", Kind: "assistant", Text: "appeared on host"}},
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	waitFor(t, "the initial chat.open attempt", 10*time.Second, func() bool {
		return len(f.backend.chatOpens()) >= 1
	})
	link := f.waitOnline()
	dialsBefore := f.dialCount()
	var lastErr string
	var projected bool
	f.ui.do(t, func() {
		lastErr = link.LastError()
		projected = link.projected()
	})
	if lastErr != "" {
		t.Fatalf("LastError() = %q, want empty", lastErr)
	}
	if projected {
		t.Fatal("projected() = true after unknown_chat, want false")
	}

	f.backend.setUnknownChat(f.chatID, false)
	f.backend.setSnapshot(remote.Snapshot{
		Chats: []remote.ChatSummary{{ID: f.chatID}},
	})
	f.server.Publish()
	f.waitText("appeared on host")
	if got := f.dialCount(); got != dialsBefore {
		t.Fatalf("dialCount = %d, want %d (no redial)", got, dialsBefore)
	}
}

func reserveUDPAddr(t *testing.T) string {
	t.Helper()
	for port := 20000; port < 24000; port++ {
		pc, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		addr := pc.LocalAddr().String()
		_ = pc.Close()
		return addr
	}
	t.Fatal("no free loopback udp port below the ephemeral range")
	return ""
}
