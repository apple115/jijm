package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobilePhoneView() {
	r := a.mobilePhoneRouter()
	overlayOpen := sel(a, func() bool {
		return a.mobileUI.castOpen || a.mobileUI.sketchOpen || a.mobileUI.qrOpen
	})
	ui.Effect(func() {
		r.DisableEdgeSwipe = overlayOpen.Get()
	})
	ui.Column().Label("phone shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		r.View(func(rt *ui.Route) {
			rt.Page().Style(s.Background(s.Palette.Background), s.Overflow(s.Clip))
			switch {
			case rt.Match("/chat/{id}"), rt.Match("/chat"):
				rt.KeepAlive(false)
				a.mobilePhoneChatView()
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
}

func (a *App) mobileOnboardingView() {
	pairSig := a.bindString(&a.mobileUI.pairInput)
	errText := sel(a, func() string { return a.mobileUI.pairErr })
	pairing := sel(a, func() bool { return a.mobileUI.pairing })

	ui.ScrollView().Label("onboarding view").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.Padding(56, 24, 32, 24), s.Gap(18), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(
				s.Width(64), s.Height(64), s.Radius(16),
				s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				s.Align(s.Center), s.Justify(s.Center),
			).Children(func() {
				ui.Icon(jui.IconMonitor).Style(s.FontSize(28), s.TextColor(s.Palette.Text))
			})
			ui.Text("jijm").Style(s.FontSize(28), s.FontWeight(700), s.TextColor(s.Palette.Text))
			ui.Text(i18n.T("Connect to your Mac host to continue conversations, review diffs, use terminals, and cast screens.", "连接到你的 Mac 主机，随时继续对话、查看变更、操作终端和远程投屏。")).Style(
				s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.MaxWidth(360),
			)
			a.mobilePillButton(i18n.T("Scan Pairing QR Code", "扫码配对 Mac"), "onboarding.scan", true, func() {
				a.mobileUI.qrOpen = true
				a.publishUI()
			}).Style(s.Width(s.Fill), s.MaxWidth(360), s.Height(44))

			ui.Column().Style(s.Width(s.Fill), s.MaxWidth(360), s.Gap(8), s.Padding(8, 0, 0, 0)).Children(func() {
				ui.Text(i18n.T("Or paste a jijm://pair URI", "或粘贴 jijm://pair 配对链接")).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
				ui.TextInput(pairSig).Label("onboarding.pairField").Placeholder("jijm://pair?...").
					Style(s.Width(s.Fill), s.Height(40), s.Padding(0, 12), s.Radius(9),
						s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						s.FontSize(13))
				ui.Show(sel(a, func() bool { return errText.Get() != "" }), func() {
					ui.Text(errText).Style(s.FontSize(12.5), s.TextColor(s.Palette.Danger))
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
	archiveOn := sel(a, func() bool { return a.mobileUI.phoneArchive })
	searchSig := a.bindString(&a.mobileUI.phoneSearch)
	needCount := sel(a, a.workbenchActivityNeedCount)
	title := sel(a, func() string {
		switch a.mobileUI.phoneTab {
		case phoneTabBot:
			return "Bot"
		case phoneTabActivity:
			return i18n.T("Activity", "动态")
		default:
			return i18n.T("Chats", "对话")
		}
	})

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Minimal top header.
		ui.Row().Label("phone.header").Style(
			s.Width(s.Fill), s.Height(44), s.NoShrink(true),
			s.Padding(4, 16), s.Gap(8), s.Align(s.Center),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(24), s.FontWeight(700), s.TextColor(s.Palette.Text), s.SingleLine(true))
			ui.Show(archiveOn, func() {
				exit := ui.ButtonBase().Label("phone.exitArchive").Style(
					s.Height(26), s.Padding(0, 10), s.Radius(13), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
				)
				exit.Children(func() {
					ui.Text(i18n.T("Archived ×", "归档 ×")).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				})
				exit.OnClick(func() {
					a.mobileUI.phoneArchive = false
					a.publishUI()
				})
			})
			castBtn := ui.ButtonBase().Label("phone.screenCast").Tooltip(i18n.T("Remote Control", "远程控制")).Style(
				s.Width(34), s.Height(34), s.Radius(17), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
				s.Hover(s.Background(s.Palette.SurfacePressed)),
			)
			castBtn.Children(func() {
				ui.Icon(jui.IconMonitor).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
			})
			castBtn.OnClick(func() {
				a.openScreenCast(a.mobilePrimaryHostID())
			})
		})

		a.mobileOfflineBanner()

		// Body by bottom tab.
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(tab.Get, func(cur phoneTab) {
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

		// Thumb-reachable search bar directly above bottom dock.
		ui.Show(searchOn, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(4, 10, 2, 10)).Children(func() {
				ui.Row().Style(
					s.Width(s.Fill), s.Height(38), s.Padding(0, 10), s.Gap(8), s.Radius(19),
					s.Align(s.Center), s.Background(s.Palette.Surface),
					s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				).Children(func() {
					ui.Icon(jui.IconSearch).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.TextInput(searchSig).Label("phone.searchField").Placeholder(i18n.T("Search conversations…", "搜索对话…")).
						Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(14)).
						OnChange(a.publishUI)
					clr := ui.ButtonBase().Label("phone.searchClose").Style(
						s.Width(24), s.Height(24), s.Radius(12), s.NoShrink(true),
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

		// Bottom thumb dock: segmented tab capsule + circular Search / New Chat / More.
		ui.Row().Label("phone.dock").Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(4, 10, 2, 10), s.Gap(8), s.Align(s.Center),
			s.Background(s.Palette.Background),
		).Children(func() {
			ui.Row().Style(
				s.Grow(1), s.MinWidth(0), s.Height(44), s.Padding(4), s.Radius(22), s.Gap(2),
				s.Align(s.Center), s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
			).Children(func() {
				seg := func(t phoneTab, label, text string, badge bool) {
					b := ui.ButtonBase().Label(label).Style(
						s.Grow(1), s.MinWidth(0), s.Height(36), s.Radius(18), s.Gap(4),
						s.Align(s.Center), s.Justify(s.Center),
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
						ui.Text(text).Style(s.FontSize(13), s.FontWeight(func() s.Weight {
							if tab.Get() == t {
								return s.Weight(600)
							}
							return s.Weight(400)
						}), s.TextColor(fg), s.SingleLine(true))
						if badge {
							ui.Show(sel(a, func() bool { return needCount.Get() > 0 }), func() {
								ui.Box().Style(s.Padding(1, 5), s.Radius(8), s.Background(s.Palette.Danger), s.NoShrink(true)).Children(func() {
									ui.Text(func() string { return fmt.Sprintf("%d", needCount.Get()) }).Style(s.FontSize(10), s.FontWeight(600), s.TextColor(s.Palette.Background))
								})
							})
						}
					})
					b.OnClick(func() {
						a.mobileUI.phoneTab = t
						a.publishUI()
					})
				}
				seg(phoneTabBot, "phone.tab.bot", "Bot", false)
				seg(phoneTabChat, "phone.tab.chat", i18n.T("Chats", "对话"), false)
				seg(phoneTabActivity, "phone.tab.activity", i18n.T("Activity", "动态"), true)
			})

			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
				searchBtn := ui.ButtonBase().Label("phone.searchToggle").Tooltip(i18n.T("Search", "搜索")).Style(
					s.Width(38), s.Height(38), s.Radius(19), s.NoShrink(true),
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

				more := ui.ButtonBase().Label("phone.more").Tooltip(i18n.T("More", "更多")).Style(
					s.Width(38), s.Height(38), s.Radius(19), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
				).PopoverMenuButton(func(m *ui.Menu) {
					m.Style(jui.MenuStyle())
					m.Item(i18n.T("Screen Cast", "投屏")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() {
						a.openScreenCast(a.mobilePrimaryHostID())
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
					archiveLabel := i18n.T("Show archived chats", "查看归档对话")
					if a.mobileUI.phoneArchive {
						archiveLabel = i18n.T("Show active chats", "查看活跃对话")
					}
					m.Item(archiveLabel).Icon(jui.MenuIcon(jui.IconArchive)).OnClick(func() {
						a.mobileUI.phoneArchive = !a.mobileUI.phoneArchive
						a.publishUI()
					})
					m.Separator()
					m.Item(i18n.T("Settings", "设置")).Icon(jui.MenuIcon(jui.IconGear)).OnClick(func() {
						a.phonePush(phoneRoute{kind: phoneRouteSettings})
						a.publishUI()
					})
					m.Item(i18n.T("Reconnect hosts", "重连主机")).Icon(jui.MenuIcon(jui.IconRefresh)).OnClick(a.mobileReconnectAll)
				}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Side: ui.SideTop, Align: s.End}})
				more.Children(func() {
					ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
				})
			})
		})
	})
}

func (a *App) mobilePhoneChatList() {
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.chatList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			q := strings.ToLower(strings.TrimSpace(a.mobileUI.phoneSearch))
			if a.mobileUI.phoneArchive {
				archived := mobileArchivedChats(a.chats)
				ui.Text(i18n.T("Archived", "已归档")).Style(s.Padding(12, 16, 4, 16), s.FontSize(12.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
				for _, ch := range archived {
					if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) {
						a.mobilePhoneChatRow(ch)
					}
				}
				return
			}
			groups := a.historyGroups()
			if len(groups) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Padding(48, 16), s.Gap(12), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("No chats yet", "暂无对话")).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
					a.mobilePillButton(i18n.T("New chat", "新建对话"), "phone.emptyNewChat", true, func() {
						a.mobileNewChat("")
					})
					if projects := a.workProjects(); len(projects) > 0 {
						ui.Row().Style(s.Wrap(true), s.Justify(s.Center), s.Gap(8)).Children(func() {
							for _, p := range projects {
								projID := p.ID
								a.mobilePillButton("+ "+p.Name, "phone.emptyProjectNewChat."+projID, false, func() {
									a.mobileNewChat(projID)
								})
							}
						})
					}
				})
				return
			}
			filterKey := a.mobileUI.phoneProjectFilter
			totalCount := 0
			hasFilter := false
			for _, g := range groups {
				totalCount += len(g.chats)
				k := g.projectID
				if k == "" {
					k = "general"
				}
				if filterKey != "" && k == filterKey {
					hasFilter = true
				}
			}
			if filterKey != "" && !hasFilter {
				filterKey = ""
			}
			projectMenu := func(m *ui.Menu) {
				m.Style(jui.MenuStyle())
				allItem := m.Item(fmt.Sprintf("%s  %d", i18n.T("All projects", "全部项目"), totalCount)).
					Icon(jui.MenuIcon(jui.IconProjects)).
					OnClick(func() { a.mobileSetPhoneProjectFilter("") })
				if filterKey == "" {
					allItem.Checked(true)
				}
				m.Separator()
				for _, gr := range groups {
					gk := gr.projectID
					if gk == "" {
						gk = "general"
					}
					item := m.Item(fmt.Sprintf("%s  %d", gr.name, len(gr.chats))).
						Icon(jui.MenuIcon(jui.IconFolder)).
						OnClick(func() { a.mobileSetPhoneProjectFilter(gk) })
					if filterKey == gk {
						item.Checked(true)
					}
				}
			}
			for _, g := range groups {
				projID := g.projectID
				key := projID
				if key == "" {
					key = "general"
				}
				if q == "" && filterKey != "" && key != filterKey {
					continue
				}
				var matched []*chatState
				for _, ch := range g.chats {
					if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) || strings.Contains(strings.ToLower(g.name), q) {
						matched = append(matched, ch)
					}
				}
				if len(matched) == 0 {
					continue
				}
				ui.Row().Style(s.Width(s.Fill), s.Padding(10, 16, 4, 16), s.Justify(s.Start), s.Align(s.Center)).Children(func() {
					switcher := ui.ButtonBase().Label("phone.projectSwitch."+key).Tooltip(i18n.T("Switch project", "切换项目")).Style(
						s.Padding(3, 6, 3, 0), s.Gap(5), s.Radius(6),
						s.Align(s.Baseline), s.Justify(s.Start),
						s.Hover(s.Background(s.Palette.SurfaceHover)),
					).PopoverMenuButton(projectMenu, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.Start}})
					switcher.Children(func() {
						ui.Text(g.name).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						ui.Text(fmt.Sprintf("%d", len(matched))).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						ui.Icon(jui.IconChevronDown).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					})
				})
				for _, ch := range matched {
					a.mobilePhoneChatRow(ch)
				}
			}
		})
	})
}

func (a *App) mobilePhoneChatRow(chat *chatState) {
	id := chat.meta.ID
	var dotColor s.Color
	showDot := false
	ring := false
	if chat.sending || a.remoteChatWorking(chat) {
		dotColor = s.Hex("#2563eb")
		showDot = true
	} else if group, clr, _ := a.workbenchActivityGroupFor(chat); group == activityNeedYou {
		dotColor = clr
		showDot = true
	} else if a.chatUnread(id) {
		dotColor = s.Palette.Text
		showDot = true
		ring = true
	}
	age := sidebarChatAge(chat, time.Now())
	preview := workbenchChatPreview(chat)
	if preview == "No messages yet" {
		preview = ""
	}
	row := ui.ButtonBase().Label("phone.chat."+id).Style(
		s.Width(s.Fill), s.Padding(11, 16),
		s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	row.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Align(s.Baseline)).Children(func() {
					ui.Text(mobileChatTitle(chat)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
					if age != "" {
						ui.Text(age).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					}
				})
				if showDot {
					if ring {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true), s.BorderWidth(1.2), s.BorderColor(dotColor))
					} else {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true), s.Background(dotColor))
					}
				}
			})
			if preview != "" {
				ui.Text(preview).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		})
	})
	row.OnClick(func() { a.mobileOpenChat(id) })
	mobileHairline(16)
}

func (a *App) mobilePhoneActivityList() {
	t := ui.Current().Theme()
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.activityList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			rows := a.workbenchActivityFeed(t)
			if len(rows) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Padding(48, 16), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("All quiet right now", "当前没有待处理动态")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			for _, r := range rows {
				item := r
				card := ui.ButtonBase().Label("phone.activity."+item.chatID).Style(
					s.Width(s.Fill), s.Padding(12, 16), s.Gap(10), s.Align(s.Center),
					s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
				)
				card.Children(func() {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(3.5), s.NoShrink(true), s.Background(item.dot))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Baseline)).Children(func() {
							ui.Text(item.title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
							ui.Text(item.age).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						})
						if item.preview != "" {
							ui.Text(item.preview).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						}
					})
				})
				card.OnClick(func() { a.mobileOpenChat(item.chatID) })
				mobileHairline(33)
			}
		})
	})
}

func (a *App) mobilePhoneBotList() {
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.botList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(0, 0, 8, 0)).Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			entries := a.sidebarBotEntries()
			if len(entries) == 0 {
				ui.Column().Style(s.Width(s.Fill), s.Padding(48, 16), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("No bots configured", "暂无 Bot")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
				})
				return
			}
			for _, e := range entries {
				entry := e
				row := ui.ButtonBase().Label("phone.bot."+entry.name).Style(
					s.Width(s.Fill), s.Padding(12, 16), s.Gap(10), s.Align(s.Center),
					s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
				)
				row.Children(func() {
					ui.Icon(jui.IconBot).Style(s.FontSize(18), s.TextColor(s.Palette.Text), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(entry.name).Style(s.FontSize(15.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
						ui.Text(entry.project.Name).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
				})
				row.OnClick(func() {
					a.openBot(entry.project.ID, entry.bot.Key())
					a.phonePush(phoneRoute{kind: phoneRouteBot, projectID: entry.project.ID})
					a.publishUI()
				})
				mobileHairline(44)
			}
		})
	})
}

func (a *App) mobilePhoneChatView() {
	title := sel(a, func() string { return mobileChatTitle(a.active()) })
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
			return proj + " · " + summary
		case proj != "":
			return proj
		default:
			return summary
		}
	})
	ui.Column().Label("phone.chatView").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "chat.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(title).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Show(sel(a, func() bool { return subtitle.Get() != "" }), func() {
					ui.Text(subtitle).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
			})
			termSummary := sel(a, a.chatTerminalToggleSummary)
			termBtn := ui.ButtonBase().Label("chat.terminal").Tooltip(i18n.T("Terminal", "终端")).Style(
				s.Position(s.Relative), s.Width(34), s.Height(34), s.Radius(8),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			termBtn.Children(func() {
				ui.Icon(jui.IconTerminal).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
				ui.Show(sel(a, func() bool { return termSummary.Get().count > 0 }), func() {
					ui.Box().Style(
						s.Position(s.Absolute), s.Top(6), s.Right(6),
						s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Success),
					)
				})
			})
			termBtn.OnClick(func() {
				a.mobileTerminalEnsureOpen()
				a.phonePush(phoneRoute{kind: phoneRouteTerminal, chatID: a.activeChatID})
				a.publishUI()
			})
			a.mobileIconButton(jui.IconMonitor, "chat.screenCast", i18n.T("Remote Control", "远程控制"), nil, func() {
				a.openScreenCast(a.mobilePrimaryHostID())
			})
			more := ui.ButtonBase().Label("chat.more").Style(
				s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
			).Menu(func(m *ui.Menu) {
				m.Item(i18n.T("Workbench (Changes / Files)", "工作区（变更 / 文件）")).Icon(jui.MenuIcon(jui.IconFolder)).OnClick(func() {
					a.mobileUI.phoneWBTab = wbTabGit
					a.inspector.tab = inspectorGit
					a.git.open = true
					a.loadGit()
					a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: a.activeChatID})
					a.publishUI()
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
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(a.chatColumnContent)
	})
}

func (a *App) mobilePhoneTerminalView() {
	ui.Column().Label("phone.terminal").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		a.mobileTerminalTabBar(true)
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
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "wb.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(i18n.T("Workbench", "工作区")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		mobileHairline(0)
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(tab.Get, func(cur workbenchTab) {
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
		mobileHairline(0)
		ui.Row().Style(
			s.Width(s.Fill), s.NoShrink(true),
			s.Padding(4, 10, 2, 10), s.Align(s.Center),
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
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "bot.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text("Bot").Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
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
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "page.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(body)
	})
}
