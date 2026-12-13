package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	chatDeskGap     float32 = 10
	historyWidth    float32 = 264
	chatToolsWidth  float32 = 376
	chatSidePadding float32 = 28
)

// chatDeskVisible reports the desk's own chat surface: the window is on a
// conversation, not on Settings, the archive or a project page.
func (a *App) chatDeskVisible() bool {
	return !a.settingsOpen && !a.archive.open && a.workbenchPage == pageChat
}

func (a *App) chatToolsVisible() bool {
	if a.workbenchPage == pageGit {
		return false
	}
	if chat := a.activeBotChat(); chat != nil {
		return !a.botMemoryVisible(chat)
	}
	return a.git.open && (a.inspector.tab == inspectorGit || a.inspector.tab == inspectorTerminal || a.inspector.tab == inspectorFiles)
}

// deskSurface is what the desk's main card shows. The rail and the cards stay
// put across all of them, so moving to Settings or the archive never
// rebuilds the window.
type deskSurface uint8

const (
	deskChat deskSurface = iota
	deskSettings
	deskArchive
	deskSchedules
	deskGit
)

type deskSurfaceKey struct {
	mode   deskSurface
	chatID string
	botID  string
	bot    bool
	memory bool
}

func (a *App) deskSurfaceMode() deskSurface {
	switch {
	case a.settingsOpen:
		return deskSettings
	case a.archive.open:
		return deskArchive
	case a.workbenchPage == pageSchedules:
		return deskSchedules
	case a.workbenchPage == pageGit:
		return deskGit
	}
	return deskChat
}

func (a *App) historyHidden(width float32) bool {
	return a.sidebarCollapsed || a.chatToolsVisible() && width < historyWidth+chatToolsWidth+4*chatDeskGap+440
}

func windowButtons(left float32) {
	bar := ui.Current().TitleBar().Peek()
	// Reserve the native window controls; headless renders the same
	// rhythm so screenshots match the artboard.
	reserve := float32(52)
	if !workbenchHeadless() {
		reserve = max(reserve, bar.Left+6-left)
		ui.Box().Style(s.Width(reserve), s.NoShrink(true))
	} else {
		ui.Row().Style(s.Gap(8), s.NoShrink(true)).Children(func() {
			for _, def := range []struct {
				label string
				color s.Color
			}{
				{"window close", s.Hex("#FF5F57")},
				{"window minimize", s.Hex("#FEBC2E")},
				{"window zoom", s.Hex("#28C840")},
			} {
				ui.Box().Style(s.Width(12), s.Height(12), s.Radius(6), s.Background(def.color), s.BorderWidth(0.5), s.BorderColor(s.RGBA(27, 27, 24, 0.12))).Label(def.label)
			}
		})
	}
}

func (a *App) chatDesk(base *ui.Theme) {
	size := ui.Current().Size()
	compact := sel(a, func() bool { return a.historyHidden(size.Get().Width) })
	tools := sel(a, a.chatToolsVisible)
	dock := s.Hex("#EFEEE9")
	if base.Dark {
		dock = s.Hex("#111110")
	}
	card := s.Of(s.Height(s.Fill), s.Background(base.Background), s.Radius(12), s.BorderWidth(.5), s.BorderColor(base.Border), s.Overflow(s.Clip), s.Shadow(s.BoxShadow{Y: 4, Blur: 18, Color: s.RGBA(27, 27, 24, .06)}))
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(dock)).Children(func() {
		ui.Show(compact, func() { a.chatDeskBar(true) })
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(chatDeskGap), s.Gap(chatDeskGap)).Children(func() {
			ui.Show(func() bool { return !compact.Get() }, func() {
				ui.Column().Label("workbench chat list").Style(s.Width(selWidth(a, workbenchRailWidth, historyWidth)), s.Height(s.Fill), s.NoShrink(true)).Children(func() {
					a.chatDeskBar(false)
					a.deskRail()
				})
			})
			ui.Themed(workbenchPageAppearance(base)).Label("workbench surface").Style(card, s.Grow(1), s.MinWidth(0)).Children(a.deskSurface)
			ui.Show(tools, func() {
				ui.Themed(workbenchPageAppearance(base)).Label("chat tools").Style(card, s.Width(chatToolsWidth), s.NoShrink(true)).Children(a.deskTools)
			})
		})
	})
}

func (a *App) chatDeskBar(compact bool) {
	bar := ui.Row().Label("history toolbar").Style(s.Width(s.Fill), s.Height(34), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).DragWindow()
	if compact {
		bar.Style(s.Padding(0, 12), s.Height(workbenchBandHeight))
	}
	bar.Children(func() {
		windowButtons(12)
		icon := iconPanelLeftClose
		if compact {
			icon = iconPanelLeftOpen
		}
		iconButton(icon, "workbench sidebar toggle", i18n.T("Toggle history", "切换历史对话"), false, func() {
			if !compact || a.sidebarCollapsed {
				a.toggleSidebar()
			}
			if compact && a.historyHidden(a.uiCtx.Size().Peek().Width) {
				a.toggleGitPanel()
			}
			a.publishUI()
		})
		if compact {
			a.workbenchBandProjectSwitcher()
			a.compactBotPicker()
		}
		ui.Spacer()
		a.newChatButton()
	})
}

func generalChatName() string { return i18n.T("General", "通用对话") }

func (a *App) newChatButton() {
	t := ui.Current().Theme()
	bar := ui.Row().Style(s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Radius(13), s.Background(s.Palette.Text))
	bar.Children(func() {
		hover := s.Hover(s.Background(t.Background.Alpha(.15)))
		b := ui.ButtonBase().Label("new chat").Style(s.Height(26), s.Padding(0, 9, 0, 11), s.Gap(5), s.Radius(13, 0, 0, 13), s.Align(s.Center), hover)
		b.Tooltip(func() string {
			name := generalChatName()
			if p, ok := a.projectByID(a.newChatProjectID()); ok {
				name = p.Name
			}
			return i18n.Tf("New chat in %s (⌘N)", "在%s中新建对话 (⌘N)", name)
		})
		b.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
			ui.Text(i18n.T("New chat", "新建对话")).Style(s.FontSize(11.5), s.TextColor(s.Palette.Background), s.SingleLine(true))
		})
		b.OnClick(func() { a.newChat(); a.publishUI() })
		ui.Box().Style(s.Width(1), s.Height(14), s.Background(t.Background.Alpha(.3)))
		arrow := ui.ButtonBase().Label("new chat destinations").Tooltip(i18n.T("Choose where to start a chat", "选择新对话的归属")).
			Style(s.Width(26), s.Height(26), s.Radius(0, 13, 13, 0), s.Align(s.Center), s.Justify(s.Center), hover)
		arrow.Children(func() {
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(10), s.TextColor(s.Palette.Background))
		})
		arrow.PopoverMenuButton(func(m *ui.Menu) {
			current := a.newChatProjectID()
			add := func(id, name string, icon *ui.SVG) {
				m.Item(name).Icon(jui.MenuIcon(icon)).Checked(id == current).OnClick(func() {
					a.newChatForProject(id)
					a.publishUI()
				})
			}
			add("", generalChatName(), jui.IconChat)
			if len(a.projects) > 0 {
				m.Separator()
				for _, p := range a.projects {
					add(p.ID, p.Name, jui.IconFolder)
				}
			}
		}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
	})
	workbenchPopover(bar, a.bindBool(&a.newChatHostPicker), func(ui.Element) {
		a.hostPickerPanel(hostPickerConfig{key: "new chat host", panel: "new chat hosts", heading: i18n.T("New chat on", "选择主机"), checkedID: a.defaultChatHostID(), options: a.newChatHostOptions(), onChoose: a.chooseNewChatHost})
	})
}

// deskRail is the left column: the chat history, or Settings' own section
// list, which takes the same place while Settings is open.
func (a *App) deskRail() {
	settings := sel(a, func() bool { return a.settingsOpen })
	ui.Show(settings, func() {
		ui.Column().Label("settings rail").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10)).Children(func() {
			ui.Text("Settings").Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Padding(4, 4, 8, 8))
			a.settingsRailBody()
		})
	}, func() {
		a.chatHistory()
	})
}

// deskSurface draws the middle card for the current mode. A bot's own chat
// keeps its conversation here and moves its board to the tools card.
func (a *App) deskSurface() {
	// One key describes the card: its mode, the conversation in it, and
	// whether that conversation shows a bot's board or its memory. The card
	// rebuilds when any of them changes, and not on every repaint.
	key := sel(a, func() deskSurfaceKey {
		k := deskSurfaceKey{mode: a.deskSurfaceMode()}
		if chat := a.active(); chat != nil {
			k.chatID = chat.meta.ID
			k.bot = ChatRoleOf(chat.meta) == ChatRoleBot
			k.botID = botChatScopeID(chat)
			k.memory = a.botMemoryVisible(chat)
		}
		return k
	})
	ui.DynamicOn(key.Get, func(k deskSurfaceKey) {
		switch k.mode {
		case deskSettings:
			a.settingsFrame()
		case deskArchive:
			a.archiveFrame()
		case deskSchedules:
			a.scheduleDeskPage()
		case deskGit:
			a.workbenchGitPage()
		default:
			if chat := a.active(); chat != nil && (k.bot || k.memory) {
				a.botChatPage(chat)
				return
			}
			a.workbenchChatPage()
		}
	})
}

// deskTools is the right card: a bot chat keeps its board there, every other
// chat keeps the Git / Terminal / Files tools.
func (a *App) deskTools() {
	key := sel(a, func() string {
		if chat := a.activeBotChat(); chat != nil {
			return "bot:" + chat.meta.ID
		}
		return "tools:" + strconv.Itoa(int(a.inspector.tab)) + ":" + strconv.FormatBool(a.git.open) +
			":" + terminalItemKey(a.terminals.selected) + ":" + terminalItemKey(a.terminals.panel) +
			":" + strconv.FormatBool(a.terminals.picker)
	})
	ui.DynamicOn(key.Get, func(string) {
		if chat := a.activeBotChat(); chat != nil {
			workbenchRebuild(a.workbenchRepaint(), func() { a.workbenchBotBoard(chat) })
			return
		}
		a.chatTools()
	})
}

// botChatPage is a project bot's conversation. Its board is a column of its
// own in the desk's tools card, so the page is the conversation alone.
func (a *App) botChatPage(chat *chatState) {
	if a.botMemoryVisible(chat) {
		ui.Column().Label("bot page").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
			a.chatHeader()
			ui.Column().Label("bot memory body").Style(s.Grow(1), s.MinHeight(0)).Children(func() {
				a.botMemorySubview()
			})
		})
		return
	}
	ui.Column().Label("bot conversation").Style(s.Grow(1), s.MinWidth(0), s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip)).
		ObserveInput(a.observeActiveChatInput).Children(func() {
		a.chatHeader()
		a.chatColumnContent()
	})
}

// scheduleDeskPage is the project's schedules in the middle card, with the
// one way back to the conversation.
type historyRow struct {
	chat            *chatState
	bot             *sidebarBotEntry
	projectID, name string
	count           int
	schedules       bool
}

func (a *App) historyRows() []historyRow {
	var rows []historyRow
	for _, g := range a.sidebarGroupsForFrame() {
		chats := a.workbenchVisibleChats(g.chats)
		bots := a.sidebarBotEntriesForProject(g.project.ID)
		if len(chats) == 0 && len(bots) == 0 {
			continue
		}
		name := g.project.Name
		if name == "" {
			name = generalChatName()
		}
		rows = append(rows, historyRow{projectID: g.project.ID, name: name, count: len(chats), schedules: a.projectHasSchedules(g.project)})
		for i := range bots {
			rows = append(rows, historyRow{projectID: g.project.ID, bot: &bots[i]})
		}
		for _, c := range chats {
			rows = append(rows, historyRow{chat: c})
		}
	}
	return rows
}

func (a *App) chatHistory() {
	t := ui.Current().Theme()
	rows := selFunc(a, a.historyRows, slices.Equal)
	filterOpen := sel(a, func() bool { return a.workbenchChatFilterOpen })
	unreadOnly := sel(a, func() bool { return a.workbenchUnreadOnly })
	filterSig := a.bindString(&a.workbenchChatFilter)
	ui.Row().Label("workbench chat list header").DragWindow().Style(s.Width(s.Fill), s.Height(30), s.NoShrink(true), s.Padding(0, 6), s.Gap(5), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconClock).Label("history icon").Tooltip(i18n.T("Chat history", "历史对话")).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		ui.Text(func() string {
			n := 0
			for _, r := range rows.Get() {
				n += r.count
			}
			return strconv.Itoa(n)
		}).Style(s.FontSize(11), s.Font("monospace"), s.TextColor(s.Palette.TextMuted))
		ui.Spacer()
		ui.Show(sel(a, func() bool { return a.conn.Err != nil }), func() { a.connDot() })
		ui.Show(sel(a, a.updateAvailable), func() { a.sidebarUpdateHint() })
		ui.DynamicOn(sel(a, func() int { return len(a.archivedChats()) }).Get, func(count int) { a.chatArchiveButton(count) })
		iconButton(iconGear, "settings", i18n.T("Settings", "设置"), false, a.openSettings)
		filter := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
			Label("workbench chat filter button").Tooltip(i18n.T("Filter chats", "筛选对话"))
		filter.Children(func() {
			ui.DynamicOn(filterOpen.Get, func(open bool) {
				filterIcon := iconSearch
				if open {
					filterIcon = iconClose
				}
				ui.Icon(filterIcon).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
			})
		})
		filter.OnClick(func() {
			a.workbenchChatFilterOpen = !a.workbenchChatFilterOpen
			if !a.workbenchChatFilterOpen {
				a.workbenchChatFilter = ""
				filterSig.Set("")
			}
			a.publishUI()
		})
		chip := ui.ButtonBase().Style(s.Height(22), s.Radius(6), s.Padding(0, 7), s.Gap(5), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			s.When(unreadOnly, s.Background(s.Palette.Surface)),
			s.When(func() bool { return !unreadOnly.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Label("unread filter").Tooltip(i18n.T("Show only unread chats", "仅显示未读对话"))
		chip.Children(func() {
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(s.Palette.Danger), s.NoShrink(true))
			ui.Text(i18n.T("Unread", "未读")).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		chip.OnClick(func() {
			a.workbenchUnreadOnly = !a.workbenchUnreadOnly
			a.publishUI()
		})
	})
	ui.Box().Style(
		s.Width(s.Fill),
		s.Height(func() float32 {
			if filterOpen.Get() {
				return 36
			}
			return 0
		}),
		s.Overflow(s.Clip),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut}, Height: true}),
	).Children(func() {
		ui.Show(filterOpen, func() {
			bar := ui.Row().Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(4, 10), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0.5, 0),
				s.Enter(s.Opacity(0)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
			bar.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Radius(6), s.Padding(0, 8), s.Gap(6), s.Align(s.Center), s.Background(s.Palette.
					SurfaceHover)).Children(func() {
					ui.Icon(iconSearch).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
					ui.TextInputBase(filterSig).
						Placeholder(i18n.T("Filter chats", "筛选对话")).OnChange(func() {
						a.workbenchChatFilter = filterSig.Peek()
						a.publishUI()
					}).Style(s.Grow(1), s.MinWidth(0), s.FontSize(12), s.TextColor(s.Palette.
						Text)).
						Label("workbench chat filter").AutoFocus()
				})
			})
		})
	})

	ui.Show(func() bool { return len(rows.Get()) == 0 }, func() {
		ui.Text(i18n.T("No chats", "暂无对话")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.Padding(12, 8))
	}, func() {
		tr := a.listExitTransition("history", nil, jui.ListRowExitTransition)
		ui.ScrollView().Label("workbench chat list scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(2, 0, 0, 0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.DynamicOn(func() string { return historyRowsKey(rows.Get()) }, func(string) {
					for _, r := range rows.Get() {
						switch {
						case r.chat != nil:
							a.workbenchChatRow(r.chat, tr)
						case r.bot != nil:
							a.workbenchBotRow(r.projectID, *r.bot)
						default:
							ui.Row().Label("history project "+r.projectID).Style(s.Width(s.Fill), s.Height(24), s.Gap(5), s.Padding(4, 4, 0, 8), s.Align(s.Center)).Children(func() {
								ink := jui.InkTertiaryColor(t)
								ui.Text(r.name).Style(s.FontSize(10.5), s.MinWidth(0), s.MaxWidth(160), s.SingleLine(true), s.TextColor(s.Palette.TextMuted)).Tooltip(r.name)
								ui.Text(strconv.Itoa(r.count)).Style(s.FontSize(10), s.Font("monospace"), s.TextColor(ink))
								ui.Box().Style(s.Grow(1), s.Height(.5), s.Background(t.Text.Alpha(.12)))
								if r.schedules {
									a.projectSchedulesButton(r.projectID)
								}
								a.historyChatActions(r.projectID, r.name)
							})
						}
					}
				})
			})
		})
	})
}

func (a *App) historyChatActions(projectID, name string) {
	button := func(label, tip string, icon *ui.SVG) ui.Element {
		b := ui.ButtonBase().Label(label).Tooltip(tip).Style(s.Width(20), s.Height(20), s.Radius(4), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover)))
		b.Children(func() {
			ui.Icon(icon).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		return b
	}
	key := projectID
	if projectID == "" {
		key = "general"
	} else {
		more := button("history project more "+projectID, i18n.T("More project actions", "更多项目操作"), jui.IconMore)
		more.PopoverMenuButton(func(m *ui.Menu) {
			m.Item(i18n.T("New Bot", "新建 Bot")).Icon(jui.MenuIcon(jui.IconBot)).Disabled(a.projectSaving).OnClick(func() {
				a.openNewBotDialog(projectID)
			})
		}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.End}})
	}
	plus := button("history new chat "+key, i18n.Tf("New chat in %s", "在%s中新建对话", name), jui.IconPlus)
	plus.OnClick(func() {
		a.newChatForProject(projectID)
		a.publishUI()
	})
}

// compactBotPicker is the narrow bar's bot list: the same rows the history
// rail draws, in a popover, for windows too narrow to hold the rail.
func (a *App) compactBotPicker() {
	entries := selFunc(a, func() []sidebarBotEntry {
		var all []sidebarBotEntry
		for _, project := range a.projects {
			all = append(all, a.sidebarBotEntriesForProject(project.ID)...)
		}
		return all
	}, func(x, y []sidebarBotEntry) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i].bot.Key() != y[i].bot.Key() || x[i].chat != y[i].chat {
				return false
			}
		}
		return true
	})
	b := ui.ButtonBase().Label("compact bots").Tooltip(i18n.T("Bots", "Bot")).Style(s.Width(24), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
		s.When(sel(a, func() bool { return a.botsPicker }), s.Background(s.Palette.SurfacePressed)),
		s.Hover(s.Background(s.Palette.SurfaceHover)))
	b.Children(func() {
		ui.Icon(jui.IconBot).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted))
	})
	b.OnClick(func() {
		a.botsPicker = !a.botsPicker
		a.publishUI()
	})
	workbenchPopover(b, a.bindBool(&a.botsPicker), func(panel ui.Element) {
		panel.Style(s.Width(228), s.Padding(6), s.Radius(12), s.Overflow(s.Clip))
		ui.Dynamic(func() {
			list := entries.Get()
			if len(list) == 0 {
				ui.Text(i18n.T("No bots", "没有 Bot")).Style(s.FontSize(12), s.Padding(8, 8), s.TextColor(s.Palette.TextMuted))
				return
			}
			for _, entry := range list {
				a.workbenchBotRow(entry.project.ID, entry)
			}
		})
	})
}

// terminalItemKey names a terminal for the tools card's rebuild key.
func terminalItemKey(item *terminalItem) string {
	if item == nil {
		return ""
	}
	return terminalRowKey(item)
}

// selWidth is one column's width: Settings keeps the rail's own 224 so its
// form still fits a narrow window; every other mode uses the history width.
func selWidth(a *App, settings, chat float32) float32 {
	if a.settingsOpen {
		return settings
	}
	return chat
}

// historyRowsKey names the list's structure: which rows, in which order. A
// repaint that leaves it alone must not rebuild the rows, or an open menu
// would close under the pointer.
func historyRowsKey(rows []historyRow) string {
	var b strings.Builder
	for _, r := range rows {
		switch {
		case r.chat != nil:
			b.WriteString("c:" + r.chat.meta.ID)
		case r.bot != nil:
			b.WriteString("b:" + r.bot.bot.Key() + "," + r.bot.name)
		default:
			b.WriteString("p:" + r.projectID + "," + strconv.FormatBool(r.schedules) + "," + strconv.Itoa(r.count))
		}
		b.WriteString("\n")
	}
	return b.String()
}
