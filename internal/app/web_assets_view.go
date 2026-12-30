package app

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	rd "jijm/internal/remotedesktop"
	jui "jijm/internal/ui"
)

func (a *App) webAssetRow(asset core.Asset, projectLevel bool) {
	editing := sel(a, func() bool { return a.assets.inline.open && a.assets.inline.editingID == asset.ID })
	ui.Show(editing, func() {
		a.webAssetInlineFormView(projectLevel)
	}, func() {
		active := sel(a, func() bool { return a.assets.activeID == asset.ID })
		hovered := ui.NewSignal(false)
		isRemote := asset.IsRemoteDesktop()

		liveURL := sel(a, func() string {
			cur := asset
			if latest, _, ok := a.webAssetByID(asset.ID); ok {
				cur = latest
			}
			return a.webAssetLiveURL(cur)
		})
		liveTitle := sel(a, func() string {
			cur := asset
			if latest, _, ok := a.webAssetByID(asset.ID); ok {
				cur = latest
			}
			return a.webAssetLiveTitle(cur)
		})
		liveHost := sel(a, func() string {
			cur := asset
			if latest, _, ok := a.webAssetByID(asset.ID); ok {
				cur = latest
			}
			return a.webAssetLiveHostHint(cur)
		})
		rdState := sel(a, func() rd.State {
			if !isRemote {
				return rd.StateDisconnected
			}
			if e := a.remoteDesktopEntry(asset.ID); e != nil {
				return e.state
			}
			return rd.StateDisconnected
		})
		sleeping := sel(a, func() bool {
			if isRemote {
				return rdState.Get() == rd.StateDisconnected
			}
			v := a.assets.views[asset.ID]
			return v != nil && v.sleeping
		})
		showHost := sel(a, func() bool {
			h := liveHost.Get()
			return h != "" && h != liveTitle.Get()
		})

		rowStyle := s.Of(
			s.Position(s.Relative),
			s.Width(s.Fill),
			s.Height(26),
			s.Radius(jui.RadiusSM),
			s.Padding(0, jui.Space8),
			s.Gap(jui.Space4),
			s.Align(s.Center),
			s.Dynamic(func() s.Attr {
				if active.Get() {
					return sidebarActiveRow(ui.Current().Theme())
				}
				return s.Of()
			}),
			s.When(func() bool { return !active.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover))),
			ui.LiveOpacity(func() float32 {
				if sleeping.Get() && !active.Get() {
					return 0.65
				}
				return 1
			}),
		)
		wrap := ui.Box().Key("wb-asset:"+asset.ID).Style(s.Width(s.Fill), s.Position(s.Relative))
		wrap.Group()
		wrap.OnHover(func(in bool) { hovered.Set(in) })
		wrap.Children(func() {
			b := ui.ButtonBase().Label("web asset " + asset.ID).Style(rowStyle).Tooltip(func() string {
				if isRemote {
					base := liveHost.Get() + " · " + liveURL.Get()
					switch rdState.Get() {
					case rd.StateConnected:
						return base + i18n.T(" · on", " · 已连")
					case rd.StateConnecting:
						return base + i18n.T(" · …", " · 连接中")
					case rd.StateError:
						return base + i18n.T(" · err", " · 失败")
					default:
						return base + i18n.T(" · off", " · 断开")
					}
				}
				if sleeping.Get() {
					return liveURL.Get() + i18n.T(" · sleep", " · 休眠")
				}
				return liveURL.Get()
			})
			favRev := sel(a, func() uint64 { return a.assets.faviconRev })
			b.Children(func() {
				if isRemote {
					ui.Box().Style(s.Position(s.Relative), s.Width(14), s.Height(14), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Icon(jui.IconMonitor).Style(
							s.FontSize(12), s.NoShrink(true),
							s.TextColor(func() s.Color {
								if active.Get() {
									return ui.Current().Theme().Text
								}
								return jui.InkTertiaryColor(ui.Current().Theme())
							}),
						)
						ui.DynamicOn(rdState.Get, func(st rd.State) {
							if st != rd.StateConnected && st != rd.StateConnecting {
								return
							}
							dotColor := s.Palette.Success
							if st == rd.StateConnecting {
								dotColor = s.Palette.Warning
							}
							ui.Box().Style(
								s.Position(s.Absolute), s.Right(-1), s.Bottom(-1),
								s.Width(5), s.Height(5), s.Radius(jui.RadiusXS),
								s.Background(dotColor),
								s.BorderWidth(1), s.BorderColor(s.Palette.Background),
							)
						})
					})
				} else {
					ui.Dynamic(func() {
						_ = favRev.Get()
						if icon, ok := a.webAssetFavicon(liveURL.Get()); ok {
							ui.Image(func() ui.ImageSource { return icon }).Fit(ui.Contain).
								Style(s.Width(13), s.Height(13), s.Radius(3), s.NoShrink(true))
							return
						}
						ui.Icon(jui.IconGlobe).Style(
							s.FontSize(12), s.NoShrink(true),
							s.TextColor(func() s.Color {
								if active.Get() {
									return ui.Current().Theme().Text
								}
								return jui.InkTertiaryColor(ui.Current().Theme())
							}),
						)
					})
				}
				ui.Text(liveTitle).Style(
					s.FontSize(textSize(textInterface, -0.5)),
					s.SingleLine(true),
					s.Grow(1),
					s.MinWidth(0),
					s.When(active, s.TextColor(s.Palette.Text), s.FontWeight(550)),
					s.When(func() bool { return !active.Get() }, s.TextColor(s.Palette.TextMuted)),
				)
				ui.Show(showHost, func() {
					ui.Text(liveHost).Style(
						s.FontSize(textSize(textInterface, -2)),
						s.Font("monospace"),
						s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }),
						s.NoShrink(true),
						s.GroupHover(s.Opacity(0)),
					)
				})
			})
			b.OnClick(func() {
				a.openWebAsset(asset.ID)
			})
			b.ContextMenu(func(m *ui.Menu) {
				if isRemote {
					a.remoteDesktopMenuItems(m, asset)
				} else {
					a.webAssetMenuItems(m, asset)
				}
			})

			reveal := s.Of(
				s.Opacity(0),
				s.GroupHover(s.Opacity(1)),
				s.GroupFocusWithin(s.Opacity(1)),
				s.When(a.mobileMode, s.Opacity(1)),
			)
			ui.DynamicOn(active.Get, func(isActive bool) {
				end := s.Palette.SurfaceHover
				if isActive {
					end = sidebarActiveFill(ui.Current().Theme())
				}
				fade := ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
					{Color: end.Alpha(0), At: 0},
					{Color: end.Alpha(0), At: .35},
					{Color: end, At: .72},
					{Color: end, At: 1},
				}}
				ui.Box().Style(
					s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(84),
					s.Radius(0, jui.RadiusSM, jui.RadiusSM, 0),
					ui.GradientFill(fade), reveal,
				).PassThrough(true).AccessHidden(true)
			})

			ui.Row().Style(
				s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0),
				s.Align(s.Center), s.Gap(1), reveal,
			).Children(func() {
				if isRemote {
					a.chatRowAction("asset reconnect "+asset.ID, jui.IconRefresh, i18n.T("Reconnect", "重连"), hovered, func() {
						a.reconnectRemoteDesktopAsset(asset.ID)
					})
					a.chatRowAction("asset external "+asset.ID, jui.IconExternal, i18n.T("Open externally", "外部打开"), hovered, func() {
						a.openRemoteDesktopExternal(asset.ID)
					})
				} else {
					a.chatRowAction("asset refresh "+asset.ID, jui.IconRefresh, i18n.T("Refresh", "刷新"), hovered, func() {
						a.refreshWebAsset(asset.ID)
					})
					a.chatRowAction("asset external "+asset.ID, jui.IconExternal, i18n.T("Browser", "浏览器打开"), hovered, func() {
						a.openWebAssetExternal(asset.ID)
					})
				}
				if asset.ChatID != "" && asset.ProjectID != "" {
					a.chatRowAction("asset promote "+asset.ID, jui.IconArrowLeft, i18n.T("Promote", "提升至项目"), hovered, func() {
						a.promoteWebAssetToProject(asset.ID)
					})
				}
			})
		})
	})
}

func (a *App) remoteDesktopMenuItems(m *ui.Menu, asset core.Asset) {
	m.Style(jui.MenuStyle())
	entry := a.remoteDesktopEntry(asset.ID)
	connected := entry != nil && entry.state == rd.StateConnected
	connecting := entry != nil && entry.state == rd.StateConnecting
	scaleNative := entry != nil && entry.scaleMode == rd.ScaleNative
	rawMods := entry != nil && entry.rawModifiers

	m.Item(i18n.T("Reconnect", "重连")).Icon(jui.IconRefreshMenu).OnClick(func() {
		a.reconnectRemoteDesktopAsset(asset.ID)
	})
	if connected {
		m.Item(i18n.T("Ctrl+Alt+Del", "Ctrl+Alt+Del")).OnClick(func() {
			a.sendRemoteDesktopCAD(asset.ID)
		})
	}
	scaleLabel := i18n.T("Fit", "自适应")
	if scaleNative {
		scaleLabel = i18n.T("1:1", "1:1")
	}
	m.Item(scaleLabel).OnClick(func() {
		a.toggleRemoteDesktopScaleMode(asset.ID)
	})
	m.Item(i18n.T("⌘ → Ctrl (all shortcuts)", "⌘ → Ctrl（全部快捷键）")).Checked(!rawMods).OnClick(func() {
		a.toggleRemoteDesktopRawModifiers(asset.ID)
	})
	m.Item(i18n.T("Open externally", "外部打开")).OnClick(func() {
		a.openRemoteDesktopExternal(asset.ID)
	})
	m.Separator()
	m.Item(i18n.T("Edit…", "编辑…")).Icon(jui.IconPencilMenu).OnClick(func() {
		a.openWebAssetInlineEdit(asset.ID)
	})
	if asset.ChatID != "" && asset.ProjectID != "" {
		m.Item(i18n.T("Promote", "提升至项目")).Icon(jui.IconFolderMenu).OnClick(func() {
			a.promoteWebAssetToProject(asset.ID)
		})
	}
	if connected || connecting {
		m.Item(i18n.T("Disconnect", "断开")).OnClick(func() {
			a.disconnectRemoteDesktopAsset(asset.ID)
		})
	}
	m.Separator()
	m.Item(i18n.T("Remove", "移除")).Icon(jui.IconTrashMenu).Danger().OnClick(func() {
		a.deleteWebAsset(asset.ID)
	})
}

func (a *App) webAssetMenuItems(m *ui.Menu, asset core.Asset) {
	m.Style(jui.MenuStyle())
	m.Item(i18n.T("Back", "返回")).OnClick(func() {
		a.goBackWebAsset(asset.ID)
	})
	m.Item(i18n.T("Forward", "前进")).OnClick(func() {
		a.goForwardWebAsset(asset.ID)
	})
	m.Item(i18n.T("Refresh", "刷新")).Icon(jui.IconRefreshMenu).OnClick(func() {
		a.refreshWebAsset(asset.ID)
	})
	m.Item(i18n.T("Browser", "浏览器打开")).OnClick(func() {
		a.openWebAssetExternal(asset.ID)
	})
	m.Item(i18n.T("DevTools", "开发者工具")).OnClick(func() {
		a.toggleWebAssetDevTools(asset.ID)
	})
	if a.canSaveCurrentWebAsset(asset.ID) {
		m.Item(i18n.T("Save page", "保存页面")).OnClick(func() {
			a.saveCurrentWebAsset(asset.ID)
		})
	}
	m.Separator()
	m.Item(i18n.T("Edit…", "编辑…")).Icon(jui.IconPencilMenu).OnClick(func() {
		a.openWebAssetInlineEdit(asset.ID)
	})
	if asset.ChatID != "" && asset.ProjectID != "" {
		m.Item(i18n.T("Promote", "提升至项目")).Icon(jui.IconFolderMenu).OnClick(func() {
			a.promoteWebAssetToProject(asset.ID)
		})
	}
	m.Separator()
	m.Item(i18n.T("Remove", "移除")).Icon(jui.IconTrashMenu).Danger().OnClick(func() {
		a.deleteWebAsset(asset.ID)
	})
}

func (a *App) webAssetProjectSection(projectID string) {
	assets := selFunc(a, func() []core.Asset { return a.projectWebAssets(projectID) }, slices.Equal)
	inlineHere := sel(a, func() bool {
		return a.assets.inline.open && a.assets.inline.editingID == "" && a.assets.inline.anchorKey == webAssetProjectAnchor(projectID)
	})
	ui.Dynamic(func() {
		list := assets.Get()
		showInline := inlineHere.Get()
		if len(list) == 0 && !showInline {
			return
		}
		ui.Column().Label("project web assets "+projectID).Style(s.Width(s.Fill), s.Padding(0, 0, jui.Space4, jui.Space8), s.Gap(1)).Children(func() {
			for _, asset := range list {
				a.webAssetRow(asset, true)
			}
			if showInline {
				a.webAssetInlineFormView(true)
			}
		})
	})
}

func (a *App) webAssetChatSection(chatID string) {
	assets := selFunc(a, func() []core.Asset { return a.chatWebAssets(chatID) }, slices.Equal)
	inlineHere := sel(a, func() bool {
		return a.assets.inline.open && a.assets.inline.editingID == "" && a.assets.inline.anchorKey == webAssetChatAnchor(chatID)
	})
	ui.Dynamic(func() {
		t := ui.Current().Theme()
		list := assets.Get()
		showInline := inlineHere.Get()
		if len(list) == 0 && !showInline {
			return
		}
		ui.Box().Label("chat web assets "+chatID).Style(
			s.Width(s.Fill),
			s.Padding(jui.SpaceTight, 0, jui.Space4, jui.Space16),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(0, 0, 0, jui.Space8),
				s.BorderWidth(0, 0, 0, 0.5),
				s.BorderColor(t.Border.Mix(t.TextMuted, 0.35)),
				s.Gap(1),
			).Children(func() {
				for _, asset := range list {
					a.webAssetRow(asset, false)
				}
				if showInline {
					a.webAssetInlineFormView(false)
				}
			})
		})
	})
}

// Borderless inline composer using only whitespace and 0.5px hairlines.
func (a *App) webAssetInlineFormView(projectLevel bool) {
	kind := sel(a, func() core.AssetKind { return core.NormalizeAssetKind(a.assets.inline.kind) })
	ui.DynamicOn(kind.Get, func(k core.AssetKind) {
		if k == core.AssetKindRDP || k == core.AssetKindVNC {
			a.remoteDesktopInlineFormView(projectLevel, k)
			return
		}
		a.webOnlyInlineFormView(projectLevel)
	})
}

func (a *App) remoteDesktopInlineFormView(projectLevel bool, kind core.AssetKind) {
	f := &a.assets.inline
	hostSig := a.bindString(&f.host)
	userSig := a.bindString(&f.username)
	pwSig := a.bindString(&f.password)
	titleSig := a.bindString(&f.title)
	errText := sel(a, func() string { return a.assets.inline.err })
	hostFocused := sel(a, func() bool { return a.assets.inline.urlFocused })
	scope := sel(a, func() string { return a.assets.inline.scope })
	canToggleScope := f.chatID != "" && f.projectID != ""
	saveLabel := i18n.T("Connect", "连接")
	if f.editingID != "" {
		saveLabel = i18n.T("Save", "保存")
	}

	keyHandler := func(k ui.TextKey) bool {
		switch k.Key {
		case ui.KeyEnter:
			a.submitWebAssetInline()
			return true
		case ui.KeyEscape:
			a.cancelWebAssetInline()
			return true
		}
		return false
	}

	leftPad := jui.Space4
	if projectLevel {
		leftPad = jui.Space8
	}
	hairline := func() s.Color { t := ui.Current().Theme(); return t.Border.Mix(t.TextMuted, 0.3) }

	hostPlaceholder := "10.0.0.5:3389"
	if kind == core.AssetKindVNC {
		hostPlaceholder = "10.0.0.5:5900"
	}
	pwPlaceholder := i18n.T("Password", "密码")
	if f.hasSavedPassword {
		pwPlaceholder = i18n.T("Password (keep)", "密码（留空保留）")
	}

	ui.Column().Label("remote desktop inline form").Style(
		s.Width(s.Fill),
		s.Margin(jui.Space4, 0, jui.Space4, 0),
		s.Padding(jui.Space8, jui.Space4, jui.Space8, leftPad),
		s.BorderWidth(0.5, 0, 0.5, 0),
		s.BorderColor(hairline),
		s.Gap(jui.Space8),
	).Children(func() {
		// Protocol switcher (RDP / VNC)
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
			a.inlineKindTextButton("RDP", core.AssetKindRDP, kind)
			a.inlineKindTextButton("VNC", core.AssetKindVNC, kind)
		})

		// Host[:Port]
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(24),
			s.Padding(0, 0, 2, 0),
			s.Gap(jui.Space4),
			s.Align(s.Center),
			s.BorderWidth(0, 0, 0.5, 0),
			s.BorderColor(func() s.Color {
				if hostFocused.Get() {
					return ui.Current().Theme().Text
				}
				return hairline()
			}),
		).Children(func() {
			ui.Icon(jui.IconMonitor).Style(s.FontSize(12), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
			hostInput := ui.TextInputBase(hostSig)
			hostInput.OnTextKey(keyHandler)
			hostInput.OnChange(func() {
				a.assets.inline.host = hostSig.Peek()
				if a.assets.inline.err != "" {
					a.assets.inline.err = ""
					a.publishUI()
				}
			})
			hostInput.Placeholder(hostPlaceholder).
				Label("remote asset host input").
				Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text)).
				AutoFocus().
				OnFocus(func(focused bool) {
					a.assets.inline.urlFocused = focused
					a.publishUI()
				})
		})

		if kind == core.AssetKindRDP {
			userInput := ui.TextInputBase(userSig)
			userInput.OnTextKey(keyHandler)
			userInput.OnChange(func() {
				a.assets.inline.username = userSig.Peek()
			})
			userInput.Placeholder(i18n.T("Username", "用户名")).
				Label("remote asset user input").
				Style(s.Width(s.Fill), s.Height(20), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
		}

		showInlinePW := ui.NewSignal(false)
		ui.Row().Style(s.Width(s.Fill), s.Height(20), s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
			pwInput := ui.TextInputBase(pwSig)
			pwInput.Password(func() bool { return !showInlinePW.Get() })
			pwInput.OnTextKey(keyHandler)
			pwInput.OnChange(func() {
				a.assets.inline.password = pwSig.Peek()
			})
			pwInput.Placeholder(pwPlaceholder).
				Label("remote asset password input").
				Style(s.Grow(1), s.MinWidth(0), s.Height(20), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text))
			eye := ui.ButtonBase().Label("toggle inline password visibility").
				Tooltip(func() string {
					if showInlinePW.Get() {
						return i18n.T("Hide", "隐藏")
					}
					return i18n.T("Show", "显示")
				}).
				Style(s.Width(18), s.Height(18), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover)))
			eye.Children(func() {
				ui.Icon(jui.IconEye).Style(
					s.FontSize(11),
					s.TextColor(func() s.Color {
						if showInlinePW.Get() {
							return ui.Current().Theme().Text
						}
						return jui.InkTertiaryColor(ui.Current().Theme())
					}),
				)
			})
			eye.OnClick(func() { showInlinePW.Set(!showInlinePW.Peek()) })
		})

		titleInput := ui.TextInputBase(titleSig)
		titleInput.OnTextKey(keyHandler)
		titleInput.OnChange(func() {
			a.assets.inline.title = titleSig.Peek()
		})
		titleInput.Placeholder(i18n.T("Name", "名称")).
			Label("remote asset title input").
			Style(s.Width(s.Fill), s.Height(20), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted))

		ui.Show(func() bool { return errText.Get() != "" }, func() {
			ui.Text(func() string { return errText.Get() }).Style(
				s.FontSize(textSize(textInterface, -1.5)),
				s.TextColor(s.Palette.Danger),
				s.SingleLine(true),
			)
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			if canToggleScope {
				a.inlineScopeTextButton(i18n.T("Chat", "对话"), "chat", scope)
				a.inlineScopeTextButton(i18n.T("Project", "项目"), "project", scope)
			}
			ui.Spacer()
			cancel := ui.ButtonBase().Label("cancel remote asset inline").Style(s.Height(20)).Children(func() {
				ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }))
			})
			cancel.OnClick(a.cancelWebAssetInline)

			save := ui.ButtonBase().Label("save remote asset inline").Style(s.Height(20)).Children(func() {
				ui.Text(saveLabel).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			save.OnClick(a.submitWebAssetInline)
		})
	})
}

func (a *App) inlineKindTextButton(label string, target, active core.AssetKind) {
	on := target == active
	b := ui.ButtonBase().Label("asset kind "+string(target)).Style(
		s.Height(18),
		s.BorderWidth(0, 0, 1, 0),
		s.When(on, s.BorderColor(s.Palette.Text)),
		s.When(!on, s.BorderColor(s.Transparent)),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(textSize(textInterface, -1)),
			s.When(on, s.TextColor(s.Palette.Text), s.FontWeight(600)),
			s.When(!on, s.TextColor(s.Palette.TextMuted)),
		)
	})
	b.OnClick(func() {
		a.assets.inline.kind = target
		a.assets.inline.err = ""
		a.publishUI()
	})
}

func (a *App) webOnlyInlineFormView(projectLevel bool) {
	f := &a.assets.inline
	urlSig := a.bindString(&f.url)
	titleSig := a.bindString(&f.title)
	errText := sel(a, func() string { return a.assets.inline.err })
	urlFocused := sel(a, func() bool { return a.assets.inline.urlFocused })
	scope := sel(a, func() string { return a.assets.inline.scope })
	canToggleScope := f.chatID != "" && f.projectID != ""
	saveLabel := i18n.T("Add", "添加")
	if f.editingID != "" {
		saveLabel = i18n.T("Save", "保存")
	}

	keyHandler := func(k ui.TextKey) bool {
		switch k.Key {
		case ui.KeyEnter:
			a.submitWebAssetInline()
			return true
		case ui.KeyEscape:
			a.cancelWebAssetInline()
			return true
		}
		return false
	}

	leftPad := jui.Space4
	if projectLevel {
		leftPad = jui.Space8
	}
	hairline := func() s.Color { t := ui.Current().Theme(); return t.Border.Mix(t.TextMuted, 0.3) }

	ui.Column().Label("web asset inline form").Style(
		s.Width(s.Fill),
		s.Margin(jui.Space4, 0, jui.Space4, 0),
		s.Padding(jui.Space8, jui.Space4, jui.Space8, leftPad),
		s.BorderWidth(0.5, 0, 0.5, 0),
		s.BorderColor(hairline),
		s.Gap(jui.Space8),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Height(24),
			s.Padding(0, 0, 2, 0),
			s.Gap(jui.Space4),
			s.Align(s.Center),
			s.BorderWidth(0, 0, 0.5, 0),
			s.BorderColor(func() s.Color {
				if urlFocused.Get() {
					return ui.Current().Theme().Text
				}
				return hairline()
			}),
		).Children(func() {
			ui.Icon(jui.IconGlobe).Style(s.FontSize(12), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
			urlInput := ui.TextInputBase(urlSig)
			urlInput.OnTextKey(keyHandler)
			urlInput.OnChange(func() {
				a.assets.inline.url = urlSig.Peek()
				if a.assets.inline.err != "" {
					a.assets.inline.err = ""
					a.publishUI()
				}
			})
			urlInput.Placeholder("localhost:5173").
				Label("web asset url input").
				Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Text)).
				AutoFocus().
				OnFocus(func(focused bool) {
					a.assets.inline.urlFocused = focused
					a.publishUI()
				})
		})

		titleInput := ui.TextInputBase(titleSig)
		titleInput.OnTextKey(keyHandler)
		titleInput.OnChange(func() {
			a.assets.inline.title = titleSig.Peek()
		})
		titleInput.Placeholder(i18n.T("Name", "名称")).
			Label("web asset title input").
			Style(s.Width(s.Fill), s.Height(20), s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.TextMuted))

		ui.Show(func() bool { return errText.Get() != "" }, func() {
			ui.Text(func() string { return errText.Get() }).Style(
				s.FontSize(textSize(textInterface, -1.5)),
				s.TextColor(s.Palette.Danger),
				s.SingleLine(true),
			)
		})

		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			if canToggleScope {
				a.inlineScopeTextButton(i18n.T("Chat", "对话"), "chat", scope)
				a.inlineScopeTextButton(i18n.T("Project", "项目"), "project", scope)
			}
			ui.Spacer()
			cancel := ui.ButtonBase().Label("cancel web asset inline").Style(s.Height(20)).Children(func() {
				ui.Text(i18n.T("Cancel", "取消")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }))
			})
			cancel.OnClick(a.cancelWebAssetInline)

			save := ui.ButtonBase().Label("save web asset inline").Style(s.Height(20)).Children(func() {
				ui.Text(saveLabel).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
			})
			save.OnClick(a.submitWebAssetInline)
		})
	})
}

func (a *App) inlineScopeTextButton(label, target string, active *ui.Memo[string]) {
	on := sel(a, func() bool { return active.Get() == target })
	b := ui.ButtonBase().Label("asset scope "+target).Style(
		s.Height(18),
		s.BorderWidth(0, 0, 1, 0),
		s.When(on, s.BorderColor(s.Palette.Text)),
		s.When(func() bool { return !on.Get() }, s.BorderColor(s.Transparent)),
	).Children(func() {
		ui.Text(label).Style(
			s.FontSize(textSize(textInterface, -1)),
			s.When(on, s.TextColor(s.Palette.Text), s.FontWeight(600)),
			s.When(func() bool { return !on.Get() }, s.TextColor(s.Palette.TextMuted)),
		)
	})
	b.OnClick(func() {
		a.assets.inline.scope = target
		a.publishUI()
	})
}

// assetPage dispatches the active asset to either the zero-topbar WebView or native 60fps remote desktop.
func (a *App) assetPage(assetID string) {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok {
		a.clearActiveWebAsset()
		a.workbenchChatPage()
		return
	}
	if asset.IsRemoteDesktop() {
		a.remoteDesktopPage(assetID)
		return
	}
	a.webAssetPage(assetID)
}

// Zero-topbar full-bleed WebView2 / WKWebView inside the main white floating card.
func (a *App) webAssetPage(assetID string) {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok {
		a.clearActiveWebAsset()
		a.workbenchChatPage()
		return
	}
	view := a.ensureWebAssetView(asset)
	errText := sel(a, func() string {
		if v := a.assets.views[assetID]; v != nil {
			return v.err
		}
		return ""
	})

	ui.Column().Label("web asset page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		if view != nil && view.web != nil {
			ui.Show(func() bool { return errText.Get() == "" }, func() {
				ui.WebView(view.web).Label("web asset view").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			}, func() {
				a.webAssetFallback(asset, errText.Get())
			})
			return
		}
		ui.Dynamic(func() {
			a.webAssetFallback(asset, errText.Get())
		})
	})
}

func (a *App) webAssetFallback(asset core.Asset, errMsg string) {
	t := ui.Current().Theme()
	ui.Column().Label("web asset fallback").Style(
		s.Width(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8), s.Padding(jui.Space24),
	).Children(func() {
		ui.Icon(jui.IconGlobe).Style(s.FontSize(22), s.TextColor(jui.InkTertiaryColor(t)))
		ui.Text(asset.DisplayTitle()).Style(s.FontSize(textSize(textInterface, 2)), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(asset.URL).Style(s.FontSize(textSize(textInterface, -0.5)), s.Font("monospace"), s.TextColor(s.Palette.TextMuted))
		if errMsg != "" {
			ui.Text(errMsg).Style(s.FontSize(textSize(textInterface, -0.5)), s.TextColor(s.Palette.Danger))
		}
		ui.Row().Style(s.Gap(jui.Space12), s.Margin(jui.Space8, 0, 0, 0)).Children(func() {
			retry := ui.ButtonBase().Label("web asset retry").Style(s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.SurfaceHover)).Children(func() {
				ui.Text(i18n.T("Retry", "重试")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))
			})
			retry.OnClick(func() { a.refreshWebAsset(asset.ID) })

			ext := ui.ButtonBase().Label("web asset open external").Style(s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.Text)).Children(func() {
				ui.Text(i18n.T("Browser", "浏览器打开")).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.AccentText))
			})
			ext.OnClick(func() { a.openWebAssetExternal(asset.ID) })
		})
	})
}
