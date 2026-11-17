package app

import (
	"strings"
	"time"

	"jijm/internal/claude"
)

const composerCommandsTimeout = 8 * time.Second

// A cache belongs to this chat and this SDK environment, never the selected run.
type commandScope struct {
	project, machine, root, node, sidecar string
}

type chatCommandState struct {
	scope      commandScope
	scoped     bool
	generation int
	cache      []claude.SlashCommand
	pending    bool
	started    time.Time
	err        string
	requestID  int
}

func (a *App) commandScope(chat *chatState) commandScope {
	scope := commandScope{project: chat.meta.ProjectID, root: a.cwd, node: a.cfg.NodePath, sidecar: a.cfg.SidecarPath}
	if p, ok := a.projectByID(chat.meta.ProjectID); ok {
		scope.machine, scope.root = p.Machine, p.Path
	}
	return scope
}

func (a *App) chatCommands(chat *chatState) *chatCommandState {
	s := &chat.composer.commands
	scope := a.commandScope(chat)
	if !s.scoped {
		*s = chatCommandState{scope: scope, scoped: true, generation: chat.generation, requestID: s.requestID + 1}
	} else if s.scope != scope {
		*s = chatCommandState{scope: scope, scoped: true, generation: -1, requestID: s.requestID + 1}
		chat.commands, chat.commandsLoaded = nil, false
	}
	return s
}

// Called before a new generation clears the session's capability fields.
func (a *App) beginChatCommands(chat *chatState) {
	s := a.chatCommands(chat)
	if chat.commandsLoaded && s.err == "" && s.generation >= 0 {
		s.cache = append([]claude.SlashCommand(nil), chat.commands...)
	}
	s.generation = chat.generation
	s.pending, s.err, s.started = true, "", time.Time{}
	s.requestID++
}

// The reader checks the session generation; the sidecar orders refreshes and
// commands_changed pushes. Any authoritative snapshot ends the pending lookup.
func (a *App) trackChatCommands(chat *chatState, m claude.Message) bool {
	if m.Type != "commands" && !(m.Type == "error" && m.Scope == "commands") {
		return true
	}
	s := a.chatCommands(chat)
	if s.generation < 0 {
		return false
	}
	if m.Type == "commands" {
		s.cache = append([]claude.SlashCommand(nil), m.Commands...)
		s.err = ""
		s.requestID++
	} else {
		s.err = strings.TrimSpace(m.Error)
		if s.err == "" {
			s.err = "命令加载失败"
		}
	}
	s.pending, s.started = false, time.Time{}
	s.generation = chat.generation
	return true
}

func (a *App) composerCommands(chat *chatState) []claude.SlashCommand {
	commands, _, _ := a.chatSessionFor(chat).Commands()
	return commands
}

// localComposerCommands keeps the sidecar discovery state machine:
// commandsLoaded is the authoritative session report, and the cache survives
// a restart until the new generation answers.
func (a *App) localComposerCommands(chat *chatState) ([]claude.SlashCommand, bool, string) {
	s := a.chatCommands(chat)
	if chat.commandsLoaded && !s.pending && s.err == "" {
		s.cache = chat.commands
	}
	if chat.orchErr != "" && !chat.commandsLoaded {
		s.pending, s.err = false, chat.orchErr
	}
	if chat.commandsLoaded && s.err == "" {
		return chat.commands, true, ""
	}
	return s.cache, chat.commandsLoaded, s.err
}

// Optional while older sidecars are in use. Retrying discovery must never
// interrupt a turn, replace its session, or send a command as a user message.
type commandRefresher interface {
	RefreshCapabilities() error
}

// retryComposerCommands retries slash discovery for a local chat. A remote
// chat has no host command RPC in stage 1, so it settles the one unsupported
// message instead of claiming its local orchestrator is missing.
func (a *App) retryComposerCommands(chat *chatState) {
	if chat == nil || a.active() != chat {
		return
	}
	chat.composer.restoreFocus = true
	session := a.chatSessionFor(chat)
	if !session.Caps().Commands {
		_, _, _ = session.Commands()
		return
	}
	a.retryLocalComposerCommands(chat)
}

func (a *App) retryLocalComposerCommands(chat *chatState) {
	if chat == nil || a.active() != chat {
		return
	}
	s := a.chatCommands(chat)
	chat.composer.restoreFocus = true
	if s.pending {
		return
	}
	if s.generation < 0 {
		s.pending, s.err = false, "正在切换项目会话"
		return
	}
	if chat.orch == nil {
		if !chat.orchStarting {
			a.startChatOrchestrator(chat)
		}
		if !chat.orchStarting {
			s.pending, s.err = false, "Claude 编排器未连接"
		}
		return
	}
	refresher, ok := chat.orch.(commandRefresher)
	if !ok {
		s.pending, s.err = false, "当前会话不支持刷新命令"
		return
	}
	s.requestID++
	id, gen, scope := s.requestID, chat.generation, s.scope
	s.pending, s.err, s.started = true, "", time.Time{}
	chat.commandsLoaded = false
	go func() {
		err := refresher.RefreshCapabilities()
		if err == nil {
			return
		}
		a.submit(func() {
			s := &chat.composer.commands
			if chat.generation != gen || s.requestID != id || s.scope != scope || a.commandScope(chat) != scope {
				return
			}
			s.pending, s.err = false, err.Error()
			chat.commandsLoaded = true
		})
	}()
}
