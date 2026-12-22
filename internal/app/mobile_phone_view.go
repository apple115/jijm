package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

func (a *App) mobilePhoneView() {
	route := sel(a, a.phoneTopRoute)
	ui.Column().Label("phone shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.DynamicOn(func() phoneRouteKind { return route.Get().kind }, func(kind phoneRouteKind) {
			switch kind {
			case phoneRouteChat:
				a.mobilePhoneChatView()
			case phoneRouteWorkbench:
				a.mobilePhoneWorkbenchView()
			case phoneRouteBot:
				a.mobilePhoneBotView()
			case phoneRouteCron:
				a.mobilePhoneSimplePage(i18n.T("Schedules", "定时任务"), a.workbenchSchedulesPage)
			case phoneRouteSettings:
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
	searchSig := a.bindString(&a.mobileUI.phoneSearch)
	needCount := sel(a, a.workbenchActivityNeedCount)

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		// Top header.
		ui.Row().Label("phone.header").Style(
			s.Width(s.Fill), s.Height(48), s.NoShrink(true),
			s.Padding(0, 12), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			ui.Text("jijm").Style(s.Grow(1), s.MinWidth(0), s.FontSize(18), s.FontWeight(700), s.TextColor(s.Palette.Text))
			a.mobileIconButton(jui.IconSearch, "phone.searchToggle", i18n.T("Search", "搜索"), searchOn.Get, func() {
				a.mobileUI.phoneSearchOn = !a.mobileUI.phoneSearchOn
				if !a.mobileUI.phoneSearchOn {
					a.mobileUI.phoneSearch = ""
				}
				a.publishUI()
			})
			a.mobileIconButton(jui.IconPlus, "phone.newChat", i18n.T("New chat", "新建对话"), nil, func() {
				a.mobileNewChat("")
			})
			a.mobileIconButton(jui.IconMonitor, "phone.screencast", i18n.T("Screen Cast", "投屏"), nil, func() {
				a.openScreenCast(a.mobilePrimaryHostID())
			})
			a.mobileIconButton(jui.IconGear, "phone.settings", i18n.T("Settings", "设置"), nil, func() {
				a.phonePush(phoneRoute{kind: phoneRouteSettings})
				a.publishUI()
			})
			more := ui.ButtonBase().Label("phone.more").Style(
				s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Menu(func(m *ui.Menu) {
				m.Item(i18n.T("Schedules", "定时任务")).OnClick(func() {
					a.ensureSchedulesPage()
					a.phonePush(phoneRoute{kind: phoneRouteCron})
					a.publishUI()
				})
				m.Item(i18n.T("Sketch pad", "画板")).OnClick(func() {
					a.mobileUI.sketchOpen = true
					a.publishUI()
				})
				m.Item(func() string {
					if a.mobileUI.phoneArchive {
						return i18n.T("Show active chats", "查看活跃对话")
					}
					return i18n.T("Show archived chats", "查看归档对话")
				}()).OnClick(func() {
					a.mobileUI.phoneArchive = !a.mobileUI.phoneArchive
					a.publishUI()
				})
				m.Separator()
				m.Item(i18n.T("Reconnect hosts", "重连主机")).OnClick(a.mobileReconnectAll)
			})
			more.Children(func() {
				ui.Icon(jui.IconMore).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
			})
		})

		a.mobileOfflineBanner()

		ui.Show(searchOn, func() {
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.Background(s.Palette.Surface), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border)).Children(func() {
				ui.TextInput(searchSig).Label("phone.searchField").Placeholder(i18n.T("Search conversations…", "搜索对话…")).
					Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 12), s.Radius(9),
						s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						s.FontSize(14)).
					OnChange(a.publishUI)
			})
		})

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

		// Bottom dock.
		ui.Row().Label("phone.dock").Style(
			s.Width(s.Fill), s.Height(54), s.NoShrink(true),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border),
			s.Align(s.Center), s.Justify(s.SpaceAround),
		).Children(func() {
			dockItem := func(t phoneTab, label, text string, icon *ui.SVG, badge bool) {
				b := ui.ButtonBase().Label(label).Style(
					s.Grow(1), s.Height(48), s.Gap(2), s.Direction(s.Vertical), s.Align(s.Center), s.Justify(s.Center),
				)
				fg := func() s.Color {
					if tab.Get() == t {
						return s.Palette.Text
					}
					return s.Palette.TextMuted
				}
				b.Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Icon(icon).Style(s.FontSize(18), s.TextColor(fg))
						if badge {
							ui.Show(sel(a, func() bool { return needCount.Get() > 0 }), func() {
								ui.Box().Style(s.Padding(1, 5), s.Radius(8), s.Background(s.Palette.Danger)).Children(func() {
									ui.Text(func() string { return fmt.Sprintf("%d", needCount.Get()) }).Style(s.FontSize(10), s.FontWeight(600), s.TextColor(s.Palette.Background))
								})
							})
						}
					})
					ui.Text(text).Style(s.FontSize(11), s.FontWeight(func() s.Weight {
						if tab.Get() == t {
							return s.Weight(600)
						}
						return s.Weight(400)
					}), s.TextColor(fg))
				})
				b.OnClick(func() {
					a.mobileUI.phoneTab = t
					a.publishUI()
				})
			}
			dockItem(phoneTabBot, "phone.tab.bot", "Bot", jui.IconBot, false)
			dockItem(phoneTabChat, "phone.tab.chat", i18n.T("Chats", "对话"), jui.IconChat, false)
			dockItem(phoneTabActivity, "phone.tab.activity", i18n.T("Activity", "动态"), jui.IconActivity, true)
		})
	})
}

func (a *App) mobilePhoneChatList() {
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.chatList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 12)).Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			q := strings.ToLower(strings.TrimSpace(a.mobileUI.phoneSearch))
			if a.mobileUI.phoneArchive {
				archived := mobileArchivedChats(a.chats)
				ui.Text(i18n.T("Archived", "已归档")).Style(s.Padding(4, 4, 8, 4), s.FontSize(12), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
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
				})
				return
			}
			for _, g := range groups {
				var matched []*chatState
				for _, ch := range g.chats {
					if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) || strings.Contains(strings.ToLower(g.name), q) {
						matched = append(matched, ch)
					}
				}
				if len(matched) == 0 {
					continue
				}
				ui.Text(g.name).Style(s.Padding(10, 4, 6, 4), s.FontSize(12), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
				for _, ch := range matched {
					a.mobilePhoneChatRow(ch)
				}
			}
		})
	})
}

func (a *App) mobilePhoneChatRow(chat *chatState) {
	id := chat.meta.ID
	row := ui.ButtonBase().Label("phone.chat."+id).Style(
		s.Width(s.Fill), s.Padding(12, 14), s.Margin(0, 0, 6, 0), s.Radius(11), s.Gap(10), s.Align(s.Center),
		s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
	)
	row.Children(func() {
		dotColor := s.Transparent
		if chat.sending || a.remoteChatWorking(chat) {
			dotColor = s.Hex("#2563eb")
		} else if group, clr, _ := a.workbenchActivityGroupFor(chat); group == activityNeedYou {
			dotColor = clr
		}
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(dotColor))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(mobileChatTitle(chat)).Style(s.FontSize(15), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
		})
		ui.Icon(jui.IconChevronRight).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
	})
	row.OnClick(func() { a.mobileOpenChat(id) })
}

func (a *App) mobilePhoneActivityList() {
	t := ui.Current().Theme()
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.activityList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 12)).Children(func() {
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
					s.Width(s.Fill), s.Padding(12, 14), s.Margin(0, 0, 6, 0), s.Radius(11), s.Gap(10), s.Align(s.Center),
					s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				)
				card.Children(func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(item.dot))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
							ui.Text(item.title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
							ui.Text(item.age).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						})
						if item.preview != "" {
							ui.Text(item.preview).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						}
					})
				})
				card.OnClick(func() { a.mobileOpenChat(item.chatID) })
			}
		})
	})
}

func (a *App) mobilePhoneBotList() {
	rev := a.mobileUIRev()
	ui.ScrollView().Label("phone.botList").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(8, 12)).Children(func() {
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
					s.Width(s.Fill), s.Padding(12, 14), s.Margin(0, 0, 6, 0), s.Radius(11), s.Gap(10), s.Align(s.Center),
					s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
				)
				row.Children(func() {
					ui.Icon(jui.IconBot).Style(s.FontSize(18), s.TextColor(s.Palette.Text), s.NoShrink(true))
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(entry.name).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
						ui.Text(entry.project.Name).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					})
					ui.Icon(jui.IconChevronRight).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				})
				row.OnClick(func() {
					a.openBot(entry.project.ID, entry.bot.Key())
					a.phonePush(phoneRoute{kind: phoneRouteBot, projectID: entry.project.ID})
					a.publishUI()
				})
			}
		})
	})
}

func (a *App) mobilePhoneChatView() {
	title := sel(a, func() string { return mobileChatTitle(a.active()) })
	ui.Column().Label("phone.chatView").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "chat.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
			a.mobileIconButton(jui.IconTerminal, "chat.workbench", i18n.T("Workbench", "工作台"), nil, func() {
				a.mobileUI.phoneWBTab = wbTabTerminal
				a.mobileTerminalEnsureOpen()
				a.phonePush(phoneRoute{kind: phoneRouteWorkbench, chatID: a.activeChatID})
				a.publishUI()
			})
			more := ui.ButtonBase().Label("chat.more").Style(
				s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center),
			).Menu(func(m *ui.Menu) {
				m.Item(i18n.T("Screen Cast", "投屏")).OnClick(func() { a.openScreenCast(a.mobilePrimaryHostID()) })
				m.Item(i18n.T("Sketch", "画板")).OnClick(func() { a.mobileUI.sketchOpen = true; a.publishUI() })
				m.Item(i18n.T("Search in chat", "查找")).OnClick(a.openChatSearch)
				if chat := a.active(); chat != nil {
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

func (a *App) mobilePhoneWorkbenchView() {
	tab := sel(a, func() workbenchTab { return a.mobileUI.phoneWBTab })
	ui.Column().Label("phone.workbench").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, 8), s.Gap(4), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconChevronLeft, "wb.back", i18n.T("Back", "返回"), nil, a.phonePop)
			ui.Text(i18n.T("Workbench", "工作台")).Style(s.Grow(1), s.MinWidth(0), s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
			ui.Show(sel(a, func() bool { return tab.Get() == wbTabTerminal }), func() {
				a.mobileIconButton(jui.IconPlus, "wb.newTerm", i18n.T("New terminal", "新建终端"), nil, a.newChatTerminal)
			})
		})
		ui.Row().Style(
			s.Width(s.Fill), s.Height(40), s.NoShrink(true),
			s.Padding(4, 10), s.Gap(6), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			items := []struct {
				t    workbenchTab
				text string
			}{
				{wbTabTerminal, i18n.T("Terminal", "终端")},
				{wbTabGit, i18n.T("Changes", "变更")},
				{wbTabFiles, i18n.T("Files", "文件")},
				{wbTabCron, i18n.T("Cron", "定时")},
			}
			for _, it := range items {
				entry := it
				b := ui.ButtonBase().Label(fmt.Sprintf("wb.tab.%d", entry.t)).Style(
					s.Grow(1), s.Height(30), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
					s.Background(func() s.Color {
						if tab.Get() == entry.t {
							return s.Palette.Text
						}
						return s.Palette.Background
					}),
				)
				fg := func() s.Color {
					if tab.Get() == entry.t {
						return s.Palette.Background
					}
					return s.Palette.Text
				}
				b.Children(func() {
					ui.Text(entry.text).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(fg))
				})
				b.OnClick(func() {
					a.mobileUI.phoneWBTab = entry.t
					switch entry.t {
					case wbTabTerminal:
						a.mobileTerminalEnsureOpen()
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
			}
		})
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
			ui.DynamicOn(tab.Get, func(cur workbenchTab) {
				switch cur {
				case wbTabGit:
					a.chatGitPanel()
				case wbTabFiles:
					a.inspector.tab = inspectorFiles
					a.chatTools()
				case wbTabCron:
					a.workbenchSchedulesPage()
				default:
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(a.chatTerminalDockBody)
						a.mobileTerminalAccessoryBar()
					})
				}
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
