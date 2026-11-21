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
	open := valid && !s.slashDismissed && !s.modelOpen && !s.effortOpen && !s.permissionOpen
	if open && !s.slashOpen {
		s.slashCursor = 0
		s.slashReveal = true
		s.slashHeight = 0
		if !chat.commandsLoaded && chat.orchErr == "" && a.chatCommands(chat).err == "" && !a.chatIsRemote(chat) {
			a.startChatOrchestrator(chat)
		}
	}
	if query != s.slashQuery {
		s.slashCursor = 0
		s.slashReveal = true
	}
	s.slashOpen, s.slashQuery = open, query
	cmds := a.composerCommands(chat)
	if chat != nil && ChatRoleOf(chat.meta) != ChatRoleBot && strings.TrimSpace(query) != "" {
		cmds = withBuiltinBtwCommand(cmds)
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

// composerKey is called only through OnTextKey. k sees text typed in the
// same input batch, and mygo leaves composing keys to the input method.
func (a *App) composerKey(chat *chatState, k ui.TextKey) bool {
	if chat == nil || a.active() != chat || k.Mods != 0 {
		return false
	}
	s := &chat.composer
	if s.permissionOpen {
		if ChatRoleOf(chat.meta) == ChatRoleBot {
			// The bot has no permission setting: a palette left open can
			// neither draw nor change the mode. Close it and let the key
			// keep its ordinary meaning.
			s.permissionOpen = false
		} else {
			switch k.Key {
			case ui.KeyEscape:
				s.permissionOpen, s.restoreFocus = false, true
				return true
			case ui.KeyUp, ui.KeyDown:
				s.permissionCursor = stepComposerCursor(s.permissionCursor, len(permissionModeChoices), k.Key)
				s.permissionReveal = true
				return true
			case ui.KeyEnter, ui.KeyTab:
				a.chooseComposerPermission(chat, permissionModeChoices[s.permissionCursor])
				return true
			}
		}
	}
	if s.effortOpen {
		switch k.Key {
		case ui.KeyEscape:
			s.effortOpen, s.restoreFocus = false, true
			return true
		case ui.KeyUp, ui.KeyDown:
			s.effortCursor = stepComposerCursor(s.effortCursor, len(effortChoices), k.Key)
			return true
		case ui.KeyEnter, ui.KeyTab:
			a.chooseComposerEffort(chat, effortChoices[s.effortCursor])
			return true
		}
	}
	if s.modelOpen {
		choices := a.composerModels(chat)
		switch k.Key {
		case ui.KeyEscape:
			s.modelOpen, s.restoreFocus = false, true
			return true
		case ui.KeyUp, ui.KeyDown:
			s.modelCursor = stepComposerCursor(s.modelCursor, len(choices), k.Key)
			s.modelReveal = true
			return true
		case ui.KeyEnter, ui.KeyTab:
			if chat.modelsLoaded && len(choices) > 0 {
				a.chooseComposerModel(chat, choices[s.modelCursor].Value)
			}
			return true
		}
	}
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
						ui.Text(c, "/"+strings.TrimPrefix(command.Name, "/")).Font("monospace").FontSize(textSize(textCode, 0)).SingleLine()
						detail := command.Description
						if detail == "" {
							detail = command.ArgumentHint
						}
						ui.Text(c, detail).MinWidth(0).Grow(1).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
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

func (a *App) composerModels(chat *chatState) []claude.ModelInfo {
	base := chat.models
	if len(base) == 0 && !a.chatIsRemote(chat) {
		base = claude.LocalModels()
	}
	if chat.meta.Model == "" {
		return base
	}
	models := make([]claude.ModelInfo, 0, len(base)+1)
	models = append(models, claude.ModelInfo{DisplayName: "默认"})
	return append(models, base...)
}

func (a *App) chooseComposerModel(chat *chatState, value string) {
	chat.composer.modelOpen = false
	chat.composer.restoreFocus = true
	a.setChatModel(chat, value)
}

func (a *App) composerModelView(c *ui.Context, chat *chatState, box ui.Element) {
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	modelWidth := min(float32(200), max(48, a.chatPaneWidth(c)-224))
	modelLabel, modelTip := a.modelStatus(chat)
	ui.Row(c).MinWidth(0).MaxWidth(modelWidth).Children(func() {
		chip := ui.ButtonBase(c).KeepFocus().MaxWidth(modelWidth).
			Label("chat model").Tooltip(modelTip).Padding(0).Radius(0).Gap(3)
		chip.Children(func() {
			ui.Text(c, modelLabel).FontSize(textSize(textInterface, -1.5)).MinWidth(0).Grow(1).TextColor(inkTertiaryColor(t)).SingleLine()
			if chat.modelPending {
				a.spinner(c, "model pending", t.TextMuted)
			} else if chat.modelError != "" {
				ui.Icon(c, iconAlert).FontSize(9).Shrink(0).TextColor(t.Danger)
			}
		})
		if chip.Clicked() {
			s.modelOpen = !s.modelOpen
			s.restoreFocus = true
			if s.modelOpen {
				s.effortOpen, s.permissionOpen = false, false
				s.dismissSlash(a.draft)
				s.modelCursor, s.modelReveal = 0, true
				if !chat.modelsLoaded {
					a.startChatOrchestrator(chat)
				}
			}
		}
		if !s.modelOpen {
			return
		}
		ui.Overlay(c, func() {
			panel := ui.Column(c.Key("model palette")).Label("model palette").KeepFocus().
				AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
				Width(min(360, box.Bounds().W)).Padding(8).Radius(10).Background(t.Background).
				BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
			panel.Children(func() {
				if !chat.modelsLoaded {
					ui.Row(c).Padding(10).Children(func() { a.spinner(c, "composer models", t.TextMuted) })
					return
				}
				choices := a.composerModels(chat)
				s.modelCursor = min(s.modelCursor, max(0, len(choices)-1))
				ui.Scroll(c).MaxHeight(320).Children(func() {
					for i, model := range choices {
						row := ui.ButtonBase(c.Key(model.Value)).KeepFocus().FillWidth().Padding(12, 10).Radius(6).
							Label("chat model " + model.Value).Gap(8)
						if i == s.modelCursor || row.Hovered() {
							row.Background(t.SurfaceHover)
						}
						row.Children(func() {
							name := model.DisplayName
							if name == "" {
								name = model.Value
							}
							ui.Text(c, name).Grow(1).FontSize(textSize(textInterface, 0)).SingleLine()
							if model.Value == chat.meta.Model {
								ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Accent)
							}
						})
						if i == s.modelCursor && s.modelReveal {
							row.ScrollIntoView()
						}
						if row.Clicked() {
							a.chooseComposerModel(chat, model.Value)
						}
					}
				})
				s.modelReveal = false
			})
			if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
				s.modelOpen, s.restoreFocus = false, true
			}
		})
	})
}

func (a *App) chooseComposerEffort(chat *chatState, value string) {
	chat.composer.effortOpen = false
	chat.composer.restoreFocus = true
	a.setChatEffort(chat, value)
}

func (a *App) composerEffortView(c *ui.Context, chat *chatState, box ui.Element) {
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	label, tip := effortStatus(chat)
	chip := ui.ButtonBase(c.Key("effort chip")).KeepFocus().Label("chat effort").
		Tooltip(tip).Padding(0).Radius(0).Gap(3)
	chip.Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(inkTertiaryColor(t)).SingleLine()
		if chat.effortPending {
			a.spinner(c, "effort pending", t.TextMuted)
		} else if chat.effortError != "" {
			ui.Icon(c, iconAlert).FontSize(9).TextColor(t.Danger)
		}
	})
	if chip.Clicked() {
		s.effortOpen = !s.effortOpen
		s.restoreFocus = true
		if s.effortOpen {
			s.modelOpen, s.permissionOpen = false, false
			s.dismissSlash(a.draft)
			for i, value := range effortChoices {
				if value == chat.meta.Effort {
					s.effortCursor = i
				}
			}
		}
	}
	if !s.effortOpen {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("effort palette")).Label("effort palette").KeepFocus().
			AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
			Width(min(220, box.Bounds().W)).Padding(6).Radius(10).Background(t.Background).
			BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		panel.Children(func() {
			for i, value := range effortChoices {
				tip := "推理强度：" + effortName(value) + "；以会话实际值为准"
				if value == "" {
					tip = "继承现有环境配置与模型默认值"
				}
				row := ui.ButtonBase(c.Key("effort "+value)).KeepFocus().FillWidth().Padding(9, 10).Radius(6).
					Label("chat effort " + effortName(value)).Tooltip(tip).Gap(8)
				if i == s.effortCursor || row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				row.Children(func() {
					ui.Text(c, effortName(value)).Grow(1).FontSize(textSize(textInterface, 0)).SingleLine()
					if value == chat.meta.Effort {
						ui.Icon(c, iconCheck).FontSize(11).TextColor(t.Accent)
					}
				})
				if row.Clicked() {
					a.chooseComposerEffort(chat, value)
				}
			}
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
			s.effortOpen, s.restoreFocus = false, true
		}
	})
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
