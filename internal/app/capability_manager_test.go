package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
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
	// The manager lives in the inspector now; a wide pane keeps list and
	// detail side by side for the rendering tests below.
	a.git.open = true
	a.inspector.tab = inspectorCapabilities
	posted := make(chan func(), 32)
	a.post = func(fn func()) { posted <- fn }
	return a, fake, posted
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
	status, _, _ := a.managedMCPStatus(chat, a.capabilities.config.MCP[0])
	if status != "needs-auth" {
		t.Fatalf("status %q", status)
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
	if got := a.skillAvailability(chat, a.capabilities.config.Skills[0]); got != "disabling when idle" {
		t.Fatal(got)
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

func TestCapabilitySkillsListGroupsManagedSkillsAndSDKCommands(t *testing.T) {
	a, _, _ := managedFixture(t)
	a.capabilities.selected = ""
	tt := ui.NewTester(a.View, 1120, 800)
	tt.Frame()
	texts := tt.Texts()
	index := func(want string) int {
		for i, text := range texts {
			if text == want {
				return i
			}
		}
		return -1
	}
	imported, sdk := index("已导入"), index("SDK 命令")
	skill, command := index("managed skill review"), index("sdk command usage")
	if imported < 0 || sdk < 0 || skill < 0 || command < 0 {
		t.Fatalf("missing skill groups: %q", texts)
	}
	if !(imported < skill && skill < sdk && sdk < command) {
		t.Fatalf("managed skills and SDK commands are not separated: %q", texts)
	}
	if !tt.HasText("已启用") {
		t.Fatalf("managed skill rows do not show their status: %q", texts)
	}
}

func TestCapabilityDetailEmptyStateExplainsSelection(t *testing.T) {
	a, _, _ := managedFixture(t)
	a.capabilities.selected = ""
	tt := ui.NewTester(a.View, 1120, 800)
	tt.Frame()
	// The card has one page at a time: no selection is the list, and a
	// chosen skill opens its detail with a way back.
	if _, ok := tt.Find("managed skill review"); !ok {
		t.Fatalf("the list is blank when nothing is selected: %q", tt.Texts())
	}
	if err := tt.Click("managed skill review"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.Find("capability back"); !ok {
		t.Fatalf("the chosen skill has no detail page: %q", tt.Texts())
	}
	if _, ok := tt.Find("managed skill review"); ok {
		t.Fatalf("the narrow card still draws list and detail together: %q", tt.Texts())
	}
}

func TestCapabilitySDKCommandDetailIsReadOnly(t *testing.T) {
	a, _, _ := managedFixture(t)
	a.capabilities.selected = ""
	chat := a.active()
	chat.commands[1].ArgumentHint = "[topic]"
	tt := ui.NewTester(a.View, 1120, 800)
	tt.Frame()
	if err := tt.Click("sdk command usage"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Claude Code / SDK") || !tt.HasText("只读") || !tt.HasText("不能在这里编辑或移除") {
		t.Fatalf("SDK command detail does not say read-only: %q", tt.Texts())
	}
	if !tt.HasText("Usage") || !tt.HasText("[topic]") {
		t.Fatalf("SDK command detail misses description or argument hint: %q", tt.Texts())
	}
	if _, ok := tt.Find("enable managed skill"); ok {
		t.Fatal("SDK command detail has a skill switch")
	}
	if _, ok := tt.Find("remove managed capability"); ok {
		t.Fatal("SDK command detail has a remove control")
	}
}

func TestCapabilitySkillsListSurfacesImportWhenNoManagedSkills(t *testing.T) {
	a, _, _ := managedFixture(t)
	a.capabilities.config.Skills = nil
	a.capabilities.selected = ""
	a.active().commands = nil
	tt := ui.NewTester(a.View, 1120, 800)
	tt.Frame()
	if !tt.HasText("还没有导入 Skill") || !tt.HasText("当前会话没有 SDK 命令") {
		t.Fatalf("empty groups are blank: %q", tt.Texts())
	}
	if _, ok := tt.Find("import managed skill from list"); !ok {
		t.Fatalf("list does not surface an import action: %q", tt.Texts())
	}
}

func TestCapabilityNativePickerAndMCPEditorSaveRealConfig(t *testing.T) {
	a, _, posted := managedFixture(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(fixtureSkill), 0600); err != nil {
		t.Fatal(err)
	}
	old := pickCapabilityPath
	t.Cleanup(func() { pickCapabilityPath = old })
	picked := make(chan bool, 1)
	pickCapabilityPath = func(_ *mygo.Window, directory bool, _ string) ([]string, error) {
		picked <- directory
		return []string{dir}, nil
	}
	tt := ui.NewTester(a.View, 1120, 800)
	tt.Frame()
	if err := tt.Click("add managed skill"); err != nil {
		t.Fatal(err)
	}
	waitCallback(t, posted)
	waitCallback(t, posted)
	if !<-picked || len(a.capabilities.config.Skills) != 2 {
		t.Fatal("directory import did not persist")
	}
	if a.capabilities.config.Skills[1].Enabled {
		t.Fatal("import connected automatically")
	}
	a.capabilities.tab = "mcp"
	tt.Frame()
	if err := tt.Click("add managed mcp"); err != nil {
		t.Fatal(err)
	}
	a.capabilities.name = "new-server"
	a.capabilities.url = "https://new.invalid/mcp"
	a.capabilities.values = "Authorization=Bearer new-fixture"
	tt.Frame()
	if err := tt.Click("save MCP config"); err != nil {
		t.Fatal(err)
	}
	waitCallback(t, posted)
	cfg, _, err := readCapabilityConfig(capabilityPath(a.capabilities.scope))
	if err != nil || len(cfg.MCP) != 3 || cfg.MCP[2].Enabled || cfg.MCP[2].Config.Headers["Authorization"] != "Bearer new-fixture" {
		t.Fatalf("editor config %+v %v", cfg, err)
	}
}
