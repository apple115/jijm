package app

import (
	"errors"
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

func TestRemoteChatCommandsOfflineReportsWithoutPanic(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	var state remoteChatCommandsState
	var orchRunning bool
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		state.commands, state.loaded, state.err = f.app.chatSessionFor(c).Commands()
		orchRunning = c.orch != nil || c.orchStarting
	})
	if len(state.commands) != 0 || state.loaded || state.err != "host 未连接" {
		t.Fatalf("offline ask = %+v, want host 未连接", state)
	}
	if orchRunning {
		t.Fatal("an offline remote chat started a local orchestrator")
	}
	if calls := f.backend.commandSnapshots(); len(calls) != 0 {
		t.Fatalf("an offline ask reached a host: %v", calls)
	}
}

func TestRemoteChatSlashPaletteDoesNotStartLocalOrchestrator(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()
	var orchRunning, starting, commandsLoaded bool
	var errText string
	f.ui.do(t, func() {
		c := f.app.chatByID(f.chatID)
		f.app.refreshSlash(c, "/")
		orchRunning, starting = c.orch != nil, c.orchStarting
		commandsLoaded = c.commandsLoaded
		errText = f.app.chatCommands(c).err
	})
	if orchRunning || starting {
		t.Fatalf("the palette started a local orchestrator: orch=%v starting=%v", orchRunning, starting)
	}
	if commandsLoaded || errText != "" {
		t.Fatalf("palette discovery state = loaded %v, err %q", commandsLoaded, errText)
	}
	waitFor(t, "the remote discovery to be asked", 10*time.Second, func() bool {
		return len(f.backend.commandRefreshCalls()) == 1
	})
}

func TestAppChatCommandsSnapshotAndRefresh(t *testing.T) {
	a, chat, _ := composerFixture(t)

	loaded, err := a.ChatCommandsSnapshot(chat.meta.ID)
	if err != nil {
		t.Fatalf("ChatCommandsSnapshot: %v", err)
	}
	if !loaded.Loaded || len(loaded.Commands) != 3 || loaded.Revision == 0 {
		t.Fatalf("loaded snapshot = %+v", loaded)
	}
	if loaded.Commands[0].Name != "compact" || loaded.Commands[0].ArgumentHint != "[instructions]" ||
		len(loaded.Commands[0].Aliases) != 1 || loaded.Commands[0].Aliases[0] != "summarize" {
		t.Fatalf("snapshot lost a command field: %+v", loaded.Commands[0])
	}
	if _, err := a.ChatCommandsSnapshot("missing-chat"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown chat error = %v, want ErrUnknownChat", err)
	}
	if err := a.RefreshChatCommands("missing-chat"); !errors.Is(err, remote.ErrUnknownChat) {
		t.Fatalf("unknown refresh error = %v, want ErrUnknownChat", err)
	}

	session := &composerRefreshSession{refreshed: make(chan struct{}, 4)}
	chat.orch, chat.orchWorking = session, true
	a.beginChatCommands(chat)
	chat.commands, chat.commandsLoaded = nil, false
	cached, err := a.ChatCommandsSnapshot(chat.meta.ID)
	if err != nil {
		t.Fatalf("cached snapshot: %v", err)
	}
	if cached.Loaded || len(cached.Commands) != 3 || cached.Revision < loaded.Revision {
		t.Fatalf("restarting snapshot = %+v", cached)
	}

	if err := a.RefreshChatCommands(chat.meta.ID); err != nil {
		t.Fatalf("pending refresh: %v", err)
	}
	select {
	case <-session.refreshed:
		t.Fatal("a pending discovery was started again")
	case <-time.After(50 * time.Millisecond):
	}

	fresh := a.chatCommands(chat)
	fresh.pending = false
	if err := a.RefreshChatCommands(chat.meta.ID); err != nil {
		t.Fatalf("RefreshChatCommands: %v", err)
	}
	fresh.pending = false
	select {
	case <-session.refreshed:
	case <-time.After(time.Second):
		t.Fatal("RefreshChatCommands never reached the sidecar")
	}
	refreshing, err := a.ChatCommandsSnapshot(chat.meta.ID)
	if err != nil {
		t.Fatalf("refreshing snapshot: %v", err)
	}
	if refreshing.Loaded || refreshing.Revision <= cached.Revision {
		t.Fatalf("refresh did not advance the revision: %+v", refreshing)
	}

	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: []claude.SlashCommand{
		{Name: "deploy", Description: "Deploy"},
	}})
	answered, err := a.ChatCommandsSnapshot(chat.meta.ID)
	if err != nil {
		t.Fatalf("answered snapshot: %v", err)
	}
	if !answered.Loaded || answered.Error != "" || len(answered.Commands) != 1 ||
		answered.Commands[0].Name != "deploy" || answered.Revision <= refreshing.Revision {
		t.Fatalf("answered snapshot = %+v", answered)
	}
}

func TestAppRefreshChatCommandsWithoutOrchestratorNamesTheReason(t *testing.T) {
	a := New("")
	chat := a.active()
	chat.orch, chat.orchStarting, chat.orchErr = nil, false, ""
	if err := a.RefreshChatCommands(chat.meta.ID); err == nil {
		t.Fatal("RefreshChatCommands reported success with no sidecar to start")
	}

	chat.orchErr = "Node/sidecar 不可用：missing node"
	snapshot, err := a.ChatCommandsSnapshot(chat.meta.ID)
	if err != nil {
		t.Fatalf("ChatCommandsSnapshot: %v", err)
	}
	if snapshot.Error != chat.orchErr || snapshot.Loaded {
		t.Fatalf("failed-start snapshot = %+v, want the readable start error", snapshot)
	}
}

func TestChatExecTurnKeepsSlashTextVerbatim(t *testing.T) {
	a := New("")
	chat := a.active()
	turns := make(chan string, 1)
	chat.orch = &fakeOrch{turns: turns}
	chat.orchWorking = false
	turn := &chatExecTurn{itemID: "0123456789abcdef", attempt: 1}
	a.beginChatExecTurn(chat, chatExecItem{ItemID: "0123456789abcdef", Text: "/compact"}, turn)
	select {
	case got := <-turns:
		if got != "/compact" {
			t.Fatalf("sidecar received %q, want /compact", got)
		}
	case <-time.After(time.Second):
		t.Fatal("the turn never reached the sidecar")
	}
}
