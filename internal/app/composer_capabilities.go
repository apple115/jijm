package app

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

// composerState belongs to a chat; popups never take the textarea's keys.
type composerState struct {
	commands       chatCommandState
	files          composerFileState
	caret          int
	setCaret       bool
	slashHeight    float32
	slashOpen      bool
	slashQuery     string
	slashCursor    int
	slashDismissed bool
	dismissedDraft string
	slashReveal    bool
	restoreFocus   bool
	caretEnd       bool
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
	open := valid && !s.slashDismissed
	if open && !s.slashOpen {
		s.slashCursor = 0
		s.slashReveal = true
		s.slashHeight = 0
		if !chat.commandsLoaded && chat.orchErr == "" && a.chatCommands(chat).err == "" {
			a.startChatOrchestrator(chat)
		}
	}
	if query != s.slashQuery {
		s.slashCursor = 0
		s.slashReveal = true
	}
	s.slashOpen, s.slashQuery = open, query
	matches := slashMatches(a.composerCommands(chat), query)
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

// composerKey is called only through OnTextKey. k sees text typed in the
// same input batch, and mygo leaves composing keys to the input method.
func (a *App) composerKey(chat *chatState, k ui.TextKey) bool {
	if chat == nil || a.active() != chat || k.Mods != 0 {
		return false
	}
	s := &chat.composer
	if a.composerFileKey(chat, k) {
		return true
	}
	matches := a.refreshSlash(chat, k.Text())
	if !s.slashOpen {
		return false
	}
	switch k.Key {
	case ui.KeyEscape:
		s.dismissSlash(k.Text())
		return true
	case ui.KeyUp, ui.KeyDown:
		s.slashCursor = stepComposerCursor(s.slashCursor, len(matches), k.Key)
		s.slashReveal = true
		return true
	case ui.KeyEnter, ui.KeyTab:
		if len(matches) > 0 {
			draft := commandDraft(matches[s.slashCursor])
			k.SetText(draft)
			chat.draft = draft
			s.caretEnd = true
			s.dismissSlash(draft)
		}
		// Loading and empty results must not accidentally submit a turn.
		return true
	}
	return false
}

func stepComposerCursor(cursor, count int, key ui.Key) int {
	if count == 0 {
		return 0
	}
	delta := 1
	if key == ui.KeyUp {
		delta = -1
	}
	return (cursor + delta + count) % count
}

func (a *App) composerSlashView(c *ui.Context, chat *chatState, in, box ui.Element) {
	if chat == nil {
		return
	}
	s := &chat.composer
	matches := a.refreshSlash(chat, a.draft)
	if !s.slashOpen || !in.Focused() || in.Composing() {
		return
	}
	status, pending := a.composerCommandStatus(c, chat, len(matches))
	if s.slashHeight == 0 {
		s.slashHeight = float32(max(2, min(7, len(matches)))) * 36
		if pending && len(matches) == 0 {
			s.slashHeight = 144
		}
	}
	t := c.Theme()
	ui.Overlay(c, func() {
		panel := composerDiscoveryPanel(c, "slash palette", box, s.slashHeight+50)
		panel.Children(func() {
			a.composerDiscoveryHeader(c, "/"+s.slashQuery, status, pending, s.commands.err,
				"retry slash commands", func() { a.retryComposerCommands(chat) })
			ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				if len(matches) == 0 {
					composerEmptyState(c, status, s.commands.err)
				}
				for i, command := range matches {
					row := ui.ButtonBase(c.Key(strconv.Itoa(i)+":"+command.Name)).FillWidth().KeepFocus().
						Height(36).Padding(9, 10).Radius(6).Gap(8).Label("slash command " + command.Name).
						Tooltip(strings.TrimSpace(command.Description + " " + command.ArgumentHint))
					if i == s.slashCursor || row.Hovered() {
						row.Background(t.SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, "/"+strings.TrimPrefix(command.Name, "/")).Font("monospace").FontSize(12).SingleLine()
						detail := command.Description
						if detail == "" {
							detail = command.ArgumentHint
						}
						ui.Text(c, detail).MinWidth(0).Grow(1).FontSize(12).TextColor(t.TextMuted).SingleLine()
					})
					if i == s.slashCursor && s.slashReveal {
						row.ScrollIntoView()
					}
					if row.Clicked() && a.active() == chat {
						a.draft = commandDraft(command)
						chat.draft = a.draft
						s.caretEnd, s.restoreFocus = true, true
						s.dismissSlash(a.draft)
					}
				}
			})
			s.slashReveal = false
		})
		if panel.PressedOutside() {
			s.dismissSlash(a.draft)
		}
	})
}

// modelStatus returns the model label and a tooltip that separates the
// selection from what the SDK actually reported. An unacknowledged or failed
// switch never reads as applied.
func (a *App) modelStatus(chat *chatState) (string, string) {
	label := a.composerModelName(chat)
	selected := a.chatModel(chat)
	if selected == "" {
		selected = "默认"
	}
	tip := "模型：" + selected
	confirmed := strings.TrimSpace(chat.currentModel)
	if confirmed == "" {
		confirmed = strings.TrimSpace(chat.orchModel)
	}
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
	// currentModel is the SDK's own report; orchModel is what the live
	// process was started with and survives until its init arrives. The
	// selection is only the last fallback, so a failed switch never reads
	// as the model in force.
	value := chat.currentModel
	if value == "" {
		value = chat.orchModel
	}
	if value == "" {
		value = a.chatModel(chat)
	}
	for _, model := range chat.models {
		if model.DisplayName != "" && (model.Value == value || model.ResolvedModel != "" && model.ResolvedModel == value) {
			return model.DisplayName
		}
	}
	configured := a.chatModel(chat)
	if configured == "" {
		return "默认"
	}
	return configured
}

func focusComposer(in ui.Element, s *composerState, draft string) {
	if s.setCaret {
		in.SetTextSelection(s.caret, s.caret)
		s.setCaret = false
	}
	if s.restoreFocus {
		in.Focus()
		s.restoreFocus = false
	}
	if s.caretEnd {
		n := utf8.RuneCountInString(draft)
		in.SetTextSelection(n, n)
		s.caretEnd = false
	}
}
