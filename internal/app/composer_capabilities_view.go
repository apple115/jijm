package app

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
	jui "jijm/internal/ui"
)

// composerKey is called only through OnTextKey. k sees text typed in the
// same input batch, and mygo leaves composing keys to the input method.
func (a *App) composerKey(chat *chatState, k ui.TextKey) bool {
	if chat == nil || a.active() != chat || k.Mods != 0 {
		return false
	}
	defer a.publishUI()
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
		s.modelCursor = min(s.modelCursor, max(0, len(choices)-1))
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

// composerSlashStatus is what the slash palette's header says of the list.
type composerSlashStatus struct {
	status  string
	pending bool
	failure string
}

// composerSlashCursor is the slash palette's keyboard choice.
type composerSlashCursor struct {
	cursor int
	reveal bool
}

func (a *App) composerSlashView(chat *chatState, in *ui.TextAreaElement, box ui.Element) {
	if chat == nil {
		return
	}
	s := &chat.composer
	list := selFunc(a, func() []claude.SlashCommand {
		s := &chat.composer
		cmds := a.composerCommands(chat)
		if ChatRoleOf(chat.meta) != ChatRoleBot && strings.TrimSpace(s.slashQuery) != "" {
			cmds = withBuiltinSlashCommands(cmds)
		}
		return slashMatches(cmds, s.slashQuery)
	}, func(x, y []claude.SlashCommand) bool { return reflect.DeepEqual(x, y) })
	status := selFunc(a, func() composerSlashStatus {
		status, pending := a.composerCommandStatus(chat, len(list.Get()))
		return composerSlashStatus{status: status, pending: pending, failure: a.chatCommands(chat).err}
	}, func(x, y composerSlashStatus) bool { return x == y })
	cursor := sel(a, func() composerSlashCursor {
		return composerSlashCursor{cursor: chat.composer.slashCursor, reveal: chat.composer.slashReveal}
	})
	open := sel(a, func() bool { return chat.composer.slashOpen })
	visible := func() bool { return open.Get() && in.Focused() && !in.Composing() }
	ui.Show(visible, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			matches := list.Peek()
			height := s.slashHeight
			if height == 0 {
				height = float32(max(2, min(7, len(matches)))) * 36
				if len(matches) == 0 && a.commandsPending(chat) {
					height = 144
				}
				s.slashHeight = height
			}
			styleComposerPalette(panel, "slash palette", box, 520, height+50)
			panel.OnPressOutside(func() {
				s.dismissSlash(a.draft)
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				s.dismissSlash(a.draft)
				a.publishUI()
			})
			ui.Dynamic(func() {
				v := status.Get()
				a.composerDiscoveryHeader("/"+s.slashQuery, v.status, v.pending, v.failure, "retry slash commands", func() {
					a.retryComposerCommands(chat)
					a.publishUI()
				})
			})
			ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
				ui.Dynamic(func() {
					matches := list.Get()
					if len(matches) == 0 {
						v := status.Get()
						composerEmptyState(v.status, v.failure)
					}
					for i, command := range matches {
						row := ui.ButtonBase().Key(strconv.Itoa(i)+":"+command.Name).KeepFocus().
							Style(
								style.Width(style.Fill), style.Height(36), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8),
								style.Background(func() style.Color {
									if cursor.Get().cursor == i {
										return style.Palette.SurfaceHover
									}
									return style.Transparent
								}),
								style.Hover(style.Background(style.Palette.SurfaceHover)),
							).
							Label("slash command " + command.Name).
							Tooltip(strings.TrimSpace(command.Description + " " + command.ArgumentHint))
						row.Children(func() {
							ui.Text("/"+strings.TrimPrefix(command.Name, "/")).Style(style.Font("monospace"), style.FontSize(textSize(textCode, 0)), style.SingleLine(true))
							detail := command.Description
							if detail == "" {
								detail = command.ArgumentHint
							}
							ui.Text(detail).Style(style.MinWidth(0), style.Grow(1), style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
						})
						ui.Effect(func() {
							if c := cursor.Get(); c.cursor == i && c.reveal {
								row.ScrollIntoView(ui.ScrollIntoViewOptions{})
							}
						})
						row.OnClick(func() {
							if a.active() != chat {
								return
							}
							next := commandDraft(command)
							a.draft, chat.draft = next, next
							in.ReplaceText(0, math.MaxInt, next)
							s.dismissSlash(next)
							s.restoreFocus = true
							a.publishUI()
						})
					}
				})
			})
		})
	})
}

// commandsPending reports whether the command list is still loading, so the
// first open of the palette can wait at its loading height.
func (a *App) commandsPending(chat *chatState) bool {
	c := ui.Current()
	s := a.chatCommands(chat)
	if chat.commandsLoaded || s.err != "" {
		return false
	}
	if s.started.IsZero() {
		s.started = c.Now()
	}
	return c.Now().Sub(s.started) < composerCommandsTimeout
}

// composerModelSnap is what the model palette draws.
type composerModelSnap struct {
	loaded   bool
	failure  string
	choices  []claude.ModelInfo
	cursor   int
	selected int
	reveal   bool
}

func (a *App) composerModelView(chat *chatState, box ui.Element) {
	c := ui.Current()
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	modelWidth := func() float32 { return min(float32(200), max(48, a.chatPaneWidth()-224)) }
	label := sel(a, func() string {
		l, _ := a.modelStatus(chat)
		return l
	})
	tip := sel(a, func() string {
		_, t := a.modelStatus(chat)
		return t
	})
	ui.Row().Style(style.MinWidth(0), style.MaxWidth(modelWidth)).Children(func() {
		chip := ui.ButtonBase().KeepFocus().Style(style.MaxWidth(modelWidth), style.Padding(0), style.Radius(0), style.Gap(jui.Space4)).Label("chat model").Tooltip(tip)
		chip.Children(func() {
			ui.Text(func() string { return label.Get() }).Style(style.FontSize(textSize(textInterface, -1.5)), style.MinWidth(0), style.Grow(1), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
			ui.Dynamic(func() {
				switch {
				case chat.modelPending:
					a.spinner("model pending", style.Palette.TextMuted)
				case chat.modelError != "":
					ui.Icon(jui.IconAlert).Style(style.FontSize(9), style.NoShrink(true), style.TextColor(style.Palette.Danger))
				}
			})
		})
		chip.OnClick(func() {
			s.modelOpen = !s.modelOpen
			s.restoreFocus = true
			if s.modelOpen {
				s.effortOpen, s.permissionOpen, s.engineOpen = false, false, false
				s.dismissSlash(a.draft)
				s.modelCursor, s.modelReveal = a.composerSelectedModelIndex(chat), true
				a.refreshChatModels(chat, false)
			}
			a.publishUI()
		})
		open := sel(a, func() bool { return chat.composer.modelOpen })
		ui.Show(open, func() {
			ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
				styleComposerPalette(panel, "model palette", box, 360, 0)
				panel.OnPressOutside(func() {
					s.modelOpen, s.restoreFocus = false, true
					a.publishUI()
				})
				panel.OverlayShortcut(0, ui.KeyEscape, func() {
					s.modelOpen, s.restoreFocus = false, true
					a.publishUI()
				})
				snap := selFunc(a, func() composerModelSnap {
					return composerModelSnap{
						loaded:   chat.modelsLoaded,
						failure:  a.composerModelsFailure(chat),
						choices:  append([]claude.ModelInfo(nil), a.composerModels(chat)...),
						cursor:   chat.composer.modelCursor,
						selected: a.composerSelectedModelIndex(chat),
						reveal:   chat.composer.modelReveal,
					}
				}, func(x, y composerModelSnap) bool { return reflect.DeepEqual(x, y) })
				ui.Dynamic(func() {
					v := snap.Get()
					if !v.loaded {
						if v.failure == "" {
							ui.Row().Style(style.Padding(jui.Space12)).Children(func() { a.spinner("composer models", style.Palette.TextMuted) })
							return
						}
						ui.Row().Style(style.Width(style.Fill), style.Padding(jui.Space12, jui.Space8), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
							ui.Icon(jui.IconAlert).Style(style.FontSize(12), style.NoShrink(true), style.TextColor(style.Palette.Danger))
							ui.Text(v.failure).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.MinWidth(0), style.Grow(1)).Tooltip(v.failure)
						})
						retry := ui.ButtonBase().Key("retry models").KeepFocus().
							Style(style.Width(style.Fill), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8), style.Hover(style.Background(style.Palette.SurfaceHover))).
							Label("retry models").Tooltip(v.failure + "\nRetry")
						retry.Children(func() {
							ui.Icon(iconRefresh).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted))
							ui.Text("Retry").Style(style.FontSize(textSize(textInterface, 0)))
						})
						retry.OnClick(func() {
							a.refreshChatModels(chat, true)
							a.publishUI()
						})
						return
					}
					cursor := min(v.cursor, max(0, len(v.choices)-1))
					ui.ScrollView().Style(style.MaxHeight(320)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
						for i, model := range v.choices {
							rowStyle := []style.Attr{style.Width(style.Fill), style.Padding(jui.Space12, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8), jui.ItemColorMotion()}
							if i == cursor {
								rowStyle = append(rowStyle, style.Background(style.Palette.SurfaceHover))
							} else {
								rowStyle = append(rowStyle, style.Hover(style.Background(style.Palette.SurfaceHover)))
							}
							row := ui.ButtonBase().Key(model.Value).KeepFocus().Style(rowStyle...).Label("chat model " + model.Value)
							row.Children(func() {
								name := model.DisplayName
								if name == "" {
									name = model.Value
								}
								ui.Text(name).Style(style.Grow(1), style.FontSize(textSize(textInterface, 0)), style.SingleLine(true))
								if i == v.selected {
									ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.Accent))
								}
							})
							if i == cursor && v.reveal {
								row.ScrollIntoView(ui.ScrollIntoViewOptions{})
							}
							row.OnClick(func() {
								a.chooseComposerModel(chat, model.Value)
								a.publishUI()
							})
						}
					})
					s.modelReveal = false
				})
			})
		})
	})
}

// composerEngineSnap is what the engine palette draws.
type composerEngineSnap struct {
	pending bool
	err     string
	current chatengine.ID
	carry   bool
	remote  bool
}

// composerEngineView is the one selector that decides who runs the chat's
// next turn. It is shown for user chats on this device; the choice keeps the
// chat, its rows and every engine's own session.
func (a *App) composerEngineView(chat *chatState, box ui.Element) {
	c := ui.Current()
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	tip := sel(a, func() string {
		tip := "Switch chat engine; history and each engine's session are kept"
		if chat.enginePending {
			tip += "; waiting for the host"
		}
		if chat.engineError != "" {
			tip += "；" + chat.engineError
		}
		return tip
	})
	label := sel(a, func() string { return chatEngineDisplayName(chatEngineID(chat.meta)) })
	chip := ui.ButtonBase().Key("engine chip").KeepFocus().Label("chat engine").
		Tooltip(tip).Style(style.Padding(0), style.Radius(0), style.Gap(jui.Space4))
	chip.Children(func() {
		ui.Text(func() string { return label.Get() }).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
		ui.Dynamic(func() {
			switch {
			case chat.enginePending:
				a.spinner("engine pending", style.Palette.TextMuted)
			case chat.engineError != "":
				ui.Icon(jui.IconAlert).Style(style.FontSize(9), style.TextColor(style.Palette.Danger))
			}
		})
	})
	chip.OnClick(func() {
		s.engineOpen = !s.engineOpen
		s.restoreFocus = true
		if s.engineOpen {
			s.modelOpen, s.effortOpen, s.permissionOpen = false, false, false
			s.dismissSlash(a.draft)
		}
		a.publishUI()
	})
	open := sel(a, func() bool { return chat.composer.engineOpen })
	ui.Show(open, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			styleComposerPalette(panel, "engine palette", box, 260, 0)
			panel.OnPressOutside(func() {
				s.engineOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				s.engineOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			snap := selFunc(a, func() composerEngineSnap {
				return composerEngineSnap{
					pending: chat.enginePending,
					err:     chat.engineError,
					current: chatEngineID(chat.meta),
					carry:   a.chatEngineCarry(chat),
					remote:  a.chatIsRemote(chat),
				}
			}, func(x, y composerEngineSnap) bool { return x == y })
			ui.Dynamic(func() {
				v := snap.Get()
				for _, choice := range chatEngineChoices {
					row := ui.ButtonBase().Key("engine "+string(choice)).KeepFocus().
						Style(style.Width(style.Fill), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8), style.Hover(style.Background(style.Palette.SurfaceHover))).
						Label("chat engine " + string(choice))
					row.Children(func() {
						ui.Text(chatEngineDisplayName(choice)).Style(style.Grow(1), style.FontSize(textSize(textInterface, 0)), style.SingleLine(true))
						if choice == v.current {
							ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.Accent)).Label("engine current")
						}
					})
					row.OnClick(func() {
						a.chooseComposerEngine(chat, choice)
						a.publishUI()
					})
				}
				// A host chat switches with the host's own carry setting; this
				// client's toggle would write its local store and change nothing.
				if !v.remote {
					toggle := ui.ButtonBase().Key("engine carry").KeepFocus().
						Style(style.Width(style.Fill), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8), style.Hover(style.Background(style.Palette.SurfaceHover))).
						Label("carry recent turns")
					toggle.Children(func() {
						ui.Text("Carry recent turns when switching").Style(style.Grow(1), style.FontSize(textSize(textInterface, 0)), style.SingleLine(true))
						if v.carry {
							ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.Accent)).Label("carry on")
						}
					})
					toggle.OnClick(func() {
						a.setChatEngineCarry(chat, !v.carry)
						a.mirrorActive(chat)
						a.publishUI()
					})
				}
			})
		})
	})
}

// composerEffortSnap is what the effort palette draws.
type composerEffortSnap struct {
	pending bool
	err     string
	loaded  bool
	catalog bool
	failure string
	choices []string
	cursor  int
	effort  string
}

func (a *App) composerEffortView(chat *chatState, box ui.Element) {
	c := ui.Current()
	if chat == nil {
		return
	}
	t, s := c.Theme(), &chat.composer
	label := sel(a, func() string {
		l, _ := a.effortStatus(chat)
		return l
	})
	tip := sel(a, func() string {
		_, t := a.effortStatus(chat)
		return t
	})
	chip := ui.ButtonBase().Key("effort chip").KeepFocus().Label("chat effort").
		Tooltip(tip).Style(style.Padding(0), style.Radius(0), style.Gap(jui.Space4))
	chip.Children(func() {
		ui.Text(func() string { return label.Get() }).Style(style.FontSize(textSize(textInterface, -1.5)), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
		ui.Dynamic(func() {
			switch {
			case chat.effortPending:
				a.spinner("effort pending", style.Palette.TextMuted)
			case chat.effortError != "":
				ui.Icon(jui.IconAlert).Style(style.FontSize(9), style.TextColor(style.Palette.Danger))
			}
		})
	})
	chip.OnClick(func() {
		s.effortOpen = !s.effortOpen
		s.restoreFocus = true
		if s.effortOpen {
			s.modelOpen, s.permissionOpen, s.engineOpen = false, false, false
			s.dismissSlash(a.draft)
			if !chat.modelsLoaded && isCatalogEngine(chat.meta) {
				a.loadComposerModels(chat)
			}
			s.effortCursor = 0
			for i, value := range a.chatEffortChoices(chat) {
				if value == chat.meta.Effort {
					s.effortCursor = i
				}
			}
		}
		a.publishUI()
	})
	open := sel(a, func() bool { return chat.composer.effortOpen })
	ui.Show(open, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			styleComposerPalette(panel, "effort palette", box, 220, 0)
			panel.OnPressOutside(func() {
				s.effortOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				s.effortOpen, s.restoreFocus = false, true
				a.publishUI()
			})
			snap := selFunc(a, func() composerEffortSnap {
				return composerEffortSnap{
					pending: chat.effortPending,
					err:     chat.effortError,
					loaded:  chat.modelsLoaded,
					catalog: isCatalogEngine(chat.meta),
					failure: a.composerModelsFailure(chat),
					choices: append([]string(nil), a.chatEffortChoices(chat)...),
					cursor:  chat.composer.effortCursor,
					effort:  chat.meta.Effort,
				}
			}, func(x, y composerEffortSnap) bool { return reflect.DeepEqual(x, y) })
			ui.Dynamic(func() {
				v := snap.Get()
				if v.catalog && !v.loaded && v.failure == "" {
					ui.Row().Style(style.Padding(jui.Space12)).Children(func() { a.spinner("composer efforts", style.Palette.TextMuted) })
					return
				}
				cursor := min(v.cursor, max(0, len(v.choices)-1))
				for i, value := range v.choices {
					tip := "Reasoning effort: " + effortName(value) + "; the chat's live value wins"
					if value == "" {
						tip = "Inherit the current environment and the model's default"
					}
					rowStyle := []style.Attr{style.Width(style.Fill), style.Padding(jui.Space8, jui.Space12), style.Radius(jui.RadiusSM), style.Gap(jui.Space8), jui.ItemColorMotion()}
					if i == cursor {
						rowStyle = append(rowStyle, style.Background(style.Palette.SurfaceHover))
					} else {
						rowStyle = append(rowStyle, style.Hover(style.Background(style.Palette.SurfaceHover)))
					}
					row := ui.ButtonBase().Key("effort " + value).KeepFocus().Style(rowStyle...).Label("chat effort " + effortName(value)).Tooltip(tip)
					row.Children(func() {
						ui.Text(effortName(value)).Style(style.Grow(1), style.FontSize(textSize(textInterface, 0)), style.SingleLine(true))
						if value == v.effort {
							ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.Accent))
						}
					})
					row.OnClick(func() {
						a.chooseComposerEffort(chat, value)
						a.publishUI()
					})
				}
			})
		})
	})
}

func focusComposer(in *ui.TextAreaElement, s *composerState, draft *ui.Signal[string]) {
	ui.OnFrame(func(ui.Frame) bool {
		if s.setCaret {
			in.SetTextSelection(s.caret, s.caret)
			s.setCaret = false
		}
		if s.restoreFocus {
			in.Focus()
			s.restoreFocus = false
		}
		if s.caretEnd {
			n := utf8.RuneCountInString(draft.Peek())
			in.SetTextSelection(n, n)
			s.caretEnd = false
		}
		return true
	})
}
