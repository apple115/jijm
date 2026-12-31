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

func mobileIPadSidebarWidthFor(w float32) float32 {
	return min(mobileIPadSidebarWidth, max(220, w*0.32))
}

func mobileIPadToolsWidthFor(w float32) float32 {
	return min(float32(340), max(260, w*0.34))
}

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
						s.Width(func() float32 { return mobileIPadToolsWidthFor(c.Size().Get().Width) }), s.NoShrink(true), s.Height(s.Fill),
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

	ui.Show(sel(a, func() bool { return !a.mobileUI.linkOpen && a.mobileUI.activeMod != mobileModAsset }), func() {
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
			ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModChat }), func() {
				a.chatGitToggle()
			})
			ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModChat }), func() {
				ui.Dynamic(func() {
					if chat := a.active(); chat != nil {
						chatEngineIcon(string(chatEngineID(chat.meta)), 15)
					}
				})
			})
			ui.Text(title).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(14.5), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true))
			ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModChat }), func() {
				a.mobileIconButton(jui.IconSearch, "pad.searchChat", i18n.T("Find", "查找"), nil, a.openChatSearch)
				a.mobileIconButton(jui.IconMonitor, "pad.cast", i18n.T("Screen Cast", "投屏"), nil, func() {
					a.mobileOpenScreenCast(a.mobileActiveChatCastHostID())
				})
				a.mobileIconButton(jui.IconPencil, "pad.sketch", i18n.T("Sketch", "画板"), nil, func() {
					a.mobileUI.sketchOpen = true
					a.publishUI()
				})
				a.agentChangeToggle()
				a.paperToolsToggle()
				a.chatToolsToggle()
				a.chatTerminalToggle()
			})
			ui.Show(sel(a, func() bool { return activeMod.Get() == mobileModTerminal }), func() {
				a.mobileIconButton(jui.IconPlus, "pad.newTerminal", i18n.T("New terminal", "新建终端"), nil, a.newChatTerminal)
				a.mobileIconButton(jui.IconRefresh, "pad.refreshTerminal", i18n.T("Refresh", "刷新"), nil, func() {
					if chat := a.active(); chat != nil {
						a.refreshChatTerminals(chat, true)
					}
				})
			})
			ui.Show(sel(a, func() bool { return activeMod.Get() != mobileModChat }), func() {
				a.mobileIconButton(jui.IconClose, "pad.closeModule", i18n.T("Close", "关闭"), nil, func() {
					a.mobileUI.activeMod = mobileModChat
					a.publishUI()
				})
			})
		})
	})
}

func (a *App) mobileIPadSidebar() {
	c := ui.Current()
	connected := sel(a, a.mobileConnectedHostCount)
	paired := sel(a, a.mobileHasPairedHosts)
	showArchive := sel(a, func() bool { return a.mobileUI.ipadShowArchive })
	filterSig := a.bindString(&a.mobileUI.ipadFilter)

	ui.Column().Label("ipad sidebar").Style(
		jui.DrawerMotion(),
		s.Width(func() float32 { return mobileIPadSidebarWidthFor(c.Size().Get().Width) }), s.NoShrink(true), s.Height(s.Fill),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0, 0.5, 0, 0), s.BorderColor(s.Palette.Border),
	).Children(func() {

		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			pill := ui.ButtonBase().Label("pad.hostPill").Style(
				s.Grow(1), s.MinWidth(0), s.Height(34), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
				s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
			)
			pill.Children(func() {
				ui.Text(func() string {
					if connected.Get() > 0 {
						return fmt.Sprintf(i18n.T("%d online", "%d 在线"), connected.Get())
					}
					if paired.Get() {
						return i18n.T("Offline", "离线")
					}
					return i18n.T("Pair", "配对")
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

		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.SpaceTight, jui.Space12, jui.Space8, jui.Space12)).Children(func() {
			ui.TextInput(filterSig).Label("pad.filter").Placeholder(i18n.T("Filter…", "筛选…")).
				Style(s.Width(s.Fill), s.Height(32), s.Padding(0, jui.Space12), s.Radius(jui.RadiusSM),
					s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
					mobileFontSize(13)).
				OnChange(a.publishUI)
		})

		mobileHairline(0)

		rev := a.mobileUIRev()
		ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8)).Children(func() {
			ui.Dynamic(func() {
				rev.Get()
				q := strings.ToLower(strings.TrimSpace(a.mobileUI.ipadFilter))
				if showArchive.Get() {
					archived := mobileArchivedChats(a.chats)
					if len(archived) == 0 {
						ui.Text(i18n.T("No archived", "暂无归档")).Style(s.Padding(jui.Space12, jui.Space8), mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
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
				botRow := func(entry sidebarBotEntry, label string) {
					row := ui.ButtonBase().Label(label).Style(
						s.Width(s.Fill), s.Height(38), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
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
				var matchedStandalone []sidebarBotEntry
				for _, b := range a.standaloneBotEntries() {
					if q == "" || strings.Contains(strings.ToLower(b.name), q) {
						matchedStandalone = append(matchedStandalone, b)
						continue
					}
					for _, pn := range b.projects {
						if strings.Contains(strings.ToLower(pn), q) {
							matchedStandalone = append(matchedStandalone, b)
							break
						}
					}
				}
				groups := a.historyGroupsForFrame()
				if len(groups) == 0 && len(matchedStandalone) == 0 {
					ui.Text(i18n.T("No chats", "暂无对话")).Style(s.Padding(jui.Space12, jui.Space8), mobileFontSize(12.5), s.TextColor(s.Palette.TextMuted))
					return
				}
				botsCollapsed := a.sidebarView().collapsedBots["_standalone"]
				ui.Row().Label("pad.botsTray").Style(s.Width(s.Fill), s.Height(32), s.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8), s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
					ui.Text(i18n.T("Bots", "Bot")).Style(mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					if len(matchedStandalone) > 0 {
						ui.Text(strconv.Itoa(len(matchedStandalone))).Style(mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
					}
					ui.Spacer()
					if len(matchedStandalone) > 0 {
						chevron := jui.IconChevronDown
						if botsCollapsed && q == "" {
							chevron = jui.IconChevronRight
						}
						toggle := ui.ButtonBase().Label("pad.bots.toggle").Tooltip(i18n.T("Hide Bots", "收起 Bot")).Style(s.Width(32), s.Height(32), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
						toggle.Children(func() { ui.Icon(chevron).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
						toggle.OnClick(func() {
							sv := a.sidebarView()
							sv.collapsedBots["_standalone"] = !sv.collapsedBots["_standalone"]
							a.publishUI()
						})
					}
					plusBot := ui.ButtonBase().Label("pad.bots.new").Tooltip(i18n.T("New Bot", "新建 Bot")).Style(s.Width(32), s.Height(32), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
					plusBot.Children(func() { ui.Icon(jui.IconPlus).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)) })
					plusBot.OnClick(func() {
						a.openNewBotDialog("")
						a.publishUI()
					})
				})
				if !botsCollapsed || q != "" {
					for _, b := range matchedStandalone {
						botRow(b, "pad.trayBot."+b.name)
					}
				}
				machineHeader := func(key string) {
					ui.Row().Label("pad.machine."+key).Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space8, jui.Space4, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
						ui.Icon(jui.IconServer).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
						ui.Text(func() string { n, _, _ := a.machineHeaderInfo(key); return n }).
							Style(mobileFontSize(12), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0)).
							Tooltip(func() string { _, _, tip := a.machineHeaderInfo(key); return tip })
						pill := ui.Row().Label("pad.machine.status."+key).Style(s.Height(18), s.Padding(0, jui.Space4), s.Radius(jui.RadiusMD), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Align(s.Center), s.Gap(jui.Space4), s.NoShrink(true))
						pill.Children(func() {
							ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(func() s.Color { return a.machineHeaderColor(key) }), s.NoShrink(true))
							ui.Text(func() string { _, status, _ := a.machineHeaderInfo(key); return status }).
								Style(mobileFontSize(10.5), s.TextColor(func() s.Color { return a.machineHeaderColor(key) }), s.SingleLine(true), s.NoShrink(true))
						})
						pill.Tooltip(func() string { _, _, tip := a.machineHeaderInfo(key); return tip })
					})
				}
				prevMachine := ""
				machineShown := make(map[string]bool)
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
					if g.machine != prevMachine {
						machineHeader(g.machine)
						machineShown[g.machine] = true
						prevMachine = g.machine
					}
					projID := g.projectID
					collapsed := a.sidebarView().collapsed[g.key] && q == ""
					ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8), s.Align(s.Center), s.Gap(jui.Space4)).Children(func() {
						toggle := ui.ButtonBase().Label("pad.projectToggle."+g.key).Tooltip(func() string {
							if collapsed {
								return i18n.Tf("Expand %s", "展开 %s", g.name)
							}
							return i18n.Tf("Collapse %s", "折叠 %s", g.name)
						}).Style(s.Grow(1), s.MinWidth(0), s.Height(32), s.Padding(0, jui.Space4), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Start), s.Hover(s.Background(s.Palette.SurfaceHover)))
						toggle.Children(func() {
							chevron := jui.IconChevronDown
							if collapsed {
								chevron = jui.IconChevronRight
							}
							ui.Icon(chevron).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(g.name).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(g.name)
							if len(g.chats) > 0 {
								ui.Text(strconv.Itoa(len(g.chats))).Style(mobileFontSize(11.5), s.FontWeight(600), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							}
						})
						toggle.OnClick(func() {
							sv := a.sidebarView()
							sv.collapsed[g.key] = !sv.collapsed[g.key]
							a.publishUI()
						})
						if g.schedules {
							clock := ui.ButtonBase().Label("pad.projectSchedules."+projID).Tooltip(i18n.T("Schedules", "定时任务")).Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
							clock.Children(func() { ui.Icon(jui.IconClock).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)) })
							clock.OnClick(func() {
								a.selectedProjectID = projID
								a.mobileOpenModule(mobileModCron)
							})
						}
						if projID != "" {
							globe := ui.ButtonBase().Label("pad.projectNewWebAsset."+projID).Tooltip(i18n.T("New web", "新建网页")).Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
							globe.Children(func() { ui.Icon(jui.IconGlobe).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)) })
							globe.OnClick(func() { a.mobileQuickCreateWebAssetForProject(projID) })
						}
						plus := ui.ButtonBase().Label("pad.projectNewChat").Tooltip(i18n.T("New chat", "新建对话")).Style(s.Width(22), s.Height(22), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
						plus.Children(func() { ui.Icon(jui.IconPlus).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted)) })
						plus.OnClick(func() { a.mobileNewChatForGroup(g) })
					})
					if !collapsed {
						if projID != "" {
							for _, it := range a.mobileProjectWebAssets(projID) {
								if q == "" || strings.Contains(strings.ToLower(a.webAssetLiveTitle(it)), q) || strings.Contains(strings.ToLower(a.webAssetLiveURL(it)), q) || strings.Contains(strings.ToLower(g.name), q) {
									a.mobileIPadWebAssetRow(it, false)
								}
							}
						}
						for _, b := range matchedBots {
							botRow(b, "pad.bot."+b.name)
						}
						for _, ch := range matchedChats {
							a.mobileSidebarChatItem(ch)
							for _, it := range a.mobileChatWebAssets(ch.meta.ID) {
								if q == "" || strings.Contains(strings.ToLower(a.webAssetLiveTitle(it)), q) || strings.Contains(strings.ToLower(a.webAssetLiveURL(it)), q) || strings.Contains(strings.ToLower(g.name), q) {
									a.mobileIPadWebAssetRow(it, true)
								}
							}
						}
					}
				}
				if q == "" {
					// Machines are always displayed, even with no visible
					// project under them right now.
					for _, m := range a.machineOptions("") {
						if !machineShown[m] {
							machineHeader(m)
							machineShown[m] = true
						}
					}
					for _, g := range groups {
						if !machineShown[g.machine] {
							machineHeader(g.machine)
							machineShown[g.machine] = true
						}
					}
				}
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.BorderWidth(0.5, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			toggle := ui.ButtonBase().Label("pad.toggleArchive").Style(
				s.Width(s.Fill), s.Height(30), s.Padding(0, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			)
			toggle.Children(func() {
				ui.Icon(jui.IconArchive).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
				ui.Text(func() string {
					if showArchive.Get() {
						return i18n.T("Active", "活跃")
					}
					return i18n.T("Archived", "已归档")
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
		m.Item(i18n.T("New web", "新建网页")).Icon(jui.MenuIcon(jui.IconGlobe)).OnClick(func() {
			a.mobileQuickCreateWebAssetForChat(id)
		})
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
		ui.Text(mobileChatTitle(chat)).Style(s.Grow(1), s.MinWidth(0), mobileFontSize(13), s.TextColor(s.Palette.Text), s.SingleLine(true))
		activity, _ := a.chatActivityFor(chat)
		view := chatStatusView{activity: activity, tool: chatRowToolIconNone}
		if activity == chatRowWorking || chat.sending || a.remoteChatWorking(chat) {
			view.working = true
			view.tool = runningChatToolIcon(chat)
		}
		chatStatusIndicator("pad.chat.status "+id, view, runningToolText(chat))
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
			case mobileModAsset:
				activeID := sel(a, func() string { return a.assets.activeID })
				sidebarOpen := sel(a, func() bool { return a.mobileUI.ipadSidebarOpen })
				ui.DynamicOn(func() string {
					if sidebarOpen.Get() {
						return activeID.Get() + "|open"
					}
					return activeID.Get() + "|closed"
				}, func(string) {
					id := activeID.Peek()
					showPill := !sidebarOpen.Peek()
					a.mobileWebAssetCanvas(id, showPill, func() {
						a.mobileUI.ipadSidebarOpen = true
						a.publishUI()
					})
				})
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
				a.mobilePaperView(true)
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

type mobileBotKey struct {
	chatID string
	tab    int
	picker string
	memory bool
}

func (a *App) mobileBotQuietTabs(choices []mobileChoice, tab ui.Reader[int], pick func(string)) {
	ui.Row().Style(
		s.Width(s.Fill), s.NoShrink(true), s.Gap(jui.Space24), s.Align(s.End),
		s.Padding(0, jui.Space16),
	).Children(func() {
		for _, ch := range choices {
			entry := ch
			selected := func() bool { return strconv.Itoa(tab.Get()) == entry.value }
			btn := ui.ButtonBase().Label("bot.tab."+entry.value).Style(
				s.Height(40), s.Padding(0, jui.SpaceTight), s.Align(s.Center), s.Justify(s.Center),
			)
			btn.Children(func() {
				ui.Column().Style(s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
					ui.Text(entry.label).Style(
						mobileFontSize(14),
						s.FontWeight(func() s.Weight {
							if selected() {
								return s.Weight(650)
							}
							return s.Weight(480)
						}),
						s.TextColor(func() s.Color {
							if selected() {
								return s.Palette.Text
							}
							return s.Palette.TextMuted
						}),
						s.SingleLine(true),
					)
					ui.Row().Label("bot.tab.underline").Style(
						s.Width(18), s.Height(2), s.Radius(1),
						s.Background(func() s.Color {
							if selected() {
								return s.Palette.Accent
							}
							return s.Transparent
						}),
					)
				})
			})
			btn.OnClick(func() { pick(entry.value) })
		}
	})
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
						ui.Text(i18n.T("No bots", "暂无 Bot")).Style(mobileFontSize(14), s.TextColor(s.Palette.TextMuted))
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

			choices := []mobileChoice{
				{"0", i18n.T("Chat", "对话")},
				{"1", i18n.T("Board", "看板")},
				{"2", i18n.T("Goals", "目标")},
				{"3", i18n.T("Memory", "记忆")},
			}
			a.mobileBotQuietTabs(choices, tab, func(val string) {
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
