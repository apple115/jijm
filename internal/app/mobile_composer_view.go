package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobileShortModelLabel(chat *chatState) string {
	if chat == nil {
		return ""
	}
	label, _ := a.modelStatus(chat)
	label = strings.TrimSpace(label)
	if len(label) >= 7 && strings.EqualFold(label[:7], "claude ") {
		label = strings.TrimSpace(label[7:])
	}
	label = strings.ReplaceAll(label, " (1M)", " 1M")
	if label == "" || strings.EqualFold(label, "default") {
		name := chatEngineDisplayName(chatEngineID(chat.meta))
		if name == "Claude Code" {
			return "Claude"
		}
		return name
	}
	return label
}

func mobileShortEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "medium":
		return "med"
	default:
		return strings.TrimSpace(effort)
	}
}

func mobileShortPermission(mode string) string {
	switch mode {
	case "bypassPermissions":
		return "Bypass"
	case "plan":
		return "Plan"
	case "acceptEdits":
		return "Edits"
	case "ask":
		return "Ask"
	default:
		return "Auto"
	}
}

func (a *App) mobileComposerSummary(chat *chatState) string {
	if chat == nil {
		return ""
	}
	base := a.mobileShortModelLabel(chat)
	if effort := strings.TrimSpace(chat.meta.Effort); effort != "" {
		return base + " · " + mobileShortEffort(effort)
	}
	if ChatRoleOf(chat.meta) != ChatRoleBot {
		return base + " · " + mobileShortPermission(permissionModeForChat(chat.meta))
	}
	return base
}

// mobileComposerExpanded reports whether the draft outgrows the single-row
// capsule, so the capsule stacks: the text takes the full width on the first
// row and the trailing controls drop to a right-aligned row below it. In the
// single row the controls reserve their column for every line, which is why
// a long draft used to wrap in the left half with the right half empty.
//
// The answer depends only on the draft and the window width, never on the
// current layout, so crossing the threshold while typing flips once and
// cannot oscillate. The width is estimated (wide runes at a full em, the
// rest at half) against the single-row text width: the column's 24 of
// side air on a phone, the capsule's own 16, the 148 of trailing controls (add, voice, options, send and their
// plus their 8 gap, and the text row's 8 left inset. The 0.95 factor
// leaves room for word wrap breaking a line a little early.
func mobileComposerExpanded(draft string, windowWidth, fontSize float32) bool {
	if strings.Contains(draft, "\n") {
		return true
	}
	if windowWidth <= 0 || fontSize <= 0 {
		return false
	}
	avail := windowWidth - 24 - 16 - 148 - 8 - 8
	if avail < 80 {
		avail = 80
	}
	return mobileDraftTextWidth(draft, fontSize) > avail*0.95
}

// mobileDraftTextWidth estimates a draft's rendered width: wide (CJK,
// fullwidth, emoji) runes at one em, combining marks at nothing, and every
// other rune at half an em.
func mobileDraftTextWidth(draft string, fontSize float32) float32 {
	width := float32(0)
	for _, r := range draft {
		switch {
		case r >= 0x0300 && r <= 0x036f:
			// Combining marks ride on the previous rune.
		case mobileWideRune(r):
			width += fontSize
		default:
			width += fontSize * 0.5
		}
	}
	return width
}

func mobileWideRune(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x11ff,
		r >= 0x2e80 && r <= 0x303e,
		r >= 0x3041 && r <= 0x33ff,
		r >= 0x3400 && r <= 0x4dbf,
		r >= 0x4e00 && r <= 0x9fff,
		r >= 0xa000 && r <= 0xa4cf,
		r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe30 && r <= 0xfe4f,
		r >= 0xff00 && r <= 0xff60,
		r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f300 && r <= 0x1f64f,
		r >= 0x1f900 && r <= 0x1f9ff,
		r >= 0x20000 && r <= 0x2fffd,
		r >= 0x30000 && r <= 0x3fffd:
		return true
	}
	return false
}

func (a *App) mobileComposerSendButton(chat *chatState, btwOpen bool) {
	ready, note := a.composerSendReady(chat)
	tip := i18n.T("Send", "发送")
	if btwOpen {
		tip = i18n.T("Ask about the aside", "追问当前旁白")
	}
	if note != "" {
		tip = tip + "（" + note + "）"
	}
	disabled := !ready || (strings.TrimSpace(a.draft) == "" && (btwOpen || (len(a.draftImages) == 0 && len(a.draftAttachments) == 0)))
	b := ui.ButtonBase().Style(
		s.Width(34), s.Height(34), s.Radius(jui.RadiusPill), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(s.Palette.Text),
		s.Disabled(s.Opacity(0.35)),
	).Label("send").Tooltip(tip).Disabled(disabled)
	b.Children(func() {
		ui.Icon(jui.IconSend).Style(s.FontSize(14), s.TextColor(s.Palette.Background))
	})
	b.OnClick(func() {
		if !disabled {
			a.send(a.draft)
		}
	})
}

// mobileComposer renders the low-slung stadium capsule composer (Radius 22,
// 5px vertical padding, concentric 34x34 Radius 17 circular end controls) so
// the transcript keeps maximum vertical breathing room on phones. A draft
// that would wrap in the single row stacks the capsule instead (see
// mobileComposerExpanded): only styles change, the same elements stay put,
// so typing across the threshold never rebuilds the text field.
func (a *App) mobileComposer() {
	// The capsule takes the chat column's width, centered: on a phone that
	// is the pane less 24, so its edges land on the same 12pt guide as the
	// transcript and the status bar above it; on a wide pane it stops at
	// the column instead of stretching edge to edge.
	ui.Column().Label("composer").Style(
		s.Width(func() float32 { return a.chatColumnWidth() }), s.AlignSelf(s.Center),
		s.Padding(0, 0, jui.Space4, 0), s.Gap(jui.Space8), s.NoShrink(true),
	).Children(func() {
		ui.Show(sel(a, func() bool {
			c := a.active()
			return c == nil || !c.btw.open
		}), func() { a.draftImageView(); a.draftAttachmentView() })

		c := ui.Current()
		expanded := sel(a, func() bool {
			return mobileComposerExpanded(a.draft, c.Size().Get().Width, textSize(textBody, 0))
		})
		stackedAxis := func() s.Axis {
			if expanded.Get() {
				return s.Vertical
			}
			return s.Horizontal
		}

		// Phones keep the stadium: at phone widths every point of capsule
		// height counts. A wide stage has room to spare, so the composer
		// takes the desktop rectangle (RadiusMD, 8px padding) instead.
		capsuleRadius := jui.RadiusXL
		capsulePadV := jui.Space4
		if c.Size().Get().Width >= mobileWideBreakpoint {
			capsuleRadius = jui.RadiusMD
			capsulePadV = jui.Space8
		}
		capsule := ui.Row().Label("mobile composer capsule").Style(
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: jui.ScaledMs(jui.Motion().ListDuration), Ease: jui.FastOut()},
				Pose:      true,
			}),
			s.Width(s.Fill), s.Padding(capsulePadV, jui.Space8), s.Gap(jui.Space8), s.Radius(capsuleRadius),
			s.Direction(stackedAxis),
			s.Align(func() s.Alignment {
				if expanded.Get() {
					return s.Stretch
				}
				return s.End
			}),
			s.Background(func() s.Color { return jui.RaisedSurface(ui.Current().Theme()) }),
			s.BorderWidth(func() float32 {
				if c := a.active(); c != nil && c.btw.open {
					return 1.5
				}
				return 1
			}),
			s.BorderColor(func() s.Color {
				if c := a.active(); c != nil && c.btw.open {
					return s.Palette.Accent
				}
				return s.Palette.Border
			}),
		)
		a.mobileComposerOptionsPalette(capsule)

		leftSig := sel(a, func() string {
			chat := a.active()
			id := ""
			btw := false
			if chat != nil {
				id = chat.meta.ID
				btw = chat.btw.open
			}
			return fmt.Sprint(id, "|", btw, "|", a.mobileUI.dictating)
		})
		rightSig := sel(a, func() string {
			chat := a.active()
			btw := chat != nil && chat.btw.open
			ready, note := a.composerSendReady(chat)
			working := a.remoteChatWorking(chat)
			stopReady, stopTip := a.composerStopReady(chat)
			pending := chat != nil && (chat.modelPending || chat.enginePending || chat.effortPending || chat.modePending)
			hasErr := chat != nil && (chat.modelError != "" || chat.engineError != "" || chat.effortError != "" || chat.modeError != "")
			id := ""
			if chat != nil {
				id = chat.meta.ID
			}
			return fmt.Sprint(
				id, "|", btw, "|", working, "|", stopReady, "|", stopTip, "|",
				ready, "|", note, "|", strings.TrimSpace(a.draft) == "", "|",
				len(a.draftImages), "|", len(a.draftAttachments), "|",
				a.mobileUI.composerOptsOpen, "|", a.mobileUI.dictating, "|", pending, "|", hasErr, "|", a.mobileComposerSummary(chat),
			)
		})

		capsule.Children(func() {
			// Leading controls inside the stadium pill.
			ui.Dynamic(func() {
				leftSig.Get()
				chat := a.active()
				btwOpen := chat != nil && chat.btw.open
				if btwOpen {
					ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true), s.Height(34)).Children(func() {
						ui.Row().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusMD), s.Background(s.Palette.Accent), s.NoShrink(true)).Children(func() {
							ui.Text("/btw").Style(s.Font("monospace"), mobileMonoFontSize(11), s.FontWeight(s.Bold), s.TextColor(s.Palette.AccentText), s.SingleLine(true))
						})
						closeBtn := ui.ButtonBase().Label("composer.mobile.closeBtw").Style(
							s.Width(30), s.Height(30), s.Radius(jui.RadiusLG), s.NoShrink(true),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
						)
						closeBtn.Children(func() {
							ui.Icon(jui.IconClose).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
						})
						closeBtn.OnClick(func() { a.handleBtwEscape(chat) })
					})
					return
				}
				if chat == nil || !a.mobileUI.dictating {
					return
				}
				stopDict := ui.ButtonBase().Label("composer.mobile.stopDictation").Style(
					s.Height(30), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Background(s.Palette.Danger),
				)
				stopDict.Children(func() {
					ui.Text(i18n.T("Stop", "停止语音")).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Background), s.SingleLine(true))
				})
				stopDict.OnClick(a.toggleMobileDictation)
			})

			// Expanding center text area.
			ui.DynamicOn(sel(a, func() string {
				if chat := a.active(); chat != nil {
					return chat.meta.ID
				}
				return ""
			}).Get, func(string) {
				ui.Row().Style(
					s.Grow(func() float32 {
						if expanded.Get() {
							return 0
						}
						return 1
					}),
					s.MinWidth(0), s.Padding(0, 0, 0, jui.Space8), s.Align(s.Center),
				).Children(func() {
					a.composerInput(capsule, 34, 7)
				})
			})

			// Trailing controls inside the stadium pill (right-hand easy reach).
			ui.Dynamic(func() {
				rightSig.Get()
				chat := a.active()
				btwOpen := chat != nil && chat.btw.open
				// Justify End is a no-op in the single row (the row hugs its
				// buttons at the end); stacked, the capsule stretches this row
				// to the full width and End puts the buttons back at the right.
				ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
					if !btwOpen && chat != nil {
						// Quiet glyphs inside the capsule: only Send is filled, so
						// the eye lands on the one action that acts. Hover (or
						// opening Options) still gives a control its ground.
						addBtn := ui.ButtonBase().Label("composer.mobile.add").Tooltip(i18n.T("Add", "添加")).Style(
							s.Width(34), s.Height(34), s.Radius(jui.RadiusPill), s.NoShrink(true),
							s.Align(s.Center), s.Justify(s.Center),
							s.Hover(s.Background(s.Palette.SurfacePressed)),
						)
						addBtn.Children(func() {
							ui.Icon(jui.IconPlus).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
						})
						addBtn.PopoverMenuButton(func(m *ui.Menu) {
							m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideTop, Align: s.End}))
							m.Item(i18n.T("Camera", "拍照")).Icon(jui.MenuIcon(jui.IconEye)).OnClick(a.pickCameraPhoto)
							m.Item(i18n.T("Photos", "相册图片")).Icon(jui.MenuIcon(jui.IconImage)).OnClick(a.pickImages)
							m.Item(i18n.T("Files", "添加文件")).Icon(jui.MenuIcon(jui.IconPaperclip)).OnClick(a.pickAttachments)
							m.Item(i18n.T("Paste image", "粘贴图片")).Icon(jui.MenuIcon(jui.IconClipboard)).OnClick(a.pasteClipboardImage)
							m.Item(i18n.T("Sketch", "手绘草图")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() {
								a.mobileUI.sketchOpen = true
								a.publishUI()
							})
						}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.End}})

						// Voice input sits outside the Add menu: it is used on nearly
						// every message, so it earns a permanent seat next to Send;
						// photos and files stay in the menu behind "+".
						dictTip := i18n.T("Voice dictation", "语音输入")
						if a.mobileUI.dictating {
							dictTip = i18n.T("Stop dictation", "停止语音输入")
						}
						dictBtn := ui.ButtonBase().Label("composer.mobile.dictation").Tooltip(dictTip).Style(
							s.Width(34), s.Height(34), s.Radius(jui.RadiusPill), s.NoShrink(true),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color {
								if a.mobileUI.dictating {
									return s.Palette.Text
								}
								return s.Transparent
							}),
							s.When(a.mobileUI.dictating, s.Hover(s.Opacity(0.88))),
							s.When(!a.mobileUI.dictating, s.Hover(s.Background(s.Palette.SurfacePressed))),
						)
						dictBtn.Children(func() {
							fg := s.Palette.Text
							if a.mobileUI.dictating {
								fg = s.Palette.Background
							}
							ui.Icon(jui.IconMic).Style(s.FontSize(15), s.TextColor(fg))
						})
						dictBtn.OnClick(a.toggleMobileDictation)
						optsOpen := a.mobileUI.composerOptsOpen
						pending := chat.modelPending || chat.enginePending || chat.effortPending || chat.modePending
						hasErr := chat.modelError != "" || chat.engineError != "" || chat.effortError != "" || chat.modeError != ""
						summary := a.mobileComposerSummary(chat)
						optsBtn := ui.ButtonBase().Label("composer.mobile.options").Tooltip(summary).Style(
							s.Width(34), s.Height(34), s.Radius(jui.RadiusPill), s.NoShrink(true),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color {
								if optsOpen {
									return s.Palette.Text
								}
								return s.Transparent
							}),
							s.When(optsOpen, s.Hover(s.Opacity(0.88))),
							s.When(!optsOpen, s.Hover(s.Background(s.Palette.SurfacePressed))),
						)
						optsBtn.Children(func() {
							switch {
							case pending:
								fg := s.Palette.TextMuted
								if optsOpen {
									fg = s.Palette.Background
								}
								a.spinner("mobile options pending", fg)
							case hasErr:
								ui.Icon(jui.IconAlert).Style(s.FontSize(14), s.TextColor(s.Palette.Danger))
							default:
								fg := s.Palette.TextMuted
								if optsOpen {
									fg = s.Palette.Background
								}
								ui.Icon(jui.IconChip).Style(s.FontSize(15), s.TextColor(fg))
							}
						})
						optsBtn.OnClick(func() {
							a.mobileUI.composerOptsOpen = !a.mobileUI.composerOptsOpen
							if a.mobileUI.composerOptsOpen {
								if cur := a.active(); cur != nil {
									a.refreshChatModels(cur, false)
									if !cur.modelsLoaded && isCatalogEngine(cur.meta) {
										a.loadComposerModels(cur)
									}
								}
							}
							a.publishUI()
						})
					}
					if !btwOpen && a.remoteChatWorking(chat) {
						ready, tip := a.composerStopReady(chat)
						workbenchStopButton(tip, !ready, a.stopActiveChatTurn)
					}
					a.mobileComposerSendButton(chat, btwOpen)
				})
			})
		})
	})
}

func (a *App) mobileComposerOptionsPalette(box ui.Element) {
	open := sel(a, func() bool { return a.mobileUI.composerOptsOpen && a.active() != nil })
	rev := a.mobileUIRev()
	ui.Show(open, func() {
		ui.AttachTo(box, composerPalettePlacement, func(panel ui.Element) {
			styleComposerPalette(panel, "mobile composer options", box, 340, 0)
			panel.OnPressOutside(func() {
				a.mobileUI.composerOptsOpen = false
				a.publishUI()
			})
			panel.OverlayShortcut(0, ui.KeyEscape, func() {
				a.mobileUI.composerOptsOpen = false
				a.publishUI()
			})
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(380)).ScrollbarStyle(jui.MenuScrollbar).Children(func() {
				ui.Dynamic(func() {
					rev.Get()
					chat := a.active()
					if chat == nil {
						return
					}
					ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12), s.Gap(jui.Space12)).Children(func() {
						sectionSep := false
						addDivider := func() {
							if sectionSep {
								jui.Hairline(s.Palette.Border, false)
							}
							sectionSep = true
						}
						if ChatRoleOf(chat.meta) == ChatRoleUser {
							addDivider()
							curEngine := chatEngineID(chat.meta)
							a.mobileOptionSection(i18n.T("Engine", "引擎"), func() {
								ui.Row().Style(s.Wrap(true), s.Gap(jui.Space8)).Children(func() {
									for _, choice := range chatEngineChoices {
										ch := choice
										mobileChoiceChip(chatEngineDisplayName(ch), "mobile.opt.engine."+string(ch), ch == curEngine, func() {
											a.chooseComposerEngine(chat, ch)
											chat.composer.restoreFocus = false
											a.publishUI()
										})
									}
								})
							})
						}

						if ChatRoleOf(chat.meta) != ChatRoleBot {
							addDivider()
							curMode := permissionModeForChat(chat.meta)
							a.mobileOptionSection(i18n.T("Permission", "权限"), func() {
								ui.Row().Style(s.Wrap(true), s.Gap(jui.Space8)).Children(func() {
									for _, value := range permissionModeChoices {
										v := value
										mobileChoiceChip(permissionModeName(v), "mobile.opt.perm."+v, v == curMode, func() {
											a.chooseComposerPermission(chat, v)
											chat.composer.restoreFocus = false
											a.publishUI()
										})
									}
								})
							})
						}

						addDivider()
						effortList := a.chatEffortChoices(chat)
						a.mobileOptionSection(i18n.T("Effort", "思考"), func() {
							ui.Row().Style(s.Wrap(true), s.Gap(jui.Space8)).Children(func() {
								for _, value := range effortList {
									v := value
									label := effortName(v)
									key := v
									if key == "" {
										key = "inherit"
									}
									mobileChoiceChip(label, "mobile.opt.effort."+key, v == chat.meta.Effort, func() {
										a.chooseComposerEffort(chat, v)
										chat.composer.restoreFocus = false
										a.publishUI()
									})
								}
							})
						})

						addDivider()
						a.mobileOptionSection(i18n.T("Model", "模型"), func() {
							if !chat.modelsLoaded {
								failure := a.composerModelsFailure(chat)
								if failure == "" {
									ui.Row().Style(s.Padding(jui.Space8, jui.Space4)).Children(func() {
										a.spinner("mobile models loading", s.Palette.TextMuted)
									})
									return
								}
								ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
									ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
										ui.Icon(jui.IconAlert).Style(s.FontSize(12), s.NoShrink(true), s.TextColor(s.Palette.Danger))
										ui.Text(failure).Style(mobileFontSize(12.5), s.TextColor(s.Palette.Danger), s.Grow(1), s.MinWidth(0))
									})
									a.mobilePillButton(i18n.T("Retry", "重试"), "mobile.opt.modelRetry", false, func() {
										a.refreshChatModels(chat, true)
										a.publishUI()
									}).Style(s.Height(30), s.Padding(0, jui.Space12))
								})
								return
							}
							models := a.composerModels(chat)
							selected := a.composerSelectedModelIndex(chat)
							ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight)).Children(func() {
								for i, model := range models {
									m := model
									name := m.DisplayName
									if name == "" {
										name = m.Value
									}
									row := ui.ButtonBase().Key("mobile-model-"+m.Value).KeepFocus().Label("mobile.opt.model."+m.Value).Style(
										s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
										s.Background(func() s.Color {
											if i == selected {
												return s.Palette.SurfaceHover
											}
											return s.Transparent
										}),
										s.Hover(s.Background(s.Palette.SurfaceHover)),
									)
									row.Children(func() {
										ui.Text(name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(13.5), s.TextColor(s.Palette.Text), s.SingleLine(true))
										if i == selected {
											ui.Icon(jui.IconCheck).Style(s.FontSize(11), s.NoShrink(true), s.TextColor(s.Palette.Accent))
										}
									})
									row.OnClick(func() {
										a.chooseComposerModel(chat, m.Value)
										chat.composer.restoreFocus = false
										a.mobileUI.composerOptsOpen = false
										a.publishUI()
									})
								}
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) mobileOptionSection(title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		ui.Text(title).Style(mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
		body()
	})
}
