package app

import (
	"fmt"
	"strconv"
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

	ui.Row().Label("ipad shell").Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip), jui.RecedeMotion(a.overlayRecede)).Children(func() {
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
						jui.DrawerMotion(),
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
	// Hidden while the link sheet is open, so the page reaches the top.
	ui.Show(sel(a, func() bool { return !a.mobileUI.linkOpen }), func() {
		ui.Row().Label("ipad stage header").Style(
			s.Width(s.Fill), s.Height(46), s.NoShrink(true),
			s.Padding(0, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border),
		).Children(func() {
			a.mobileIconButton(jui.IconPanelLeft, "pad.toggleSidebar", i18n.T("Sidebar", "侧栏"), sidebarOpen.Get, func() {
				a.mobileUI.ipadSidebarOpen = !a.mobileUI.ipadSidebarOpen
				a.publishUI()
			})
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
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
	})
}

func (a *App) mobileIPadSidebar() {
	connected := sel(a, a.mobileConnectedHostCount)
	paired := sel(a, a.mobileHasPairedHosts)
	activeMod := sel(a, func() mobileModule { return a.mobileUI.activeMod })
	showArchive := sel(a, func() bool { return a.mobileUI.ipadShowArchive })
	filterSig := a.bindString(&a.mobileUI.ipadFilter)

	ui.Column().Label("ipad sidebar").Style(
		jui.DrawerMotion(),
		s.Width(mobileIPadSidebarWidth), s.NoShrink(true), s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0.5, 0, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {
		// Host pill + new chat.
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			pill := ui.ButtonBase().Label("pad.hostPill").Style(
				s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
			)
			pill.Children(func() {
				ui.Text(func() string {
					if connected.Get() > 0 {
						return fmt.Sprintf(i18n.T("%d Mac online", "%d 台 Mac 在线"), connected.Get())
					}
					if paired.Get() {
						return i18n.T("Offline", "未连接")
					}
					return i18n.T("Pair a Mac", "配对 Mac")
				}).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Background(func() s.Color {
					if connected.Get() > 0 {
						return s.Hex("#16a34a")
					}
					if paired.Get() {
						return s.Palette.Danger
					}
					return s.Palette.TextMuted
				}))
			})
			pill.OnClick(func() { a.mobileOpenModule(mobileModSettings) })
			a.mobileNewChatButton("pad.newChat")
		})

		// Filter box.
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.SpaceTight, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
			ui.TextInput(filterSig).Label("pad.filter").Placeholder(i18n.T("Filter chats…", "搜索对话…")).
				Style(s.Width(s.Fill), s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
					s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
					mobileFontSize(13)).
				OnChange(a.publishUI)
		})

		// Module bar: 4 primary tabs + More menu.
		primaryMods := []mobileChoice{
			{"chat", i18n.T("Chat", "对话")},
			{"bot", "Bot"},
			{"git", i18n.T("Git", "变更")},
			{"terminal", i18n.T("Term", "终端")},
		}
		modFromKey := func(k string) mobileModule {
			switch k {
			case "bot":
				return mobileModBot
			case "git":
				return mobileModGit
			case "terminal":
				return mobileModTerminal
			default:
				return mobileModChat
			}
		}
		keyFromMod := func(mod mobileModule) string {
			switch mod {
			case mobileModBot:
				return "bot"
			case mobileModGit:
				return "git"
			case mobileModTerminal:
				return "terminal"
			case mobileModChat:
				return "chat"
			default:
				return ""
			}
		}
		moreActive := func() bool {
			return keyFromMod(activeMod.Get()) == ""
		}
		ui.Row().Label("pad.moduleBar").Style(
			s.Width(s.Fill), s.Padding(0, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center),
		).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				mobileSegmentedTrack("pad.mod", primaryMods, func() string {
					return keyFromMod(activeMod.Get())
				}, func(k string) {
					a.mobileOpenModule(modFromKey(k))
				})
			})
			more := ui.ButtonBase().Label("pad.mod.more").Tooltip(i18n.T("More modules", "更多功能")).Style(
				s.Width(36), s.Height(36), s.Radius(jui.RadiusMD), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(func() s.Color {
					if moreActive() {
						return s.Palette.Text
					}
					return jui.ControlSurface(ui.Current().Theme())
				}),
			).PopoverMenuButton(func(m *ui.Menu) {
				m.Style(jui.MenuStyleForPlacement(ui.Placement{Align: s.End}))
				m.Item(i18n.T("Files", "文件")).Icon(jui.MenuIcon(jui.IconFolder)).OnClick(func() { a.mobileOpenModule(mobileModFiles) })
				m.Item(i18n.T("Schedules", "定时任务")).Icon(jui.MenuIcon(jui.IconClock)).OnClick(func() { a.mobileOpenModule(mobileModCron) })
				m.Item(i18n.T("Screen Cast", "投屏")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() { a.mobileOpenModule(mobileModScreenCast) })
				m.Item(i18n.T("Sketch", "画板")).Icon(jui.MenuIcon(jui.IconPencil)).OnClick(func() { a.mobileOpenModule(mobileModSketch) })
				m.Separator()
				m.Item(i18n.T("Settings", "设置")).Icon(jui.MenuIcon(jui.IconGear)).OnClick(func() { a.mobileOpenModule(mobileModSettings) })
			}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
			more.Children(func() {
				ui.Icon(jui.IconMore).Style(s.FontSize(15), s.TextColor(func() s.Color {
					if moreActive() {
						return s.Palette.Background
					}
					return s.Palette.Text
				}))
			})
		})
		mobileHairline(0)

		// Grouped chats and bots list.
		rev := a.mobileUIRev()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8)).Children(func() {
			ui.Dynamic(func() {
				rev.Get()
				q := strings.ToLower(strings.TrimSpace(a.mobileUI.ipadFilter))
				if showArchive.Get() {
					archived := mobileArchivedChats(a.chats)
					if len(archived) == 0 {
						ui.Text(i18n.T("No archived chats", "暂无归档对话")).Style(s.Padding(jui.Space12, jui.Space8), mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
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
					ui.Text(i18n.T("No conversations yet", "暂无对话")).Style(s.Padding(jui.Space12, jui.Space8), mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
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
					ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8), s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
						ui.Text(g.name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						plus := ui.ButtonBase().Label("pad.projectNewChat").Tooltip(i18n.T("New chat", "新建对话")).Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
						plus.Children(func() { ui.Icon(jui.IconPlus).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)) })
						plus.OnClick(func() { a.mobileNewChat(projID) })
					})
					for _, b := range matchedBots {
						entry := b
						row := ui.ButtonBase().Label("pad.bot."+entry.name).Style(
							s.Width(s.Fill), s.Height(34), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						row.Children(func() {
							ui.Icon(jui.IconBot).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(entry.name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true))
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
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			toggle := ui.ButtonBase().Label("pad.toggleArchive").Style(
				s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			toggle.Children(func() {
				ui.Icon(jui.IconArchive).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if showArchive.Get() {
						return i18n.T("Active chats", "返回对话")
					}
					return i18n.T("Archived chats", "已归档对话")
				}).Style(mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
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
		s.Width(s.Fill), s.MinHeight(36), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
		s.Background(func() s.Color {
			if selected {
				return jui.SidebarSelectedFill(ui.Current().Theme())
			}
			return s.Transparent
		}),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Menu(func(m *ui.Menu) {
		m.Style(jui.MenuStyleForPlacement(ui.Placement{Side: ui.SideRight, Align: s.Center}))
		m.Item(i18n.T("Rename", "重命名")).OnClick(func() {
			a.openRename("chat", id, chat.meta.Title)
		})
		m.Item(i18n.T("Archive", "归档")).OnClick(func() {
			a.archiveChatFromSidebar(chat)
		})
		m.Separator()
		m.Item(i18n.T("Delete", "删除")).Danger().OnClick(func() {
			a.requestDeleteChatFrom(id, confirmAnchorIPadChatRow)
		})
	})
	row.Children(func() {
		dotColor := s.Transparent
		if chat.sending || a.remoteChatWorking(chat) {
			dotColor = s.Hex("#2563eb")
		} else if group, clr, _ := a.workbenchActivityGroupFor(chat); group == activityNeedYou {
			dotColor = clr
		}
		ui.Text(mobileChatTitle(chat)).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true))
		mobileStatusDot(dotColor)
	})
	row.OnClick(func() {
		a.mobileOpenChat(id)
	})
	a.confirmDeletePopover(row, confirmAnchorIPadChatRow, deleteChatKind, id, "", ui.Placement{Side: ui.SideRight, Align: s.Center, Offset: 8})
}

func (a *App) mobileIPadStageBody() {
	activeMod := sel(a, func() mobileModule { return a.mobileUI.activeMod })
	ui.DynamicOn(activeMod.Get, func(mod mobileModule) {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Overflow(s.Clip), jui.PageInMotion()).Children(func() {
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
					a.mobileTerminalTabBar(false)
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
	})
}

// mobileBotKey is the one value the bot page rebuilds for: which bot (or
// the picker list's contents), which sub-tab, and whether the chat tab's
// Memory takeover owns the page. Everything else — streaming rows, the
// draft, host sync — updates through the sub-views' own sel memos, so a
// publish while typing never remakes the composer: under the old
// Dynamic(rev) wrapper every keystroke rebuilt the native text field
// and the iOS keyboard lost its editor after the first character.
type mobileBotKey struct {
	chatID string
	tab    int
	picker string
	memory bool
}

func (a *App) mobileBotBody(tabPtr *int) {
	tab := sel(a, func() int { return *tabPtr })
	key := selFunc(a, func() mobileBotKey {
		if botChat := a.activeBotChat(); botChat != nil {
			return mobileBotKey{
				chatID: botChat.meta.ID,
				tab:    *tabPtr,
				memory: a.botMemoryVisible(botChat),
			}
		}
		var picker strings.Builder
		for _, e := range a.sidebarBotEntries() {
			picker.WriteString(e.project.ID + "\x00" + e.bot.Key() + "\x00" + e.name + "\x00")
		}
		return mobileBotKey{tab: *tabPtr, picker: picker.String()}
	}, func(x, y mobileBotKey) bool { return x == y })
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.DynamicOn(key.Get, func(k mobileBotKey) {
			botChat := a.activeBotChat()
			if botChat == nil {
				entries := a.sidebarBotEntries()
				if len(entries) == 0 {
					ui.Column().Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center), s.Padding(jui.Space24), s.Gap(jui.Space8)).Children(func() {
						ui.Icon(jui.IconBot).Style(s.FontSize(28), s.TextColor(s.Palette.TextMuted))
						ui.Text(i18n.T("No bots available yet", "暂无可用 Bot")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
						a.mobilePillButton(i18n.T("New Bot", "新建 Bot"), "bot.picker.new", false, func() {
							a.openNewBotDialog("")
							a.publishUI()
						}).Style(s.Height(38), s.Padding(0, jui.Space16))
					})
					return
				}
				ui.ScrollView().Style(s.Grow(1), s.Width(s.Fill)).Children(func() {
					for _, e := range entries {
						entry := e
						row := ui.ButtonBase().Label("bot.pick."+entry.name).Style(
							s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16), s.Gap(jui.Space12), s.Align(s.Center),
							s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
						)
						row.Children(func() {
							ui.Icon(jui.IconBot).Style(s.FontSize(18), s.TextColor(s.Palette.Text), s.NoShrink(true))
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
								ui.Text(entry.name).Style(mobileFontSize(14.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
								ui.Text(entry.project.Name).Style(mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
							})
						})
						row.OnClick(func() {
							a.openBot(entry.project.ID, entry.bot.Key())
							a.publishUI()
						})
						mobileHairline(44)
					}
				})
				return
			}

			// Sub-tab bar.
			choices := []mobileChoice{
				{"0", i18n.T("Chat", "对话")},
				{"1", i18n.T("Board", "看板")},
				{"2", i18n.T("Goals", "目标")},
				{"3", i18n.T("Memory", "记忆")},
			}
			ui.Row().Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Padding(jui.Space8, jui.Space12), s.Align(s.Center),
			).Children(func() {
				mobileSegmentedTrack("bot.tab", choices, func() string {
					return strconv.Itoa(tab.Get())
				}, func(val string) {
					i, err := strconv.Atoi(val)
					if err != nil {
						return
					}
					*tabPtr = i
					if i == 2 {
						a.ensureBotGoalsLoaded(botChat.meta.ProjectID, botChat.meta.BotID)
					} else if i == 3 {
						a.openBotMemory(botChat.meta.ProjectID, botChat.meta.BotID)
					}
					a.publishUI()
				})
			})
			mobileHairline(0)

			switch k.tab {
			case 1:
				a.workbenchBotBoard(botChat)
			case 2:
				a.ensureBotGoalsLoaded(botChat.meta.ProjectID, botChat.meta.BotID)
				ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.Space12)).Children(func() {
					a.botGoalsBody(botChat.meta.ProjectID, botChat.meta.BotID, 0, false)
				})
			case 3:
				a.botMemorySubview()
			default:
				a.botChatPage(botChat)
			}
		})
	})
}
