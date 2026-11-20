package app

import (
	"errors"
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
	// revision is the host's discovery revision this cache was built from. A
	// remote chat accepts a response or pushed event only when it is at or
	// ahead of it, so a late frame from an older attempt cannot undo a newer
	// list. It is reset when the link's watch resets or reconnects.
	revision uint64
	// attempt identifies the newest remote chat.commands request, so a
	// response that lands after a newer attempt (or after a watch reset) does
	// not settle the newer one's pending state.
	attempt int
	// inflight says a remote chat.commands call is outstanding. It is the
	// client's own flag because the palette's status line forces pending true
	// while a list is missing (composerCommandStatus), so pending alone cannot
	// tell an outstanding host call from a frame that merely wants one.
	inflight bool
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

// retryComposerCommands retries slash discovery for one chat. A local chat
// keeps its sidecar refresh; a remote chat asks the host instead, and never
// starts a local orchestrator it does not have.
func (a *App) retryComposerCommands(chat *chatState) {
	if chat == nil || a.active() != chat {
		return
	}
	chat.composer.restoreFocus = true
	if a.chatIsRemote(chat) {
		a.retryRemoteChatCommands(chat)
		return
	}
	a.retryLocalComposerCommands(chat)
}

func (a *App) retryLocalComposerCommands(chat *chatState) {
	if chat == nil || a.active() != chat {
		return
	}
	chat.composer.restoreFocus = true
	if err := a.refreshChatCommands(chat); err != nil {
		s := a.chatCommands(chat)
		s.pending, s.err = false, err.Error()
	}
}

// refreshChatCommands starts one slash-command discovery attempt for a chat
// and returns as soon as the work is under way, or names the readable reason
// it cannot start. It deliberately has no "active desktop chat" gate: the
// host serves discovery for the chat a phone watches, which is usually not the
// tab its own window draws (App.RefreshChatCommands).
func (a *App) refreshChatCommands(chat *chatState) error {
	s := a.chatCommands(chat)
	if s.pending {
		return nil
	}
	if s.generation < 0 {
		return errors.New("正在切换项目会话")
	}
	if chat.orch == nil {
		if !chat.orchStarting {
			a.startChatOrchestrator(chat)
		}
		if chat.orchStarting {
			return nil
		}
		if chat.orchErr != "" {
			return errors.New(chat.orchErr)
		}
		return errors.New("Claude 编排器未连接")
	}
	refresher, ok := chat.orch.(commandRefresher)
	if !ok {
		return errors.New("当前会话不支持刷新命令")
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
	return nil
}
