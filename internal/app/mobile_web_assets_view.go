package app

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

type mobileWebAssetRowState struct {
	exists   bool
	title    string
	host     string
	sleeping bool
	favURL   string
	favRev   uint64
}

func (a *App) mobileWebAssetRowSnapshot(assetID string) mobileWebAssetRowState {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || asset.EffectiveKind() != core.AssetKindWeb {
		return mobileWebAssetRowState{}
	}
	var sleeping bool
	if view := a.assets.views[assetID]; view != nil && view.sleeping && view.web == nil {
		sleeping = true
	}
	liveURL := a.webAssetLiveURL(asset)
	return mobileWebAssetRowState{
		exists:   true,
		title:    a.webAssetLiveTitle(asset),
		host:     a.webAssetLiveHostHint(asset),
		sleeping: sleeping,
		favURL:   liveURL,
		favRev:   a.assets.faviconRev,
	}
}

func (a *App) mobileWebAssetIcon(rawURL string, size float32) {
	if bmp, ok := a.webAssetFavicon(rawURL); ok && bmp != nil {
		ui.Image(func() ui.ImageSource { return bmp }).Fit(ui.Contain).Style(
			s.Width(size), s.Height(size), s.Radius(3), s.NoShrink(true),
		)
		return
	}
	ui.Icon(jui.IconGlobe).Style(s.FontSize(size), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
}

// mobilePhoneWebAssetRow renders a clean, paper-quiet web asset row matching
// Round 2 option A: pure white background, monochrome globe/favicon, quiet monospace host.
func (a *App) mobilePhoneWebAssetRow(assetID string, chatSub bool, trailingDivider bool) {
	st := selFunc(a, func() mobileWebAssetRowState {
		return a.mobileWebAssetRowSnapshot(assetID)
	}, func(x, y mobileWebAssetRowState) bool { return x == y })

	drawRow := func() {
		iconSize := float32(14)
		rowH := float32(36)
		titleSize := float32(14)
		hostSize := float32(11.5)
		padH := jui.Space16
		gap := float32(9)
		if chatSub {
			iconSize = 13
			rowH = 32
			titleSize = 13.5
			hostSize = 11
			padH = 0
			gap = 8
		}
		row := ui.ButtonBase().Label("phone.asset."+assetID).Style(
			s.Width(s.Fill), s.Height(rowH), s.Padding(0, padH), s.Gap(gap),
			s.Align(s.Center), s.Justify(s.Start),
			s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Opacity(func() float32 {
				if st.Get().sleeping {
					return 0.65
				}
				return 1
			}),
		)
		row.Children(func() {
			ui.DynamicOn(func() string {
				cur := st.Get()
				return cur.favURL + "#" + strconv.FormatUint(cur.favRev, 10)
			}, func(string) {
				a.mobileWebAssetIcon(st.Peek().favURL, iconSize)
			})
			ui.Text(func() string { return st.Get().title }).Style(
				s.Grow(1), s.MinWidth(0), mobileFontSize(titleSize), s.FontWeight(450),
				s.TextColor(func() s.Color {
					if chatSub {
						return s.Palette.TextMuted
					}
					return s.Palette.Text
				}),
				s.SingleLine(true),
			)
			ui.Show(sel(a, func() bool { return st.Get().host != "" }), func() {
				ui.Text(func() string { return st.Get().host }).Style(
					s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(hostSize),
					s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }),
					s.MaxWidth(142), s.SingleLine(true), s.NoShrink(true),
				)
			})
		})
		row.OnClick(func() { a.mobileOpenWebAsset(assetID) })
		row.OnLongPress(func() {
			a.mobileUI.phoneAssetActionID = assetID
			a.publishUI()
		})
	}

	if chatSub {
		ui.Box().Style(
			s.Width(s.Fill), s.Padding(0, jui.Space16, 0, 18),
		).Children(func() {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(0, 0, 0, 11),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border),
			).Children(drawRow)
		})
	} else {
		drawRow()
	}
	if trailingDivider {
		mobileHairline(16)
	}
}

type mobileWebAssetPageState struct {
	exists       bool
	liveURL      string
	hostLabel    string
	tunneled     bool
	tunnelHost   string
	loading      bool
	err          string
	hasWeb       bool
	canSave      bool
	canPromote   bool
	assetTitle   string
}

func (a *App) mobileWebAssetPageSnapshot(assetID string) mobileWebAssetPageState {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || asset.EffectiveKind() != core.AssetKindWeb {
		return mobileWebAssetPageState{}
	}
	liveURL := a.webAssetLiveURL(asset)
	st := mobileWebAssetPageState{
		exists:     true,
		liveURL:    liveURL,
		hostLabel:  mobileLinkLabel(liveURL),
		canSave:    a.canSaveCurrentWebAsset(assetID),
		canPromote: asset.ChatID != "" && strings.TrimSpace(asset.ProjectID) != "",
		assetTitle: a.webAssetLiveTitle(asset),
	}
	if st.hostLabel == "" {
		st.hostLabel = asset.DisplayTitle()
	}
	if view := a.assets.views[assetID]; view != nil {
		st.loading = view.loading
		st.err = view.err
		st.hasWeb = view.web != nil
		st.tunneled = view.tunnelHost != ""
		st.tunnelHost = view.tunnelHost
	}
	return st
}

// mobileWebAssetCanvas renders a zero-topbar full-bleed WKWebView with the
// signature floating obsidian bottom capsule (Round 1 selected option A).
func (a *App) mobileWebAssetCanvas(assetID string, showPill bool, onBack func()) {
	c := ui.Current()
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || asset.EffectiveKind() != core.AssetKindWeb {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space12)).Children(func() {
			ui.Text(i18n.T("Web page removed", "网页已移除")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
			if onBack != nil {
				a.mobilePillButton(i18n.T("Back", "返回"), "mobile.asset.missingBack", true, onBack)
			}
		})
		return
	}
	a.ensureWebAssetView(asset)

	st := selFunc(a, func() mobileWebAssetPageState {
		return a.mobileWebAssetPageSnapshot(assetID)
	}, func(x, y mobileWebAssetPageState) bool { return x == y })

	ui.Box().Label("mobile.asset.stage "+assetID).Style(
		s.Position(s.Relative), s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
		s.Background(s.Palette.Background),
	).Children(func() {
		ui.Show(sel(a, func() bool { return st.Get().err != "" }), func() {
			ui.Column().Label("mobile.asset.error").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center),
				s.Padding(jui.Space24, jui.Space24, jui.Space64, jui.Space24), s.Gap(jui.Space12),
				s.Background(s.Palette.Background),
			).Children(func() {
				ui.Icon(jui.IconGlobe).Style(s.FontSize(32), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string { return st.Get().assetTitle }).Style(mobileFontSize(16), s.FontWeight(600), s.TextColor(s.Palette.Text))
				ui.Text(func() string { return st.Get().err }).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted), s.Align(s.Center))
				ui.Row().Style(s.Gap(jui.Space8)).Children(func() {
					retry := a.mobilePillButton(i18n.T("Retry", "重试"), "mobile.asset.retry", true, func() {
						a.refreshWebAsset(assetID)
					})
					retry.Style(s.Height(38), s.Padding(0, jui.Space20))
					editBtn := a.mobilePillButton(i18n.T("Edit URL", "改地址"), "mobile.asset.editErr", false, func() {
						a.openMobileAssetEditSheet(assetID, asset.ProjectID, asset.ChatID)
					})
					editBtn.Style(s.Height(38), s.Padding(0, jui.Space16))
				})
			})
		}, func() {
			ui.Box().Label("mobile.asset.webview").Style(
				s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background),
			).Children(func() {
				ui.DynamicOn(func() bool { return st.Get().hasWeb }, func(hasWeb bool) {
					if hasWeb {
						if view := a.assets.views[assetID]; view != nil && view.web != nil {
							ui.WebView(view.web).Style(s.Width(s.Fill), s.Height(s.Fill))
							return
						}
					}
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
						ui.Text(i18n.T("Loading…", "加载中…")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
					})
				})
			})
		})

		if showPill {
			ui.Row().Label("mobile.asset.floatbar").Style(
				s.Position(s.Absolute), s.Left(14), s.Right(14), s.Bottom(14),
				s.Gap(jui.Space8), s.Align(s.Center),
				s.Enter(s.Y(18), s.Opacity(0)),
				s.Exit(s.Y(18), s.Opacity(0)),
				ui.Animate(&ui.Transition{
					Animation:    ui.Animation{Duration: jui.ScaledMs(jui.Motion().TabDuration), Ease: jui.FastOut()},
					Pose:         true,
					Opacity:      true,
					ExitDuration: jui.ScaledMs(150),
					ExitEase:     jui.EaseInLeave(),
				}),
			).Children(func() {
				if onBack != nil {
					a.linkFloatBtn(jui.IconChevronLeft, "mobile.asset.back", i18n.T("Back", "返回"), onBack)
				}
				pill := ui.Row().Label("mobile.asset.domain").Style(
					s.Grow(1), s.MinWidth(0), s.Height(38), s.Radius(jui.RadiusPill), s.NoShrink(true),
					s.Padding(0, jui.Space12), s.Gap(6), s.Align(s.Center), s.Justify(s.Center),
					s.Background(s.Hex("#17181d")),
					s.BorderWidth(0.5), s.BorderColor(s.Hex("#3a3d47")),
					s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, 0.35)}),
				)
				pill.Children(func() {
					ui.Show(sel(a, func() bool { return st.Get().tunneled }), func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusPill), s.Background(s.Hex("#3DD68C")), s.NoShrink(true))
					}, func() {
						ui.Icon(jui.IconGlobe).Style(s.FontSize(14), s.TextColor(s.Hex("#9aa0aa")), s.NoShrink(true))
					})
					ui.Text(func() string { return st.Get().hostLabel }).Style(
						mobileFontSize(13.5), s.FontWeight(600), s.TextColor(s.Hex("#ffffff")), s.SingleLine(true), s.Shrink(1), s.MinWidth(0),
					)
				})
				pill.OnClick(func() {
					if cur := st.Peek().liveURL; cur != "" {
						c.WriteClipboard(cur)
						a.notify(i18n.T("Link copied", "链接已复制"), false)
					}
				})
				a.linkFloatBtn(jui.IconRefresh, "mobile.asset.reload", i18n.T("Reload", "刷新"), func() {
					a.refreshWebAsset(assetID)
				})
				more := ui.ButtonBase().Label("mobile.asset.more").Tooltip(i18n.T("More", "更多")).Style(
					s.Width(36), s.Height(36), s.Radius(jui.RadiusPill),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(s.Hex("#17181d")),
					s.BorderWidth(0.5), s.BorderColor(s.Hex("#3a3d47")),
					s.Shadow(s.BoxShadow{Y: 3, Blur: 10, Color: s.RGBA(0, 0, 0, 0.35)}),
				).PopoverMenuButton(func(m *ui.Menu) {
					m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideTop, Align: s.End}))
					a.populateMobileWebAssetMenu(m, assetID, true)
				}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.End}})
				more.Children(func() {
					ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Hex("#ffffff")))
				})
			})
		}
	})
}

func (a *App) populateMobileWebAssetMenu(m *ui.Menu, assetID string, popOnDelete bool) {
	asset, _, ok := a.webAssetByID(assetID)
	if !ok || asset.EffectiveKind() != core.AssetKindWeb {
		return
	}
	m.Item(i18n.T("Back", "后退")).Icon(jui.MenuIcon(jui.IconChevronLeft)).OnClick(func() {
		a.goBackWebAsset(assetID)
	})
	m.Item(i18n.T("Forward", "前进")).Icon(jui.MenuIcon(jui.IconChevronRight)).OnClick(func() {
		a.goForwardWebAsset(assetID)
	})
	if a.canSaveCurrentWebAsset(assetID) {
		m.Item(i18n.T("Save current page", "保存当前页")).Icon(jui.MenuIcon(jui.IconCheck)).OnClick(func() {
			a.saveCurrentWebAsset(assetID)
		})
	}
	m.Item(i18n.T("Open in Safari", "在 Safari 打开")).Icon(jui.MenuIcon(jui.IconExternal)).OnClick(func() {
		live := a.webAssetLiveURL(asset)
		if a.uiCtx != nil && ui.SafeToOpen(live) {
			a.uiCtx.OpenURL(live)
		} else {
			a.openWebAssetExternal(assetID)
		}
	})
	m.Separator()
	m.Item(i18n.T("Edit…", "编辑名称与地址…")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() {
		a.openMobileAssetEditSheet(assetID, asset.ProjectID, asset.ChatID)
	})
	if asset.ChatID != "" && strings.TrimSpace(asset.ProjectID) != "" {
		m.Item(i18n.T("Move to project", "提升为项目共享")).Icon(jui.MenuIcon(jui.IconFolder)).OnClick(func() {
			a.promoteWebAssetToProject(assetID)
		})
	}
	m.Separator()
	m.Item(i18n.T("Remove", "移除")).Icon(jui.MenuIcon(jui.IconTrash)).Danger().OnClick(func() {
		a.deleteWebAsset(assetID)
		if popOnDelete {
			if a.mobileIsWide() {
				a.mobileUI.activeMod = mobileModChat
				a.publishUI()
			} else {
				a.phonePop()
			}
		}
	})
}

func (a *App) mobilePhoneWebAssetView(assetID string) {
	if assetID == "" {
		assetID = a.assets.activeID
	}
	a.mobileWebAssetCanvas(assetID, true, a.phonePop)
}

// mobilePhoneChatWebAssetsButton sits quietly beside "···" in the iPhone chat header.
func (a *App) mobilePhoneChatWebAssetsButton() {
	count := sel(a, func() int {
		chat := a.active()
		if chat == nil {
			return 0
		}
		n := len(a.mobileChatWebAssets(chat.meta.ID))
		if chat.meta.ProjectID != "" {
			n += len(a.mobileProjectWebAssets(chat.meta.ProjectID))
		}
		return n
	})
	btn := ui.ButtonBase().Label("chat.webAssets").Tooltip(i18n.T("Web pages", "网页资产")).Style(
		s.Height(34), s.MinWidth(34), s.Padding(0, jui.Space4), s.Radius(jui.RadiusSM),
		s.Gap(3), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).PopoverMenuButton(func(m *ui.Menu) {
		m.Style(jui.MenuStyleAt(1, 0))
		chat := a.active()
		if chat == nil {
			return
		}
		chatAssets := a.mobileChatWebAssets(chat.meta.ID)
		var projAssets []core.Asset
		if chat.meta.ProjectID != "" {
			projAssets = a.mobileProjectWebAssets(chat.meta.ProjectID)
		}
		for _, item := range chatAssets {
			it := item
			m.Item(a.webAssetLiveTitle(it)).Icon(jui.MenuIcon(jui.IconGlobe)).OnClick(func() {
				a.mobileOpenWebAsset(it.ID)
			})
		}
		if len(chatAssets) > 0 && len(projAssets) > 0 {
			m.Separator()
		}
		for _, item := range projAssets {
			it := item
			m.Item(a.webAssetLiveTitle(it)).Icon(jui.MenuIcon(jui.IconGlobe)).OnClick(func() {
				a.mobileOpenWebAsset(it.ID)
			})
		}
		if len(chatAssets) > 0 || len(projAssets) > 0 {
			m.Separator()
		}
		m.Item(i18n.T("New web page", "快捷新建网页")).Icon(jui.MenuIcon(jui.IconPlus)).OnClick(func() {
			a.mobileQuickCreateWebAssetForChat(chat.meta.ID)
		})
		m.Item(i18n.T("Add URL…", "输入网址添加…")).Icon(jui.MenuIcon(jui.IconGlobe)).OnClick(func() {
			a.openMobileAssetEditSheet("", chat.meta.ProjectID, chat.meta.ID)
		})
	}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideBottom, Align: s.End}})
	btn.Children(func() {
		ui.Icon(jui.IconGlobe).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		ui.Show(sel(a, func() bool { return count.Get() > 0 }), func() {
			ui.Textf("%d", count).Style(
				s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(11),
				s.TextColor(s.Palette.TextMuted),
			)
		})
	})
}

func (a *App) mobilePhoneAssetActionSheet() {
	open := sel(a, func() bool { return a.mobileUI.phoneAssetActionID != "" })
	dismiss := func() {
		a.mobileUI.phoneAssetActionID = ""
		a.publishUI()
	}
	ui.Show(open, func() {
		ui.Box().Label("phone.assetActionSheet").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(58),
		).Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				jui.ScrimMotion(), s.Background(s.Palette.Text), s.Opacity(0.28),
			).OnClick(dismiss)
			ui.DynamicOn(func() string { return a.mobileUI.phoneAssetActionID }, func(assetID string) {
				asset, _, ok := a.webAssetByID(assetID)
				if !ok {
					return
				}
				ui.Column().Style(
					jui.DrawerMotion(),
					s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
					s.Padding(jui.Space12, jui.Space16, jui.Space24, jui.Space16), s.Gap(jui.Space4),
					s.Radius(20, 20, 0, 0), s.Background(s.Palette.Surface),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, jui.Space8, 0)).Children(func() {
						ui.Box().Style(s.Width(36), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border))
					})
					ui.Column().Style(s.Width(s.Fill), s.Padding(0, jui.Space8, jui.Space8, jui.Space8), s.Gap(2)).Children(func() {
						ui.Text(a.webAssetLiveTitle(asset)).Style(mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
						ui.Text(a.webAssetLiveURL(asset)).Style(s.Font("monospace"), mobileMonoFontSize(11.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
					actionRow := func(icon *ui.SVG, label string, danger bool, fn func()) {
						b := ui.ButtonBase().Label("phone.assetAction."+label).Style(
							s.Width(s.Fill), s.Height(44), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD),
							s.Gap(jui.Space12), s.Align(s.Center), s.Justify(s.Start),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						fg := s.Palette.Text
						if danger {
							fg = s.Palette.Danger
						}
						b.Children(func() {
							ui.Icon(icon).Style(s.FontSize(15), s.TextColor(fg), s.NoShrink(true))
							ui.Text(label).Style(mobileFontSize(14.5), s.FontWeight(500), s.TextColor(fg))
						})
						b.OnClick(func() {
							dismiss()
							fn()
						})
					}
					if a.canSaveCurrentWebAsset(assetID) {
						actionRow(jui.IconCheck, i18n.T("Save current page", "保存当前页"), false, func() {
							a.saveCurrentWebAsset(assetID)
						})
					}
					actionRow(jui.IconPencil, i18n.T("Edit name & URL…", "编辑名称与地址…"), false, func() {
						a.openMobileAssetEditSheet(assetID, asset.ProjectID, asset.ChatID)
					})
					if asset.ChatID != "" && strings.TrimSpace(asset.ProjectID) != "" {
						actionRow(jui.IconFolder, i18n.T("Move to project", "提升为项目共享"), false, func() {
							a.promoteWebAssetToProject(assetID)
						})
					}
					actionRow(jui.IconExternal, i18n.T("Open in Safari", "在 Safari 打开"), false, func() {
						live := a.webAssetLiveURL(asset)
						if a.uiCtx != nil && ui.SafeToOpen(live) {
							a.uiCtx.OpenURL(live)
						} else {
							a.openWebAssetExternal(assetID)
						}
					})
					mobileHairline(8)
					actionRow(jui.IconTrash, i18n.T("Remove", "移除"), true, func() {
						a.deleteWebAsset(assetID)
					})
				})
			})
		})
	})
}

func (a *App) mobileAssetEditSheetView() {
	open := sel(a, func() bool { return a.mobileUI.assetEditOpen })
	urlSig := a.bindString(&a.mobileUI.assetEditURL)
	titleSig := a.bindString(&a.mobileUI.assetEditTitle)
	errText := sel(a, func() string { return a.mobileUI.assetEditErr })
	isEditing := sel(a, func() bool { return a.mobileUI.assetEditID != "" })

	ui.Show(open, func() {
		ui.Box().Label("mobile.assetEditSheet").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(62),
		).Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				jui.ScrimMotion(), s.Background(s.Palette.Text), s.Opacity(0.28),
			).OnClick(a.closeMobileAssetEditSheet)
			ui.Column().Style(
				jui.DrawerMotion(),
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
				s.Padding(jui.Space12, jui.Space16, jui.Space24, jui.Space16), s.Gap(jui.Space12),
				s.Radius(20, 20, 0, 0), s.Background(s.Palette.Surface),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center)).Children(func() {
					ui.Box().Style(s.Width(36), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text(func() string {
						if isEditing.Get() {
							return i18n.T("Edit web page", "编辑网页")
						}
						return i18n.T("Add web page", "添加网页")
					}).Style(s.Grow(1), mobileFontSize(15.5), s.FontWeight(600), s.TextColor(s.Palette.Text))
					closeBtn := ui.ButtonBase().Label("mobile.assetEdit.close").Style(
						s.Width(30), s.Height(30), s.Radius(jui.RadiusLG),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
					)
					closeBtn.Children(func() { ui.Icon(jui.IconClose).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
					closeBtn.OnClick(a.closeMobileAssetEditSheet)
				})
				ui.TextInput(urlSig).OnSubmit(a.submitMobileAssetEditSheet).Label("mobile.assetEdit.url").Placeholder("https://… 或 localhost:3000").
					Style(s.Width(s.Fill), s.Height(42), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						mobileFontSize(14))
				ui.TextInput(titleSig).OnSubmit(a.submitMobileAssetEditSheet).Label("mobile.assetEdit.title").Placeholder(i18n.T("Name (optional)", "名称（可选）")).
					Style(s.Width(s.Fill), s.Height(42), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						mobileFontSize(14))
				ui.Show(sel(a, func() bool { return errText.Get() != "" }), func() {
					ui.Text(errText).Style(mobileFontSize(12.5), s.TextColor(s.Palette.Danger))
				})
				saveBtn := a.mobilePillButton(i18n.T("Save & Open", "保存并打开"), "mobile.assetEdit.submit", true, a.submitMobileAssetEditSheet)
				saveBtn.Style(s.Width(s.Fill), s.Height(42))
			})
		})
	})
}

func (a *App) mobileIPadWebAssetRow(asset core.Asset, chatSub bool) {
	id := asset.ID
	selected := a.assets.activeID == id && a.mobileUI.activeMod == mobileModAsset
	st := a.mobileWebAssetRowSnapshot(id)

	draw := func() {
		iconSize := float32(13.5)
		rowH := float32(34)
		if chatSub {
			iconSize = 12.5
			rowH = 30
		}
		row := ui.ButtonBase().Label("pad.asset."+id).Style(
			s.Width(s.Fill), s.Height(rowH), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM),
			s.Gap(jui.Space8), s.Align(s.Center), s.Justify(s.Start),
			s.Background(func() s.Color {
				if selected {
					return jui.SidebarSelectedFill(ui.Current().Theme())
				}
				return s.Transparent
			}),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
			s.Opacity(func() float32 {
				if st.sleeping {
					return 0.65
				}
				return 1
			}),
		).Menu(func(m *ui.Menu) {
			m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideRight, Align: s.Center}))
			a.populateMobileWebAssetMenu(m, id, selected)
		})
		row.Children(func() {
			a.mobileWebAssetIcon(st.favURL, iconSize)
			ui.Text(st.title).Style(
				s.Grow(1), s.MinWidth(0), mobileFontSize(13),
				s.FontWeight(func() int {
					if selected {
						return 600
					}
					return 450
				}()),
				s.TextColor(s.Palette.Text), s.SingleLine(true),
			)
			if st.host != "" {
				ui.Text(st.host).Style(
					s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(10.5),
					s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }),
					s.MaxWidth(100), s.SingleLine(true), s.NoShrink(true),
				)
			}
		})
		row.OnClick(func() { a.mobileOpenWebAsset(id) })
	}

	if chatSub {
		ui.Box().Style(s.Width(s.Fill), s.Padding(0, 0, 0, 14)).Children(func() {
			ui.Box().Style(
				s.Width(s.Fill), s.Padding(0, 0, 0, 8),
				s.BorderWidth(0, 0, 0, 1), s.BorderColor(s.Palette.Border),
			).Children(draw)
		})
	} else {
		draw()
	}
}
