package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/claude"
)

type projectSwitchSession struct {
	messages    chan claude.Message
	turns       chan string
	closed      atomic.Int32
	interrupted atomic.Int32
	once        sync.Once
}

func newProjectSwitchSession() *projectSwitchSession {
	return &projectSwitchSession{messages: make(chan claude.Message, 16), turns: make(chan string, 16)}
}

func (s *projectSwitchSession) Turn(_ context.Context, text string, _ ...claude.Image) error {
	s.turns <- text
	return nil
}
func (s *projectSwitchSession) Interrupt(context.Context) error {
	s.interrupted.Add(1)
	return nil
}
func (s *projectSwitchSession) SetModel(string, int) error    { return nil }
func (s *projectSwitchSession) Events() <-chan claude.Message { return s.messages }
func (s *projectSwitchSession) Close() error {
	s.closed.Add(1)
	s.once.Do(func() { close(s.messages) })
	return nil
}

type projectSwitchStart struct {
	opts    claude.Options
	session *projectSwitchSession
}

func projectSwitchFixture(t *testing.T) (*App, *chatState, chan func(), chan projectSwitchStart) {
	t.Helper()
	settingsFile(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	a := New("")
	a.cwd = t.TempDir()
	a.projects = []Project{{ID: "project-a", Name: "A", Path: filepath.Join(a.cwd, "a")},
		{ID: "project-b", Name: "B", Path: filepath.Join(a.cwd, "b")}}
	a.projectsLoaded, a.chatsLoaded = true, true
	a.runCtx = context.Background()
	c := newChatState("A conversation", "project-a")
	c.meta.SessionID = "session-a"
	c.items = []ChatItem{{ID: "user-a", Kind: ChatUser, Text: "only A knows this"}}
	c.generation, c.orchProjectID = 7, c.meta.ProjectID
	c.orch = newProjectSwitchSession()
	a.chats = []*chatState{c}
	a.loadActiveMirror(c)
	a.installChatCapabilities(c, a.capabilityScopeFor(c), capabilityConfig{Version: 1})
	posted := make(chan func(), 128)
	a.post = func(fn func()) { posted <- fn }
	started := make(chan projectSwitchStart, 16)
	old := startSidecar
	startSidecar = func(_ context.Context, opts claude.Options) (claudeSession, error) {
		s := newProjectSwitchSession()
		started <- projectSwitchStart{opts: opts, session: s}
		return s, nil
	}
	t.Cleanup(func() {
		a.stopping = true
		for _, chat := range a.chats {
			a.stopChat(chat)
		}
		startSidecar = old
		waitSettings()
	})
	return a, c, posted, started
}

func waitProjectSwitchStart(t *testing.T, started <-chan projectSwitchStart) projectSwitchStart {
	t.Helper()
	select {
	case call := <-started:
		return call
	case <-time.After(2 * time.Second):
		t.Fatal("target chat did not start its sidecar")
		return projectSwitchStart{}
	}
}

func TestProjectChatSwitchStartsFreshAndRestoresSource(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	source := first.orch.(*projectSwitchSession)
	a.draft = "unsent A draft"
	a.draftImages = []ChatImage{{Name: "a.png", MediaType: "image/png", Data: []byte("A")}}
	first.commands = []claude.SlashCommand{{Name: "a-command"}}
	first.commandsLoaded = true
	first.models = []claude.ModelInfo{{Value: "a-model"}}
	first.modelsLoaded = true
	first.composer.slashOpen = true
	first.meta.Model, first.meta.Effort = "a-model", "high"
	scope := a.capabilityScopeFor(first)
	cfg := fixtureCapabilityConfig(t)
	if _, err := saveCapabilityConfig(capabilityPath(scope), "", cfg); err != nil {
		t.Fatal(err)
	}
	a.installChatCapabilities(first, scope, cfg)
	runtime := a.capabilityRuntimeFor(first)
	runtime.servers = []claude.MCPServerStatus{{Name: "a-server", Status: "connected"}}
	a.capabilities.open, a.capabilities.chatID, a.capabilities.scope = true, first.meta.ID, scope
	a.capabilities.config, a.capabilities.selected = cfg, "skill:fixture"
	original := first.meta
	a.runs = []Run{{ID: "a-run", ChatID: first.meta.ID, Project: first.meta.ProjectID, Cwd: a.projects[0].Path, Status: "working"}}

	a.selectProject("project-b")
	second := a.active()
	call := waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	if second == first || len(a.chats) != 2 || second.meta.ProjectID != "project-b" {
		t.Fatalf("project switch did not create an independent chat: %+v", a.chatMetas())
	}
	if call.opts.Resume != "" || call.opts.Cwd != a.projects[1].Path ||
		!strings.Contains(call.opts.SystemPrompt, "jijm.chat="+second.meta.ID) ||
		strings.Contains(call.opts.SystemPrompt, "jijm.chat="+first.meta.ID) ||
		strings.Contains(call.opts.SystemPrompt, "only A knows this") {
		t.Fatalf("target launch reused the source environment: %+v", call.opts)
	}
	if len(call.opts.MCPServers) != 0 || len(call.opts.ManagedSkills) != 0 || call.opts.Model != "" || call.opts.Effort != "" {
		t.Fatalf("target inherited source capabilities/model: %+v", call.opts)
	}
	if first.meta != original || first.generation != 7 || first.orch != source || source.closed.Load() != 0 || source.interrupted.Load() != 0 {
		t.Fatal("switch modified or stopped the source session")
	}
	if len(first.items) != 2 || first.items[0].Text != "only A knows this" || first.items[1].RunID != "a-run" || len(a.runs) != 1 {
		t.Fatalf("source conversation or worker card lost: %+v", first.items)
	}
	if a.draft != "" || len(a.draftImages) != 0 || len(a.chat) != 0 || len(second.pending) != 0 || second.meta.SessionID != "" ||
		len(second.commands) != 0 || len(second.models) != 0 || second.composer.slashOpen || a.capabilities.open || a.capabilities.chatID != "" {
		t.Fatal("target inherited source conversation, composer or editor state")
	}
	if a.capabilityRuntimeFor(first) != runtime || len(a.capabilityRuntimeFor(second).servers) != 0 {
		t.Fatal("MCP runtime moved between chats")
	}
	if len(source.turns) != 0 || len(call.session.turns) != 0 {
		t.Fatal("selecting a project sent a message")
	}
	waitSettings()
	if got := loadSettings(); got.SessionID != "" || got.ActiveChat != second.meta.ID || got.SelectedProject != "project-b" {
		t.Fatalf("fresh target settings retained source session: %+v", got)
	}

	gen := second.generation
	a.selectProject("project-b")
	a.selectProject("project-a")
	if a.active() != first || a.draft != "unsent A draft" || len(a.draftImages) != 1 || first.orch != source {
		t.Fatal("return to A did not restore its original chat and composer")
	}
	a.selectProject("project-a")
	if len(a.chats) != 2 || second.generation != gen || len(started) != 0 {
		t.Fatal("repeat selection or return created an unnecessary session")
	}
	waitSettings()
	if got := loadSettings(); got.SessionID != "session-a" || got.ActiveChat != first.meta.ID || got.SelectedProject != "project-a" {
		t.Fatalf("source selection did not restore its own settings: %+v", got)
	}
}

func TestProjectChatSwitchKeepsBusySourceAndQueuedTurns(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	source := first.orch.(*projectSwitchSession)
	first.orchWorking, first.sending, first.flushing, first.orchActing = true, true, true, true
	first.sendingGen, first.flushingGen, first.orchQueued = first.generation, first.generation, 2
	first.pending = []pendingTurn{{id: "queued-a", text: "continue A"}}
	a.mirrorActive(first)
	a.selectProject("project-b")
	call := waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	if a.active() == first || a.orchWorking || a.sending || a.orchActing || a.orchQueued != 0 {
		t.Fatal("B mirrored the busy source")
	}
	if !first.orchWorking || !first.sending || !first.flushing || !first.orchActing || first.orchQueued != 2 ||
		first.generation != 7 || first.pending[0].text != "continue A" || first.orch != source ||
		source.closed.Load() != 0 || source.interrupted.Load() != 0 || len(call.session.turns) != 0 {
		t.Fatal("switch changed A's in-flight work or moved its queue")
	}
}

func TestProjectChatSwitchWhileSourceStartsFlushesOnlySource(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	_ = first.orch.Close()
	first.orch = nil
	first.pending = []pendingTurn{{id: "pending-a", text: "queued for A"}}
	first.items = append(first.items, ChatItem{ID: "pending-a", Kind: ChatUser, Text: "queued for A"})
	a.startChatOrchestrator(first)
	source := waitProjectSwitchStart(t, started)
	// The startup callback is already queued, but has not installed A yet.
	a.selectProject("project-b")
	second := a.active()
	target := waitProjectSwitchStart(t, started)
	waitPosted(t, posted, func() bool { return first.orch != nil && second.orch != nil && !first.flushing })
	waitTurn(t, source.session.turns, "queued for A")
	if source.opts.Resume != "session-a" || target.opts.Resume != "" || len(target.session.turns) != 0 ||
		first.meta.ProjectID != "project-a" || a.active() != second || len(second.items) != 0 || source.session.closed.Load() != 0 {
		t.Fatal("delayed source startup crossed the project boundary")
	}
}

func TestProjectChatSwitchResumesOnlyTheExistingTarget(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	second := newChatState("B conversation", "project-b")
	second.meta.SessionID = "session-b"
	second.items = []ChatItem{{ID: "user-b", Kind: ChatUser, Text: "B history"}}
	second.draft = "B draft"
	a.chats = append(a.chats, second)
	a.selectProject("project-b")
	call := waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	if a.active() != second || len(a.chats) != 2 || call.opts.Resume != "session-b" || a.draft != "B draft" || a.chat[0].Text != "B history" {
		t.Fatalf("target did not resume its own chat: %+v", a.chatMetas())
	}
	if first.meta.SessionID != "session-a" || first.meta.ProjectID != "project-a" {
		t.Fatal("resuming B changed A")
	}
}

func TestProjectChatSwitchLateEventsKeepSourceTargets(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	source := first.orch.(*projectSwitchSession)
	notifications := &fakeNotifications{access: notificationAuthorized}
	a.notifications.service = notifications
	a.windowActive = func() bool { return false }
	go a.readChatOrchestrator(first, source, first.generation)
	a.selectProject("project-b")
	second := a.active()
	waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	for _, message := range []claude.Message{
		{Type: "ready", SessionID: "session-a-updated"},
		{Type: "event", Event: json.RawMessage(`{"type":"assistant","uuid":"late-a","message":{"content":[{"type":"text","text":"A changed [code](src/a.go)"}]}}`)},
		{Type: "commands", Commands: []claude.SlashCommand{{Name: "late-a-command"}}},
		{Type: "mcp_status", Servers: []claude.MCPServerStatus{{Name: "late-a-server", Status: "connected"}}},
		{Type: "turn_end"},
	} {
		source.messages <- message
		waitCallback(t, posted)
	}
	notificationPost(t, posted)
	if len(first.items) != 2 || first.meta.SessionID != "session-a-updated" || len(first.commands) != 1 || len(a.capabilityRuntimeFor(first).servers) != 1 {
		t.Fatal("background events did not reach their source chat")
	}
	origin := first.items[1].FileOrigin
	if origin.chatID != first.meta.ID || origin.projectID != "project-a" || origin.target.root != a.projects[0].Path {
		t.Fatalf("late source file link points at the target: %+v", origin)
	}
	_, shown := notifications.snapshot()
	if len(shown) != 1 || shown[0].ID != notificationID(notificationTarget{Chat: first.meta.ID, Project: "project-a"}) {
		t.Fatalf("background notification lost source target: %+v", shown)
	}
	waitSettings()
	if a.active() != second || a.sessionID != "" || loadSettings().SessionID != "" || len(a.chat) != 0 ||
		len(second.commands) != 0 || len(a.capabilityRuntimeFor(second).servers) != 0 {
		t.Fatal("late source events contaminated B or its saved session")
	}
	// A callback queued before closing A must fail its per-chat generation check.
	source.messages <- claude.Message{Type: "ready", SessionID: "closed-a"}
	var late func()
	select {
	case late = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("source event was not queued")
	}
	a.deleteChat(first.meta.ID)
	late()
	if first.meta.SessionID != "session-a-updated" || a.active() != second || a.sessionID != "" {
		t.Fatal("closed source callback was applied")
	}
}

func TestProjectChatSwitchPersistsAndReloadsProjectChatMapping(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	store := &chatDocStore{}
	a.docsOverride = store
	a.selectProject("project-b")
	second := a.active()
	waitProjectSwitchStart(t, started)
	waitPosted(t, posted, func() bool { return !a.chatsSaving && second.orch != nil })
	loaded, version, err := LoadChats(context.Background(), store)
	if err != nil || len(loaded) != 2 || loaded[0] != first.meta || loaded[1] != second.meta {
		t.Fatalf("project/chat/session mappings were not saved: %+v, %v", loaded, err)
	}
	waitSettings()
	saved := loadSettings()
	// Even stale legacy settings must not seed a fresh B from a nonempty doc.
	saved.SessionID = "session-a"
	restored := New("")
	restored.post = func(fn func()) { posted <- fn }
	restored.restoreSettings(saved)
	restored.projects, restored.projectsLoaded = cloneProjects(a.projects), true
	path := filepath.Join(localProjectDir(claudeConfigDir(), a.projects[0].Path), "session-a.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"type":"user","uuid":"history-a","message":{"role":"user","content":"restored A history"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restored.applyLoadedChats(loaded, version)
	waitPosted(t, posted, func() bool { return len(restored.chatByID(first.meta.ID).items) > 0 })
	if restored.activeChatID != second.meta.ID || restored.active().meta.SessionID != "" || len(restored.chat) != 0 {
		t.Fatal("restart restored source session/history into B")
	}
	restored.selectProject("project-a")
	if restored.activeChatID != first.meta.ID || restored.sessionID != "session-a" || restored.chat[0].Text != "restored A history" {
		t.Fatal("return to A after restart did not restore its independent history")
	}
	restored.selectProject("project-b")
	if len(restored.chats) != 2 || restored.sessionID != "" || len(restored.chat) != 0 {
		t.Fatal("document restoration changed project ownership")
	}
}

func TestProjectChatSwitchLateHistoryRemainsInSource(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	first.items = nil
	req := a.beginChatHistory(first)
	if req == nil {
		t.Fatal("source replay did not begin")
	}
	a.selectProject("project-b")
	second := a.active()
	waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	a.applyChatHistory(req, []ChatItem{{ID: "history-a", Kind: ChatAssistant, Text: "A history"}}, nil)
	if len(first.items) != 1 || first.items[0].FileOrigin.projectID != "project-a" || len(second.items) != 0 || len(a.chat) != 0 {
		t.Fatal("late source transcript was lost or applied to B")
	}
}

func TestProjectChatSwitchDiscardedStartupDoesNotInstall(t *testing.T) {
	for _, stop := range []string{"delete", "shutdown", "cancel"} {
		t.Run(stop, func(t *testing.T) {
			a, first, posted, started := projectSwitchFixture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a.runCtx = ctx
			a.selectProject("project-b")
			second := a.active()
			call := waitProjectSwitchStart(t, started)
			switch stop {
			case "delete":
				a.deleteChat(second.meta.ID)
			case "shutdown":
				a.stopping = true
			case "cancel":
				cancel()
			}
			waitCallback(t, posted)
			if second.orch != nil || call.session.closed.Load() == 0 || len(call.session.turns) != 0 || first.meta.ProjectID != "project-a" {
				t.Fatal("discarded startup installed or sent a turn")
			}
		})
	}
}

func TestProjectChatSwitchStartupFailureStaysWithTarget(t *testing.T) {
	a, first, posted, _ := projectSwitchFixture(t)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		return nil, errors.New("fixture startup failed")
	}
	a.selectProject("project-b")
	second := a.active()
	a.selectProject("project-a")
	waitCallback(t, posted)
	if second.orchStarting || second.orchErr != "fixture startup failed" || len(second.items) != 1 ||
		a.active() != first || a.orchErr != "" || len(first.items) != 1 || first.meta.SessionID != "session-a" {
		t.Fatal("background target startup failure changed the source chat")
	}
}

func TestProjectChatSwitchBeforeEmptyDocumentKeepsLegacySourceMapping(t *testing.T) {
	settingsFile(t)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	a := New("")
	first := a.active()
	a.restoreSettings(settingsState{SelectedProject: "project-a", SessionID: "legacy-a"})
	a.projects = []Project{{ID: "project-a", Path: "/fixture/a"}, {ID: "project-b", Path: "/fixture/b"}}
	a.projectsLoaded = true
	a.selectProject("project-b")
	second := a.active()
	a.applyLoadedChats(nil, 0)
	if a.active() != second || second.meta.ProjectID != "project-b" || second.meta.SessionID != "" {
		t.Fatal("the empty document restored legacy A into B")
	}
	a.selectProject("project-a")
	if a.active() != first || first.meta.ProjectID != "project-a" || first.meta.SessionID != "legacy-a" || len(a.chats) != 2 {
		t.Fatalf("legacy source project/session mapping was lost: %+v", a.chatMetas())
	}
}

func TestProjectChatSwitchCapabilityCallbacksStayInScope(t *testing.T) {
	a, first, posted, started := projectSwitchFixture(t)
	scope := a.capabilityScopeFor(first)
	cfg := capabilityConfig{Version: 1, MCP: []managedMCP{{Name: "a-server", Config: claude.MCPServerConfig{Type: "http", URL: "https://a.invalid/mcp"}}}}
	a.capabilities.chatID, a.capabilities.scope = first.meta.ID, scope
	a.capabilities.open = true
	a.loadCapabilities()
	var loaded func()
	select {
	case loaded = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("capability read did not complete")
	}
	a.selectProject("project-b")
	second := a.active()
	waitProjectSwitchStart(t, started)
	waitCallback(t, posted)
	loaded()
	if a.capabilities.chatID != "" || a.capabilities.open || a.capabilities.config.Version != 0 {
		t.Fatal("old capability read repopulated the target editor")
	}
	a.selectProject("project-a")
	a.capabilities.chatID, a.capabilities.scope = first.meta.ID, scope
	a.saveCapabilities(cfg)
	var saved func()
	select {
	case saved = <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("capability save did not complete")
	}
	a.selectProject("project-b")
	saved()
	if a.capabilities.chatID != "" || a.capabilities.config.Version != 0 ||
		!reflect.DeepEqual(a.capabilities.desired[scope.Key], cfg) ||
		!reflect.DeepEqual(a.capabilityRuntimeFor(first).config, cfg) || len(a.capabilityRuntimeFor(second).config.MCP) != 0 {
		t.Fatal("completed source capability save affected B or lost A's configuration")
	}
}
