package app

import (
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	cardGap float32 = 5
	// historyWidth is the rail's width. historyScrollGutter is the strip
	// its scrollbar runs in, so the bar has an edge of its own and a row's
	// age and a heading's actions end short of it instead of under it.
	historyWidth        float32 = 294
	historyScrollGutter float32 = 10
	chatToolsWidth      float32 = 376
	toolsMinWidth       float32 = 300
	chatMinWidth        float32 = 400
	chatSidePadding     float32 = 28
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
	return a.git.open && (a.inspector.tab == inspectorGit || a.inspector.tab == inspectorFiles || a.inspector.tab == inspectorAgentChanges)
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
	return a.sidebarCollapsed || a.chatToolsVisible() && width < historyWidth+chatToolsWidth+4*cardGap+440
}

// windowControlInset and windowControlTop place the close button in the
// 42 DIP band. They follow Chrome's taller macOS tab strip rather than the
// 28 DIP native title bar: the group is inset from the rounded corner and
// sits slightly below the band's geometric midline for optical balance with
// the heavy New chat pill. left is where the band's content starts (the
// rail's 10 DIP inset, or the 12 DIP padding of the full-width collapsed
// band).
const (
	windowControlInset float32 = 16
	windowControlTop   float32 = 16
)

func windowButtons(left float32) {
	bar := ui.Current().TitleBar().Peek()
	// Reserve the native window controls and a 6 DIP gap before the next
	// control. Headless draws the same 14 DIP buttons at the same inset so
	// screenshots keep the native geometry.
	reserve := windowControlInset + 60 - left
	if !workbenchHeadless() {
		reserve = max(reserve, bar.Left+6-left)
		ui.Box().Style(s.Width(reserve), s.NoShrink(true))
	} else {
		ui.Box().Style(s.Width(60), s.Height(workbenchBandHeight), s.NoShrink(true), s.Margin(0, 0, 0, windowControlInset-left)).Children(func() {
			ui.Row().Style(s.Gap(6) /* window-control pitch: 14pt buttons on 20pt centers (see windowControlInset) */, s.NoShrink(true), s.Margin(windowControlTop, 0, 0, 0)).Children(func() {
				for _, def := range []struct {
					label string
					color s.Color
				}{
					{"window close", s.Hex("#FF5F57")},
					{"window minimize", s.Hex("#FEBC2E")},
					{"window zoom", s.Hex("#28C840")},
				} {
					ui.Box().Style(s.Width(14), s.Height(14), s.Radius(jui.RadiusSM), s.Background(def.color), s.BorderWidth(0.5), s.BorderColor(s.RGBA(27, 27, 24, 0.12))).Label(def.label)
				}
			})
		})
	}
}

// deskCardWidth is the room left for the chat and tools cards after the
// desk's left and right insets and, when shown, the history rail.
func (a *App) deskCardWidth(window float32) float32 {
	room := window - 2*cardGap
	if !a.historyHidden(window) {
		room -= selWidth(a, workbenchRailWidth, historyWidth) + cardGap
	}
	return room
}

func fitToolsWidth(requested, room float32) float32 {
	return max(toolsMinWidth, min(requested, room-cardGap-chatMinWidth))
}

func (a *App) chatDesk(base *ui.Theme) {
	size := ui.Current().Size()
	compact := sel(a, func() bool { return a.historyHidden(size.Get().Width) })
	tools := sel(a, a.chatToolsVisible)
	a.inspector.toolsWidth = ui.NewSignal(chatToolsWidth)
	dock := sidebarBackdrop(base)
	card := s.Of(s.Background(base.Background), s.Radius(jui.RadiusMD), s.BorderWidth(.5), s.BorderColor(base.Border), s.Overflow(s.Clip), s.Shadow(s.BoxShadow{Y: 4, Blur: 18, Color: s.RGBA(27, 27, 24, .06)}))
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(dock)).Children(func() {
		ui.Show(compact, func() { a.chatDeskBar(true) })
		// The band starts at the window's top edge in both layouts: the
		// rail puts its toolbar there itself, while the collapsed layout has
		// the full-width bar above this row. Every card and the rail sit one
		// cardGap in from the window's left, right and bottom edges, and the
		// cards sit one cardGap below the band.
		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch), s.Padding(0, cardGap, cardGap, cardGap)).Children(func() {
			ui.Show(func() bool { return !compact.Get() }, func() {
				ui.Column().Label("workbench chat list").Style(s.Width(selWidth(a, workbenchRailWidth, historyWidth)), s.NoShrink(true), s.Margin(0, cardGap, cardGap, 0)).Children(func() {
					a.chatDeskBar(false)
					a.deskRail()
				})
			})
			ui.Themed(workbenchPageAppearance(base)).Label("workbench surface").Style(card, s.Grow(1), s.MinWidth(0), s.Margin(cardGap, 0, 0, 0)).Children(a.deskSurface)
			ui.Show(tools, func() {
				room := sel(a, func() float32 { return a.deskCardWidth(size.Get().Width) })
				requested := a.inspector.toolsWidth
				ui.OnCleanup(func() { requested.Set(chatToolsWidth) })
				width := func() float32 { return fitToolsWidth(requested.Get(), room.Get()) }
				chatToolsGrip(base, requested, room)
				ui.Themed(workbenchPageAppearance(base)).Label("chat tools").Style(card, s.Width(width), s.NoShrink(true), s.Margin(cardGap, 0, 0, 0)).Children(a.deskTools)
			})
		})
	})
}

func chatToolsGrip(t *ui.Theme, requested *ui.Signal[float32], room *ui.Memo[float32]) {
	hover, dragging := ui.NewSignal(false), ui.NewSignal(false)
	grip := ui.Box().Label("chat tools resize").KeepFocus().Style(
		s.Width(cardGap), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeEW), s.Margin(cardGap, 0, 0, 0),
	).Tooltip(i18n.T("Drag to resize, double-click to reset", "拖动调整宽度，双击恢复默认"))
	grip.Children(func() {
		ui.Box().Style(s.Width(3), s.Height(36), s.Radius(jui.RadiusXS), s.Background(t.Text.Alpha(.22)),
			s.When(func() bool { return hover.Get() || dragging.Get() }, s.Background(t.Text.Alpha(.55))))
	})
	grip.OnHover(func(in bool) { hover.Set(in) })
	var startX, startWidth float32
	grip.OnPointer(func(ev ui.PointerEvent) {
		switch ev.Kind {
		case ui.PointerPress:
			if ev.Button != 0 {
				return
			}
			if ev.Clicks == 2 {
				requested.Set(chatToolsWidth)
				return
			}
			startX, startWidth = ev.Window.X, fitToolsWidth(requested.Peek(), room.Peek())
			dragging.Set(true)
		case ui.PointerMove:
			if dragging.Peek() {
				requested.Set(fitToolsWidth(startWidth+startX-ev.Window.X, room.Peek()))
			}
		case ui.PointerRelease, ui.PointerCancel:
			dragging.Set(false)
		}
	})
}

func (a *App) chatDeskBar(compact bool) {
	bar := ui.Row().Label("history toolbar").Style(s.Width(s.Fill), s.Height(workbenchBandHeight), s.NoShrink(true), s.Align(s.Center), s.Gap(6) /* band seat: toggle sits 12 right of the traffic lights */).DragWindow()
	left := cardGap
	if compact {
		bar.Style(s.Padding(0, jui.Space12))
		left = 12
	} else {
		// Keep the New chat pill clear of the surface card's corner,
		// which starts a cardGap past the rail and reads as covering
		// the pill's end when the pill runs flush to the rail's edge.
		// Only the right inset: the left keeps the window controls'
		// shared seat at the rail's edge.
		bar.Style(s.Padding(0, jui.Space12, 0, 0))
	}
	bar.Children(func() {
		windowButtons(left)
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
	bar := ui.Row().Style(s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Radius(jui.RadiusMD), s.Background(s.Palette.Text))
	bar.Children(func() {
		hover := s.Hover(s.Background(t.Background.Alpha(.15)))
		b := ui.ButtonBase().Label("new chat").Style(s.Height(26), s.Padding(0, jui.Space8, 0, jui.Space12), s.Gap(jui.Space4), s.Radius(jui.RadiusMD, 0, 0, jui.RadiusMD), s.Align(s.Center), hover)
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
			Style(s.Width(26), s.Height(26), s.Radius(0, jui.RadiusMD, jui.RadiusMD, 0), s.Align(s.Center), s.Justify(s.Center), hover)
		arrow.Children(func() {
			ui.Icon(jui.IconChevronDown).Style(s.FontSize(10), s.TextColor(s.Palette.Background))
		})
		arrow.PopoverMenuButton(func(m *ui.Menu) {
			m.Style(jui.MenuStyle())
			current := a.newChatProjectID()
			add := func(id, name string, icon *ui.SVG) {
				m.Item(name).Icon(jui.MenuIcon(icon)).Checked(id == current).OnClick(func() {
					a.newChatForProject(id)
					a.publishUI()
				})
			}
			add("", generalChatName(), jui.IconChat)
			if projects := a.workProjects(); len(projects) > 0 {
				m.Separator()
				for _, p := range projects {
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
		ui.Column().Label("settings rail").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space12)).Children(func() {
			ui.Text("Settings").Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space8))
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
		return "tools:" + strconv.Itoa(int(a.inspector.tab)) + ":" + strconv.FormatBool(a.git.open)
	})
	ui.DynamicOn(key.Get, func(string) {
		if chat := a.activeBotChat(); chat != nil {
			a.workbenchBotBoard(chat)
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

type historyGroup struct {
	projectID, name string
	schedules       bool
	bots            []sidebarBotEntry
	chats           []*chatState
}

func (a *App) historyGroups() []historyGroup {
	var groups []historyGroup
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
		groups = append(groups, historyGroup{projectID: g.project.ID, name: name, schedules: a.projectHasSchedules(g.project), bots: bots, chats: chats})
	}
	return groups
}

// Keep menus open while individual rows update their selection and activity.
func sameHistoryGroups(x, y []historyGroup) bool {
	return slices.EqualFunc(x, y, sameHistoryGroup)
}

func sameHistoryGroup(a, b historyGroup) bool {
	return a.projectID == b.projectID && a.name == b.name && a.schedules == b.schedules &&
		slices.Equal(a.chats, b.chats) && slices.EqualFunc(a.bots, b.bots, sameSidebarBot)
}

func sameSidebarBot(a, b sidebarBotEntry) bool {
	return a.project.ID == b.project.ID && a.bot.Key() == b.bot.Key() && a.name == b.name &&
		a.chat == b.chat && a.bot.Instructions == b.bot.Instructions &&
		slices.Equal(a.projects, b.projects)
}

func (a *App) chatHistory() {
	t := ui.Current().Theme()
	groups := selFunc(a, a.historyGroups, sameHistoryGroups)
	groupIDs := selFunc(a, func() []string {
		groups := groups.Get()
		ids := make([]string, len(groups))
		for i := range groups {
			ids[i] = groups[i].projectID
		}
		return ids
	}, slices.Equal)
	standalone := selFunc(a, a.standaloneBotEntries, func(x, y []sidebarBotEntry) bool {
		return slices.EqualFunc(x, y, sameSidebarBot)
	})
	filterOpen := sel(a, func() bool { return a.workbenchChatFilterOpen })
	activityOpen := sel(a, func() bool { return a.workbenchActivity })
	chatsView := sel(a, func() bool { return !a.workbenchActivity })
	activityNeeds := sel(a, a.workbenchActivityNeedCount)
	filterSig := a.bindString(&a.workbenchChatFilter)
	historyHighlight := newSlidingListHighlight("history", t, a.activeChatHighlightKey)
	ui.Row().Label("workbench chat list header").DragWindow().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconClock).Label("history icon").Tooltip(i18n.T("Chat history", "历史对话")).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		ui.Text(func() string {
			n := 0
			for _, g := range groups.Get() {
				n += len(g.chats)
			}
			return strconv.Itoa(n)
		}).Style(s.FontSize(11), s.Font("monospace"), s.TextColor(s.Palette.TextMuted))
		ui.Spacer()
		ui.Show(sel(a, func() bool { return a.conn.Err != nil }), func() { a.connDot() })
		ui.Show(sel(a, a.updateAvailable), func() { a.sidebarUpdateHint() })
		ui.DynamicOn(sel(a, func() int { return len(a.archivedChats()) }).Get, func(count int) { a.chatArchiveButton(count) })
		iconButton(iconGear, "settings", i18n.T("Settings", "设置"), false, a.openSettings)
		filter := ui.ButtonBase().Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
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
			if !a.workbenchChatFilterOpen {
				a.setWorkbenchActivity(false)
			}
			a.workbenchChatFilterOpen = !a.workbenchChatFilterOpen
			if !a.workbenchChatFilterOpen {
				a.workbenchChatFilter = ""
				filterSig.Set("")
			}
			a.publishUI()
		})
		chip := ui.ButtonBase().Style(s.Height(22), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
			s.When(activityOpen, sidebarActiveRow(t)),
			s.When(activityOpen, s.BorderColor(s.Palette.Text.Alpha(.16))),
			s.When(func() bool { return !activityOpen.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Label("activity chip").Tooltip(i18n.T("Activity: what needs you, new replies, and running chats", "动态：待你处理、新回复和正在运行的对话"))
		chip.Children(func() {
			ui.Icon(jui.IconActivity).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
				s.When(activityOpen, s.TextColor(s.Palette.Text)))
			ui.Text(i18n.T("Activity", "动态")).Style(s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
				s.When(activityOpen, s.TextColor(s.Palette.Text)))
			ui.Show(sel(a, func() bool { return activityNeeds.Get() > 0 }), func() {
				ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(4), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Warning), s.NoShrink(true))
					ui.Text(func() string { return strconv.Itoa(activityNeeds.Get()) }).
						Style(s.Font("monospace"), s.FontSize(9.5), s.TextColor(s.Palette.Warning), s.SingleLine(true)).
						Label(func() string { return "activity need count " + strconv.Itoa(activityNeeds.Get()) })
				})
			})
		})
		chip.OnClick(func() {
			a.setWorkbenchActivity(!a.workbenchActivity)
			if a.workbenchActivity && a.workbenchChatFilterOpen {
				a.workbenchChatFilterOpen = false
				a.workbenchChatFilter = ""
				filterSig.Set("")
			}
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
			bar := ui.Row().Style(s.Width(s.Fill), s.Height(36), s.NoShrink(true), s.Padding(jui.Space4, jui.Space12), s.BorderColor(s.Palette.
				Border), s.BorderWidth(0, 0, 0.5, 0),
				s.Enter(s.Opacity(0)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut}, Opacity: true}))
			bar.Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(26), s.Radius(jui.RadiusSM), s.Padding(0, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center), s.Background(s.Palette.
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

	ui.Show(activityOpen, func() { a.workbenchActivityView() })
	ui.Show(chatsView, func() { a.sidebarBotsTray(standalone) })
	ui.Show(chatsView, func() {
		tr := a.listExitTransition("history", nil, jui.ListRowExitTransition)
		ui.ScrollView().Label("workbench chat list scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.SpaceTight, historyScrollGutter, 0, 0)).Children(func() {
			list := ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight))
			historyHighlight.setContainer(list)
			list.Children(func() {
				ui.For(groupIDs, func(projectID string) string { return projectID }, func(projectID string) {
					a.historyGroupView(projectID, tr, historyHighlight)
				})
				historyHighlight.box()
			})
		})
	})
}

// historyGroupView is one project's header and its rows. The group, bot and
// chat rows keep their elements as the list changes, so archiving a chat only
// moves its siblings and never replays their entrance.
func (a *App) historyGroupView(projectID string, tr s.Attr, historyHighlight *slidingListHighlight) {
	t := ui.Current().Theme()
	group := selFunc(a, func() historyGroup {
		for _, g := range a.historyGroups() {
			if g.projectID == projectID {
				return g
			}
		}
		return historyGroup{projectID: projectID}
	}, sameHistoryGroup)
	collapsed := sel(a, func() bool { return a.sidebarView().collapsed[projectID] })
	expanded := sel(a, func() bool {
		if cleanName(a.sidebarFilter) != "" || cleanName(a.workbenchChatFilter) != "" {
			return true
		}
		return !a.sidebarView().collapsed[projectID]
	})
	name := sel(a, func() string { return group.Get().name })
	chats := selFunc(a, func() []*chatState { return group.Get().chats }, slices.Equal)
	bots := selFunc(a, func() []sidebarBotEntry { return group.Get().bots }, func(x, y []sidebarBotEntry) bool {
		return slices.EqualFunc(x, y, sameSidebarBot)
	})
	ui.Dynamic(func() {
		g := group.Get()
		isCollapsed := collapsed.Get()
		open := expanded.Get()
		ui.Row().Label("history project "+g.projectID).Style(s.Width(s.Fill), s.Height(26), s.Gap(jui.SpaceTight), s.Padding(jui.SpaceTight, jui.Space4, 0, jui.Space4), s.Align(s.Center)).Children(func() {
			toggle := ui.ButtonBase().Label("project toggle "+g.projectID).
				Tooltip(func() string {
					if isCollapsed {
						return i18n.Tf("Expand %s", "展开 %s", g.name)
					}
					return i18n.Tf("Collapse %s", "折叠 %s", g.name)
				}).
				Style(s.Grow(1), s.MinWidth(0), s.Height(24), s.Padding(0, jui.Space4), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Start),
					s.Hover(s.Background(s.Palette.SurfaceHover)))
			toggle.Children(func() {
				chevron := jui.IconChevronDown
				if !open {
					chevron = jui.IconChevronRight
				}
				ui.Icon(chevron).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				ui.Text(g.name).Style(s.FontSize(11), s.FontWeight(600), s.MinWidth(0), s.MaxWidth(160), s.SingleLine(true), s.TextColor(s.Palette.TextMuted)).Tooltip(g.name)
				if len(g.chats) > 0 {
					ui.Text(strconv.Itoa(len(g.chats))).Style(s.FontSize(10), s.Font("monospace"), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				}
			})
			toggle.OnClick(func() {
				sv := a.sidebarView()
				sv.collapsed[g.projectID] = !sv.collapsed[g.projectID]
				a.publishUI()
			})
			if g.schedules {
				a.projectSchedulesButton(g.projectID)
			}
			a.historyChatActions(g.projectID, func() string { return name.Get() })
		})
	})
	ui.Show(expanded, func() {
		ui.Dynamic(func() {
			entries := bots.Get()
			if len(entries) == 0 {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space4), s.Padding(0, 0, jui.Space4, 0)).Children(func() {
				for _, entry := range entries {
					a.workbenchBotRow(entry, s.Of(s.MaxWidth(historyWidth), s.Background(t.Text.Alpha(.04))), historyHighlight)
				}
			})
		})
		ui.For(chats, func(chat *chatState) string { return chat.meta.ID }, func(chat *chatState) {
			index := slices.Index(chats.Peek(), chat)
			if index < 0 {
				index = 0
			}
			a.workbenchChatRow(chat, tr, historyHighlight, index)
		})
	})
}

func (a *App) sidebarBotsTray(standalone *ui.Memo[[]sidebarBotEntry]) {
	t := ui.Current().Theme()
	collapsed := sel(a, func() bool { return a.sidebarView().collapsedBots["_standalone"] })
	highlight := newSlidingListHighlight("bots-tray", t, a.activeChatHighlightKey)
	ui.Column().Label("bots tray").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(jui.SpaceTight, 0, jui.Space8, 0), s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Dynamic(func() {
			highlight.begin()
			entries := standalone.Get()
			isCollapsed := collapsed.Get()
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, jui.Space4, 0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Label("bots section").Children(func() {
				ui.Text(i18n.T("Bots", "Bot")).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(s.Palette.TextMuted))
				if len(entries) > 0 {
					ui.Text(strconv.Itoa(len(entries))).Style(s.FontSize(10), s.Font("monospace"), s.TextColor(jui.InkTertiaryColor(t)))
				}
				ui.Spacer()
				if len(entries) > 0 {
					ic := jui.IconChevronDown
					tip := i18n.T("Collapse Bots", "收起 Bot 列表")
					if isCollapsed {
						ic = jui.IconChevronRight
						tip = i18n.T("Expand Bots", "展开 Bot 列表")
					}
					toggle := ui.ButtonBase().Label("bots section toggle").Tooltip(tip).
						Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover)))
					toggle.Children(func() {
						ui.Icon(ic).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
					})
					toggle.OnClick(func() {
						sv := a.sidebarView()
						sv.collapsedBots["_standalone"] = !sv.collapsedBots["_standalone"]
						a.publishUI()
					})
				}
				iconButton(iconPlus, "sidebar new standalone bot", i18n.T("New Bot", "新建 Bot"), false, func() {
					a.openNewBotDialog("")
					a.publishUI()
				})
			})
			if !isCollapsed && len(entries) > 0 {
				ui.ScrollView().Label("bots tray scroll").Style(s.Width(s.Fill), s.MaxHeight(160), s.MinHeight(0), s.Padding(jui.SpaceTight, jui.Space4, 0, jui.Space4)).Children(func() {
					list := ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight))
					highlight.setContainer(list)
					list.Children(func() {
						for _, entry := range entries {
							a.workbenchBotRow(entry, s.Width(s.Fill), highlight)
						}
						highlight.box()
					})
				})
			}
		})
	})
}

func (a *App) historyChatActions(projectID string, name func() string) {
	button := func(label string, tip func() string, icon *ui.SVG) ui.Element {
		b := ui.ButtonBase().Label(label).Tooltip(tip).Style(s.Width(20), s.Height(20), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover)))
		b.Children(func() {
			ui.Icon(icon).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		return b
	}
	key := projectID
	if projectID == "" {
		key = "general"
	}
	plus := button("history new chat "+key, func() string {
		return i18n.Tf("New chat in %s", "在%s中新建对话", name())
	}, jui.IconPlus)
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
		return slices.EqualFunc(x, y, sameSidebarBot)
	})
	b := ui.ButtonBase().Label("compact bots").Tooltip(i18n.T("Bots", "Bot")).Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Center),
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
		panel.Style(s.Width(228), s.Padding(jui.Space8), s.Radius(jui.RadiusMD), s.Overflow(s.Clip))
		ui.Dynamic(func() {
			list := entries.Get()
			if len(list) == 0 {
				ui.Text(i18n.T("No bots", "没有 Bot")).Style(s.FontSize(12), s.Padding(jui.Space8, jui.Space8), s.TextColor(s.Palette.TextMuted))
				return
			}
			for _, entry := range list {
				a.workbenchBotRow(entry, s.Width(s.Fill), nil)
			}
		})
	})
}

// selWidth is one column's width: Settings keeps the rail's own 224 so its
// form still fits a narrow window; every other mode uses the history width.
func selWidth(a *App, settings, chat float32) float32 {
	if a.settingsOpen {
		return settings
	}
	return chat
}
