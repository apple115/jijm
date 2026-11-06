package app

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"jijm/internal/claude"
)

type capabilityRuntime struct {
	generation      int
	scope           string
	skillsKey       string
	mcpKey          string
	requestedMCPKey string
	config          capabilityConfig
	servers         []claude.MCPServerStatus
	loaded          bool
	pending         bool
	request         int
	err             string
}

type capabilityManagerState struct {
	open         bool
	tab          string
	chatID       string
	scope        capabilityScope
	config       capabilityConfig
	revision     string
	loading      bool
	saving       bool
	seq          int
	err          string
	selected     string
	editor       bool
	originalName string
	name         string
	transport    string
	command      string
	url          string
	args         string
	values       string
	runtimes     map[string]*capabilityRuntime
	desired      map[string]capabilityConfig
}

type mcpSession interface {
	MCPStatus(int) error
	SetMCPServers(map[string]claude.MCPServerConfig, int) error
	ReconnectMCP(string, int) error
}

func (a *App) capabilityRuntimeFor(chat *chatState) *capabilityRuntime {
	if chat == nil {
		return nil
	}
	if a.capabilities.runtimes == nil {
		a.capabilities.runtimes = map[string]*capabilityRuntime{}
	}
	r := a.capabilities.runtimes[chat.meta.ID]
	if r == nil || r.generation != chat.generation {
		r = &capabilityRuntime{generation: chat.generation}
		a.capabilities.runtimes[chat.meta.ID] = r
	}
	return r
}

func (a *App) installChatCapabilities(chat *chatState, scope capabilityScope, cfg capabilityConfig) {
	r := a.capabilityRuntimeFor(chat)
	r.scope, r.skillsKey, r.mcpKey, r.config = scope.Key, cfg.skillsKey(), cfg.mcpKey(), cfg
	if desired, ok := a.capabilities.desired[scope.Key]; ok {
		r.config = desired
	}
}

// invalidateCapabilitySelection drops the old chat's editor and pending UI
// callbacks. Runtime state and saved choices remain owned by their scopes.
func (a *App) invalidateCapabilitySelection() {
	m := &a.capabilities
	*m = capabilityManagerState{seq: m.seq + 1, runtimes: m.runtimes, desired: m.desired}
}

// openCapabilities selects the inspector's capabilities tab and loads the
// active chat's scope. tab keeps the person's skills/mcp choice; an empty
// or unknown choice starts on skills.
func (a *App) openCapabilities(tab string) {
	chat := a.active()
	if chat == nil {
		return
	}
	m := &a.capabilities
	if m.saving {
		return
	}
	if tab != "mcp" {
		tab = "skills"
	}
	a.inspector.tab = inspectorCapabilities
	m.open, m.tab, m.chatID = true, tab, chat.meta.ID
	m.scope = a.capabilityScopeFor(chat)
	m.editor, m.selected, m.err = false, "", ""
	a.loadCapabilities()
}

func (a *App) loadCapabilities() {
	m := &a.capabilities
	if m.saving {
		return
	}
	m.loading, m.err = true, ""
	m.seq++
	seq, path := m.seq, capabilityPath(m.scope)
	go func() {
		cfg, revision, err := readCapabilityConfig(path)
		a.submit(func() {
			if a.capabilities.seq != seq {
				return
			}
			m := &a.capabilities
			m.loading = false
			if err != nil {
				m.err = err.Error()
				return
			}
			m.config, m.revision = cfg, revision
		})
	}()
}

func (a *App) saveCapabilities(cfg capabilityConfig) {
	m := &a.capabilities
	if m.loading || m.saving {
		return
	}
	m.saving, m.err = true, ""
	seq, scope, revision := m.seq, m.scope, m.revision
	go func() {
		nextRevision, err := saveCapabilityConfig(capabilityPath(scope), revision, cfg)
		a.submit(func() {
			m := &a.capabilities
			if m.seq == seq {
				m.saving = false
				if err != nil {
					m.err = err.Error()
				} else {
					m.config, m.revision, m.editor = cfg, nextRevision, false
				}
			}
			if err != nil {
				return
			}
			// A completed save still belongs to its captured scope after a
			// chat switch; only the editor callback was invalidated.
			if m.desired == nil {
				m.desired = map[string]capabilityConfig{}
			}
			m.desired[scope.Key] = cfg
			for _, chat := range a.chats {
				if a.capabilityScopeFor(chat).Key != scope.Key {
					continue
				}
				r := a.capabilityRuntimeFor(chat)
				r.config = cfg
				a.syncChatCapabilities(chat)
			}
		})
	}()
}

// Apply changes to existing sessions. Skill allowlists are launch options;
// replace only idle sessions, preserving their session ID and queued turns.
func (a *App) syncChatCapabilities(chat *chatState) {
	if chat == nil || chat.orch == nil || chat.orchStarting {
		return
	}
	r := a.capabilityRuntimeFor(chat)
	if r.scope != a.capabilityScopeFor(chat).Key {
		return
	}
	if r.skillsKey != r.config.skillsKey() {
		if chat.orchWorking || chat.orchActing || chat.sending || chat.orchQueued > 0 || len(chat.pending) > 0 {
			if r.mcpKey != r.config.mcpKey() && !r.pending {
				a.requestMCP(chat, "apply", "")
			}
			return
		}
		a.restartChatOrchestrator(chat)
		return
	}
	if r.mcpKey != r.config.mcpKey() && !r.pending {
		a.requestMCP(chat, "apply", "")
	}
}

func (a *App) requestMCP(chat *chatState, action, name string) {
	if chat == nil {
		return
	}
	if chat.orch == nil {
		a.startChatOrchestrator(chat)
		return
	}
	r := a.capabilityRuntimeFor(chat)
	if r.pending {
		return
	}
	if action == "status" && r.mcpKey != r.config.mcpKey() {
		action = "apply"
	}
	control, ok := chat.orch.(mcpSession)
	if !ok {
		r.err = "当前 sidecar 不支持 MCP 管理"
		return
	}
	r.request++
	r.pending, r.err = true, ""
	r.requestedMCPKey = ""
	if action == "apply" {
		r.requestedMCPKey = r.config.mcpKey()
	}
	request, gen, servers := r.request, chat.generation, r.config.mcpServers()
	go func() {
		var err error
		switch action {
		case "apply":
			err = control.SetMCPServers(servers, request)
		case "reconnect":
			err = control.ReconnectMCP(name, request)
		default:
			err = control.MCPStatus(request)
		}
		if err != nil {
			a.submit(func() {
				if chat.generation != gen || r.request != request {
					return
				}
				r.pending, r.err = false, err.Error()
			})
		}
	}()
}

func (a *App) onMCPCapability(chat *chatState, message claude.Message) {
	r := a.capabilityRuntimeFor(chat)
	if (message.RequestID != 0 && message.RequestID != r.request) || (message.RequestID == 0 && r.pending) {
		return
	}
	if message.Type == "error" {
		r.pending, r.err = false, message.Error
		return
	}
	r.pending, r.loaded = false, true
	r.servers = append([]claude.MCPServerStatus(nil), message.Servers...)
	r.err = strings.Join(message.Errors, "\n")
	if r.requestedMCPKey != "" {
		r.mcpKey, r.requestedMCPKey = r.requestedMCPKey, ""
	}
	if desired, ok := a.capabilities.desired[r.scope]; ok && (r.skillsKey != desired.skillsKey() || r.mcpKey != desired.mcpKey()) {
		a.syncChatCapabilities(chat)
	}
}

func (a *App) refreshManagedCapabilities() {
	chat := a.chatByID(a.capabilities.chatID)
	if chat == nil {
		return
	}
	a.loadCapabilities()
	a.requestMCP(chat, "status", "")
	if refresh, ok := chat.orch.(interface{ RefreshCapabilities() error }); ok {
		gen, seq := chat.generation, a.capabilities.seq
		go func() {
			if err := refresh.RefreshCapabilities(); err != nil {
				a.submit(func() {
					if chat.generation == gen && a.capabilities.seq == seq && a.capabilities.chatID == chat.meta.ID {
						a.capabilities.err = err.Error()
					}
				})
			}
		}()
	}
}

var pickCapabilityPath = func(win *mygo.Window, directory bool, start string) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: directory, DefaultPath: start, ShowHiddenFiles: true})
}

func (a *App) browseCapabilityPath(skill bool) {
	m := &a.capabilities
	if m.saving || m.loading {
		return
	}
	m.loading, m.err = true, ""
	seq, start := m.seq, m.scope.Path
	go func() {
		paths, err := pickCapabilityPath(a.win, skill, start)
		var imported managedSkill
		if err == nil && len(paths) > 0 && skill {
			imported, err = importManagedSkill(paths[0])
		}
		a.submit(func() {
			m := &a.capabilities
			if m.seq != seq {
				return
			}
			m.loading = false
			if err != nil {
				m.err = err.Error()
				return
			}
			if len(paths) == 0 {
				return
			}
			if !skill {
				m.command = paths[0]
				return
			}
			cfg := cloneCapabilityConfig(m.config)
			for _, item := range cfg.Skills {
				if item.ID == imported.ID {
					m.err = "此 Skill 已添加"
					return
				}
			}
			cfg.Skills = append(cfg.Skills, imported)
			m.selected = "skill:" + imported.ID
			a.saveCapabilities(cfg)
		})
	}()
}

func cloneCapabilityConfig(cfg capabilityConfig) capabilityConfig {
	cfg.Skills = append([]managedSkill(nil), cfg.Skills...)
	cfg.MCP = append([]managedMCP(nil), cfg.MCP...)
	return cfg
}

func (a *App) toggleManagedSkill(id string) {
	cfg := cloneCapabilityConfig(a.capabilities.config)
	for i := range cfg.Skills {
		if cfg.Skills[i].ID == id {
			cfg.Skills[i].Enabled = !cfg.Skills[i].Enabled
		}
	}
	a.saveCapabilities(cfg)
}

func (a *App) toggleManagedMCP(name string) {
	cfg := cloneCapabilityConfig(a.capabilities.config)
	for i := range cfg.MCP {
		if cfg.MCP[i].Name == name {
			cfg.MCP[i].Enabled = !cfg.MCP[i].Enabled
		}
	}
	a.saveCapabilities(cfg)
}

func (a *App) removeManagedCapability() {
	m := &a.capabilities
	cfg := cloneCapabilityConfig(m.config)
	for i, skill := range cfg.Skills {
		if m.selected == "skill:"+skill.ID {
			cfg.Skills = append(cfg.Skills[:i], cfg.Skills[i+1:]...)
			a.saveCapabilities(cfg)
			return
		}
	}
	for i, server := range cfg.MCP {
		if m.selected == "mcp:"+server.Name {
			cfg.MCP = append(cfg.MCP[:i], cfg.MCP[i+1:]...)
			a.saveCapabilities(cfg)
			return
		}
	}
}

func decodeCapabilityValues(raw string) (map[string]string, error) {
	result := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, "\x00\r\n") {
			return nil, errors.New("凭据格式：每行 KEY=value")
		}
		if _, exists := result[key]; exists {
			return nil, errors.New("凭据键重复")
		}
		result[key] = value
	}
	return result, nil
}

func (a *App) saveMCPEditor() {
	m := &a.capabilities
	values, err := decodeCapabilityValues(m.values)
	if err != nil {
		m.err = err.Error()
		return
	}
	server := managedMCP{Name: strings.TrimSpace(m.name), Config: claude.MCPServerConfig{Type: m.transport}}
	if m.transport == "stdio" {
		server.Config.Command, server.Config.Env = m.command, values
		if m.args != "" {
			server.Config.Args = strings.Split(strings.ReplaceAll(m.args, "\r\n", "\n"), "\n")
		}
	} else {
		server.Config.URL, server.Config.Headers = strings.TrimSpace(m.url), values
	}
	cfg := cloneCapabilityConfig(m.config)
	found := false
	for i, old := range cfg.MCP {
		if old.Name == m.originalName {
			server.Enabled = old.Enabled
			cfg.MCP[i] = server
			found = true
			break
		}
	}
	if !found {
		cfg.MCP = append(cfg.MCP, server)
	}
	if err := validateCapabilityConfig(cfg); err != nil {
		m.err = err.Error()
		return
	}
	m.selected = "mcp:" + server.Name
	a.saveCapabilities(cfg)
}

func capabilityBundleParent(scope capabilityScope) string {
	return filepath.Join(filepath.Dir(capabilityPath(scope)), "runtime")
}
