package app

import (
	"time"

	"jijm/internal/claude"
)

const composerCommandsTimeout = 8 * time.Second

// A cache belongs to this chat and this Claude CLI environment, never the selected run.
type commandScope struct {
	project, machine, root, claude string
}

type chatCommandState struct {
	scope       commandScope
	scoped      bool
	generation  int
	cache       []claude.SlashCommand
	pending     bool
	started     time.Time
	lastRequest time.Time
	err         string
	requestID   int
	revision    uint64
	attempt     int
	inflight    bool
}

func (a *App) commandScope(chat *chatState) commandScope {
	scope := commandScope{project: chat.meta.ProjectID, root: a.cwd, claude: a.cfg.ClaudePath}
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

func (a *App) composerCommands(chat *chatState) []claude.SlashCommand {
	commands, _, _ := a.chatSessionFor(chat).Commands()
	return commands
}

func (a *App) retryComposerCommands(chat *chatState) {
	if chat == nil || a.active() != chat {
		return
	}
	chat.composer.restoreFocus = true
	a.retryRemoteChatCommands(chat)
}
