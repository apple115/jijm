package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

type remoteChatCommandsState struct {
	commands []claude.SlashCommand
	loaded   bool
	err      string
}

func readRemoteChatCommands(t *testing.T, f *remoteChatTestFixture) remoteChatCommandsState {
	t.Helper()
	var state remoteChatCommandsState
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		if c == nil {
			t.Fatal("the fixture's chat disappeared")
		}
		state.commands, state.loaded, state.err = f.app.chatSessionFor(c).Commands()
	})
	return state
}

func TestRemoteChatCommandsLoadsOnceAndCaches(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	var first remoteChatCommandsState
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		session := f.app.chatSessionFor(c)
		first.commands, first.loaded, first.err = session.Commands()
		for i := 0; i < 5; i++ {
			session.Commands()
		}
	})
	if len(first.commands) != 0 || first.loaded || first.err != "" {
		t.Fatalf("first ask = %+v, want a silent pending state", first)
	}
	waitFor(t, "one chat.commands refresh on the host", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
	if calls := f.backend.commandRefreshCalls(); len(calls) != 1 || calls[0] != f.chatID {
		t.Fatalf("refresh calls = %v, want exactly one for %s", calls, f.chatID)
	}

	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{
			{Name: "compact", Description: "Compact", ArgumentHint: "[instructions]", Aliases: []string{"summarize"}},
			{Name: "review", Description: "Review changes", Builtin: true},
		},
		Loaded:   true,
		Revision: 4,
	})
	waitFor(t, "the host's command list to reach the chat", 10*time.Second, func() bool {
		return readRemoteChatCommands(t, f).loaded
	})
	state := readRemoteChatCommands(t, f)
	if state.err != "" || len(state.commands) != 2 ||
		state.commands[0].Name != "compact" || state.commands[0].ArgumentHint != "[instructions]" ||
		len(state.commands[0].Aliases) != 1 || state.commands[0].Aliases[0] != "summarize" ||
		!state.commands[1].Builtin || state.commands[1].Description != "Review changes" {
		t.Fatalf("loaded commands = %+v, %q", state.commands, state.err)
	}
	if again := readRemoteChatCommands(t, f); !again.loaded || len(again.commands) != 2 {
		t.Fatalf("second ask = %+v", again)
	}
	if calls := f.backend.commandRefreshCalls(); len(calls) != 1 {
		t.Fatalf("a loaded list asked the host again: %v", calls)
	}
}

func TestRemoteChatCommandsFailureAndExplicitRetry(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{{Name: "compact", Description: "Compact"}},
		Loaded:   false,
		Error:    "sidecar 启动失败",
		Revision: 2,
	})

	if state := readRemoteChatCommands(t, f); state.err != "" || state.loaded || len(state.commands) != 0 {
		t.Fatalf("first ask before the answer = %+v", state)
	}
	waitFor(t, "the host's command error", 10*time.Second, func() bool {
		return readRemoteChatCommands(t, f).err == "sidecar 启动失败"
	})
	state := readRemoteChatCommands(t, f)
	if state.loaded || len(state.commands) != 1 || state.commands[0].Name != "compact" {
		t.Fatalf("failed discovery lost its cache: %+v", state)
	}
	before := len(f.backend.commandSnapshots())
	for i := 0; i < 3; i++ {
		if got := readRemoteChatCommands(t, f); got.err != "sidecar 启动失败" {
			t.Fatalf("repeated ask = %+v, want the settled error", got)
		}
	}
	if got := len(f.backend.commandSnapshots()); got != before {
		t.Fatalf("a settled error was retried automatically: %d -> %d snapshots", before, got)
	}

	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{{Name: "deploy", Description: "Deploy"}},
		Loaded:   true,
		Revision: 3,
	})
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.retryComposerCommands(c)
	})
	waitFor(t, "the retry to reach the host", 10*time.Second, func() bool {
		return len(f.backend.commandSnapshots()) > before
	})
	waitFor(t, "the retried list", 10*time.Second, func() bool {
		return readRemoteChatCommands(t, f).loaded
	})
	if state := readRemoteChatCommands(t, f); state.err != "" || len(state.commands) != 1 || state.commands[0].Name != "deploy" {
		t.Fatalf("retried commands = %+v", state)
	}
}

func TestRemoteChatCommandsPushUpdatesWithoutRPC(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	waitFor(t, "the remote chat watch to project", 10*time.Second, func() bool {
		var projected bool
		f.ui.do(t, func() {
			l := f.app.remoteChatLink()
			projected = l != nil && l.projected()
		})
		return projected
	})
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		st := f.app.chatCommands(c)
		st.cache = []claude.SlashCommand{{Name: "compact"}}
		c.commands, c.commandsLoaded = []claude.SlashCommand{{Name: "compact"}}, true
		st.revision = 5
	})
	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{{Name: "deploy", Description: "Deploy"}},
		Loaded:   true,
		Revision: 6,
	})
	f.server.Publish()
	waitFor(t, "the pushed command list", 10*time.Second, func() bool {
		state := readRemoteChatCommands(t, f)
		return len(state.commands) == 1 && state.commands[0].Name == "deploy"
	})

	f.backend.setChatCommands(f.chatID, remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{{Name: "stale"}},
		Loaded:   true,
		Revision: 4,
	})
	f.server.Publish()
	time.Sleep(100 * time.Millisecond)
	if state := readRemoteChatCommands(t, f); state.commands[0].Name != "deploy" {
		t.Fatalf("a stale event replaced the list: %+v", state)
	}
	if calls := f.backend.commandRefreshCalls(); len(calls) != 0 {
		t.Fatalf("a pushed event sent chat.commands: %v", calls)
	}
}

// TestRemoteChatCommandsOfflineReportsWithoutPanic pins the offline answer:
// a chat whose host link is not up reports that plainly instead of asking a
// host that cannot answer. Every chat executes on a host, so there is no
// local fallback left that could be started by the palette.
func TestRemoteChatCommandsOfflineReportsWithoutPanic(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	var state remoteChatCommandsState
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		state.commands, state.loaded, state.err = f.app.chatSessionFor(c).Commands()
	})
	if len(state.commands) != 0 || state.loaded || state.err != "host 未连接" {
		t.Fatalf("offline ask = %+v, want host 未连接", state)
	}
	if calls := f.backend.commandSnapshots(); len(calls) != 0 {
		t.Fatalf("an offline ask reached a host: %v", calls)
	}
}

// TestRemoteChatSlashPaletteDoesNotStartLocalOrchestrator pins that typing a
// slash in a remote chat only asks the host for its command list: the local
// palette is never marked loaded and reports no error while it waits.
func TestRemoteChatSlashPaletteDoesNotStartLocalOrchestrator(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	var commandsLoaded bool
	var errText string
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.refreshSlash(c, "/")
		commandsLoaded = c.commandsLoaded
		errText = f.app.chatCommands(c).err
	})
	if commandsLoaded || errText != "" {
		t.Fatalf("palette discovery state = loaded %v, err %q", commandsLoaded, errText)
	}
	waitFor(t, "the remote discovery to be asked", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
}

// TestSendKeepsSlashTextVerbatim pins that a slash message reaches the host
// exactly as typed: the composer must not strip or rewrite the command.
func TestSendKeepsSlashTextVerbatim(t *testing.T) {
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
	a.remoteHosts = mgr

	chat := Chat{ID: "abcdef21", Title: "remote", HostID: hostSvc.DeviceID()}
	if err := guiSvc.CreateChatRow(chat); err != nil {
		t.Fatal(err)
	}
	c := &chatState{meta: chat}
	c.list.FollowEnd = true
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

	loop.do(t, func() {
		a.draft = "/compact"
		a.send("/compact")
	})
	loop.do(t, func() {
		if err := a.remoteHosts.syncNow(chat.HostID); err != nil {
			t.Fatalf("syncNow: %v", err)
		}
	})
	waitFor(t, "the host to receive the slash turn", 10*time.Second, func() bool {
		items, err := hostSvc.LoadChatItems(chat.ID)
		if err != nil {
			return false
		}
		for _, item := range items {
			if item.Kind == ChatUser && item.Text == "/compact" {
				return true
			}
		}
		return false
	})
}

func TestRemoteChatCommandsUIRenderClockDoesNotThrottleRPCAndCachesByScope(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")

	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		c.meta.ProjectID = "proj-1"
		// Simulate UI render clock setting st.started before Commands() runs.
		st := f.app.chatCommands(c)
		st.started = time.Now()
		f.app.syncRemoteChatLink()
	})
	f.waitOnline()

	f.backend.setUnknownChat(f.chatID, true)
	f.backend.setOnProjectCommands(func(projectID, engine string) {
		f.backend.mu.Lock()
		if f.backend.projectCommands == nil {
			f.backend.projectCommands = make(map[string]remote.ChatCommandsResult)
		}
		f.backend.projectCommands[projectID+"|"+engine] = remote.ChatCommandsResult{
			Commands: []remote.ChatCommand{{Name: "lead", Description: "Lead work"}},
			Loaded:   true,
			Revision: 1,
		}
		f.backend.mu.Unlock()
	})

	// Must not be throttled by st.started; must fall back to project scope for unsent new chat.
	readRemoteChatCommands(t, f)
	waitFor(t, "project-scoped commands to load and cache", 10*time.Second, func() bool {
		return readRemoteChatCommands(t, f).loaded
	})

	// A new chat in the same scope starts uncached (the projection
	// commands cache retired with the store) and loads live.
	var offlineID string
	f.ui.do(t, func() {
		offlineChat := newChatState("offline chat", "proj-1")
		offlineChat.meta.HostID = f.backend.svc.DeviceID()
		offlineID = offlineChat.meta.ID
		f.backend.setUnknownChat(offlineID, true)
		f.app.chats = append(f.app.chats, offlineChat)
		f.app.selectChat(offlineID)
	})
	waitFor(t, "link to watch the new chat", 10*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() {
			link := f.app.remoteChatLinkForHost(f.backend.svc.DeviceID())
			ok = link != nil && link.ChatID() == offlineID && link.State() == remoteChatOnline
		})
		return ok
	})
	waitFor(t, "new chat commands to load live", 10*time.Second, func() bool {
		var ok bool
		f.ui.do(t, func() {
			c := f.app.chatByID(offlineID)
			if c == nil {
				return
			}
			cmds, loaded, _ := f.app.chatSessionFor(c).Commands()
			ok = loaded && len(cmds) == 1 && cmds[0].Name == "lead"
		})
		return ok
	})
}
