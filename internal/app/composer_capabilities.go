package app

import (
	"strings"
	"unicode"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

// composerState belongs to a chat; popups never take the textarea's keys.
type composerState struct {
	commands         chatCommandState
	files            composerFileState
	caret            int
	setCaret         bool
	slashHeight      float32
	slashOpen        bool
	slashQuery       string
	slashCursor      int
	slashDismissed   bool
	dismissedDraft   string
	slashReveal      bool
	effortOpen       bool
	effortCursor     int
	modelOpen        bool
	modelCursor      int
	modelReveal      bool
	permissionOpen   bool
	permissionCursor int
	permissionReveal bool
	engineOpen       bool
	restoreFocus     bool
	caretEnd         bool
	// questionComposing is set for the frame in which a question card's
	// free-text field holds the keyboard while an input method composes.
	// The window shortcuts refuse to answer under an in-flight composition.
	questionComposing bool
}

func slashQuery(draft string) (string, bool) {
	if !strings.HasPrefix(draft, "/") || strings.ContainsFunc(draft, unicode.IsSpace) {
		return "", false
	}
	return strings.ToLower(strings.TrimPrefix(draft, "/")), true
}

func slashMatches(commands []claude.SlashCommand, query string) []claude.SlashCommand {
	query = strings.ToLower(query)
	var matches []claude.SlashCommand
	for _, command := range commands {
		fields := append([]string{command.Name, command.Description, command.ArgumentHint}, command.Aliases...)
		for _, field := range fields {
			if strings.Contains(strings.ToLower(field), query) {
				matches = append(matches, command)
				break
			}
		}
	}
	return matches
}

func (a *App) refreshSlash(chat *chatState, draft string) []claude.SlashCommand {
	s := &chat.composer
	query, valid := slashQuery(draft)
	if s.slashDismissed && draft != s.dismissedDraft {
		s.slashDismissed = false
	}
	open := valid && !s.slashDismissed && !s.modelOpen && !s.effortOpen && !s.permissionOpen && !s.engineOpen
	if open && !s.slashOpen {
		s.slashCursor = 0
		s.slashReveal = true
		s.slashHeight = 0
	}
	if query != s.slashQuery {
		s.slashCursor = 0
		s.slashReveal = true
	}
	s.slashOpen, s.slashQuery = open, query
	cmds := a.composerCommands(chat)
	if chat != nil && ChatRoleOf(chat.meta) != ChatRoleBot && strings.TrimSpace(query) != "" {
		cmds = withBuiltinSlashCommands(cmds)
	}
	matches := slashMatches(cmds, query)
	if s.slashCursor >= len(matches) {
		s.slashCursor = max(0, len(matches)-1)
	}
	return matches
}

func (s *composerState) dismissSlash(draft string) {
	s.slashOpen = false
	s.slashDismissed = true
	s.dismissedDraft = draft
}

func commandDraft(command claude.SlashCommand) string {
	return "/" + strings.TrimPrefix(command.Name, "/") + " "
}

// modelStatus returns the model label and a tooltip that separates the
// selection from what the SDK actually reported. An unacknowledged or failed
// switch never reads as applied.
func (a *App) modelStatus(chat *chatState) (string, string) {
	label := a.composerModelName(chat)
	selected := a.chatModel(chat)
	if selected == "" {
		selected = "Default"
	}
	tip := "Model: " + selected
	confirmed := strings.TrimSpace(chat.currentModel)
	if confirmed != "" && !sameWireModel(chat, confirmed, selected) {
		tip += "；SDK 当前值：" + confirmed
	}
	if chat.modelPending {
		tip += "；等待 SDK 确认"
	}
	if chat.modelError != "" {
		tip += "；" + chat.modelError
	}
	return label, tip
}

func (a *App) composerModelName(chat *chatState) string {
	// currentModel is the host's own report. The selection is only the last
	// fallback, so a failed switch never reads as the model in force.
	value := chat.currentModel
	if value == "" {
		value = a.chatModel(chat)
	}
	for _, model := range chat.models {
		if model.DisplayName != "" && (model.Value == value || model.ResolvedModel != "" && model.ResolvedModel == value) {
			return model.DisplayName
		}
	}
	if value != "" && isCatalogEngine(chat.meta) {
		return value
	}
	configured := a.chatModel(chat)
	if configured == "" {
		return "Default"
	}
	return configured
}

func (c *chatState) hasDefaultModelRow() bool {
	return c.meta.Model != "" || isCatalogEngine(c.meta)
}

func (a *App) composerModels(chat *chatState) []claude.ModelInfo {
	base := chat.models
	if !chat.hasDefaultModelRow() {
		return base
	}
	models := make([]claude.ModelInfo, 0, len(base)+1)
	models = append(models, claude.ModelInfo{DisplayName: "Default"})
	return append(models, base...)
}

// composerSelectedModelIndex is the row of composerModels(chat) the model
// palette preselects and ticks. The chat's own choice wins; a chat that
// never picked one still runs the model the host reported, and that row is
// preselected instead of the Default row the chip no longer names. Aliases
// match their resolved id, as in composerModelName.
func (a *App) composerSelectedModelIndex(chat *chatState) int {
	choices := a.composerModels(chat)
	for _, value := range []string{a.chatModel(chat), chat.currentModel} {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		for i, model := range choices {
			if model.Value == value || (model.ResolvedModel != "" && model.ResolvedModel == value) {
				return i
			}
		}
	}
	return 0
}

func (a *App) composerModelsFailure(chat *chatState) string {
	if chat == nil || chat.modelsLoaded {
		return ""
	}
	if chat.modelError != "" {
		return chat.modelError
	}
	return a.chatCommands(chat).err
}

func (a *App) loadComposerModels(chat *chatState) {
	if a.composerModelsFailure(chat) == "" {
		a.retryRemoteChatCommands(chat)
	}
}

func (a *App) chooseComposerModel(chat *chatState, value string) {
	chat.composer.modelOpen = false
	chat.composer.restoreFocus = true
	a.setChatModel(chat, value)
}

// chatEngineDisplayName is the short label the composer chip shows.
func chatEngineDisplayName(id chatengine.ID) string {
	switch id {
	case chatengine.Agy:
		return "agy"
	case chatengine.Codex:
		return "Codex"
	case chatengine.Pi:
		return "Pi"
	}
	return "Claude Code"
}

func (a *App) chooseComposerEngine(chat *chatState, id chatengine.ID) {
	if err := a.switchChatEngine(chat, id, a.chatEngineCarry(chat)); err != nil {
		a.notify(err.Error(), true)
		return
	}
	chat.composer.engineOpen = false
	chat.composer.restoreFocus = true
}

func (a *App) chooseComposerEffort(chat *chatState, value string) {
	chat.composer.effortOpen = false
	chat.composer.restoreFocus = true
	a.setChatEffort(chat, value)
}

// composerSlashCommand, composerModelInfo and composerEngineID alias the
// sidecar/engine types so composer_capabilities_view.go (a mygo/ui file)
// names only the aliases; the concrete imports live here.
type composerSlashCommand = claude.SlashCommand
type composerModelInfo = claude.ModelInfo
type composerEngineID = chatengine.ID
