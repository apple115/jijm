package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"jijm/internal/claude"
)

// remoteHostTestID is a paired host id that is not this device's id.
const remoteHostTestID = "aaaaaaaaaaaaaaaa"

// writeTestProjects installs one project list in the workspace document.
func writeTestProjects(t *testing.T, svc *localDocsService, projects []Project) {
	t.Helper()
	_, err := svc.DocSet(context.Background(), ProjectsDoc,
		projectsDoc{Projects: projects}, localProjectsVersion(t, svc))
	if err != nil {
		t.Fatalf("DocSet(%s): %v", ProjectsDoc, err)
	}
}

// writeTestHost adds one host row to the workspace document so a chat
// projection can resolve its display name.
func writeTestHost(t *testing.T, svc *localDocsService, hostID, name string) {
	t.Helper()
	err := svc.AppendWorkspaceOp("host.upsert", localHostUpsert{
		ID: hostID, Name: name, Kind: "linux",
	})
	if err != nil {
		t.Fatalf("host.upsert %s: %v", hostID, err)
	}
}

// workspaceChatOpFor returns the last chat.upsert op naming id.
func workspaceChatOpFor(t *testing.T, dir, id string) (localChatUpsert, bool) {
	t.Helper()
	ops := readWorkspaceOpsFile(t, dir)
	var found localChatUpsert
	ok := false
	for _, op := range ops {
		if op.Type != "chat.upsert" {
			continue
		}
		var payload localChatUpsert
		if err := json.Unmarshal(op.Payload, &payload); err != nil {
			t.Fatalf("decode chat.upsert: %v", err)
		}
		if payload.ID == id {
			found, ok = payload, true
		}
	}
	return found, ok
}

func TestChatProjectionCarriesHostID(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestHost(t, svc, remoteHostTestID, "VPS")
	writeLocalChats(t, svc, []Chat{
		{ID: "abcdef12", Title: "remote", HostID: remoteHostTestID},
		{ID: "abcdef13", Title: "local"},
	})

	chats := svc.ChatList()
	if len(chats) != 2 {
		t.Fatalf("chats = %+v", chats)
	}
	byID := make(map[string]Chat, len(chats))
	for _, chat := range chats {
		byID[chat.ID] = chat
	}
	remote := byID["abcdef12"]
	if remote.HostID != remoteHostTestID {
		t.Fatalf("remote HostID = %q, want %q", remote.HostID, remoteHostTestID)
	}
	if remote.Host != "VPS" {
		t.Fatalf("remote Host = %q, want VPS", remote.Host)
	}
	local := byID["abcdef13"]
	if local.HostID != svc.DeviceID() {
		t.Fatalf("local HostID = %q, want the device id %q", local.HostID, svc.DeviceID())
	}
	if local.Host != "" {
		t.Fatalf("local Host = %q, want empty (the local host is the default)", local.Host)
	}

	meta, ok := svc.ChatMeta("abcdef12")
	if !ok || meta.HostID != remoteHostTestID || meta.Host != "VPS" {
		t.Fatalf("ChatMeta = %+v, ok %v", meta, ok)
	}
}

func TestNewChatBindsSelectedRemoteHost(t *testing.T) {
	t.Run("no project", func(t *testing.T) {
		dir := t.TempDir()
		svc := mustOpenLocalDocs(t, dir)
		a := New("")
		a.localDocs = svc
		a.runCtx = context.Background()
		a.chatsLoaded = false

		a.newChatWithHost("", remoteHostTestID)
		c := a.active()
		if c == nil {
			t.Fatal("new chat was not selected")
		}
		if c.meta.HostID != remoteHostTestID {
			t.Fatalf("chat HostID = %q, want %q", c.meta.HostID, remoteHostTestID)
		}
		if a.lastNewChatHostID != remoteHostTestID {
			t.Fatalf("remembered host = %q, want %q", a.lastNewChatHostID, remoteHostTestID)
		}
		flushLocalDocs(t, svc)
		op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
		if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
			t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
		}
	})

	t.Run("picker choice", func(t *testing.T) {
		dir := t.TempDir()
		svc := mustOpenLocalDocs(t, dir)
		a := New("")
		a.localDocs = svc
		a.runCtx = context.Background()
		a.chatsLoaded = false
		a.newChatHostPicker = true

		a.chooseNewChatHost(remoteHostTestID)
		if a.newChatHostPicker {
			t.Fatal("the picker stayed open after a choice")
		}
		c := a.active()
		if c == nil || c.meta.HostID != remoteHostTestID {
			t.Fatalf("chosen chat = %+v", c)
		}
		flushLocalDocs(t, svc)
		op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
		if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
			t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
		}
	})

	t.Run("project inherits its host", func(t *testing.T) {
		dir := t.TempDir()
		svc := mustOpenLocalDocs(t, dir)
		writeTestProjects(t, svc, []Project{{
			ID: "12345678", Name: "proj", Machine: "VPS", Path: "/srv/proj",
		}})
		// A named Machine is where the path lives; the project's jijm host
		// is still this device, so its chats belong here.
		wantHost := svc.DeviceID()
		a := New("")
		a.localDocs = svc
		// This subtest binds a chat to the local host, so a run context would
		// spawn a sidecar startup goroutine the binding assertions do not
		// need — and that goroutine would still be reading the startSidecar
		// seam when the next test swaps it (race detector: write at the seam
		// vs. read in startChatOrchestrator).
		a.chatsLoaded = false

		a.newChatWithHost("12345678", remoteHostTestID)
		c := a.active()
		if c == nil {
			t.Fatal("new chat was not selected")
		}
		if c.meta.HostID != wantHost {
			t.Fatalf("chat HostID = %q, want the project host %q", c.meta.HostID, wantHost)
		}
		flushLocalDocs(t, svc)
		op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
		if !ok || op.HostID == nil || *op.HostID != wantHost {
			t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, wantHost)
		}
	})
}

func TestNewChatWithSelectedProjectBindsProjectHostWithoutPicker(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestProjects(t, svc, []Project{{
		ID: "12345678", Name: "proj", Machine: "VPS", Path: "/srv/proj",
	}})
	if _, err := svc.RebindProjectHost("12345678", remoteHostTestID); err != nil {
		t.Fatalf("RebindProjectHost: %v", err)
	}
	a := New("")
	a.localDocs = svc
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "VPS"))
	a.selectedProjectID = "12345678"
	a.chatsLoaded = false

	a.newChat()

	if a.newChatHostPicker {
		t.Fatal("a project chat opened the host picker")
	}
	c := a.active()
	if c == nil {
		t.Fatal("new chat was not selected")
	}
	if c.meta.ProjectID != "12345678" {
		t.Fatalf("chat ProjectID = %q, want 12345678", c.meta.ProjectID)
	}
	if c.meta.HostID != remoteHostTestID {
		t.Fatalf("chat HostID = %q, want the project host %q", c.meta.HostID, remoteHostTestID)
	}
	if a.lastNewChatHostID != "" {
		t.Fatalf("remembered host = %q, want it unchanged for a project chat", a.lastNewChatHostID)
	}
	flushLocalDocs(t, svc)
	op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
	if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
		t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
	}
}

// TestChatDocWriteWritesHostBindingFirst covers a chat that reached the list
// through an implicit path: the workspace row, host binding included, must
// exist before its first chat document item, or a sync session can route
// the document before the binding it routes by.
func TestChatDocWriteWritesHostBindingFirst(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	// An unfinished document read: saveChats only marks the list dirty, so
	// the item write is the first thing that can persist this chat.
	a.chatsLoaded = false
	c := a.freshChatState("chat 1", "")
	c.meta.HostID = remoteHostTestID
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.sendRemoteTurn(c, "hello", nil)
	flushLocalDocs(t, svc)

	op, ok := workspaceChatOpFor(t, dir, c.meta.ID)
	if !ok || op.HostID == nil || *op.HostID != remoteHostTestID {
		t.Fatalf("chat.upsert = %+v, found %v; want host %q", op, ok, remoteHostTestID)
	}
	items, err := svc.LoadChatItems(c.meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems(%s): %v", c.meta.ID, err)
	}
	if len(items) == 0 {
		t.Fatal("the user item was not written to the chat document")
	}
}

// TestAsyncDeleteBindsDefaultToProjectHost covers the fresh default chat an
// async delete creates when the list empties: it must inherit the project's
// host, not start as an unbound local chat.
func TestAsyncDeleteBindsDefaultToProjectHost(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	writeTestProjects(t, svc, []Project{{
		ID: "12345678", Name: "proj", Machine: "VPS", Path: "/srv/proj",
	}})
	wantHost := svc.DeviceID()

	a := New("")
	a.localDocs = svc
	a.selectedProjectID = "12345678"
	a.deleteDwell = 0 // the test drives no tick
	c := a.freshChatState("chat 1", "12345678")
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	a.beginDeleteChat(c.meta.ID)

	next := a.active()
	if next == nil {
		t.Fatal("async delete left no active chat")
	}
	if next.meta.HostID != wantHost {
		t.Fatalf("default chat HostID = %q, want the project host %q", next.meta.HostID, wantHost)
	}
}

// TestRemoteChatDoesNotStartTerminalWorkspace covers the wide terminal's
// second pane, which syncTerminalPanel's own guard does not reach: it must
// not attach a local worker while a remote chat is active.
func TestRemoteChatDoesNotStartTerminalWorkspace(t *testing.T) {
	a := New("")
	c := a.freshChatState("chat 1", "")
	c.meta.HostID = remoteHostTestID
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	a.terminalWorkspace.wide = true
	a.terminalWorkspace.secondID = "run1"
	a.terminalWorkspace.scope = a.activeChatID + ":"
	a.runs = []Run{{
		ID: "run1", Terminal: "t1", ChatID: c.meta.ID, State: "live",
	}}

	a.syncTerminalWorkspace()

	if got := a.terminalWorkspace.second.phase; got != terminalIdle {
		t.Fatalf("second terminal phase = %v, want idle for a remote chat", got)
	}
}

func TestNewChatHostOptionsOrderAndState(t *testing.T) {
	const (
		localID  = "bbbbbbbbbbbbbbbb"
		vpsID    = "cccccccccccccccc"
		studioID = "dddddddddddddddd"
	)
	states := []RemoteHostState{
		{HostID: vpsID, Name: "VPS", Connected: false},
		{HostID: studioID, Name: "Studio", Connected: true},
	}
	want := []struct {
		hostID string
		name   string
		local  bool
		online bool
	}{
		{studioID, "Studio", false, true},
		{localID, "本机", true, true},
		{vpsID, "VPS", false, false},
	}

	got := chatHostOptions(studioID, localID, states)
	if len(got) != len(want) {
		t.Fatalf("options = %+v", got)
	}
	for i, w := range want {
		if got[i].HostID != w.hostID || got[i].Name != w.name ||
			got[i].Local != w.local || got[i].Online != w.online {
			t.Fatalf("option %d = %+v, want %+v", i, got[i], w)
		}
	}

	// No remembered/default host: the local host leads.
	got = chatHostOptions("", localID, states)
	if !got[0].Local || got[0].HostID != localID {
		t.Fatalf("local-first default = %+v", got[0])
	}

	// An unnamed host falls back to its id and keeps its offline state.
	got = chatHostOptions("", localID, []RemoteHostState{{HostID: vpsID, Connected: false}})
	last := got[len(got)-1]
	if last.Name != vpsID || last.Online {
		t.Fatalf("unnamed offline host = %+v", last)
	}
}

func TestRemoteChatDoesNotStartLocalSidecar(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan struct{}, 1)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		started <- struct{}{}
		return &fakeOrch{}, nil
	}

	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	a.runCtx = context.Background()
	a.post = func(func()) {}
	c := &chatState{meta: Chat{
		ID: "abcdef21", Title: "remote", HostID: remoteHostTestID,
		Created: 1762764000, Updated: 1762764000000,
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID

	if !a.chatIsRemote(c) {
		t.Fatal("the chat is not recognized as remote")
	}
	a.startChatOrchestrator(c)
	if c.orchStarting || c.orch != nil {
		t.Fatal("startChatOrchestrator started a local sidecar for a remote chat")
	}
	a.restartChatOrchestrator(c)
	if c.orchStarting || c.orch != nil {
		t.Fatal("restartChatOrchestrator started a local sidecar for a remote chat")
	}

	// Switching to the chat drops any local sidecar it still holds.
	c.orch = &fakeOrch{}
	a.activeChatID = ""
	a.selectChat(c.meta.ID)
	if c.orch != nil || c.orchStarting {
		t.Fatal("switching to a remote chat kept a local sidecar")
	}
	select {
	case <-started:
		t.Fatal("a local sidecar was started for a remote chat")
	default:
	}
}

func TestRemoteChatSendWritesUserItemWithoutSidecar(t *testing.T) {
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan struct{}, 1)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		started <- struct{}{}
		return &fakeOrch{}, nil
	}

	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	a.runCtx = context.Background()
	a.post = func(func()) {}
	c := &chatState{meta: Chat{
		ID: "abcdef22", Title: "chat 1", HostID: remoteHostTestID,
		Created: 1762764000, Updated: 1762764000000,
	}}
	c.list.FollowEnd = true
	a.chats = []*chatState{c}
	a.activeChatID = c.meta.ID
	a.draft = "hello host"

	a.send("hello host")

	if len(c.pending) != 0 {
		t.Fatalf("remote send queued a local turn: %+v", c.pending)
	}
	if c.sending || c.orchWorking || c.orch != nil || c.orchStarting {
		t.Fatalf("remote send touched a local sidecar: %+v", c)
	}
	if c.meta.Title != "hello host" {
		t.Fatalf("title = %q, want the first message", c.meta.Title)
	}
	items, err := svc.LoadChatItems(c.meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 || items[0].Kind != ChatUser || items[0].Text != "hello host" {
		t.Fatalf("chat document items = %+v", items)
	}
	select {
	case <-started:
		t.Fatal("a local sidecar was started for a remote chat")
	default:
	}
}

func TestSidebarRemoteHostLabel(t *testing.T) {
	const (
		localID = "bbbbbbbbbbbbbbbb"
		vpsID   = "cccccccccccccccc"
	)
	remote := &chatState{meta: Chat{ID: "abcdef31", Title: "deploy", HostID: vpsID, Host: "VPS"}}
	states := []RemoteHostState{{HostID: vpsID, Name: "VPS", Connected: true}}

	if label, tip, offline := sidebarChatHostLabel(remote, "2h", localID, states); label != "VPS · 2h" ||
		tip != "VPS · 在线" || offline {
		t.Fatalf("online label = %q tip = %q offline %v", label, tip, offline)
	}

	states[0].Connected = false
	if label, tip, offline := sidebarChatHostLabel(remote, "2h", localID, states); label != "VPS · 2h" ||
		tip != "VPS · 离线" || !offline {
		t.Fatalf("offline label = %q tip = %q offline %v", label, tip, offline)
	}

	// A chat whose pairing row is gone (or never synced) still names the
	// host and reads offline rather than pretending it is healthy.
	bare := &chatState{meta: Chat{ID: "abcdef32", Title: "gone", HostID: vpsID}}
	if label, tip, offline := sidebarChatHostLabel(bare, "", localID, nil); label != vpsID ||
		tip != vpsID+" · 离线" || !offline {
		t.Fatalf("unpaired label = %q tip = %q offline %v", label, tip, offline)
	}

	// A local chat keeps today's look: no host label at all.
	legacy := &chatState{meta: Chat{ID: "abcdef33", Title: "local"}}
	if label, tip, _ := sidebarChatHostLabel(legacy, "2h", localID, states); label != "" || tip != "" {
		t.Fatalf("local label = %q tip = %q", label, tip)
	}
	device := &chatState{meta: Chat{ID: "abcdef34", Title: "device", HostID: localID}}
	if label, tip, _ := sidebarChatHostLabel(device, "2h", localID, states); label != "" || tip != "" {
		t.Fatalf("device label = %q tip = %q", label, tip)
	}
}

func TestInspectorDeclinesHostTabsForRemoteChat(t *testing.T) {
	const localID = "bbbbbbbbbbbbbbbb"
	remote := &chatState{meta: Chat{ID: "abcdef41", HostID: remoteHostTestID, Host: "VPS"}}
	local := &chatState{meta: Chat{ID: "abcdef42", HostID: localID}}
	online := remoteChatHealth{State: remoteChatOnline}
	offline := remoteChatHealth{State: remoteChatOffline, Err: "dial: connection refused"}
	connecting := remoteChatHealth{State: remoteChatConnecting}

	// Git, Terminal and Files live on the chat's host.
	for _, tab := range []inspectorTab{inspectorGit, inspectorTerminal, inspectorFiles} {
		if !inspectorHostLocalTab(tab) {
			t.Fatalf("tab %d should be host-bound", tab)
		}
		host, isOnline, blocked := inspectorHostUnavailableFor(remote, tab, localID, offline)
		if !blocked || host != "VPS" || isOnline {
			t.Fatalf("offline tab %d = host %q online %v blocked %v", tab, host, isOnline, blocked)
		}
		if host, isOnline, blocked := inspectorHostUnavailableFor(remote, tab, localID, connecting); !blocked || isOnline || host != "VPS" {
			// A connecting host declines its tabs without claiming 离线.
			t.Fatalf("connecting tab %d = host %q online %v blocked %v", tab, host, isOnline, blocked)
		}
		if host, isOnline, blocked := inspectorHostUnavailableFor(remote, tab, localID, online); blocked || !isOnline || host != "VPS" {
			t.Fatalf("online tab %d = host %q online %v blocked %v", tab, host, isOnline, blocked)
		}
		if _, _, blocked := inspectorHostUnavailableFor(local, tab, localID, online); blocked {
			t.Fatalf("local chat blocked tab %d", tab)
		}
	}
	// Memory and GitHub stay local/account UI state.
	for _, tab := range []inspectorTab{inspectorMemory, inspectorGitHub} {
		if inspectorHostLocalTab(tab) {
			t.Fatalf("tab %d should not be host-bound", tab)
		}
		if _, _, blocked := inspectorHostUnavailableFor(remote, tab, localID, offline); blocked {
			t.Fatalf("tab %d was declined for a remote chat", tab)
		}
	}
}

func TestRemoteChatUserRowExecState(t *testing.T) {
	cases := []struct {
		state string
		want  string
	}{
		{"", "待同步"},
		{"queued", "排队中"},
		{"waiting_blob", "等待附件"},
		{"running", "运行中"},
		{"done", "完成"},
		{"error", "失败"},
		{"interrupted", "已中断"},
	}
	online := remoteChatHealth{State: remoteChatOnline}
	offline := remoteChatHealth{State: remoteChatOffline, Err: "dial: connection refused"}
	connecting := remoteChatHealth{State: remoteChatConnecting}
	for _, tc := range cases {
		label, _ := chatUserExecLabel(ChatItem{Kind: ChatUser, ExecState: tc.state}, online)
		if label != tc.want {
			t.Fatalf("state %q = %q, want %q", tc.state, label, tc.want)
		}
	}

	// A failed row exposes the host's error in its tooltip.
	_, tip := chatUserExecLabel(ChatItem{Kind: ChatUser, ExecState: "error", ExecError: "blob_missing"}, online)
	if !strings.Contains(tip, "blob_missing") {
		t.Fatalf("error tip = %q", tip)
	}
	// An offline host outranks a waiting state but not a recorded result.
	if label, tip := chatUserExecLabel(ChatItem{Kind: ChatUser, ExecState: "queued"}, offline); label != "等待 host" ||
		!strings.Contains(tip, "connection refused") {
		t.Fatalf("offline queued = %q tip %q", label, tip)
	}
	if label, _ := chatUserExecLabel(ChatItem{Kind: ChatUser, ExecState: "done"}, offline); label != "完成" {
		t.Fatalf("offline done = %q", label)
	}
	// A connecting host waits without claiming 离线.
	if label, tip := chatUserExecLabel(ChatItem{Kind: ChatUser, ExecState: "queued"}, connecting); label != "连接中" ||
		strings.Contains(tip, "离线") {
		t.Fatalf("connecting queued = %q tip %q", label, tip)
	}
	// Only person's rows carry execution state.
	if label, _ := chatUserExecLabel(ChatItem{Kind: ChatAssistant, ExecState: "running"}, online); label != "" {
		t.Fatalf("assistant row = %q", label)
	}
}
