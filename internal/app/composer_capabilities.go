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
	slashOpen      bool
	slashQuery     string
	slashCursor    int
	slashDismissed bool
	dismissedDraft string
	slashReveal    bool
	modelOpen      bool
	modelCursor    int
	modelReveal    bool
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
	var matches []claude.SlashCommand
	for _, command := range commands {
		if strings.Contains(strings.ToLower(command.Name), query) {
			matches = append(matches, command)
			continue
		}
		for _, alias := range command.Aliases {
			if strings.Contains(strings.ToLower(alias), query) {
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
	open := valid && !s.slashDismissed && !s.modelOpen
	if open && !s.slashOpen {
		s.slashCursor = 0
		s.slashReveal = true
		if !chat.commandsLoaded {
			a.startChatOrchestrator(chat)
		}
	}
	if query != s.slashQuery {
		s.slashCursor = 0
		s.slashReveal = true
	}
	s.slashOpen, s.slashQuery = open, query
	matches := slashMatches(chat.commands, query)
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
	t := c.Theme()
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("slash palette")).Label("slash palette").KeepFocus().
			AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(6, 16).
			Width(max(280, in.Bounds().W)).MaxWidth(520).Padding(4).Radius(8).
			Background(t.Background).BorderWidth(1).BorderColor(t.Border).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		panel.Children(func() {
			if !chat.commandsLoaded {
				ui.Row(c).Padding(10).Children(func() {
					a.spinner(c, "slash commands", t.TextMuted)
				})
				return
			}
			if len(matches) == 0 {
				ui.Icon(c, iconSearch).Padding(10).FontSize(13).TextColor(t.TextMuted)
				return
			}
			ui.Scroll(c).MaxHeight(260).Children(func() {
				for i, command := range matches {
					row := ui.ButtonBase(c.Key(strconv.Itoa(i)+":"+command.Name)).FillWidth().KeepFocus().
						Padding(7, 10).Radius(5).Gap(8).Label("slash command " + command.Name)
					if i == s.slashCursor || row.Hovered() {
						row.Background(t.SurfaceHover)
					}
					row.Children(func() {
						ui.Text(c, "/"+strings.TrimPrefix(command.Name, "/")).Font("monospace").FontSize(12).SingleLine()
						detail := command.Description
						if detail == "" {
							detail = command.ArgumentHint
						}
						ui.Text(c, detail).Grow(1).FontSize(11).TextColor(t.TextMuted).SingleLine()
					})
					if i == s.slashCursor && s.slashReveal {
						row.ScrollIntoView()
					}
					if row.Clicked() {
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

func (a *App) composerModelName(chat *chatState) string {
	value := chat.currentModel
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
	if chat.meta.Model == "" {
		return chat.models
	}
	models := make([]claude.ModelInfo, 0, len(chat.models)+1)
	models = append(models, claude.ModelInfo{DisplayName: "默认"})
	return append(models, chat.models...)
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
	ui.Row(c).Padding(0, 16, 8, 16).Children(func() {
		chip := ui.ButtonBase(c).KeepFocus().Label("chat model").Padding(3, 7).Radius(5).Gap(5)
		chip.Children(func() {
			ui.Text(c, a.composerModelName(chat)).FontSize(10).TextColor(t.TextMuted).SingleLine()
			ui.Icon(c, iconDown).FontSize(9).TextColor(t.TextMuted)
		})
		if chip.Hovered() || s.modelOpen {
			chip.Background(t.SurfaceHover)
		}
		if chip.Clicked() {
			s.modelOpen = !s.modelOpen
			s.restoreFocus = true
			if s.modelOpen {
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
				AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(6, 16).
				Width(320).Padding(4).Radius(8).Background(t.Background).
				BorderWidth(1).BorderColor(t.Border).Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
			panel.Children(func() {
				if !chat.modelsLoaded {
					ui.Row(c).Padding(10).Children(func() { a.spinner(c, "composer models", t.TextMuted) })
					return
				}
				choices := a.composerModels(chat)
				s.modelCursor = min(s.modelCursor, max(0, len(choices)-1))
				ui.Scroll(c).MaxHeight(260).Children(func() {
					for i, model := range choices {
						row := ui.ButtonBase(c.Key(model.Value)).KeepFocus().FillWidth().Padding(7, 10).Radius(5).
							Label("chat model " + model.Value).Gap(8)
						if i == s.modelCursor || row.Hovered() {
							row.Background(t.SurfaceHover)
						}
						row.Children(func() {
							name := model.DisplayName
							if name == "" {
								name = model.Value
							}
							ui.Text(c, name).Grow(1).FontSize(12).SingleLine()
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

func focusComposer(in ui.Element, s *composerState, draft string) {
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
