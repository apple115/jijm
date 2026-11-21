package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/claude"
)

type managedControl struct {
	kind    string
	request int
	name    string
	servers map[string]claude.MCPServerConfig
}

type managedSessionFake struct {
	fakeOrch
	calls chan managedControl
}

func (s *managedSessionFake) MCPStatus(request int) error {
	s.calls <- managedControl{kind: "status", request: request}
	return nil
}
func (s *managedSessionFake) SetMCPServers(servers map[string]claude.MCPServerConfig, request int) error {
	s.calls <- managedControl{kind: "set", request: request, servers: servers}
	return nil
}
func (s *managedSessionFake) ReconnectMCP(name string, request int) error {
	s.calls <- managedControl{kind: "reconnect", request: request, name: name}
	return nil
}
func (s *managedSessionFake) RefreshCapabilities() error {
	s.calls <- managedControl{kind: "refresh"}
	return nil
}

func waitManagedControl(t *testing.T, calls <-chan managedControl) managedControl {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("missing MCP control")
		return managedControl{}
	}
}

func managedFixture(t *testing.T) (*App, *managedSessionFake, chan func()) {
	t.Helper()
	t.Setenv("JIJM_SETTINGS", filepath.Join(t.TempDir(), "settings.json"))
	a := New("")
	chat := a.active()
	chat.meta.Title, chat.meta.ProjectID = "Review changes", "fixture"
	a.projects = []Project{{ID: "fixture", Name: "Fixture project", Path: "/fixture/project"}}
	fake := &managedSessionFake{calls: make(chan managedControl, 16)}
	chat.orch = fake
	cfg := fixtureCapabilityConfig(t)
	scope := a.capabilityScopeFor(chat)
	rev, err := saveCapabilityConfig(capabilityPath(scope), "", cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.capabilities = capabilityManagerState{open: true, tab: "skills", chatID: chat.meta.ID, scope: scope, config: cfg, revision: rev, selected: "skill:fixture"}
	a.installChatCapabilities(chat, scope, cfg)
	chat.commands = []claude.SlashCommand{{Name: managedSkillCommand(cfg.Skills[0]), Description: cfg.Skills[0].Description}, {Name: "usage", Builtin: true, Description: "Usage"}}
	chat.commandsLoaded = true
	chat.models = []claude.ModelInfo{{Value: "sonnet", DisplayName: "Sonnet"}, {Value: "opus", DisplayName: "Opus"}}
	chat.modelsLoaded = true
	a.mirrorActive(chat)
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }
	return a, fake, posted
}

func loadCapabilitiesForChat(a *App, chat *chatState) {
	m := &a.capabilities
	m.open, m.tab, m.chatID = true, "skills", chat.meta.ID
	m.scope = a.capabilityScopeFor(chat)
	a.loadCapabilities()
}

func TestManagedMCPChangesReachOnlyProjectSessionsAndIgnoreStaleReplies(t *testing.T) {
	a, fake, posted := managedFixture(t)
	chat := a.active()
	other := newChatState("Other", "other")
	otherFake := &managedSessionFake{calls: make(chan managedControl, 4)}
	other.orch = otherFake
	a.chats = append(a.chats, other)
	a.toggleManagedMCP("docs")
	waitCallback(t, posted)
	call := waitManagedControl(t, fake.calls)
	if call.kind != "set" || len(call.servers) != 0 {
		t.Fatalf("disable %+v", call)
	}
	select {
	case call := <-otherFake.calls:
		t.Fatalf("other chat affected %+v", call)
	default:
	}
	r := a.capabilityRuntimeFor(chat)
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request + 1, Servers: []claude.MCPServerStatus{{Name: "stale"}}})
	if len(r.servers) != 0 || !r.pending {
		t.Fatal("stale status accepted")
	}
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request})
	if r.pending || r.mcpKey != a.capabilities.config.mcpKey() {
		t.Fatal("disabled config not acknowledged")
	}
	a.toggleManagedMCP("docs")
	waitCallback(t, posted)
	call = waitManagedControl(t, fake.calls)
	if call.servers["docs"].URL != "https://docs.invalid/mcp" {
		t.Fatal("enable did not send config")
	}
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request, Servers: []claude.MCPServerStatus{{Name: "docs", Status: "needs-auth"}}})
	if len(r.servers) != 1 || r.servers[0].Name != "docs" || r.servers[0].Status != "needs-auth" {
		t.Fatalf("status %+v", r.servers)
	}
	a.requestMCP(chat, "reconnect", "docs")
	call = waitManagedControl(t, fake.calls)
	if call.kind != "reconnect" || call.name != "docs" {
		t.Fatalf("reconnect %+v", call)
	}
	a.onMCPCapability(chat, claude.Message{Type: "error", Scope: "mcp", RequestID: call.request, Error: "fixture connection failed"})
	if r.err != "fixture connection failed" || r.pending {
		t.Fatal("MCP error lost")
	}
}

func TestManagedSkillWaitsForIdleAndStartsWithExactBundle(t *testing.T) {
	a, _, posted := managedFixture(t)
	chat := a.active()
	a.runCtx = context.Background()
	chat.meta.SessionID = "fixture-session"
	chat.orchWorking = true
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		started <- opts
		return nil, errors.New("fixture stop")
	}
	a.toggleManagedSkill("fixture")
	waitCallback(t, posted)
	select {
	case <-started:
		t.Fatal("restarted busy session")
	default:
	}
	if r := a.capabilityRuntimeFor(chat); r.skillsKey == r.config.skillsKey() {
		t.Fatal("disabled skill still reads as applied")
	}
	chat.orchWorking = false
	chat.orchQueued = 1
	a.syncChatCapabilities(chat)
	select {
	case <-started:
		t.Fatal("discarded queued turn")
	default:
	}
	chat.orchQueued = 0
	a.syncChatCapabilities(chat)
	opts := waitOptions(t, started)
	if opts.Resume != "fixture-session" || len(opts.ManagedSkills) != 0 || opts.MCPServers["docs"].Type != "http" {
		t.Fatalf("restart options %+v", opts)
	}
	waitCallback(t, posted)
}

func TestManagedSkillStartsWithValidatedPluginAndCleansItAfterExit(t *testing.T) {
	a, _, posted := managedFixture(t)
	chat := a.active()
	chat.orch = nil
	a.runCtx = context.Background()
	old := startSidecar
	t.Cleanup(func() { startSidecar = old })
	started := make(chan claude.Options, 1)
	var content string
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		if len(opts.ManagedSkills) == 1 {
			raw, _ := os.ReadFile(filepath.Join(opts.ManagedSkills[0].Path, "skills", "review", "SKILL.md"))
			content = string(raw)
		}
		started <- opts
		return nil, errors.New("fixture stop")
	}
	a.startChatOrchestrator(chat)
	opts := waitOptions(t, started)
	waitCallback(t, posted)
	if len(opts.ManagedSkills) != 1 || opts.ManagedSkills[0].Name != "jijm-fixture:review" || content == "" {
		t.Fatalf("skill did not reach SDK %+v", opts)
	}
}
