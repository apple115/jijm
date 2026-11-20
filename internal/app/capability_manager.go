package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"jijm/internal/claude"
	"jijm/internal/host"
	"jijm/internal/remote"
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
	reports         int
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
	modelOpen    bool
	editor       bool
	remote       bool
	unsupported  bool
	skillEditor  bool
	skillDir     string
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
	if chat := a.chatByID(m.chatID); chat != nil && a.chatIsRemote(chat) {
		a.loadRemoteCapabilities(chat)
		return
	}
	m.remote, m.unsupported = false, false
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
	if chat := a.chatByID(m.chatID); chat != nil && a.chatIsRemote(chat) {
		a.saveRemoteCapabilities(chat, cfg)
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
				if a.chatIsRemote(chat) || a.capabilityScopeFor(chat).Key != scope.Key {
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
	if a.chatIsRemote(chat) {
		a.requestRemoteMCP(chat, action, name)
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
		a.flushMCPReport(chat, r.err)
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
				a.flushMCPReport(chat, r.err)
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
		a.flushMCPReport(chat, r.err)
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
	a.flushMCPReport(chat, r.err)
}

var pickCapabilityPath = func(win *mygo.Window, directory bool, start string) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: directory, DefaultPath: start, ShowHiddenFiles: true})
}

func (a *App) browseCapabilityPath(skill bool) {
	m := &a.capabilities
	if m.saving || m.loading {
		return
	}
	if chat := a.chatByID(m.chatID); chat != nil && a.chatIsRemote(chat) {
		if !skill {
			m.err = "远端 MCP 可执行文件请在编辑器里直接填写 host 上的绝对路径"
			return
		}
		m.skillEditor, m.skillDir = true, m.scope.Path
		m.err = ""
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

const remoteCapabilityTimeout = 20 * time.Second

const (
	remoteCapabilitiesUnsupported = "host 版本过旧，不支持远端 Skills / MCP 管理，请升级 host"
	remoteChatRestartUnsupported  = "host 版本过旧，不支持重启远端编排器，请升级 host"
	remoteFilesSearchUnsupported  = "host 版本过旧，不支持远端 @ 文件检索，请升级 host"
)

func (a *App) remoteCapabilityHost(chat *chatState) (*host.RemoteHost, *remoteChatLink, string) {
	l, why := remoteChatSession{app: a, chat: chat}.link()
	if l == nil {
		return nil, nil, why
	}
	if !l.HelloSeen() {
		return nil, nil, "host 未连接"
	}
	return host.NewRemoteHost(chat.meta.HostID, l, l.Caps()), l, ""
}

func remoteCapabilityError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, host.ErrOutdated) {
		return remoteCapabilitiesUnsupported
	}
	if errors.Is(err, host.ErrCapabilityStale) {
		return "配置已被其它窗口修改，请刷新后重试"
	}
	if errors.Is(err, host.ErrCapabilityInvalid) {
		message := err.Error()
		prefix := host.ErrCapabilityInvalid.Error() + ": "
		return strings.TrimPrefix(message, prefix)
	}
	var protocol *remote.ProtocolError
	if errors.As(err, &protocol) {
		if protocol.Code == "unsupported" ||
			(protocol.Code == "bad_request" && strings.Contains(protocol.Message, "unknown method")) {
			return remoteCapabilitiesUnsupported
		}
	}
	return err.Error()
}

func (a *App) loadRemoteCapabilities(chat *chatState) {
	m := &a.capabilities
	m.remote = true
	m.loading, m.err, m.unsupported = true, "", false
	m.seq++
	seq := m.seq
	h, _, why := a.remoteCapabilityHost(chat)
	if h == nil {
		m.loading = false
		m.err = why
		return
	}
	if !h.Capabilities().CanManage() {
		m.loading, m.unsupported = false, true
		m.err = remoteCapabilitiesUnsupported
		return
	}
	chatID, gen := chat.meta.ID, chat.generation
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCapabilityTimeout)
		defer cancel()
		snapshot, err := h.Capabilities().Load(ctx, chatID)
		a.submit(func() {
			if a.capabilities.seq != seq {
				return
			}
			m := &a.capabilities
			m.loading = false
			if err != nil {
				if errors.Is(err, host.ErrOutdated) {
					m.unsupported = true
				}
				m.err = remoteCapabilityError(err)
				return
			}
			if current := a.chatByID(chatID); current == nil || current.generation != gen || !a.chatIsRemote(current) {
				return
			}
			cfg := capabilityConfigFromSnapshot(snapshot)
			m.config, m.revision = cfg, snapshot.Revision
			m.unsupported = false
			if snapshot.ScopeLabel != "" {
				m.scope.Label = snapshot.ScopeLabel
			}
			if snapshot.ScopePath != "" {
				m.scope.Path = snapshot.ScopePath
			}
			r := a.capabilityRuntimeFor(chat)
			r.scope, r.config = m.scope.Key, cfg
			r.skillsKey, r.mcpKey = cfg.skillsKey(), cfg.mcpKey()
			applyRemoteMCPStatus(r, snapshot)
			a.mirrorActive(chat)
		})
	}()
}

func (a *App) saveRemoteCapabilities(chat *chatState, cfg capabilityConfig) {
	m := &a.capabilities
	h, _, why := a.remoteCapabilityHost(chat)
	if h == nil {
		m.err = why
		return
	}
	if !h.Capabilities().CanManage() {
		m.unsupported = true
		m.err = remoteCapabilitiesUnsupported
		return
	}
	m.saving, m.err = true, ""
	seq, chatID, gen, scopeKey := m.seq, chat.meta.ID, chat.generation, m.scope.Key
	revision := m.revision
	save := host.CapabilitySave{Revision: revision, Skills: managedSkillsToWire(cfg.Skills), MCP: managedMCPToWire(cfg.MCP)}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCapabilityTimeout)
		defer cancel()
		snapshot, err := h.Capabilities().Save(ctx, chatID, save)
		a.submit(func() {
			m := &a.capabilities
			if m.seq == seq {
				m.saving = false
				if err != nil {
					if errors.Is(err, host.ErrOutdated) {
						m.unsupported = true
					}
					m.err = remoteCapabilityError(err)
					return
				}
				m.config, m.revision, m.editor = cfg, snapshot.Revision, false
			}
			if err != nil {
				return
			}
			if current := a.chatByID(chatID); current == nil || current.generation != gen || !a.chatIsRemote(current) {
				return
			}
			r := a.capabilityRuntimeFor(chat)
			if r.scope != scopeKey {
				return
			}
			r.config = cfg
			r.loaded, r.pending = snapshot.MCPLoaded, snapshot.MCPPending
			r.servers = mcpStatusesFromSnapshot(snapshot)
			if !snapshot.MCPPending && snapshot.MCPLoaded {
				r.mcpKey = cfg.mcpKey()
			}
			if a.capabilities.open && a.capabilities.chatID == chatID {
				a.refreshRemoteCapabilitiesLater(chat, seq)
			}
		})
	}()
}

func (a *App) refreshRemoteCapabilitiesLater(chat *chatState, seq int) {
	chatID := chat.meta.ID
	go func() {
		time.Sleep(750 * time.Millisecond)
		a.submit(func() {
			m := &a.capabilities
			if !m.open || m.chatID != chatID || m.saving || m.seq != seq {
				return
			}
			a.loadCapabilities()
		})
	}()
}

func (a *App) requestRemoteMCP(chat *chatState, action, name string) {
	r := a.capabilityRuntimeFor(chat)
	h, _, why := a.remoteCapabilityHost(chat)
	if h == nil {
		r.err = why
		return
	}
	if !h.Capabilities().CanManage() {
		r.err = remoteCapabilitiesUnsupported
		return
	}
	if r.pending {
		return
	}
	r.pending, r.err = true, ""
	chatID, gen := chat.meta.ID, chat.generation
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCapabilityTimeout)
		defer cancel()
		err := h.Capabilities().MCP(ctx, chatID, action, name)
		a.submit(func() {
			if current := a.chatByID(chatID); current == nil || current.generation != gen {
				return
			}
			r := a.capabilityRuntimeFor(chat)
			r.pending = false
			if err != nil {
				r.err = remoteCapabilityError(err)
				return
			}
			if a.capabilities.open && a.capabilities.chatID == chatID {
				a.loadCapabilities()
			}
		})
	}()
}

func (a *App) browseRemoteSkill(chat *chatState, dir string) {
	m := &a.capabilities
	h, _, why := a.remoteCapabilityHost(chat)
	if h == nil {
		m.err = why
		return
	}
	if !h.Capabilities().CanManage() {
		m.unsupported = true
		m.err = remoteCapabilitiesUnsupported
		return
	}
	m.loading, m.err = true, ""
	seq, chatID := m.seq, chat.meta.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), remoteCapabilityTimeout)
		defer cancel()
		skill, err := h.Capabilities().ImportSkill(ctx, chatID, dir)
		a.submit(func() {
			m := &a.capabilities
			if m.seq != seq {
				return
			}
			m.loading = false
			if err != nil {
				m.err = remoteCapabilityError(err)
				return
			}
			cfg := cloneCapabilityConfig(m.config)
			for _, item := range cfg.Skills {
				if item.ID == skill.ID {
					m.err = "此 Skill 已添加"
					return
				}
			}
			cfg.Skills = append(cfg.Skills, managedSkillFromWire(skill))
			m.selected, m.skillEditor = "skill:"+skill.ID, false
			a.saveCapabilities(cfg)
		})
	}()
}

func (a *App) ChatCapabilities(chatID string) (remote.CapabilitySnapshot, error) {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.CapabilitySnapshot{}, remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.CapabilitySnapshot{}, remote.ErrUnsupported
	}
	scope := a.capabilityScopeFor(c)
	cfg, revision, err := readCapabilityConfig(capabilityPath(scope))
	snapshot := a.capabilitySnapshotFor(c, scope, cfg, revision)
	if err != nil {
		snapshot.Error = err.Error()
	}
	return snapshot, nil
}

func (a *App) SaveChatCapabilities(chatID string, save remote.CapabilitySave) (remote.CapabilitySnapshot, error) {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.CapabilitySnapshot{}, remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.CapabilitySnapshot{}, remote.ErrUnsupported
	}
	scope := a.capabilityScopeFor(c)
	if scope.Key == "" || capabilityPath(scope) == "" {
		return remote.CapabilitySnapshot{}, fmt.Errorf("%w: capability storage unavailable", host.ErrCapabilityInvalid)
	}
	cfg := capabilityConfigFromSnapshot(remote.CapabilitySnapshot{Skills: save.Skills, MCP: save.MCP})
	if err := validateCapabilityConfig(cfg); err != nil {
		return remote.CapabilitySnapshot{}, fmt.Errorf("%w: %v", host.ErrCapabilityInvalid, err)
	}
	revision, err := saveCapabilityConfig(capabilityPath(scope), save.Revision, cfg)
	if err != nil {
		if strings.Contains(err.Error(), "配置已被其它窗口修改") {
			return remote.CapabilitySnapshot{}, fmt.Errorf("%w: %v", host.ErrCapabilityStale, err)
		}
		return remote.CapabilitySnapshot{}, fmt.Errorf("%w: %v", host.ErrCapabilityInvalid, err)
	}
	a.applySavedCapabilities(c, scope, cfg, revision)
	return a.ChatCapabilities(chatID)
}

func (a *App) applySavedCapabilities(c *chatState, scope capabilityScope, cfg capabilityConfig, revision string) {
	if a.capabilities.desired == nil {
		a.capabilities.desired = map[string]capabilityConfig{}
	}
	a.capabilities.desired[scope.Key] = cfg
	if a.capabilities.chatID == c.meta.ID {
		a.capabilities.config, a.capabilities.revision = cfg, revision
	}
	for _, chat := range a.chats {
		if chat == nil || chat == c {
			continue
		}
		if a.chatIsRemote(chat) || a.capabilityScopeFor(chat).Key != scope.Key {
			continue
		}
		a.capabilityRuntimeFor(chat).config = cfg
		a.syncChatCapabilities(chat)
	}
	r := a.capabilityRuntimeFor(c)
	r.scope, r.config = scope.Key, cfg
	a.syncChatCapabilities(c)
}

func (a *App) ImportChatSkill(chatID, dir string) (remote.ManagedSkill, error) {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.ManagedSkill{}, remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.ManagedSkill{}, remote.ErrUnsupported
	}
	scope := a.capabilityScopeFor(c)
	root := strings.TrimSpace(scope.Path)
	if root == "" || !filepath.IsAbs(dir) {
		return remote.ManagedSkill{}, fmt.Errorf("%w: skill directory must be absolute inside the project", host.ErrCapabilityInvalid)
	}
	dir = filepath.Clean(dir)
	if !host.PathWithin(root, dir) {
		return remote.ManagedSkill{}, fmt.Errorf("%w: skill directory is outside the project", host.ErrCapabilityInvalid)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return remote.ManagedSkill{}, fmt.Errorf("%w: %v", host.ErrCapabilityInvalid, err)
	}
	resolvedDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return remote.ManagedSkill{}, fmt.Errorf("%w: %v", host.ErrCapabilityInvalid, err)
	}
	if !host.PathWithin(resolvedRoot, resolvedDir) {
		return remote.ManagedSkill{}, fmt.Errorf("%w: skill directory is outside the project", host.ErrCapabilityInvalid)
	}
	info, err := os.Stat(resolvedDir)
	if err != nil || !info.IsDir() {
		return remote.ManagedSkill{}, fmt.Errorf("%w: skill directory not found", host.ErrCapabilityInvalid)
	}
	skill, err := importManagedSkill(resolvedDir)
	if err != nil {
		return remote.ManagedSkill{}, fmt.Errorf("%w: %v", host.ErrCapabilityInvalid, err)
	}
	return managedSkillToWire(skill), nil
}

func (a *App) ChatMCPAction(chatID, action, name string) error {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.ErrUnsupported
	}
	switch action {
	case "status", "apply", "reconnect":
	default:
		return fmt.Errorf("%w: unknown MCP action", host.ErrCapabilityInvalid)
	}
	a.requestMCP(c, action, name)
	return nil
}

func (a *App) RestartChat(chatID string) error {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.ErrUnsupported
	}
	if a.runCtx == nil || a.stopping {
		return remote.ErrNotReady
	}
	a.forceRestartChatOrchestrator(c)
	return nil
}

func (a *App) capabilitySnapshotFor(c *chatState, scope capabilityScope, cfg capabilityConfig, revision string) remote.CapabilitySnapshot {
	r := a.capabilityRuntimeFor(c)
	return remote.CapabilitySnapshot{
		ChatID:     c.meta.ID,
		Revision:   revision,
		ScopeKey:   scope.Key,
		ScopeLabel: scope.Label,
		ScopePath:  scope.Path,
		Skills:     managedSkillsToWire(cfg.Skills),
		MCP:        managedMCPToWire(cfg.MCP),
		MCPStatus:  mcpStatusesToWire(r.servers),
		MCPLoaded:  r.loaded,
		MCPPending: r.pending,
	}
}

func managedSkillToWire(skill managedSkill) remote.ManagedSkill {
	return remote.ManagedSkill{
		ID: skill.ID, Name: skill.Name, Description: skill.Description,
		Source: skill.Source, Document: skill.Document, Enabled: skill.Enabled,
	}
}

func managedSkillsToWire(skills []managedSkill) []remote.ManagedSkill {
	out := make([]remote.ManagedSkill, 0, len(skills))
	for _, skill := range skills {
		out = append(out, managedSkillToWire(skill))
	}
	return out
}

func managedSkillFromWire(skill remote.ManagedSkill) managedSkill {
	return managedSkill{
		ID: skill.ID, Name: skill.Name, Description: skill.Description,
		Source: skill.Source, Document: skill.Document, Enabled: skill.Enabled,
	}
}

func mcpConfigToWire(cfg claude.MCPServerConfig) remote.MCPConfig {
	return remote.MCPConfig{
		Type: cfg.Type, Command: cfg.Command, Args: append([]string(nil), cfg.Args...),
		Env: cloneStringMap(cfg.Env), URL: cfg.URL, Headers: cloneStringMap(cfg.Headers),
	}
}

func mcpConfigFromWire(cfg remote.MCPConfig) claude.MCPServerConfig {
	return claude.MCPServerConfig{
		Type: cfg.Type, Command: cfg.Command, Args: append([]string(nil), cfg.Args...),
		Env: cloneStringMap(cfg.Env), URL: cfg.URL, Headers: cloneStringMap(cfg.Headers),
	}
}

func managedMCPToWire(servers []managedMCP) []remote.ManagedMCP {
	out := make([]remote.ManagedMCP, 0, len(servers))
	for _, server := range servers {
		out = append(out, remote.ManagedMCP{Name: server.Name, Enabled: server.Enabled, Config: mcpConfigToWire(server.Config)})
	}
	return out
}

func managedMCPFromWire(servers []remote.ManagedMCP) []managedMCP {
	out := make([]managedMCP, 0, len(servers))
	for _, server := range servers {
		out = append(out, managedMCP{Name: server.Name, Enabled: server.Enabled, Config: mcpConfigFromWire(server.Config)})
	}
	return out
}

func capabilityConfigFromSnapshot(snapshot remote.CapabilitySnapshot) capabilityConfig {
	cfg := capabilityConfig{Version: 1}
	for _, skill := range snapshot.Skills {
		cfg.Skills = append(cfg.Skills, managedSkillFromWire(skill))
	}
	cfg.MCP = managedMCPFromWire(snapshot.MCP)
	return cfg
}

func mcpStatusesToWire(statuses []claude.MCPServerStatus) []remote.MCPStatus {
	out := make([]remote.MCPStatus, 0, len(statuses))
	for _, status := range statuses {
		out = append(out, remote.MCPStatus{
			Name: status.Name, Status: status.Status, Error: status.Error, ToolCount: status.ToolCount,
		})
	}
	return out
}

func mcpStatusesFromSnapshot(snapshot remote.CapabilitySnapshot) []claude.MCPServerStatus {
	out := make([]claude.MCPServerStatus, 0, len(snapshot.MCPStatus))
	for _, status := range snapshot.MCPStatus {
		out = append(out, claude.MCPServerStatus{
			Name: status.Name, Status: status.Status, Error: status.Error, ToolCount: status.ToolCount,
		})
	}
	return out
}

func applyRemoteMCPStatus(r *capabilityRuntime, snapshot remote.CapabilitySnapshot) {
	r.loaded, r.pending = snapshot.MCPLoaded, snapshot.MCPPending
	r.servers = mcpStatusesFromSnapshot(snapshot)
	r.err = snapshot.Error
}

func cloneStringMap(values map[string]string) map[string]string {
	if values == nil {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}
