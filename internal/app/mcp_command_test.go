package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
	"jijm/internal/host"
)

func mcpReportFixture(t *testing.T) (*App, *chatState, *managedSessionFake) {
	t.Helper()
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	a := New("")
	chat := a.active()
	fake := &managedSessionFake{calls: make(chan managedControl, 8), fakeOrch: fakeOrch{turns: make(chan string, 8)}}
	chat.orch = fake
	r := a.capabilityRuntimeFor(chat)
	r.config = capabilityConfig{Version: 1}
	r.mcpKey = r.config.mcpKey()
	return a, chat, fake
}

func lastChatItem(t *testing.T, chat *chatState) ChatItem {
	t.Helper()
	if len(chat.items) == 0 {
		t.Fatal("chat has no rows")
	}
	return chat.items[len(chat.items)-1]
}

func waitMCPTurn(t *testing.T, turns <-chan string) string {
	t.Helper()
	select {
	case text := <-turns:
		return text
	case <-time.After(2 * time.Second):
		t.Fatal("missing model turn")
		return ""
	}
}

func TestMCPCommandAppearsInSlashMenuForLocalAndRemoteChats(t *testing.T) {
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	a := New("")
	chat := a.active()
	chat.commands = []claude.SlashCommand{{Name: "usage", Description: "Usage"}}
	chat.commandsLoaded = true

	matches := a.refreshSlash(chat, "/mc")
	if !chat.composer.slashOpen || len(matches) != 1 || matches[0].Name != "mcp" || matches[0].Description != "显示当前聊天已连接的 MCP" {
		t.Fatalf("local slash matches = %+v", matches)
	}

	remote := &chatState{meta: Chat{ID: "remote-mcp", ProjectID: "p", HostID: "host-1"}}
	found := slashMatches(a.composerCommands(remote), "mcp")
	if len(found) != 1 || found[0].Name != "mcp" {
		t.Fatalf("remote slash matches = %+v", found)
	}

	chat.commands = append(chat.commands, claude.SlashCommand{Name: "mcp", Description: "SDK copy"})
	commands := a.composerCommands(chat)
	count := 0
	for _, command := range commands {
		if command.Name == "mcp" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("SDK /mcp was not deduplicated: %+v", commands)
	}
}

func TestMCPCommandSubmitListsServerStatusesWithoutATurn(t *testing.T) {
	a, chat, fake := mcpReportFixture(t)
	a.draft = "  /mcp  "
	a.submitComposer(a.draft)
	if a.draft != "" || len(a.draftImages) != 0 {
		t.Fatalf("draft survived the local command: %q", a.draft)
	}
	call := waitManagedControl(t, fake.calls)
	if call.kind != "status" {
		t.Fatalf("MCP refresh = %+v", call)
	}
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request, Servers: []claude.MCPServerStatus{
		{Name: "search", Status: "connected"},
		{Name: "docs", Status: "needs-auth"},
		{Name: "local", Status: "failed"},
		{Name: "custom", Status: "starting"},
	}})

	item := lastChatItem(t, chat)
	if item.Kind != ChatNotice || item.IsErr || item.Action != chatActionMCP {
		t.Fatalf("report row = %+v", item)
	}
	for _, want := range []string{"search  connected", "docs  needs-auth", "local  failed", "custom  starting"} {
		if !strings.Contains(item.Text, want) {
			t.Fatalf("report %q misses %q", item.Text, want)
		}
	}
	for _, row := range chat.items {
		if row.Kind == ChatUser {
			t.Fatalf("a local command produced a user row: %+v", row)
		}
	}
	if chat.sending || chat.pending != nil || len(fake.turns) != 0 {
		t.Fatal("a local command produced a model turn")
	}
	r := a.capabilityRuntimeFor(chat)
	if r.pending || r.reports != 0 {
		t.Fatalf("runtime after the report = %+v", r)
	}
}

func TestMCPCommandSubmitSaysWhenNoServerIsConnected(t *testing.T) {
	a, chat, fake := mcpReportFixture(t)
	a.submitComposer("/mcp")
	call := waitManagedControl(t, fake.calls)
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request})

	if item := lastChatItem(t, chat); item.Text != "未连接任何 MCP" || item.IsErr {
		t.Fatalf("empty report = %+v", item)
	}
}

func TestMCPCommandSubmitKeepsRefreshFailuresInformational(t *testing.T) {
	a, chat, fake := mcpReportFixture(t)
	a.submitComposer("/mcp")
	call := waitManagedControl(t, fake.calls)
	a.onMCPCapability(chat, claude.Message{Type: "error", Scope: "mcp", RequestID: call.request, Error: "fixture connection failed"})

	item := lastChatItem(t, chat)
	if item.IsErr || !strings.Contains(item.Text, "fixture connection failed") || item.Action != chatActionMCP {
		t.Fatalf("failed refresh report = %+v", item)
	}
}

func TestUnmatchedSlashTextStillSendsATurn(t *testing.T) {
	a, chat, fake := mcpReportFixture(t)
	a.draft = "/mcp now"
	a.submitComposer("/mcp now")
	if got := waitMCPTurn(t, fake.turns); got != "/mcp now" {
		t.Fatalf("turn = %q", got)
	}
	item := chat.items[0]
	if item.Kind != ChatUser || item.Text != "/mcp now" {
		t.Fatalf("user row = %+v", item)
	}
}

func TestMCPNoticeRendersAsPlainInfo(t *testing.T) {
	a := &App{}
	tt := ui.NewTester(func(c *ui.Context) {
		a.noticeMessage(c, ChatItem{Kind: ChatNotice, Action: chatActionMCP, Text: "search  connected\ndocs  needs-auth"})
	}, 900, 200)
	tt.Frame()
	if !tt.HasText("search  connected") || !tt.HasText("docs  needs-auth") {
		t.Fatalf("report text missing: %q", tt.Texts())
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton {
			t.Fatalf("MCP notice renders a control: %+v", info)
		}
	}
}

func remoteMCPReport(t *testing.T, fixture *parityRemoteFixture) ChatItem {
	t.Helper()
	var item ChatItem
	fixture.ui.do(t, func() {
		fixture.app.draft = "/mcp"
		fixture.app.submitComposer("/mcp")
	})
	waitFor(t, "the remote MCP report", 10*time.Second, func() bool {
		fixture.ui.do(t, func() {
			chat := fixture.app.chatByID(fixture.chatID)
			if chat != nil && len(chat.items) > 0 {
				last := chat.items[len(chat.items)-1]
				if last.Action == chatActionMCP {
					item = last
				}
			}
		})
		return item.Action == chatActionMCP
	})
	return item
}

func TestMCPCommandReadsTheRemoteSnapshot(t *testing.T) {
	f := newParityRemoteFixture(t, 0)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	item := remoteMCPReport(t, f)
	if item.IsErr || !strings.Contains(item.Text, "search  connected") {
		t.Fatalf("remote report = %+v", item)
	}
	waitFor(t, "the host MCP status action", 10*time.Second, func() bool {
		return len(f.backend.mcpCalls()) == 1
	})
	if calls := f.backend.mcpCalls(); calls[0] != f.chatID+"\x00status\x00" {
		t.Fatalf("host MCP calls = %v", calls)
	}
}

func TestMCPCommandSaysWhenTheRemoteHostIsOld(t *testing.T) {
	f := newParityRemoteFixture(t, host.HostCapabilitiesAPIVersion-1)
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	item := remoteMCPReport(t, f)
	if item.IsErr || !strings.Contains(item.Text, remoteCapabilitiesUnsupported) {
		t.Fatalf("old host report = %+v", item)
	}
}
