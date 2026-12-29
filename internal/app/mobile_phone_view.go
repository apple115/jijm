package app

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobilePhoneView() {
	r := a.mobilePhoneRouter()
	overlayOpen := sel(a, func() bool {
		return a.mobileUI.castOpen || a.mobileUI.sketchOpen || a.mobileUI.qrOpen ||
			a.mobileUI.phoneProjectSheet || a.mobileUI.phoneChatActionID != "" ||
			a.mobileUI.phoneAssetActionID != "" || a.mobileUI.assetEditOpen ||
			a.mobileUI.scrubber.expanded
	})
	ui.Effect(func() {
		r.DisableEdgeSwipe = overlayOpen.Get()
	})
	ui.Box().Label("phone shell").Style(
		s.Position(s.Relative), s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), jui.RecedeMotion(a.overlayRecede)).Children(func() {
			r.View(func(rt *ui.Route) {
				rt.Page().Style(s.Background(s.Palette.Background), s.Overflow(s.Clip))
				switch {
				case rt.Match("/chat/{id}"), rt.Match("/chat"):
					rt.KeepAlive(false)
					a.mobilePhoneChatView()
				case rt.Match("/asset/{id}"), rt.Match("/asset"):
					rt.KeepAlive(false)
					a.mobilePhoneWebAssetView(rt.Param("id"))
				case rt.Match("/terminal/{id}"), rt.Match("/terminal"):
					rt.KeepAlive(false)
					a.mobilePhoneTerminalView()
				case rt.Match("/workbench/{id}"), rt.Match("/workbench"):
					rt.KeepAlive(false)
					a.mobilePhoneWorkbenchView()
				case rt.Match("/bot/{project}"), rt.Match("/bot"):
					rt.KeepAlive(false)
					a.mobilePhoneBotView()
				case rt.Match("/cron"):
					rt.KeepAlive(false)
					a.mobilePhoneSimplePage(i18n.T("Schedules", "定时任务"), a.workbenchSchedulesPage)
				case rt.Match("/settings"):
					rt.KeepAlive(false)
					a.mobilePhoneSimplePage(i18n.T("Settings", "设置"), a.mobileSettingsBody)
				default:
					showOnboarding := sel(a, func() bool {
						return !a.mobileHasPairedHosts() && len(a.chats) <= 1
					})
					ui.Show(showOnboarding, a.mobileOnboardingView, a.mobilePhoneListView)
				}
			})
		})
		a.mobilePhoneScrubberOverlay()
		a.mobilePhoneProjectSheet()
		a.mobilePhoneChatActionSheet()
		a.mobilePhoneAssetActionSheet()
	})
}

func (a *App) mobileOnboardingView() {
	pairSig := a.bindString(&a.mobileUI.pairInput)
	errText := sel(a, func() string { return a.mobileUI.pairErr })
	pairing := sel(a, func() bool { return a.mobileUI.pairing })

	ui.ScrollView().Label("onboarding view").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(jui.Space64, jui.Space24, jui.Space32, jui.Space24), s.Gap(jui.Space20), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(
				s.Width(64), s.Height(64), s.Radius(jui.RadiusLG),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Icon(jui.IconMonitor).Style(s.FontSize(28), s.TextColor(s.Palette.Text))
			})
			ui.Text("jijm").Style(mobileFontSize(28), s.FontWeight(700), s.TextColor(s.Palette.Text))
			ui.Text(i18n.T("Connect to your Mac host to continue conversations, review diffs, use terminals, and cast screens.", "连接到你的 Mac 主机，随时继续对话、查看变更、操作终端和远程投屏。")).Style(
				mobileFontSize(14), s.TextColor(s.Palette.TextMuted), s.MaxWidth(360),
			)
			a.mobilePillButton(i18n.T("Scan Pairing QR Code", "扫码配对 Mac"), "onboarding.scan", true, func() {
				a.mobileUI.qrOpen = true
				a.publishUI()
			}).Style(s.Width(s.Fill), s.MaxWidth(360), s.Height(44))

			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(360), s.Gap(jui.Space8), s.Padding(jui.Space8, 0, 0, 0)).Children(func() {
				ui.Text(i18n.T("Or paste a jijm://pair URI", "或粘贴 jijm://pair 配对链接")).Style(mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(pairSig).Label("onboarding.pairField").Placeholder("jijm://pair?...").
					Style(s.Width(s.Fill), s.Height(40), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
						s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						mobileFontSize(13))
				ui.Show(sel(a, func() bool { return errText.Get() != "" }), func() {
					ui.Text(errText).Style(mobileFontSize(12.5), s.TextColor(s.Palette.Danger))
				})
				submit := a.mobilePillButtonDyn(func() string {
					if pairing.Get() {
						return i18n.T("Pairing…", "配对中…")
					}
					return i18n.T("Connect Host", "连接主机")
				}, "onboarding.pairSubmit", false, func() {
					a.HandleIncomingPairingURL(a.mobileUI.pairInput)
				})
				submit.Style(s.Width(s.Fill), s.Height(42))
			})
		})
	})
}

func (a *App) mobilePhoneListView() {
	tab := sel(a, func() phoneTab { return a.mobileUI.phoneTab })
	searchOn := sel(a, func() bool { return a.mobileUI.phoneSearchOn })
	searchSig := a.bindString(&a.mobileUI.phoneSearch)
	needCount := sel(a, a.workbenchActivityNeedCount)
	statusBar := sel(a, func() string {
		if a.mobileUI.phoneArchive {
			return "archive"
		}
		if a.mobileUI.phoneTab == phoneTabBot {
			return "bot"
		}
		if a.mobileUI.phoneProjectFilter != "" && (a.mobileUI.phoneSearchOn || a.mobileUI.phoneTab != phoneTabChat || len(a.historyGroups()) == 0) {
			return "filter:" + a.mobileUI.phoneProjectFilter
		}
		return ""
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		a.mobileOfflineBanner()

		ui.DynamicOn(statusBar.Get, func(mode string) {
			if mode == "" {
				return
			}
			ui.Row().Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(jui.Space8, jui.Space16, jui.SpaceTight, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(s.Palette.Background),
			).Children(func() {
				switch {
				case mode == "archive":
					ui.Text(i18n.T("Archived", "已归档对话")).Style(s.Grow(1), mobileFontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
					exit := ui.ButtonBase().Label("phone.exitArchive").Style(
						s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD), s.NoShrink(true),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
					)
					exit.Children(func() {
						ui.Text(i18n.T("Exit ×", "退出 ×")).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
					})
					exit.OnClick(func() {
						a.mobileUI.phoneArchive = false
						a.publishUI()
					})
				case mode == "bot":
					ui.Text("Bot").Style(mobileFontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
				case strings.HasPrefix(mode, "filter:"):
					filterKey := strings.TrimPrefix(mode, "filter:")
					name := filterKey
					if filterKey == "general" {
						name = generalChatName()
					} else if p, ok := a.projectByID(filterKey); ok {
						name = p.Name
					}
					openBtn := ui.ButtonBase().Label("phone.projectFilterPill").Style(
						s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.Space4), s.NoShrink(true),
						s.Align(s.Center), s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
					)
					openBtn.Children(func() {
						ui.Text(name).Style(mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.Text))
						ui.Icon(jui.IconChevronDown).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					})
					openBtn.OnClick(func() {
						a.mobileUI.phoneProjectSheet = true
						a.publishUI()
					})
					clr := ui.ButtonBase().Label("phone.clearProjectFilter").Style(
						s.Height(26), s.Padding(0, jui.Space8), s.Radius(jui.RadiusMD), s.NoShrink(true),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
					)
					clr.Children(func() {
						ui.Text("×").Style(mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
					})
					clr.OnClick(func() { a.mobileSetPhoneProjectFilter("") })
				}
			})
		})

		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(tab.Get, func(cur phoneTab) {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), jui.PageInMotion()).Children(func() {
					switch cur {
					case phoneTabActivity:
						a.mobilePhoneActivityList()
					case phoneTabBot:
						a.mobilePhoneBotList()
					default:
						a.mobilePhoneChatList()
					}
				})
			})
		})

		ui.Show(searchOn, func() {
			ui.Row().Style(jui.BannerMotion(), s.Width(s.Fill), s.Padding(jui.Space4, jui.Space12, jui.SpaceTight, jui.Space12)).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill), s.Height(38), s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Radius(20),
					s.Align(s.Center), s.Background(s.Palette.Surface),
					s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Icon(jui.IconSearch).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.TextInput(searchSig).Label("phone.searchField").Placeholder(i18n.T("Search conversations…", "搜索对话…")).
						Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.BorderWidth(0), s.Background(s.Transparent), mobileFontSize(14)).
						OnChange(a.publishUI)
					clr := ui.ButtonBase().Label("phone.searchClose").Style(
						s.Width(24), s.Height(24), s.Radius(jui.RadiusMD), s.NoShrink(true),
						s.Align(s.Center), s.Justify(s.Center),
					)
					clr.Children(func() {
						ui.Icon(jui.IconClose).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
					})
					clr.OnClick(func() {
						a.mobileUI.phoneSearch = ""
						a.mobileUI.phoneSearchOn = false
						a.publishUI()
					})
				})
			})
		})

		ui.Row().Label("phone.dock").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(jui.Space4, jui.Space12, jui.SpaceTight, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
			s.Background(s.Palette.Background),
		).Children(func() {
			more := ui.ButtonBase().Label("phone.more").Tooltip(i18n.T("More", "更多")).Style(
				s.Width(38), s.Height(38), s.Radius(20), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
			).PopoverMenuButton(func(m *ui.Menu) {
				m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideTop, Align: s.Start}))
				archiveLabel := i18n.T("Show archived chats", "查看归档对话")
				if a.mobileUI.phoneArchive {
					archiveLabel = i18n.T("Show active chats", "查看活跃对话")
				}
				m.Item(archiveLabel).Icon(jui.MenuIcon(jui.IconArchive)).OnClick(func() {
					a.mobileUI.phoneArchive = !a.mobileUI.phoneArchive
					a.publishUI()
				})
				m.Item(i18n.T("Settings", "设置")).Icon(jui.MenuIcon(jui.IconGear)).OnClick(func() {
					a.phonePush(phoneRoute{kind: phoneRouteSettings})
					a.publishUI()
				})
				m.Item(i18n.T("Reconnect hosts", "重连主机")).Icon(jui.MenuIcon(jui.IconRefresh)).OnClick(a.mobileReconnectAll)
				m.Separator()
				m.Item(i18n.T("Remote Control", "远程控制")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() {
					a.openScreenCast(a.mobilePrimaryHostID())
				})
				m.Item("Bot").Icon(jui.MenuIcon(jui.IconBot)).OnClick(func() {
					a.mobileUI.phoneTab = phoneTabBot
					a.publishUI()
				})
				m.Item(i18n.T("Sketch pad", "画板")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() {
					a.mobileUI.sketchOpen = true
					a.publishUI()
				})
				m.Item(i18n.T("Schedules", "定时任务")).Icon(jui.MenuIcon(jui.IconClock)).OnClick(func() {
					a.ensureSchedulesPage()
					a.phonePush(phoneRoute{kind: phoneRouteCron})
					a.publishUI()
				})
			}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.Start}})
			more.Children(func() {
				ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Palette.TextMuted))
			})

			ui.Spacer()

			ui.Row().Style(s.Gap(jui.Space8), s.NoShrink(true), s.Align(s.Center)).Children(func() {
				ui.Row().Style(
					s.NoShrink(true), s.Height(44), s.Padding(jui.Space4), s.Radius(jui.RadiusXL), s.Gap(jui.SpaceTight),
					s.Align(s.Center), s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
				).Children(func() {
					seg := func(t phoneTab, label, text string, badge bool) {
						b := ui.ButtonBase().Label(label).Style(
							s.MinWidth(60), s.Height(36), s.Padding(0, jui.Space12), s.Radius(20), s.Gap(jui.Space4),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Background(func() s.Color {
								if tab.Get() == t {
									return s.Palette.Text
								}
								return s.Transparent
							}),
						)
						fg := func() s.Color {
							if tab.Get() == t {
								return s.Palette.Background
							}
							return s.Palette.TextMuted
						}
						b.Children(func() {
							ui.Text(text).Style(mobileFontSize(13), s.FontWeight(func() s.Weight {
								if tab.Get() == t {
									return s.Weight(600)
								}
								return s.Weight(400)
							}), s.TextColor(fg), s.SingleLine(true))
							if badge {
								ui.Show(sel(a, func() bool { return needCount.Get() > 0 }), func() {
									ui.Box().Style(s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Danger), s.NoShrink(true)).Children(func() {
										ui.Text(func() string { return fmt.Sprintf("%d", needCount.Get()) }).Style(mobileFontSize(10), s.FontWeight(600), s.TextColor(s.Palette.Background))
									})
								})
							}
						})
						b.OnClick(func() {
							a.mobileUI.phoneTab = t
							a.publishUI()
						})
					}
					seg(phoneTabChat, "phone.tab.chat", i18n.T("Chats", "对话"), false)
					seg(phoneTabActivity, "phone.tab.activity", i18n.T("Activity", "动态"), true)
				})

				searchBtn := ui.ButtonBase().Label("phone.searchToggle").Tooltip(i18n.T("Search", "搜索")).Style(
					s.Width(38), s.Height(38), s.Radius(20), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color {
						if searchOn.Get() {
							return s.Palette.Text
						}
						return jui.GroupSurface(ui.Current().Theme())
					}),
				)
				searchBtn.Children(func() {
					ui.Icon(jui.IconSearch).Style(s.FontSize(15), s.TextColor(func() s.Color {
						if searchOn.Get() {
							return s.Palette.Background
						}
						return s.Palette.Text
					}))
				})
				searchBtn.OnClick(func() {
					a.mobileUI.phoneSearchOn = !a.mobileUI.phoneSearchOn
					if !a.mobileUI.phoneSearchOn {
						a.mobileUI.phoneSearch = ""
					}
					a.publishUI()
				})

				a.mobileNewChatButtonWith("phone.newChat", 38, 19, true, ui.Placement{Side: ui.SideTop, Align: s.End})
			})
		})
	})
}

type mobileChatListEntry struct {
	key             string
	header          bool
	asset           bool
	chatSub         bool
	trailingDivider bool
	projID          string
	chatID          string
	assetID         string
}

func (a *App) mobileChatListEntries() []mobileChatListEntry {
	q := strings.ToLower(strings.TrimSpace(a.mobileUI.phoneSearch))
	if a.mobileUI.phoneArchive {
		var out []mobileChatListEntry
		for _, ch := range mobileArchivedChats(a.chats) {
			if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) {
				out = append(out, mobileChatListEntry{key: "c:" + ch.meta.ID, projID: ch.meta.ProjectID, chatID: ch.meta.ID})
			}
		}
		return out
	}
	groups := a.historyGroups()
	filterKey := a.mobileUI.phoneProjectFilter
	if filterKey != "" {
		hasFilter := false
		for _, g := range groups {
			k := g.projectID
			if k == "" {
				k = "general"
			}
			if k == filterKey {
				hasFilter = true
			}
		}
		if !hasFilter {
			filterKey = ""
		}
	}
	matchAsset := func(it core.Asset, groupName string) bool {
		if q == "" {
			return true
		}
		return strings.Contains(strings.ToLower(a.webAssetLiveTitle(it)), q) ||
			strings.Contains(strings.ToLower(a.webAssetLiveURL(it)), q) ||
			strings.Contains(strings.ToLower(groupName), q)
	}
	var out []mobileChatListEntry
	for _, g := range groups {
		projID := g.projectID
		key := projID
		if key == "" {
			key = "general"
		}
		if q == "" && filterKey != "" && key != filterKey {
			continue
		}
		var matchedProjAssets []core.Asset
		if projID != "" {
			for _, it := range a.mobileProjectWebAssets(projID) {
				if matchAsset(it, g.name) {
					matchedProjAssets = append(matchedProjAssets, it)
				}
			}
		}
		var matched []*chatState
		for _, ch := range g.chats {
			chatMatched := q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) || strings.Contains(strings.ToLower(g.name), q)
			if !chatMatched {
				for _, it := range a.mobileChatWebAssets(ch.meta.ID) {
					if matchAsset(it, g.name) {
						chatMatched = true
						break
					}
				}
			}
			if chatMatched {
				matched = append(matched, ch)
			}
		}
		if len(matched) == 0 && len(matchedProjAssets) == 0 {
			continue
		}
		if filterKey == "" {
			out = append(out, mobileChatListEntry{key: "h:" + key, header: true, projID: projID})
		}
		if q == "" && filterKey == "" && a.mobileUI.phoneCollapsed[key] {
			continue
		}
		for i, it := range matchedProjAssets {
			out = append(out, mobileChatListEntry{
				key:             "a:" + it.ID,
				asset:           true,
				projID:          projID,
				assetID:         it.ID,
				trailingDivider: i == len(matchedProjAssets)-1 && len(matched) > 0,
			})
		}
		for _, ch := range matched {
			var chatAssets []core.Asset
			for _, it := range a.mobileChatWebAssets(ch.meta.ID) {
				if matchAsset(it, g.name) {
					chatAssets = append(chatAssets, it)
				}
			}
			out = append(out, mobileChatListEntry{
				key:             "c:" + ch.meta.ID,
				projID:          projID,
				chatID:          ch.meta.ID,
				trailingDivider: len(chatAssets) == 0,
			})
			for i, it := range chatAssets {
				out = append(out, mobileChatListEntry{
					key:             "a:" + it.ID,
					asset:           true,
					chatSub:         true,
					projID:          projID,
					chatID:          ch.meta.ID,
					assetID:         it.ID,
					trailingDivider: i == len(chatAssets)-1,
				})
			}
		}
	}
	return out
}

func (a *App) mobileChatGroupName(projID string) string {
	for _, g := range a.historyGroups() {
		if g.projectID == projID {
			return g.name
		}
	}
	if projID == "" {
		return generalChatName()
	}
	if p, ok := a.projectByID(projID); ok {
		return p.Name
	}
	return projID
}

func (a *App) mobileChatGroupMatchedCount(projID string) int {
	q := strings.ToLower(strings.TrimSpace(a.mobileUI.phoneSearch))
	for _, g := range a.historyGroups() {
		if g.projectID != projID {
			continue
		}
		n := 0
		for _, ch := range g.chats {
			if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) || strings.Contains(strings.ToLower(g.name), q) {
				n++
			}
		}
		return n
	}
	return 0
}

func (a *App) mobileChatGroupTotal(projID string) int {
	for _, g := range a.historyGroups() {
		if g.projectID == projID {
			return len(g.chats)
		}
	}
	return 0
}

func (a *App) mobilePhoneChatList() {
	entries := selFunc(a, a.mobileChatListEntries, slices.Equal)
	archived := sel(a, func() bool { return a.mobileUI.phoneArchive })
	showEmpty := sel(a, func() bool {
		return !a.mobileUI.phoneArchive && len(a.historyGroups()) == 0
	})
	showBreathing := sel(a, func() bool {
		return !a.mobileUI.phoneArchive && !a.mobileUI.phoneSearchOn && len(a.historyGroups()) > 0
	})
	ui.ScrollView().Label("phone.chatList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, jui.Space8, 0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Show(archived, func() {
				ui.Text(i18n.T("Archived", "已归档")).Style(s.Padding(jui.Space12, jui.Space16, jui.Space4, jui.Space16), mobileFontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
			})
			ui.Show(showBreathing, a.mobilePhoneOneUIHeader)
			ui.Show(showEmpty, func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space48, jui.Space16), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("No chats yet", "暂无对话")).Style(mobileFontSize(15), s.TextColor(s.Palette.TextMuted))
					a.mobilePillButton(i18n.T("New chat", "新建对话"), "phone.emptyNewChat", true, func() {
						a.mobileNewChat("")
					})
					if projects := a.workProjects(); len(projects) > 0 {
						ui.Row().Style(s.Wrap(true), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
							for _, p := range projects {
								projID := p.ID
								a.mobilePillButton("+ "+p.Name, "phone.emptyProjectNewChat."+projID, false, func() {
									a.mobileNewChat(projID)
								})
							}
						})
					}
				})
			})
			ui.For(entries, func(e mobileChatListEntry) string { return e.key }, func(e mobileChatListEntry) {
				if e.header {
					a.mobilePhoneProjectHeader(e.projID)
					return
				}
				if e.asset {
					a.mobilePhoneWebAssetRow(e.assetID, e.chatSub, e.trailingDivider)
					return
				}
				idx := 0
				for i, other := range entries.Peek() {
					if other.key == e.key {
						idx = i
						break
					}
				}
				a.mobilePhoneChatRow(e.chatID, idx, e.trailingDivider)
			})
		})
	})
}

func (a *App) mobilePhoneOneUIHeader() {
	hasFilter := sel(a, func() bool { return a.mobileUI.phoneProjectFilter != "" })
	title := sel(a, func() string {
		fk := a.mobileUI.phoneProjectFilter
		if fk == "" {
			return i18n.T("Chats", "对话")
		}
		if fk == "general" {
			return generalChatName()
		}
		if p, ok := a.projectByID(fk); ok {
			return p.Name
		}
		return fk
	})
	subtitle := sel(a, func() string {
		fk := a.mobileUI.phoneProjectFilter
		groups := a.historyGroups()
		if fk == "" {
			total := 0
			for _, g := range groups {
				total += len(g.chats)
			}
			return i18n.Tf("All projects · %d chats", "全部项目 · %d 个对话", total)
		}
		count := 0
		for _, g := range groups {
			gk := g.projectID
			if gk == "" {
				gk = "general"
			}
			if gk == fk {
				count = len(g.chats)
				break
			}
		}
		return i18n.Tf("%d chats", "%d 个对话", count)
	})
	ui.Column().Label("phone.oneuiHeader").Style(
		s.Width(s.Fill), s.Height(196), s.NoShrink(true),
		s.Padding(0, jui.Space16, jui.Space16, jui.Space16), s.Justify(s.End), s.Gap(jui.Space4),
		s.Background(s.Palette.Background),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Show(hasFilter, func() {
				openBtn := ui.ButtonBase().Label("phone.projectFilterPill").Style(
					s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Baseline), s.Justify(s.Start), s.Radius(jui.RadiusSM),
				)
				openBtn.Children(func() {
					ui.Text(title).Style(mobileFontSize(28), s.FontWeight(700), s.TextColor(s.Palette.Text), s.SingleLine(true))
					ui.Icon(jui.IconChevronDown).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				})
				openBtn.OnClick(func() {
					a.mobileUI.phoneProjectSheet = true
					a.publishUI()
				})
				clr := ui.ButtonBase().Label("phone.clearProjectFilter").Style(
					s.Height(26), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
				)
				clr.Children(func() {
					ui.Text(i18n.T("All ×", "全部 ×")).Style(mobileFontSize(12), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				})
				clr.OnClick(func() { a.mobileSetPhoneProjectFilter("") })
			}, func() {
				ui.Text(title).Style(mobileFontSize(28), s.FontWeight(700), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
		})
		ui.Text(subtitle).Style(mobileFontSize(12.5), s.FontFeatures("tnum"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
}

func (a *App) mobilePhoneProjectHeader(projID string) {
	key := projID
	if key == "" {
		key = "general"
	}
	name := sel(a, func() string { return a.mobileChatGroupName(projID) })
	count := sel(a, func() int { return a.mobileChatGroupMatchedCount(projID) })
	collapsed := sel(a, func() bool {
		return strings.TrimSpace(a.mobileUI.phoneSearch) == "" && a.mobileUI.phoneCollapsed[key]
	})
	ui.Row().Style(
		s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space16), s.Gap(jui.Space4),
		s.Align(s.Center),
	).Children(func() {
		row := ui.ButtonBase().Label("phone.group."+key).Tooltip(i18n.T("Collapse or expand group", "折叠或展开分组")).Style(
			s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8),
			s.Align(s.Center), s.Justify(s.Start), s.Radius(jui.RadiusSM),
			s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
		)
		row.Children(func() {
			ui.Show(collapsed, func() {
				ui.Icon(jui.IconChevronRight).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			}, func() {
				ui.Icon(jui.IconChevronDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			})
			ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Baseline)).Children(func() {
				ui.Text(name).Style(mobileFontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Textf("%d", count).Style(s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			})
		})
		row.OnClick(func() {
			a.mobileTogglePhoneGroup(key)
		})
		if projID != "" {
			globe := ui.ButtonBase().Label("phone.group.newAsset."+key).Tooltip(i18n.T("New web page", "快捷新建网页")).Style(
				s.Width(28), s.Height(28), s.Radius(jui.RadiusSM), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			globe.Children(func() {
				ui.Icon(jui.IconGlobe).Style(s.FontSize(14), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }))
			})
			globe.OnClick(func() {
				a.mobileQuickCreateWebAssetForProject(projID)
			})
		}
	})
	ui.Show(collapsed, func() {
		mobileHairline(16)
	})
}

type mobileChatDot struct {
	show   bool
	unread bool
	view   chatStatusView
}

func (a *App) mobilePhoneChatRow(chatID string, index int, trailingDivider bool) {
	title := sel(a, func() string {
		if chat := a.chatByID(chatID); chat != nil {
			return mobileChatTitle(chat)
		}
		return ""
	})
	age := sel(a, func() string {
		if chat := a.chatByID(chatID); chat != nil {
			return sidebarChatAge(chat, time.Now())
		}
		return ""
	})
	preview := sel(a, func() string {
		if chat := a.chatByID(chatID); chat != nil {
			p := workbenchChatPreview(chat)
			if p == "No messages yet" {
				return ""
			}
			return p
		}
		return ""
	})
	dot := selFunc(a, func() mobileChatDot {
		chat := a.chatByID(chatID)
		if chat == nil {
			return mobileChatDot{}
		}
		activity, _ := a.chatActivityFor(chat)
		view := chatStatusView{activity: activity, tool: chatRowToolIconNone}
		if activity == chatRowWorking || chat.sending || a.remoteChatWorking(chat) {
			view.working = true
			view.tool = runningChatToolIcon(chat)
			return mobileChatDot{show: true, view: view}
		}
		if activity != chatRowIdle {
			return mobileChatDot{show: true, view: view}
		}
		if a.chatUnread(chatID) {
			return mobileChatDot{show: true, unread: true, view: view}
		}
		return mobileChatDot{}
	}, func(x, y mobileChatDot) bool { return x == y })
	actionActive := sel(a, func() bool { return a.mobileUI.phoneChatActionID == chatID })

	row := ui.ButtonBase().Label("phone.chat."+chatID).Style(
		jui.MenuItemMotion(index),
		s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16),
		s.Background(func() s.Color {
			if actionActive.Get() {
				return jui.ControlSurface(ui.Current().Theme())
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	row.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Baseline)).Children(func() {
					ui.Text(title).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(15.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
					ui.Show(sel(a, func() bool { return age.Get() != "" }), func() {
						ui.Text(age).Style(s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					})
				})
				ui.Show(sel(a, func() bool { return dot.Get().show }), func() {
					ui.Dynamic(func() {
						st := dot.Get()
						if st.unread {
							ui.Box().Label("phone.chat.status "+chatID).Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.NoShrink(true), s.BorderWidth(1.2), s.BorderColor(s.Palette.Text))
							return
						}
						chatStatusIndicator("phone.chat.status "+chatID, st.view, "")
					})
				})
			})
			ui.Show(sel(a, func() bool { return preview.Get() != "" }), func() {
				ui.Text(preview).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})
	})
	row.OnClick(func() {

		if a.mobileUI.phoneChatActionID == chatID {
			return
		}
		a.mobileOpenChat(chatID)
	})
	row.OnLongPress(func() { a.openPhoneChatActionSheet(chatID, row.Bounds()) })
	if trailingDivider {
		mobileHairline(16)
	}
}

func (a *App) mobilePhoneActivityList() {
	t := ui.Current().Theme()
	ids := selFunc(a, func() []string {
		rows := a.workbenchActivityFeed(t)
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.chatID)
		}
		return out
	}, slices.Equal)
	rowOf := func(chatID string) workbenchActivityRow {
		for _, r := range a.workbenchActivityFeed(t) {
			if r.chatID == chatID {
				return r
			}
		}
		return workbenchActivityRow{}
	}
	ui.ScrollView().Label("phone.activityList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, jui.Space8, 0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Show(sel(a, func() bool { return len(ids.Get()) == 0 }), func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space48, jui.Space16), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("All quiet right now", "当前没有待处理动态")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
				})
			})
			ui.For(ids, func(id string) string { return id }, func(chatID string) {
				title := sel(a, func() string { return rowOf(chatID).title })
				age := sel(a, func() string { return rowOf(chatID).age })
				preview := sel(a, func() string { return rowOf(chatID).preview })
				dot := selFunc(a, func() workbenchActivityRow { return rowOf(chatID) }, func(x, y workbenchActivityRow) bool { return x == y })
				card := ui.ButtonBase().Label("phone.activity."+chatID).Style(
					jui.ListItemMotion(slices.Index(ids.Peek(), chatID)),
					s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16), s.Gap(jui.Space12), s.Align(s.Center),
					s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
				)
				card.Children(func() {
					ui.Dynamic(func() {
						r := dot.Get()
						if r.ring {
							ui.Box().Label("phone.activity.status "+chatID).Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.NoShrink(true), s.BorderWidth(1.2), s.BorderColor(r.dot))
							return
						}
						chatStatusIndicator("phone.activity.status "+chatID, chatStatusView{activity: r.activity, working: r.working, tool: r.tool}, r.preview)
					})
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
						ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Baseline)).Children(func() {
							ui.Text(title).Style(mobileFontSize(15), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
							ui.Text(age).Style(s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						})
						ui.Show(sel(a, func() bool { return preview.Get() != "" }), func() {
							ui.Text(preview).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						})
					})
				})
				card.OnClick(func() { a.mobileOpenChat(chatID) })
				mobileHairline(33)
			})
		})
	})
}

func (a *App) mobilePhoneBotList() {
	keyOf := func(e sidebarBotEntry) string { return e.project.ID + "\x00" + e.bot.Key() }
	keys := selFunc(a, func() []string {
		entries := a.sidebarBotEntries()
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, keyOf(e))
		}
		return out
	}, slices.Equal)
	entryOf := func(key string) sidebarBotEntry {
		for _, e := range a.sidebarBotEntries() {
			if keyOf(e) == key {
				return e
			}
		}
		return sidebarBotEntry{}
	}
	ui.ScrollView().Label("phone.botList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, jui.Space8, 0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {

			ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16, jui.Space4, jui.Space16)).Children(func() {
				ui.Spacer()
				a.mobilePillButton(i18n.T("New Bot", "新建 Bot"), "phone.newBot", false, func() {
					a.openNewBotDialog("")
					a.publishUI()
				}).Style(s.Height(38), s.Padding(0, jui.Space16))
			})
			ui.Show(sel(a, func() bool { return len(keys.Get()) == 0 }), func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space48, jui.Space16), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("No bots configured", "暂无 Bot")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
				})
			})
			ui.For(keys, func(k string) string { return k }, func(key string) {
				projID, botKey, _ := strings.Cut(key, "\x00")
				labelName := entryOf(key).name
				if labelName == "" {
					labelName = botKey
				}
				name := sel(a, func() string { return entryOf(key).name })
				projName := sel(a, func() string { return entryOf(key).project.Name })
				row := ui.ButtonBase().Label("phone.bot."+labelName).Style(
					jui.ListItemMotion(slices.Index(keys.Peek(), key)),
					s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16), s.Gap(jui.Space12), s.Align(s.Center),
					s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
				)
				row.Children(func() {
					ui.Icon(jui.IconBot).Style(s.FontSize(18), s.TextColor(s.Palette.Text), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
						ui.Text(name).Style(mobileFontSize(15.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
						ui.Text(projName).Style(mobileFontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
				})
				row.OnClick(func() {
					a.openBot(projID, botKey)
					a.phonePush(phoneRoute{kind: phoneRouteBot, projectID: projID})
					a.publishUI()
				})
				mobileHairline(44)
			})
		})
	})
}
func (a *App) mobilePhoneChatView() {
	title := sel(a, func() string { return mobileChatTitle(a.active()) })
	engine := sel(a, func() string {
		if chat := a.active(); chat != nil {
			return string(chatEngineID(chat.meta))
		}
		return ""
	})
	subtitle := sel(a, func() string {
		chat := a.active()
		if chat == nil {
			return ""
		}
		proj := ""
		if chat.meta.ProjectID != "" {
			if p, ok := a.projectByID(chat.meta.ProjectID); ok {
				proj = p.Name
			}
		}
		summary := a.mobileComposerSummary(chat)
		switch {
		case proj != "" && summary != "":
			return proj + " " + summary
		case proj != "":
			return proj
		default:
			return summary
		}
	})
	ui.Column().Label("phone.chatView").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		termSummary := sel(a, a.chatTerminalToggleSummary)

		linkOpen := sel(a, func() bool { return a.mobileUI.linkOpen })
		ui.Show(sel(a, func() bool { return !linkOpen.Get() }), func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Height(46), s.NoShrink(true),
				s.Padding(0, jui.Space8, 0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(s.Palette.Surface),
				s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
			).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
					ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						ui.DynamicOn(engine.Get, func(id string) {
							if id != "" {
								chatEngineIcon(chatengine.ID(id), 15)
							}
						})
						ui.Text(title).Style(mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
					})
					ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						ui.Show(sel(a, func() bool { return termSummary.Get().count > 0 }), func() {
							ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(s.Palette.Success), s.NoShrink(true))
						})
						ui.Show(sel(a, func() bool { return subtitle.Get() != "" }), func() {
							ui.DynamicOn(subtitle.Get, func(string) {
								chat := a.active()
								if chat == nil {
									return
								}
								seg := func(text string) {
									ui.Text(text).Style(mobileFontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
								}
								// Segments are separated by the row gap alone, no dot glyph.
								join := func() {}
								if chat.meta.ProjectID != "" {
									if p, ok := a.projectByID(chat.meta.ProjectID); ok && p.Name != "" {
										join()
										seg(p.Name)
									}
								}
								if model := a.mobileShortModelLabel(chat); model != "" {
									join()
									seg(model)
								}
								if effort := strings.TrimSpace(chat.meta.Effort); effort != "" {
									join()
									effortBarsIcon(effort, 12)
								} else if ChatRoleOf(chat.meta) != ChatRoleBot {
									join()
									if permissionModeForChat(chat.meta) == "auto" {
										ui.Icon(jui.IconSparkles).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Label("permission auto icon")
									} else {
										seg(mobileShortPermission(permissionModeForChat(chat.meta)))
									}
								}
							})
						})
					})
				})
				a.mobilePhoneChatWebAssetsButton()
				more := ui.ButtonBase().Label("chat.more").Style(
					s.Width(34), s.Height(34), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
				).Menu(func(m *ui.Menu) {
					m.Style(jui.MenuStyleAt(1, 0))
					m.Item(i18n.T("Workbench (Changes / Files)", "工作区（变更 / 文件）")).Icon(jui.MenuIcon(jui.IconFolder)).OnClick(func() {
						a.mobileUI.phoneWBTab = wbTabGit
						a.inspector.tab = inspectorGit
						a.git.open = true
						a.loadGit()
						a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: a.activeChatID})
						a.publishUI()
					})
					m.Item(i18n.T("Terminal", "终端")).Icon(jui.MenuIcon(jui.IconTerminal)).OnClick(func() {
						a.mobileTerminalEnsureOpen()
						a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: a.activeChatID})
						a.publishUI()
					})
					m.Item(i18n.T("Remote Control", "远程控制")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() {
						a.openScreenCast(a.mobilePrimaryHostID())
					})
					m.Item(i18n.T("Sketch", "画板")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() { a.mobileUI.sketchOpen = true; a.publishUI() })
					m.Item(i18n.T("Search in chat", "查找")).OnClick(a.openChatSearch)
					if chat := a.active(); chat != nil {
						projID := chat.meta.ProjectID
						label := i18n.T("New chat", "新建对话")
						if projID != "" {
							if p, ok := a.projectByID(projID); ok {
								label = i18n.Tf("New chat in %s", "在「%s」新建对话", p.Name)
							}
						}
						m.Separator()
						m.Item(label).OnClick(func() { a.mobileNewChat(projID) })
						m.Separator()
						m.Item(i18n.T("Rename", "重命名")).OnClick(func() { a.openRename("chat", chat.meta.ID, chat.meta.Title) })
						m.Item(i18n.T("Archive", "归档")).OnClick(func() { a.archiveChatFromSidebar(chat); a.phonePop() })
						m.Item(i18n.T("Delete", "删除")).Danger().OnClick(func() { a.requestDeleteChat(chat.meta.ID) })
					}
				})
				more.Children(func() { ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Palette.Text)) })
			})
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(a.chatColumnContent)
	})
}

func (a *App) mobilePhoneProjectSheet() {
	open := sel(a, func() bool { return a.mobileUI.phoneProjectSheet })
	groups := selFunc(a, func() []string {
		out := []string{}
		for _, g := range a.historyGroups() {
			out = append(out, g.projectID)
		}
		return out
	}, slices.Equal)
	total := sel(a, func() int {
		n := 0
		for _, g := range a.historyGroups() {
			n += len(g.chats)
		}
		return n
	})
	ui.Show(open, func() {
		ui.Box().Label("phone.projectSheet").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(50),
		).Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
				jui.ScrimMotion(),
				s.Background(s.Palette.Text), s.Opacity(0.28),
			).OnClick(func() {
				a.mobileUI.phoneProjectSheet = false
				a.publishUI()
			})
			ui.Column().Style(
				jui.DrawerMotion(),
				s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0),
				s.MaxHeight(460), s.Padding(jui.Space12, jui.Space16, jui.Space20, jui.Space16), s.Gap(jui.Space8),
				s.Radius(20, 20, 0, 0), s.Background(s.Palette.Surface),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center), s.Padding(0, 0, jui.SpaceTight, 0)).Children(func() {
					ui.Box().Style(s.Width(36), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border))
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(0, jui.SpaceTight)).Children(func() {
					ui.Text(i18n.T("Switch project", "切换项目")).Style(s.Grow(1), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
					closeBtn := ui.ButtonBase().Label("phone.projectSheet.close").Style(
						s.Width(30), s.Height(30), s.Radius(jui.RadiusLG),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
					)
					closeBtn.Children(func() {
						ui.Icon(jui.IconClose).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
					})
					closeBtn.OnClick(func() {
						a.mobileUI.phoneProjectSheet = false
						a.publishUI()
					})
				})
				ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
					ui.Column().Style(s.Width(s.Fill)).Children(func() {
						allRow := ui.ButtonBase().Label("phone.projectSheet.all").Style(
							s.Width(s.Fill), s.MinHeight(46), s.Padding(0, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.Space12), s.Align(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						allRow.Children(func() {
							ui.Icon(jui.IconProjects).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(i18n.T("All projects", "全部项目")).Style(s.Grow(1), mobileFontSize(14.5), s.FontWeight(500), s.TextColor(s.Palette.Text))
							ui.Textf("%d", total).Style(s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(12), s.TextColor(s.Palette.TextMuted))
							ui.Show(sel(a, func() bool { return a.mobileUI.phoneProjectFilter == "" }), func() {
								ui.Icon(jui.IconCheck).Style(s.FontSize(14), s.TextColor(s.Palette.Text))
							})
						})
						allRow.OnClick(func() {
							a.mobileUI.phoneProjectSheet = false
							a.mobileSetPhoneProjectFilter("")
						})
						ui.For(groups, func(projID string) string { return projID }, func(projID string) {
							gk := projID
							if gk == "" {
								gk = "general"
							}
							name := sel(a, func() string { return a.mobileChatGroupName(projID) })
							count := sel(a, func() int { return a.mobileChatGroupTotal(projID) })
							checked := sel(a, func() bool { return a.mobileUI.phoneProjectFilter == gk })
							mobileHairline(34)
							ui.Row().Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(0, jui.Space4, 0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
								pick := ui.ButtonBase().Label("phone.projectSheet.item."+gk).Style(
									s.Grow(1), s.MinWidth(0), s.MinHeight(46), s.Gap(jui.Space12), s.Align(s.Center),
								)
								pick.Children(func() {
									ui.Icon(jui.IconFolder).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
									ui.Text(name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(14.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
									ui.Textf("%d", count).Style(s.Font("monospace"), s.FontFeatures("tnum"), mobileMonoFontSize(12), s.TextColor(s.Palette.TextMuted))
									ui.Show(checked, func() {
										ui.Icon(jui.IconCheck).Style(s.FontSize(14), s.TextColor(s.Palette.Text))
									})
								})
								pick.OnClick(func() {
									a.mobileUI.phoneProjectSheet = false
									a.mobileSetPhoneProjectFilter(gk)
								})
								addBtn := ui.ButtonBase().Label("phone.projectSheet.new."+gk).Tooltip(i18n.T("New chat", "新建对话")).Style(
									s.Width(32), s.Height(32), s.Radius(jui.RadiusLG), s.NoShrink(true),
									s.Align(s.Center), s.Justify(s.Center),
									s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
								)
								addBtn.Children(func() {
									ui.Icon(jui.IconPlus).Style(s.FontSize(14), s.TextColor(s.Palette.Text))
								})
								addBtn.OnClick(func() {
									a.mobileNewChat(projID)
								})
							})
						})
					})
				})
			})
		})
	})
}

func (a *App) openPhoneChatActionSheet(chatID string, rect ui.Rect) {
	if a.mobileUI.phoneChatActionID == chatID {
		return
	}
	a.mobileUI.phoneChatActionRect = rect
	a.mobileUI.phoneChatActionID = chatID
	a.mobileUI.phoneChatConfirmDelete = false
	a.publishUI()
}

func mobileChatActionPopoverTop(rowTop, rowBottom, viewH, menuH float32) float32 {
	if viewH <= 0 {
		viewH = 844
	}
	if rowBottom <= rowTop {
		return scrubClamp((viewH-menuH)/2, 24, viewH-menuH-24)
	}
	if rowBottom+6+menuH <= viewH-24 {
		return rowBottom + 6
	}
	if rowTop-6-menuH >= 16 {
		return rowTop - 6 - menuH
	}
	return scrubClamp(rowBottom+6, 16, viewH-menuH-24)
}

// phoneChatActionRowHeight matches the drawn PopoverMenuButton rows
// (measured 25.7pt pitch, no gap) so every phone menu has one rhythm.
const phoneChatActionRowHeight float32 = 26

const phoneChatActionSepHeight float32 = 9

func mobileMenuTextWidth(s string) float32 {
	w := float32(0)
	for _, r := range s {
		switch {
		case r > 0x2E80:
			w += 15
		case r == ' ':
			w += 5
		default:
			w += 8
		}
	}
	return w
}

type phoneChatActionKey struct {
	id         string
	confirmDel bool
	archived   bool
	canArchive bool
	impact     string
	viewW      float32
	viewH      float32
}

func (a *App) mobilePhoneChatActionSheet() {
	open := sel(a, func() bool { return a.mobileUI.phoneChatActionID != "" })
	rev := a.mobileUIRev()
	dismiss := func() {
		a.mobileUI.phoneChatActionID = ""
		a.mobileUI.phoneChatActionRect = ui.Rect{}
		a.mobileUI.phoneChatConfirmDelete = false
		a.publishUI()
	}
	ui.Show(open, func() {
		overlay := ui.Box().Label("phone.chatActionSheet").Style(
			s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0), s.ZIndex(55),
		)
		overlay.Children(func() {
			ui.Box().Style(
				s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(0),
			).OnClick(dismiss)
			// DynamicOn, not Dynamic(rev): unrelated publishes must not tear
			// the panel down and replay its Exit/Enter (visible flash).
			ui.DynamicOn(func() phoneChatActionKey {
				rev.Get()
				k := phoneChatActionKey{id: a.mobileUI.phoneChatActionID, confirmDel: a.mobileUI.phoneChatConfirmDelete}
				if sz := ui.Current().Size().Get(); sz.Width > 0 {
					k.viewW, k.viewH = sz.Width, sz.Height
				}
				if chat := a.chatByID(k.id); chat != nil {
					k.archived = chatArchived(chat)
					k.canArchive = k.archived || ChatRoleOf(chat.meta) != ChatRoleBot
					if k.confirmDel {
						k.impact = deleteImpact(a.liveWorkersForChat(chat.meta.ID), "聊天")
					}
				}
				return k
			}, func(k phoneChatActionKey) {
				chat := a.chatByID(k.id)
				if chat == nil {
					return
				}
				confirmDel := k.confirmDel
				archived := k.archived
				canArchive := k.canArchive
				impact := k.impact

				ob := overlay.Bounds()
				viewH := ob.H
				if viewH <= 0 {
					viewH = ui.Current().Size().Get().Height
				}
				rb := a.mobileUI.phoneChatActionRect
				rowTop := rb.Y - ob.Y
				rowBottom := rowTop + rb.H

				actionCount := float32(2)
				if canArchive {
					actionCount = 3
				}

				renameLabel := i18n.T("Rename", "重命名")
				deleteLabel := i18n.T("Delete chat", "删除对话")
				confirmLabel := i18n.T("Tap again to delete", "再次点击确认删除")
				archiveLabel := i18n.T("Archive chat", "归档对话")
				if archived {
					archiveLabel = i18n.T("Restore to active chats", "恢复到活跃对话")
				}
				widest := float32(0)
				for _, l := range []string{renameLabel, deleteLabel, archiveLabel} {
					if w := mobileMenuTextWidth(l); w > widest {
						widest = w
					}
				}
				if confirmDel {
					if w := mobileMenuTextWidth(confirmLabel); w > widest {
						widest = w
					}
				}
				panelW := scrubClamp(widest+50, 176, 264)

				menuH := scrubMenuPad*2 + actionCount*phoneChatActionRowHeight + phoneChatActionSepHeight
				if impact != "" {
					menuH += 56
				}
				top := mobileChatActionPopoverTop(rowTop, rowBottom, viewH, menuH)
				originY := float32(1)
				if top >= rowBottom-1 {
					originY = 0
				}

				ui.Column().Label("phone.chatActionMenu").Style(
					s.Position(s.Absolute), s.Right(16), s.Top(top),
					jui.MenuStyleAt(1, originY), mobileMenuPanelStyle(),
					s.Width(panelW),
				).Children(func() {

					actionRow := func(label string, icon *ui.SVG, text string, fg s.Color, bg func() s.Color, center bool, fn func()) {
						justify := s.Start
						if center {
							justify = s.Center
						}
						b := ui.ButtonBase().Label(label).Style(
							s.Width(s.Fill), s.Height(phoneChatActionRowHeight), s.Padding(0, jui.Space8), s.Radius(5),
							s.Gap(8), s.Align(s.Center), s.Justify(justify),
							s.Background(bg), s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						b.Children(func() {
							if icon != nil {
								ui.Icon(icon).Style(s.FontSize(16), s.TextColor(fg), s.NoShrink(true))
							}
							ui.Text(text).Style(mobileFontSize(15), s.TextColor(fg), s.SingleLine(true))
						})
						b.OnClick(fn)
					}

					clearBg := func() s.Color { return s.Transparent }

					actionRow("phone.chatAction.rename", jui.IconPencil, renameLabel, s.Palette.Text, clearBg, false, func() {
						id, title := chat.meta.ID, chat.meta.Title
						a.mobileUI.phoneChatActionID = ""
						a.mobileUI.phoneChatActionRect = ui.Rect{}
						a.mobileUI.phoneChatConfirmDelete = false
						a.openRename("chat", id, title)
						a.publishUI()
					})

					if canArchive {
						if archived {
							actionRow("phone.chatAction.archive", jui.IconUndo, archiveLabel, s.Palette.Text, clearBg, false, func() {
								a.mobileUI.phoneChatActionID = ""
								a.mobileUI.phoneChatActionRect = ui.Rect{}
								a.mobileUI.phoneChatConfirmDelete = false
								a.restoreArchivedChat(chat)
							})
						} else {
							actionRow("phone.chatAction.archive", jui.IconArchive, archiveLabel, s.Palette.Text, clearBg, false, func() {
								a.mobileUI.phoneChatActionID = ""
								a.mobileUI.phoneChatActionRect = ui.Rect{}
								a.mobileUI.phoneChatConfirmDelete = false
								a.archiveChatFromSidebar(chat)
								a.publishUI()
							})
						}
					}

					ui.Box().Style(s.Width(s.Fill), s.Height(phoneChatActionSepHeight), s.Padding(jui.Space4, jui.Space8), s.Justify(s.Center)).Children(func() {
						jui.Hairline(s.Palette.Border, false)
					})

					if !confirmDel {

						neverSent := a.chatNeverSent(chat)
						actionRow("phone.chatAction.delete", jui.IconTrash, deleteLabel, s.Palette.Danger, clearBg, false, func() {
							if neverSent {
								id := chat.meta.ID
								a.mobileUI.phoneChatActionID = ""
								a.mobileUI.phoneChatActionRect = ui.Rect{}
								a.mobileUI.phoneChatConfirmDelete = false
								mygo.Haptics.Heavy()
								a.beginDeleteChat(id)
								a.publishUI()
								return
							}
							a.mobileUI.phoneChatConfirmDelete = true
							mygo.Haptics.Warning()
							a.publishUI()
						})
					} else {
						dangerBg := func() s.Color { return s.Palette.Danger }
						b := ui.ButtonBase().Label("phone.chatAction.delete").Style(
							s.Width(s.Fill), s.Height(phoneChatActionRowHeight), s.Padding(0, jui.Space8), s.Radius(5),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(dangerBg),
						)
						b.Children(func() {
							ui.Text(confirmLabel).Style(
								mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Background), s.SingleLine(true),
							)
						})
						b.OnClick(func() {
							id := chat.meta.ID
							a.mobileUI.phoneChatActionID = ""
							a.mobileUI.phoneChatActionRect = ui.Rect{}
							a.mobileUI.phoneChatConfirmDelete = false
							mygo.Haptics.Heavy()
							a.beginDeleteChat(id)
							a.publishUI()
						})
						if impact != "" {
							ui.Text(impact).Style(s.Padding(jui.SpaceTight, jui.Space8, jui.Space4, jui.Space8), mobileFontSize(11.5), s.TextColor(s.Palette.TextMuted))
						}
					}
				})
			})
		})
	})
}

func (a *App) mobilePhoneTerminalView() {
	ui.Column().Label("phone.terminal").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space12), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "term.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(i18n.T("Terminal", "终端")).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		mobileHairline(0)
		ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(a.chatTerminalDockBody)
		a.mobileTerminalAccessoryBar()
	})
}

func (a *App) mobilePhoneWorkbenchView() {
	tab := sel(a, func() workbenchTab {
		if a.mobileUI.phoneWBTab == wbTabTerminal {
			return wbTabGit
		}
		return a.mobileUI.phoneWBTab
	})
	ui.Column().Label("phone.workbench").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "wb.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(i18n.T("Workbench", "工作区")).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		mobileHairline(0)
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(tab.Get, func(cur workbenchTab) {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), jui.PageInMotion()).Children(func() {
					switch cur {
					case wbTabFiles:
						a.inspector.tab = inspectorFiles
						a.chatTools()
					case wbTabCron:
						a.workbenchSchedulesPage()
					default:
						a.chatGitPanel()
					}
				})
			})
		})
		mobileHairline(0)
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(jui.Space4, jui.Space12, jui.SpaceTight, jui.Space12), s.Align(s.Center),
			s.Background(s.Palette.Background),
		).Children(func() {
			choices := []mobileChoice{
				{strconv.Itoa(int(wbTabGit)), i18n.T("Changes", "变更")},
				{strconv.Itoa(int(wbTabFiles)), i18n.T("Files", "文件")},
				{strconv.Itoa(int(wbTabCron)), i18n.T("Cron", "定时")},
			}
			mobileSegmentedTrack("wb.tab", choices, func() string {
				return strconv.Itoa(int(tab.Get()))
			}, func(val string) {
				n, err := strconv.Atoi(val)
				if err != nil {
					return
				}
				next := workbenchTab(n)
				a.mobileUI.phoneWBTab = next
				switch next {
				case wbTabGit:
					a.inspector.tab = inspectorGit
					a.git.open = true
					a.loadGit()
				case wbTabFiles:
					a.inspector.tab = inspectorFiles
					a.git.open = true
					a.loadFiles()
				case wbTabCron:
					a.ensureSchedulesPage()
				}
				a.publishUI()
			})
		})
	})
}

func (a *App) mobilePhoneBotView() {
	ui.Column().Label("phone.botView").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "bot.back", i18n.T("Back", "返回"), nil, a.phonePop)
			title := "Bot"
			if botChat := a.activeBotChat(); botChat != nil {
				if p, ok := a.projectByID(botChat.meta.ProjectID); ok && strings.TrimSpace(p.Name) != "" {
					title = p.Name + " · Bot"
				}
			}
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			a.mobileBotBody(&a.mobileUI.phoneBotTab)
		})
	})
}

func (a *App) mobilePhoneSimplePage(title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "page.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(body)
	})
}
