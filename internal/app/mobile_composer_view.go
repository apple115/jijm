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

func mobileDraftTextWidth(draft string, fontSize float32) float32 {
	width := float32(0)
	for _, r := range draft {
		switch {
		case r >= 0x0300 && r <= 0x036f:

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
		tip = i18n.T("Ask aside", "追问旁白")
	}
	if note != "" {
		tip = tip + "（" + note + "）"
	}
	disabled := !ready || (strings.TrimSpace(a.draft) == "" && (btwOpen || (len(a.draftImages) == 0 && len(a.draftAttachments) == 0)))
	b := ui.ButtonBase().KeepFocus().Style(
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

func (a *App) mobileComposer() {

	ui.Column().Label("composer").Style(
		s.Width(func() float32 { return a.chatColumnWidth() }), s.AlignSelf(s.Center),
		s.Padding(0, 0, jui.Space4, 0), s.Gap(jui.Space8), s.NoShrink(true),
	).Children(func() {
		a.stashedDraftBanner()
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

		size := c.Size()
		capsule := ui.Row().Label("mobile composer capsule").Style(
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: jui.ScaledMs(jui.Motion().ListDuration), Ease: jui.FastOut()},
				Pose:      true,
			}),
			s.Width(s.Fill),
			s.Padding(func() s.Edges {
				padV := jui.Space4
				if size.Get().Width >= mobileWideBreakpoint {
					padV = jui.Space8
				}
				return s.Pad(padV, jui.Space8)
			}),
			s.Gap(jui.Space8),
			s.Radius(func() float32 {
				if size.Get().Width >= mobileWideBreakpoint {
					return jui.RadiusMD
				}
				return jui.RadiusXL
			}),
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

		// 键盘开着时只用键盘右下角的「发送」键：应用内圆钮先收键盘、要点
		// 第二次才发，故此时藏起来；键盘收起后它再出现。
		var composerField *ui.TextAreaElement
		capsule.Children(func() {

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
					ui.Text(i18n.T("Stop", "停止")).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Background), s.SingleLine(true))
				})
				stopDict.OnClick(a.toggleMobileDictation)
			})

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
					composerField = a.composerInput(capsule, 34, 7)
				})
			})

			ui.Dynamic(func() {
				rightSig.Get()
				keyboardOpen := composerField != nil && composerField.Focused()
				chat := a.active()
				btwOpen := chat != nil && chat.btw.open

				ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.Justify(s.End), s.NoShrink(true)).Children(func() {
					if !btwOpen && chat != nil {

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
							m.Item(i18n.T("Files", "文件")).Icon(jui.MenuIcon(jui.IconPaperclip)).OnClick(a.pickAttachments)
							m.Item(i18n.T("Paste image", "粘贴图片")).Icon(jui.MenuIcon(jui.IconClipboard)).OnClick(a.pasteClipboardImage)
							m.Item(i18n.T("Sketch", "画板")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() {
								a.mobileUI.sketchOpen = true
								a.publishUI()
							})
						}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.End}})

						dictTip := i18n.T("Dictate", "语音")
						if a.mobileUI.dictating {
							dictTip = i18n.T("Stop", "停止")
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
					if !keyboardOpen {
						a.mobileComposerSendButton(chat, btwOpen)
					}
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
						if ChatRoleOf(chat.meta) != ChatRoleBot {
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
