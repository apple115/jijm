package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const mobileIPadSidebarWidth float32 = 300

func (a *App) mobileIPadView() {
	c := ui.Current()
	sidebarOpen := sel(a, func() bool { return a.mobileUI.ipadSidebarOpen })
	showTools := sel(a, func() bool {
		return a.mobileUI.ipadShowTools && a.mobileUI.activeMod == mobileModChat && c.Size().Get().Width >= 1000
	})

	ui.Row().Label("ipad shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip)).Children(func() {
		ui.Show(sidebarOpen, func() {
			a.mobileIPadSidebar()
		})
		ui.Column().Label("ipad main stage").Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			a.mobileOfflineBanner()
			a.mobileIPadStageHeader()
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
					a.mobileIPadStageBody()
				})
				ui.Show(showTools, func() {
					ui.Box().Style(
						s.Width(340), s.NoShrink(true), s.Height(s.Fill),
						s.BorderWidth(0, 0, 0, 0.5), s.BorderColor(s.Palette.Border),
						s.Background(s.Palette.Background),
					).Children(a.chatTools)
				})
			})
		})
	})
}

func (a *App) mobileIPadStageHeader() {
	activeMod := sel(a, func() mobileModule { return a.mobileUI.activeMod })
	sidebarOpen := sel(a, func() bool { return a.mobileUI.ipadSidebarOpen })
	showTools := sel(a, func() bool { return a.mobileUI.ipadShowTools })
	title := sel(a, func() string {
		switch a.mobileUI.activeMod {
		case mobileModBot:
			return "Bot"
		case mobileModGit:
			return i18n.T("Changes", "变更")
		case mobileModFiles:
			return i18n.T("Files", "文件")
		case mobileModTerminal:
			return i18n.T("Terminal", "终端")
		case mobileModCron:
			return i18n.T("Schedules", "定时任务")
		case mobileModScreenCast:
			return i18n.T("Screen Cast", "投屏")
		case mobileModSketch:
			return i18n.T("Sketch", "画板")
		case mobileModSettings:
			return i18n.T("Settings", "设置")
		default:
			if chat := a.active(); chat != nil {
				return mobileChatTitle(chat)
			}
			return "jijm"
		}
	})
	ui.Row().Label("ipad stage header").Style(
		s.Width(s.Fill), s.Height(46), s.NoShrink(true),
		s.Padding(0, 12), s.Gap(8), s.Align(s.Center),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		a.mobileIconButton(jui.IconPanelLeft, "pad.toggleSidebar", i18n.T("Sidebar", "侧栏"), sidebarOpen.Get, func() {
			a.mobileUI.ipadSidebarOpen = !a.mobileUI.ipadSidebarOpen
			a.publishUI()
		})
		ui.Text(title).Style(s.Grow(1), s.MinWidth(0), s.FontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
		ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModChat }), func() {
			a.mobileIconButton(jui.IconSearch, "pad.searchChat", i18n.T("Search", "查找"), nil, a.openChatSearch)
			a.mobileIconButton(jui.IconMonitor, "pad.cast", i18n.T("Screen Cast", "投屏"), nil, func() {
				a.openScreenCast(a.mobilePrimaryHostID())
			})
			a.mobileIconButton(jui.IconPencil, "pad.sketch", i18n.T("Sketch", "画板"), nil, func() {
				a.mobileUI.sketchOpen = true
				a.publishUI()
			})
			a.mobileIconButton(jui.IconPanelRight, "pad.toggleTools", i18n.T("Inspector", "工具栏"), showTools.Get, func() {
				a.mobileUI.ipadShowTools = !a.mobileUI.ipadShowTools
				if a.mobileUI.ipadShowTools {
					a.git.open = true
					if a.inspector.tab == inspectorFiles {
						a.loadFiles()
					} else {
						a.inspector.tab = inspectorGit
						a.loadGit()
					}
				}
				a.publishUI()
			})
		})
		ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModTerminal }), func() {
			a.mobileIconButton(jui.IconPlus, "pad.newTerminal", i18n.T("New terminal", "新建终端"), nil, a.newChatTerminal)
			a.mobileIconButton(jui.IconRefresh, "pad.refreshTerminal", i18n.T("Refresh", "刷新"), nil, func() {
				if chat := a.active(); chat != nil {
					a.refreshChatTerminals(chat, true)
				}
			})
		})
	})
}

func (a *App) mobileIPadSidebar() {
	connected := sel(a, a.mobileConnectedHostCount)
	paired := sel(a, a.mobileHasPairedHosts)
	activeMod := sel(a, func() mobileModule { return a.mobileUI.activeMod })
	showArchive := sel(a, func() bool { return a.mobileUI.ipadShowArchive })
	filterSig := a.bindString(&a.mobileUI.ipadFilter)

	ui.Column().Label("ipad sidebar").Style(
		s.Width(mobileIPadSidebarWidth), s.NoShrink(true), s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0.5, 0, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		// Host pill + new chat.
		ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12, 6, 12), s.Gap(8), s.Align(s.Center)).Children(func() {
			pill := ui.ButtonBase().Label("pad.hostPill").Style(
				s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, 10), s.Radius(8), s.Gap(7), s.Align(s.Center),
				s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			)
			pill.Children(func() {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.NoShrink(true), s.Background(func() s.Color {
					if connected.Get() > 0 {
						return s.Hex("#16a34a")
					}
					if paired.Get() {
						return s.Palette.Danger
					}
					return s.Palette.TextMuted
				}))
				ui.Text(func() string {
					if connected.Get() > 0 {
						return fmt.Sprintf(i18n.T("%d Mac online", "%d 台 Mac 在线"), connected.Get())
					}
					if paired.Get() {
						return i18n.T("Offline", "未连接")
					}
					return i18n.T("Pair a Mac", "配对 Mac")
				}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
			})
			pill.OnClick(func() { a.mobileOpenModule(mobileModSettings) })
			a.mobileIconButton(jui.IconPlus, "pad.newChat", i18n.T("New chat", "新建对话"), nil, func() {
				a.mobileNewChat("")
			})
		})

		// Filter box.
		ui.Row().Style(s.Width(s.Fill), s.Padding(2, 12, 8, 12)).Children(func() {
			ui.TextInput(filterSig).Label("pad.filter").Placeholder(i18n.T("Filter chats…", "搜索对话…")).
				Style(s.Width(s.Fill), s.Height(32), s.Padding(0, 10), s.Radius(8),
					s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
					s.FontSize(13)).
				OnChange(a.publishUI)
		})

		// Module strip.
		mods := []struct {
			mod   mobileModule
			label string
			text  string
			icon  *ui.SVG
		}{
			{mobileModChat, "pad.mod.chat", i18n.T("Chat", "对话"), jui.IconChat},
			{mobileModBot, "pad.mod.bot", "Bot", jui.IconBot},
			{mobileModGit, "pad.mod.git", i18n.T("Git", "变更"), jui.IconGit},
			{mobileModFiles, "pad.mod.files", i18n.T("Files", "文件"), jui.IconFolder},
			{mobileModTerminal, "pad.mod.terminal", i18n.T("Term", "终端"), jui.IconTerminal},
			{mobileModCron, "pad.mod.cron", i18n.T("Cron", "定时"), jui.IconClock},
			{mobileModScreenCast, "pad.mod.screencast", i18n.T("Cast", "投屏"), jui.IconMonitor},
			{mobileModSketch, "pad.mod.sketch", i18n.T("Sketch", "画板"), jui.IconPencil},
			{mobileModSettings, "pad.mod.settings", i18n.T("Set", "设置"), jui.IconGear},
		}
		ui.Row().Label("pad.moduleBar").Style(
			s.Width(s.Fill), s.Padding(0, 10, 8, 10), s.Gap(4), s.Wrap(true),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			for _, m := range mods {
				entry := m
				b := ui.ButtonBase().Label(entry.label).Style(
					s.Height(28), s.Padding(0, 8), s.Radius(7), s.Gap(4), s.Align(s.Center),
					s.Background(func() s.Color {
						if activeMod.Get() == entry.mod {
							return s.Palette.Text
						}
						return s.Palette.Background
					}),
					s.BorderWidth(0.5),
					s.BorderColor(func() s.Color {
						if activeMod.Get() == entry.mod {
							return s.Transparent
						}
						return s.Palette.Border
					}),
				)
				fg := func() s.Color {
					if activeMod.Get() == entry.mod {
						return s.Palette.Background
					}
					return s.Palette.Text
				}
				b.Children(func() {
					ui.Icon(entry.icon).Style(s.FontSize(12), s.TextColor(fg), s.NoShrink(true))
					ui.Text(entry.text).Style(s.FontSize(11.5), s.FontWeight(500), s.TextColor(fg), s.SingleLine(true))
				})
				b.OnClick(func() { a.mobileOpenModule(entry.mod) })
			}
		})

		// Grouped chats and bots list.
		rev := a.mobileUIRev()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(6, 8)).Children(func() {
			ui.Dynamic(func() {
				rev.Get()
				q := strings.ToLower(strings.TrimSpace(a.mobileUI.ipadFilter))
				if showArchive.Get() {
					archived := mobileArchivedChats(a.chats)
					if len(archived) == 0 {
						ui.Text(i18n.T("No archived chats", "暂无归档对话")).Style(s.Padding(12, 8), s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
						return
					}
					for _, ch := range archived {
						chat := ch
						if q != "" && !strings.Contains(strings.ToLower(mobileChatTitle(chat)), q) {
							continue
						}
						a.mobileSidebarChatItem(chat)
					}
					return
				}
				groups := a.historyGroups()
				if len(groups) == 0 {
					ui.Text(i18n.T("No conversations yet", "暂无对话")).Style(s.Padding(12, 8), s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
					return
				}
				for _, g := range groups {
					var matchedChats []*chatState
					for _, ch := range g.chats {
						if q == "" || strings.Contains(strings.ToLower(mobileChatTitle(ch)), q) || strings.Contains(strings.ToLower(g.name), q) {
							matchedChats = append(matchedChats, ch)
						}
					}
					var matchedBots []sidebarBotEntry
					for _, b := range g.bots {
						if q == "" || strings.Contains(strings.ToLower(b.name), q) || strings.Contains(strings.ToLower(g.name), q) {
							matchedBots = append(matchedBots, b)
						}
					}
					if len(matchedChats) == 0 && len(matchedBots) == 0 {
						continue
					}
					projID := g.projectID
					ui.Row().Style(s.Width(s.Fill), s.Padding(8, 6, 4, 6), s.Align(s.Center), s.Gap(4)).Children(func() {
						ui.Text(g.name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						plus := ui.ButtonBase().Label("pad.projectNewChat").Style(s.Width(22), s.Height(22), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
						plus.Children(func() { ui.Icon(jui.IconPlus).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)) })
						plus.OnClick(func() { a.mobileNewChat(projID) })
					})
					for _, b := range matchedBots {
						entry := b
						row := ui.ButtonBase().Label("pad.bot."+entry.name).Style(
							s.Width(s.Fill), s.Height(34), s.Padding(0, 8), s.Radius(8), s.Gap(7), s.Align(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						row.Children(func() {
							ui.Icon(jui.IconBot).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(entry.name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true))
						})
						row.OnClick(func() {
							a.openBot(entry.project.ID, entry.bot.Key())
							a.mobileUI.activeMod = mobileModBot
							a.publishUI()
						})
					}
					for _, ch := range matchedChats {
						a.mobileSidebarChatItem(ch)
					}
				}
			})
		})

		// Archived toggle footer.
		ui.Row().Style(s.Width(s.Fill), s.Padding(8, 12), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			toggle := ui.ButtonBase().Label("pad.toggleArchive").Style(
				s.Width(s.Fill), s.Height(30), s.Padding(0, 8), s.Radius(7), s.Gap(6), s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			toggle.Children(func() {
				ui.Icon(jui.IconArchive).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if showArchive.Get() {
						return i18n.T("Active chats", "返回对话")
					}
					return i18n.T("Archived chats", "已归档对话")
				}).Style(s.FontSize(12.5), s.TextColor(s.Palette.TextMuted))
			})
			toggle.OnClick(func() {
				a.mobileUI.ipadShowArchive = !a.mobileUI.ipadShowArchive
				a.publishUI()
			})
		})
	})
}

func (a *App) mobileSidebarChatItem(chat *chatState) {
	if chat == nil {
		return
	}
	id := chat.meta.ID
	selected := a.activeChatID == id && a.mobileUI.activeMod == mobileModChat
	row := ui.ButtonBase().Label("pad.chat."+id).Style(
		s.Width(s.Fill), s.MinHeight(36), s.Padding(6, 8), s.Radius(8), s.Gap(7), s.Align(s.Center),
		s.Background(func() s.Color {
			if selected {
				return s.Palette.Background
			}
			return s.Transparent
		}),
		s.When(selected, s.Of(s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Menu(func(m *ui.Menu) {
		m.Item(i18n.T("Rename", "重命名")).OnClick(func() {
			a.openRename("chat", id, chat.meta.Title)
		})
		m.Item(i18n.T("Archive", "归档")).OnClick(func() {
			a.archiveChatFromSidebar(chat)
		})
		m.Separator()
		m.Item(i18n.T("Delete", "删除")).Danger().OnClick(func() {
			a.requestDeleteChat(id)
		})
	})
	row.Children(func() {
		dotColor := s.Transparent
		if chat.sending || a.remoteChatWorking(chat) {
			dotColor = s.Hex("#2563eb")
		} else if group, clr, _ := a.workbenchActivityGroupFor(chat); group == activityNeedYou {
			dotColor = clr
		}
		ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Background(dotColor))
		ui.Text(mobileChatTitle(chat)).Style(s.Grow(1), s.MinWidth(0), s.FontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true))
	})
	row.OnClick(func() {
		a.mobileOpenChat(id)
	})
}

func (a *App) mobileIPadStageBody() {
	activeMod := sel(a, func() mobileModule { return a.mobileUI.activeMod })
	ui.DynamicOn(activeMod.Get, func(mod mobileModule) {
		switch mod {
		case mobileModBot:
			a.mobileBotBody(&a.mobileUI.ipadBotTab)
		case mobileModGit:
			a.workbenchGitPage()
		case mobileModFiles:
			a.inspector.tab = inspectorFiles
			a.chatTools()
		case mobileModTerminal:
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
				ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(a.chatTerminalDockBody)
				a.mobileTerminalAccessoryBar()
			})
		case mobileModCron:
			a.workbenchSchedulesPage()
		case mobileModScreenCast:
			a.mobileScreenCastBody()
		case mobileModSketch:
			a.mobileSketchBody()
		case mobileModSettings:
			a.mobileSettingsBody()
		default:
			showOnboarding := sel(a, func() bool {
				return !a.mobileHasPairedHosts() && len(a.chats) <= 1
			})
			ui.Show(showOnboarding, a.mobileOnboardingView, a.chatColumnContent)
		}
	})
}

func (a *App) mobileBotBody(tabPtr *int) {
	tab := sel(a, func() int { return *tabPtr })
	rev := a.mobileUIRev()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.Dynamic(func() {
			rev.Get()
			botChat := a.activeBotChat()
			if botChat == nil {
				entries := a.sidebarBotEntries()
				if len(entries) == 0 {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(24), s.Gap(8)).Children(func() {
						ui.Icon(jui.IconBot).Style(s.FontSize(28), s.TextColor(s.Palette.TextMuted))
						ui.Text(i18n.T("No bots available yet", "暂无可用 Bot")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
					})
					return
				}
				ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
					for _, e := range entries {
						entry := e
						row := ui.ButtonBase().Label("bot.pick."+entry.name).Style(
							s.Width(s.Fill), s.Padding(12, 14), s.Radius(10), s.Gap(10), s.Align(s.Center),
							s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						)
						row.Children(func() {
							ui.Icon(jui.IconBot).Style(s.FontSize(18), s.TextColor(s.Palette.Text), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text(entry.name).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
								ui.Text(entry.project.Name).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
							})
							ui.Icon(jui.IconChevronRight).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
						})
						row.OnClick(func() {
							a.openBot(entry.project.ID, entry.bot.Key())
							a.publishUI()
						})
					}
				})
				return
			}

			// Sub-tab bar.
			tabs := []string{
				i18n.T("Chat", "对话"),
				i18n.T("Board", "看板"),
				i18n.T("Goals", "目标"),
				i18n.T("Memory", "记忆"),
			}
			ui.Row().Style(
				s.Width(s.Fill), s.Height(40), s.NoShrink(true),
				s.Padding(4, 12), s.Gap(6), s.Align(s.Center),
				s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
			).Children(func() {
				for idx, title := range tabs {
					i := idx
					b := ui.ButtonBase().Label(fmt.Sprintf("bot.tab.%d", i)).Style(
						s.Height(28), s.Padding(0, 12), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
						s.Background(func() s.Color {
							if tab.Get() == i {
								return s.Palette.Text
							}
							return s.Palette.Surface
						}),
					)
					fg := func() s.Color {
						if tab.Get() == i {
							return s.Palette.Background
						}
						return s.Palette.Text
					}
					b.Children(func() {
						ui.Text(title).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(fg))
					})
					b.OnClick(func() {
						*tabPtr = i
						if i == 2 {
							a.openBotGoals(botChat.meta.ProjectID, botChat.meta.BotID)
						} else if i == 3 {
							a.openBotMemory(botChat.meta.ProjectID, botChat.meta.BotID)
						}
						a.publishUI()
					})
				}
			})

			switch tab.Get() {
			case 1:
				a.workbenchBotBoard(botChat)
			case 2:
				ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Gap(12), s.Padding(24)).Children(func() {
					ui.Text(i18n.T("Manage goals for this bot", "管理此 Bot 的目标")).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
					a.mobilePillButton(i18n.T("Open Goals", "打开目标"), "bot.openGoals", true, func() {
						a.openBotGoals(botChat.meta.ProjectID, botChat.meta.BotID)
					})
				})
			case 3:
				a.botMemorySubview()
			default:
				a.botChatPage(botChat)
			}
		})
	})
}
