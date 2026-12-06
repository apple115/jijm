package app

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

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
		choices := a.chatEffortChoices(chat)
		s.effortCursor = min(s.effortCursor, len(choices)-1)
		switch k.Key {
		case ui.KeyEscape:
			s.effortOpen, s.restoreFocus = false, true
			return true
		case ui.KeyUp, ui.KeyDown:
			s.effortCursor = stepComposerCursor(s.effortCursor, len(choices), k.Key)
			return true
		case ui.KeyEnter, ui.KeyTab:
			a.chooseComposerEffort(chat, choices[s.effortCursor])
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
			ui.Text(c, modelLabel).FontSize(textSize(textInterface, -1.5)).MinWidth(0).Grow(1).TextColor(jui.InkTertiaryColor(t)).SingleLine()
			if chat.modelPending {
				a.spinner(c, "model pending", t.TextMuted)
			} else if chat.modelError != "" {
				ui.Icon(c, jui.IconAlert).FontSize(9).Shrink(0).TextColor(t.Danger)
			}
		})
		if chip.Clicked() {
			s.modelOpen = !s.modelOpen
			s.restoreFocus = true
			if s.modelOpen {
				s.effortOpen, s.permissionOpen, s.engineOpen = false, false, false
				s.dismissSlash(a.draft)
				s.modelCursor, s.modelReveal = 0, true
				if !chat.modelsLoaded {
					a.loadComposerModels(chat)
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
					failure := a.composerModelsFailure(chat)
					if failure == "" {
						ui.Row(c).Padding(10).Children(func() { a.spinner(c, "composer models", t.TextMuted) })
						return
					}
					ui.Row(c).FillWidth().Padding(10, 9).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, jui.IconAlert).FontSize(12).Shrink(0).TextColor(t.Danger)
						ui.Text(c, failure).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).MinWidth(0).Grow(1).Tooltip(failure)
					})
					retry := ui.ButtonBase(c.Key("retry models")).KeepFocus().FillWidth().Padding(9, 10).Radius(6).
						Gap(8).Label("retry models").Tooltip(failure + "\nRetry")
					retry.Children(func() {
						ui.Icon(c, iconRefresh).FontSize(12).TextColor(t.TextMuted)
						ui.Text(c, "Retry").FontSize(textSize(textInterface, 0))
					})
					if retry.Hovered() {
						retry.Background(t.SurfaceHover)
					}
					if retry.Clicked() {
						a.retryComposerCommands(chat)
					}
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
								ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Accent)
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

// composerEngineView is the one selector that decides who runs the chat's
// next turn. It is shown for user chats on this device; the choice keeps the
// chat, its rows and every engine's own session.
func (a *App) composerEngineView(c *ui.Context, chat *chatState, box ui.Element) {
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	current := chatEngineID(chat.meta)
	tip := "Switch chat engine; history and each engine's session are kept"
	if chat.enginePending {
		tip += "; waiting for the host"
	}
	if chat.engineError != "" {
		tip += "；" + chat.engineError
	}
	chip := ui.ButtonBase(c.Key("engine chip")).KeepFocus().Label("chat engine").
		Tooltip(tip).Padding(0).Radius(0).Gap(3)
	chip.Children(func() {
		ui.Text(c, chatEngineDisplayName(current)).FontSize(textSize(textInterface, -1.5)).
			TextColor(jui.InkTertiaryColor(t)).SingleLine()
		if chat.enginePending {
			a.spinner(c, "engine pending", t.TextMuted)
		} else if chat.engineError != "" {
			ui.Icon(c, jui.IconAlert).FontSize(9).TextColor(t.Danger)
		}
	})
	if chip.Clicked() {
		s.engineOpen = !s.engineOpen
		s.restoreFocus = true
		if s.engineOpen {
			s.modelOpen, s.effortOpen, s.permissionOpen = false, false, false
			s.dismissSlash(a.draft)
		}
	}
	if !s.engineOpen {
		return
	}
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("engine palette")).Label("engine palette").KeepFocus().
			AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
			Width(min(260, box.Bounds().W)).Padding(6).Radius(10).Background(t.Background).
			BorderWidth(0.5).BorderColor(t.Border).Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
		panel.Children(func() {
			for _, choice := range chatEngineChoices {
				row := ui.ButtonBase(c.Key("engine "+string(choice))).KeepFocus().FillWidth().
					Padding(9, 10).Radius(6).Label("chat engine " + string(choice)).Gap(8)
				if row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				row.Children(func() {
					ui.Text(c, chatEngineDisplayName(choice)).Grow(1).
						FontSize(textSize(textInterface, 0)).SingleLine()
					if choice == current {
						ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Accent).Label("engine current")
					}
				})
				if row.Clicked() {
					a.chooseComposerEngine(chat, choice)
				}
			}
			// A host chat switches with the host's own carry setting; this
			// client's toggle would write its local store and change nothing.
			if !a.chatIsRemote(chat) {
				carry := a.chatEngineCarry(chat)
				toggle := ui.ButtonBase(c.Key("engine carry")).KeepFocus().FillWidth().Padding(9, 10).
					Radius(6).Label("carry recent turns").Gap(8)
				if toggle.Hovered() {
					toggle.Background(t.SurfaceHover)
				}
				toggle.Children(func() {
					ui.Text(c, "Carry recent turns when switching").Grow(1).
						FontSize(textSize(textInterface, 0)).SingleLine()
					if carry {
						ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Accent).Label("carry on")
					}
				})
				if toggle.Clicked() {
					a.setChatEngineCarry(chat, !carry)
					a.mirrorActive(chat)
				}
			}
		})
		if panel.OverlayShortcut(0, ui.KeyEscape) || panel.PressedOutside() {
			s.engineOpen, s.restoreFocus = false, true
		}
	})
}

func (a *App) composerEffortView(c *ui.Context, chat *chatState, box ui.Element) {
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	choices := a.chatEffortChoices(chat)
	label, tip := effortStatus(chat)
	chip := ui.ButtonBase(c.Key("effort chip")).KeepFocus().Label("chat effort").
		Tooltip(tip).Padding(0).Radius(0).Gap(3)
	chip.Children(func() {
		ui.Text(c, label).FontSize(textSize(textInterface, -1.5)).TextColor(jui.InkTertiaryColor(t)).SingleLine()
		if chat.effortPending {
			a.spinner(c, "effort pending", t.TextMuted)
		} else if chat.effortError != "" {
			ui.Icon(c, jui.IconAlert).FontSize(9).TextColor(t.Danger)
		}
	})
	if chip.Clicked() {
		s.effortOpen = !s.effortOpen
		s.restoreFocus = true
		if s.effortOpen {
			s.modelOpen, s.permissionOpen, s.engineOpen = false, false, false
			s.dismissSlash(a.draft)
			if !chat.modelsLoaded && isCatalogEngine(chat.meta) {
				a.loadComposerModels(chat)
			}
			s.effortCursor = 0
			for i, value := range choices {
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
			if isCatalogEngine(chat.meta) && !chat.modelsLoaded && a.composerModelsFailure(chat) == "" {
				ui.Row(c).Padding(10).Children(func() { a.spinner(c, "composer efforts", t.TextMuted) })
				return
			}
			s.effortCursor = min(s.effortCursor, len(choices)-1)
			for i, value := range choices {
				tip := "Reasoning effort: " + effortName(value) + "; the chat's live value wins"
				if value == "" {
					tip = "Inherit the current environment and the model's default"
				}
				row := ui.ButtonBase(c.Key("effort "+value)).KeepFocus().FillWidth().Padding(9, 10).Radius(6).
					Label("chat effort " + effortName(value)).Tooltip(tip).Gap(8)
				if i == s.effortCursor || row.Hovered() {
					row.Background(t.SurfaceHover)
				}
				row.Children(func() {
					ui.Text(c, effortName(value)).Grow(1).FontSize(textSize(textInterface, 0)).SingleLine()
					if value == chat.meta.Effort {
						ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.Accent)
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
