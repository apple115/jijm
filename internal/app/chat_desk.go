package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	cardGap float32 = 5

	historyWidth        float32 = 316
	historyScrollGutter float32 = 10
	// historyChatTitleIndent is the column chat titles align to: the
	// project row's beginning (row Space12 + toggle Space4), where
	// the project name now starts.
	historyChatTitleIndent float32 = jui.Space12 + jui.Space4
	chatToolsWidth         float32 = 520
	toolsMinWidth          float32 = 300
	chatMinWidth           float32 = 400
	chatSidePadding        float32 = 28
)

func (a *App) chatDeskVisible() bool {
	return !a.settingsOpen && !a.archive.open && a.workbenchPage == pageChat
}

func (a *App) chatToolsVisible() bool {
	if a.workbenchPage == pageGit || a.workbenchPage == pageScreenCast || a.assets.activeID != "" {
		return false
	}
	if chat := a.activeBotChat(); chat != nil {
		return !a.botMemoryVisible(chat)
	}
	return a.git.open && (a.inspector.tab == inspectorGit || a.inspector.tab == inspectorFiles || a.inspector.tab == inspectorAgentChanges || a.inspector.tab == inspectorPaper)
}

type deskSurface uint8

const (
	deskChat deskSurface = iota
	deskAsset
	deskSettings
	deskArchive
	deskSchedules
	deskGit
	deskScreenCast
)

type deskSurfaceKey struct {
	mode     deskSurface
	assetID  string
	chatID   string
	botID    string
	bot      bool
	memory   bool
	castHost string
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
	case a.workbenchPage == pageScreenCast:
		return deskScreenCast
	case a.assets.activeID != "":
		return deskAsset
	}
	return deskChat
}

func (a *App) effectiveToolsWidth(requested, room float32) float32 {
	if requested <= 0 {
		requested = chatToolsWidth
	}
	if a.inspector.tab == inspectorPaper && a.activeBotChat() == nil && a.paper.expanded {
		requested = max(requested, room*0.6)
	}
	return fitToolsWidth(requested, room)
}

const (
	deskCompactBreakpoint float32 = 760
	deskToolsDockMinWidth float32 = chatMinWidth + toolsMinWidth + cardGap
	deskUltraNarrowWidth  float32 = 440
)

func (a *App) historyHidden(width float32) bool {
	return a.sidebarCollapsed || width < deskCompactBreakpoint ||
		(a.chatToolsVisible() && width < historyWidth+chatToolsWidth+4*cardGap+440)
}

func (a *App) deskToolsOverlay(window float32) bool {
	return a.deskCardWidth(window) < deskToolsDockMinWidth
}

func (a *App) deskToolsDockedVisible(window float32) bool {
	return a.chatToolsVisible() && !a.deskToolsOverlay(window)
}

func (a *App) deskToolsOverlayVisible(window float32) bool {
	if !a.deskToolsOverlay(window) {
		return false
	}
	if chat := a.activeBotChat(); chat != nil && !a.botMemoryVisible(chat) {
		return a.compactBoardOpen
	}
	return a.chatToolsVisible()
}

const (
	windowControlInset float32 = 16
	windowControlTop   float32 = 16
)

func windowButtons(left float32) {
	bar := ui.Current().TitleBar().Peek()

	reserve := windowControlInset + 60 - left
	if !workbenchHeadless() {
		reserve = max(reserve, bar.Left+6-left)
		ui.Box().Style(s.Width(reserve), s.NoShrink(true))
	} else {
		ui.Box().Style(s.Width(60), s.Height(workbenchBandHeight), s.NoShrink(true), s.Margin(0, 0, 0, windowControlInset-left)).Children(func() {
			ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Margin(windowControlTop, 0, 0, 0)).Children(func() {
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

func (a *App) chatDesk() {
	size := ui.Current().Size()
	compact := sel(a, func() bool { return a.historyHidden(size.Get().Width) })
	dockedTools := sel(a, func() bool { return a.deskToolsDockedVisible(size.Get().Width) })
	overlayTools := sel(a, func() bool { return a.deskToolsOverlayVisible(size.Get().Width) })
	railOverlay := sel(a, func() bool { return a.compactRailOpen && a.historyHidden(size.Get().Width) })
	a.inspector.toolsWidth = ui.NewSignal(float32(0))
	dock := func() s.Color { return sidebarBackdrop(ui.Current().Theme()) }
	card := s.Of(s.Background(s.Palette.Background), s.Radius(jui.RadiusMD), s.BorderWidth(.5), s.BorderColor(s.Palette.Border), s.Overflow(s.Clip), s.Shadow(s.BoxShadow{Y: 4, Blur: 18, Color: s.RGBA(27, 27, 24, .06)}))
	ui.Column().Style(s.Position(s.Relative), s.Width(s.Fill), s.Height(s.Fill), s.Background(dock)).Children(func() {
		ui.Show(compact, func() { a.chatDeskBar(true) })

		ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Align(s.Stretch), s.Padding(0, cardGap, cardGap, cardGap)).Children(func() {
			ui.Show(func() bool { return !compact.Get() }, func() {
				railWidth := sel(a, func() float32 { return selWidth(a, workbenchRailWidth, historyWidth) })
				ui.Column().Label("workbench chat list").Style(s.Width(railWidth.Get), s.NoShrink(true), s.Margin(0, cardGap, cardGap, 0)).Children(func() {
					a.chatDeskBar(false)
					a.deskRail()
				})
			})
			ui.Column().Label("workbench surface").Style(card, s.Grow(1), s.MinWidth(0), s.Margin(cardGap, 0, 0, 0)).Children(a.deskSurface)
			ui.Show(dockedTools, func() {
				room := sel(a, func() float32 { return a.deskCardWidth(size.Get().Width) })
				requested := a.inspector.toolsWidth
				ui.OnCleanup(func() { requested.Set(0) })
				width := func() float32 { return a.effectiveToolsWidth(requested.Get(), room.Get()) }
				a.chatToolsGrip(requested, room)
				ui.Column().Label("chat tools").Style(card, s.Width(width), s.NoShrink(true), s.Margin(cardGap, 0, 0, 0)).Children(a.deskTools)
			})
		})

		ui.Show(railOverlay, func() {
			ui.Box().Label("compact rail scrim").Style(
				s.Position(s.Absolute), s.Top(workbenchBandHeight), s.Left(0), s.Right(0), s.Bottom(0),
				s.ZIndex(25), s.Background(func() s.Color { return jui.DialogScrim(ui.Current().Theme()) }),
			).OnClick(func() {
				a.compactRailOpen = false
				a.publishUI()
			})
			ui.Column().Label("workbench chat list drawer").Style(
				jui.DrawerMotion(),
				s.Position(s.Absolute), s.Top(workbenchBandHeight+cardGap), s.Left(cardGap), s.Bottom(cardGap),
				s.ZIndex(26),
				s.Width(func() float32 { return min(historyWidth, max(240, size.Get().Width-36)) }),
				s.Background(dock), s.Radius(jui.RadiusMD), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Overflow(s.Clip),
			).Children(func() {
				a.deskRail()
			})
		})

		ui.Show(overlayTools, func() {
			ui.Box().Label("compact tools scrim").Style(
				s.Position(s.Absolute), s.Top(workbenchBandHeight), s.Left(0), s.Right(0), s.Bottom(0),
				s.ZIndex(30), s.Background(func() s.Color { return jui.DialogScrim(ui.Current().Theme()) }),
			).OnClick(func() {
				if chat := a.activeBotChat(); chat != nil && !a.botMemoryVisible(chat) {
					a.compactBoardOpen = false
				} else {
					a.git.open = false
				}
				a.publishUI()
			})
			ui.Column().Label("chat tools").Style(
				card, jui.DrawerMotion(),
				s.Position(s.Absolute), s.Top(workbenchBandHeight+cardGap), s.Right(cardGap), s.Bottom(cardGap),
				s.ZIndex(31),
				s.Width(func() float32 { return min(chatToolsWidth, max(260, size.Get().Width-24)) }),
			).Children(a.deskTools)
		})
	})
}

func (a *App) chatToolsGrip(requested *ui.Signal[float32], room *ui.Memo[float32]) {
	hover, dragging := ui.NewSignal(false), ui.NewSignal(false)
	grip := ui.Box().Label("chat tools resize").KeepFocus().Style(
		s.Width(cardGap), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeEW), s.Margin(cardGap, 0, 0, 0),
	).Tooltip(i18n.T("Drag resize · 2× reset", "拖动调整 · 双击重置"))
	grip.Children(func() {
		ui.Box().Style(s.Width(3), s.Height(36), s.Radius(jui.RadiusXS), s.Background(func() s.Color {
			t := ui.Current().Theme()
			if hover.Get() || dragging.Get() {
				return t.Text.Alpha(.55)
			}
			return t.Text.Alpha(.22)
		}))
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
				requested.Set(0)
				return
			}
			startX, startWidth = ev.Window.X, a.effectiveToolsWidth(requested.Peek(), room.Peek())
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
	size := ui.Current().Size()
	bar := ui.Row().Label("history toolbar").Style(s.Width(s.Fill), s.Height(workbenchBandHeight), s.NoShrink(true), s.Align(s.Center), s.Gap(6)).DragWindow()
	left := cardGap
	if compact {
		bar.Style(s.Padding(0, jui.Space12))
		left = 12
	} else {

		bar.Style(s.Padding(0, jui.Space12, 0, 0))
	}
	bar.Children(func() {
		windowButtons(left)
		icon := iconPanelLeftClose
		if compact {
			icon = iconPanelLeftOpen
		}
		iconButton(icon, "workbench sidebar toggle", i18n.T("History", "历史"), false, func() {
			width := a.uiCtx.Size().Peek().Width
			if compact && width < deskCompactBreakpoint {
				a.compactRailOpen = !a.compactRailOpen
				a.publishUI()
				return
			}
			if !compact || a.sidebarCollapsed {
				a.toggleSidebar()
			}
			if compact && a.historyHidden(width) {
				a.toggleGitPanel()
			}
			a.publishUI()
		})
		if compact {
			a.workbenchBandProjectSwitcher()
			a.compactBotPicker()
			showBoardToggle := sel(a, func() bool {
				chat := a.activeBotChat()
				return chat != nil && !a.botMemoryVisible(chat) && a.deskToolsOverlay(size.Get().Width)
			})
			ui.Show(showBoardToggle, func() {
				iconButton(jui.IconBoard, "compact bot board toggle", i18n.T("Board", "看板"), false, func() {
					a.compactBoardOpen = !a.compactBoardOpen
					a.publishUI()
				})
			})
		}
		ui.Spacer()
		a.newChatButton(compact)
	})
}

func generalChatName() string { return i18n.T("Chat", "对话") }

func (a *App) newChatButton(compact bool) {
	size := ui.Current().Size()
	showLabel := sel(a, func() bool { return !compact || size.Get().Width >= deskUltraNarrowWidth })
	bar := ui.Row().Style(s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Radius(jui.RadiusMD), s.Background(s.Palette.Text))
	bar.Children(func() {
		hover := s.Hover(s.Opacity(0.88))
		b := ui.ButtonBase().Label("new chat").Style(s.Height(26), s.Padding(0, jui.Space8, 0, jui.Space12), s.Gap(jui.Space4), s.Radius(jui.RadiusMD, 0, 0, jui.RadiusMD), s.Align(s.Center), hover)
		b.Tooltip(func() string {
			if p, ok := a.projectByID(a.newChatProjectID()); ok {
				return i18n.Tf("New in %s (⌘N)", "新建于 %s (⌘N)", p.Name)
			}
			return i18n.T("New chat (⌘N)", "新建对话 (⌘N)")
		})
		b.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(12), s.TextColor(s.Palette.Background))
			ui.Show(showLabel, func() {
				ui.Text(i18n.T("New chat", "新建对话")).Style(s.FontSize(11.5), s.TextColor(s.Palette.Background), s.SingleLine(true))
			})
		})
		b.OnClick(func() { a.newChat(); a.publishUI() })
		ui.Box().Style(s.Width(1), s.Height(14), s.Background(func() s.Color { return ui.Current().Theme().Background.Alpha(.3) }))
		arrow := ui.ButtonBase().Label("new chat destinations").Tooltip(i18n.T("Choose target", "选择归属")).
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
		a.hostPickerPanel(hostPickerConfig{key: "new chat host", panel: "new chat hosts", heading: i18n.T("Host", "主机"), checkedID: a.defaultChatHostID(), options: a.newChatHostOptions(), onChoose: a.chooseNewChatHost})
	})
}

func (a *App) deskRail() {
	settings := sel(a, func() bool { return a.settingsOpen })
	ui.Show(settings, func() {
		ui.Column().Label("settings rail").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space12)).Children(func() {
			ui.Text(i18n.T("Settings", "设置")).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space8))
			a.settingsRailBody()
		})
	}, func() {
		a.chatHistory()
	})
}

func (a *App) deskSurface() {

	key := sel(a, func() deskSurfaceKey {
		k := deskSurfaceKey{mode: a.deskSurfaceMode(), assetID: a.assets.activeID}
		if a.workbenchPage == pageScreenCast {
			k.castHost = a.screenCastHostID
		}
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
		case deskAsset:
			a.assetPage(k.assetID)
		case deskSettings:
			a.settingsFrame()
		case deskArchive:
			a.archiveFrame()
		case deskSchedules:
			a.scheduleDeskPage()
		case deskGit:
			a.workbenchGitPage()
		case deskScreenCast:
			a.desktopScreenCastPage()
		default:
			if chat := a.active(); chat != nil && (k.bot || k.memory) {
				a.botChatPage(chat)
				return
			}
			a.workbenchChatPage()
		}
	})
}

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
	// key uniquely identifies the group for row identity and collapse
	// state: the project ID, or "general:"+machine for project-less
	// chats (every machine can have its own Chat group).
	key       string
	machine   string
	schedules bool
	bots      []sidebarBotEntry
	chats     []*chatState
	assets    []core.Asset
	inlineKey string
}

func (a *App) historyGroupsForFrame() []historyGroup {
	a.sidebarMemoForFrame()
	inlineKey := ""
	if a.assets.inline.open {
		inlineKey = a.assets.inline.projectID + ":" + a.assets.inline.anchorKey + ":" + a.assets.inline.editingID
	}
	if a.sidebarMemo.historyValid &&
		a.sidebarMemo.historyFilter == a.workbenchChatFilter &&
		a.sidebarMemo.historyInlineKey == inlineKey {
		return a.sidebarMemo.history
	}
	groups := a.historyGroups()
	a.sidebarMemo.history = groups
	a.sidebarMemo.historyFilter = a.workbenchChatFilter
	a.sidebarMemo.historyInlineKey = inlineKey
	a.sidebarMemo.historyValid = true
	return groups
}

func (a *App) historyGroups() []historyGroup {
	var groups []historyGroup
	for _, g := range a.sidebarGroupsForFrame() {
		visible := a.workbenchVisibleChats(g.chats)
		// Project-less chats split by the machine each chat lives on:
		// every machine can have its own Chat group.
		type part struct {
			chats   []*chatState
			machine string
		}
		var parts []part
		if g.project.ID != "" {
			parts = []part{{visible, a.historyMachineKey(g.project)}}
		} else if len(visible) == 0 {
			parts = []part{{visible, "local"}}
		} else {
			index := make(map[string]int)
			for _, c := range visible {
				m := a.chatMachineKey(c)
				if i, ok := index[m]; ok {
					parts[i].chats = append(parts[i].chats, c)
				} else {
					index[m] = len(parts)
					parts = append(parts, part{[]*chatState{c}, m})
				}
			}
		}
		for _, p := range parts {
			bots := a.sidebarBotEntriesForProject(g.project.ID)
			assets := a.projectAllWebAssetsSnapshot(g.project.ID, p.chats)
			inlineKey := ""
			if a.assets.inline.open && a.assets.inline.projectID == g.project.ID {
				inlineKey = a.assets.inline.anchorKey + ":" + a.assets.inline.editingID
			}
			if len(p.chats) == 0 && len(bots) == 0 && len(assets) == 0 && inlineKey == "" {
				continue
			}
			name := g.project.Name
			if name == "" {
				name = generalChatName()
			}
			key := g.project.ID
			if key == "" {
				key = "general:" + p.machine
			}
			groups = append(groups, historyGroup{projectID: g.project.ID, key: key, name: name, machine: p.machine, schedules: a.projectHasSchedules(g.project), bots: bots, chats: p.chats, assets: assets, inlineKey: inlineKey})
		}
	}
	// Projects nest under their machine: group contiguous by machine,
	// keeping each machine's first-appearance order (ungrouped chats
	// lead, so local stays on top as before).
	var order []string
	buckets := make(map[string][]historyGroup)
	for _, g := range groups {
		if _, ok := buckets[g.machine]; !ok {
			order = append(order, g.machine)
		}
		buckets[g.machine] = append(buckets[g.machine], g)
	}
	groups = groups[:0]
	for _, m := range order {
		groups = append(groups, buckets[m]...)
	}
	return groups
}

// historyMachineKey is the sidebar grouping key for a project: its hc
// machine, or the remote host it is bound to.
func (a *App) historyMachineKey(p Project) string {
	if id := a.remoteProjectHostID(p.Machine, p.HostID); id != "" && !a.isLocalHostID(id) {
		return "host:" + id
	}
	return formMachine(p.Machine)
}

// chatMachineKey is the sidebar grouping key for a project-less chat:
// the host it runs on (the paired primary host in mobile mode), or
// local when that host is this device.
func (a *App) chatMachineKey(c *chatState) string {
	id := a.chatHostID(c)
	if id == "" || a.isLocalHostID(id) {
		return "local"
	}
	return "host:" + id
}

// machineHeaderInfo resolves a sidebar machine key to its display name,
// status word, and tooltip.
func (a *App) machineHeaderInfo(key string) (name, status, tip string) {
	if id, ok := strings.CutPrefix(key, "host:"); ok {
		name = a.hostDisplayName(id)
		if name == "" {
			name = id
		}
		if word, t, ok := projectHostStatus(id, a.localDeviceID(), a.hostDisplayName, a.remoteHostStates()); ok {
			return name, word, t
		}
		return name, machineStatusWord("unknown"), name
	}
	name = formMachine(key)
	if name == "local" {
		// machineStatus reports 本机 as both name and status; use the
		// connection state so the pill reads like the other machines.
		state := "disconnected"
		for _, m := range a.machines {
			if m.Name == "local" {
				state = m.State
				break
			}
		}
		// The cached state only refreshes with the hc connection; the
		// embedded local host being known (endpoint or doc store
		// device) means local is up.
		if a.localHostEndpoint != nil || a.localDeviceID() != "" {
			state = "connected"
		}
		word := machineStatusWord(state)
		return i18n.T("Local", "本机"), word, "local\n" + word
	}
	word, tip := a.machineStatus(name)
	return name, word, tip
}

func (a *App) machineHeaderColor(key string) s.Color {
	_, status, _ := a.machineHeaderInfo(key)
	switch status {
	case machineStatusWord("connected"), i18n.T("Online", "在线"):
		return s.Palette.Success
	case machineStatusWord("connecting"):
		return s.Palette.Warning
	case machineStatusWord("needs_login"), machineStatusWord("unreachable"):
		return s.Palette.Danger
	}
	return s.Palette.TextMuted
}

// historyRowIDs flattens the sidebar into machine-header rows ("m:"+key)
// and project rows ("p:"+projectID). Every known machine gets a header —
// machines are always displayed; while filtering, machines without a
// matching group are skipped so results stay scannable.
func (a *App) historyRowIDs() []string {
	groups := a.historyGroupsForFrame()
	present := make(map[string][]string)
	seenOpt := make(map[string]bool)
	for _, m := range a.machineOptions("") {
		seenOpt[m] = true
	}
	var extra []string
	for _, g := range groups {
		if _, ok := present[g.machine]; !ok && !seenOpt[g.machine] {
			extra = append(extra, g.machine)
		}
		present[g.machine] = append(present[g.machine], g.key)
	}
	filtering := cleanName(a.workbenchChatFilter) != "" || cleanName(a.sidebarFilter) != ""
	var rows []string
	appendMachine := func(m string) {
		ids, ok := present[m]
		if !ok && filtering {
			return
		}
		rows = append(rows, "m:"+m)
		for _, id := range ids {
			rows = append(rows, "p:"+id)
		}
	}
	for _, m := range a.machineOptions("") {
		appendMachine(m)
	}
	for _, m := range extra {
		appendMachine(m)
	}
	seenMachine := make(map[string]bool, len(rows))
	for _, row := range rows {
		if m, ok := strings.CutPrefix(row, "m:"); ok {
			seenMachine[m] = true
		}
	}
	for _, state := range a.castRemoteHostStates() {
		if !hostSupportsScreenCast(state.Kind) {
			continue
		}
		m := "host:" + state.HostID
		if seenMachine[m] {
			continue
		}
		rows = append(rows, "m:"+m)
	}
	return rows
}

func sameHistoryGroups(x, y []historyGroup) bool {
	return slices.EqualFunc(x, y, sameHistoryGroup)
}

func sameHistoryGroup(a, b historyGroup) bool {
	return a.projectID == b.projectID && a.key == b.key && a.name == b.name && a.machine == b.machine && a.schedules == b.schedules &&
		a.inlineKey == b.inlineKey &&
		slices.Equal(a.chats, b.chats) &&
		slices.Equal(a.assets, b.assets) &&
		slices.EqualFunc(a.bots, b.bots, sameSidebarBot)
}

func sameSidebarBot(a, b sidebarBotEntry) bool {
	return a.project.ID == b.project.ID && a.bot.Key() == b.bot.Key() && a.name == b.name &&
		a.chat == b.chat && a.bot.Instructions == b.bot.Instructions &&
		slices.Equal(a.projects, b.projects)
}

func (a *App) chatHistory() {
	groups := selFunc(a, a.historyGroupsForFrame, sameHistoryGroups)
	activeChatID := sel(a, func() string {
		if a.assets.activeID != "" || a.workbenchPage == pageScreenCast {
			return ""
		}
		return a.activeChatID
	})
	activeChatSel := ui.NewSelector(activeChatID)
	rowIDs := selFunc(a, a.historyRowIDs, slices.Equal)
	standalone := selFunc(a, a.standaloneBotEntries, func(x, y []sidebarBotEntry) bool {
		return slices.EqualFunc(x, y, sameSidebarBot)
	})
	filterOpen := sel(a, func() bool { return a.workbenchChatFilterOpen })
	activityOpen := sel(a, func() bool { return a.workbenchActivity })
	chatsView := sel(a, func() bool { return !a.workbenchActivity })
	activityNeeds := sel(a, a.workbenchActivityNeedCount)
	filterSig := a.bindString(&a.workbenchChatFilter)
	historyHighlight := newSlidingListHighlight("history", a.activeChatHighlightKey)
	ui.Row().Label("workbench chat list header").DragWindow().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
		ui.Icon(jui.IconClock).Label("history icon").Tooltip(i18n.T("History", "历史")).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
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
			s.Dynamic(func() s.Attr {
				if activityOpen.Get() {
					return sidebarActiveRow(ui.Current().Theme())
				}
				return s.Of()
			}),
			s.When(activityOpen, s.BorderColor(s.Palette.Text.Alpha(.16))),
			s.When(func() bool { return !activityOpen.Get() }, s.Hover(s.Background(s.Palette.SurfaceHover)))).
			Label("activity chip").Tooltip(i18n.T("Pending & running", "待处理与运行中"))
		chip.Children(func() {
			ui.Icon(jui.IconActivity).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true),
				s.When(activityOpen, s.TextColor(s.Palette.Text)))
			ui.Text(i18n.T("Activity", "活动")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true),
				s.When(activityOpen, s.TextColor(s.Palette.Text)))
			ui.Show(sel(a, func() bool { return activityNeeds.Get() > 0 }), func() {
				ui.Row().Style(s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					ui.Box().Style(s.Width(4), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Warning), s.NoShrink(true))
					ui.Text(func() string { return strconv.Itoa(activityNeeds.Get()) }).
						Style(s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"), s.TextColor(s.Palette.Warning), s.SingleLine(true)).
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
		tr := jui.ListRowExitMotion()
		ui.ScrollView().Label("workbench chat list scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.SpaceTight, historyScrollGutter, 0, 0)).Children(func() {
			list := ui.Column().Style(s.Width(s.Fill), s.Gap(jui.SpaceTight))
			historyHighlight.setContainer(list)
			list.Children(func() {
				ui.For(rowIDs, func(rowID string) string { return rowID }, func(rowID string) {
					if machine, ok := strings.CutPrefix(rowID, "m:"); ok {
						a.historyMachineView(machine)
						a.historyMachineCastRow(machine)
						return
					}
					a.historyGroupView(strings.TrimPrefix(rowID, "p:"), groups, rowIDs, activeChatSel, tr, historyHighlight)
				})
				historyHighlight.box()
			})
		})
	})
}

// historyMachineView is the always-visible machine header above its
// projects: machine name plus a status pill (在线/离线/…), like the
// reference sidebars where the machine row never collapses away.
func (a *App) historyMachineView(key string) {
	nameText := sel(a, func() string { name, _, _ := a.machineHeaderInfo(key); return name })
	statusText := sel(a, func() string { _, status, _ := a.machineHeaderInfo(key); return status })
	ui.Row().Label("history machine "+key).Style(s.Width(s.Fill), s.Height(28), s.Padding(jui.Space12, jui.Space4, jui.SpaceTight, jui.Space4), s.Gap(jui.Space4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(jui.IconServer).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(nameText).
			Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.NoShrink(true)).
			Tooltip(func() string { _, _, tip := a.machineHeaderInfo(key); return tip })
		if hostID, ok := strings.CutPrefix(key, "host:"); ok {
			if state, found := a.castRemoteHostState(hostID); found {
				ui.Text(remoteHostKindLabel(state.Kind)).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			}
		}
		pill := ui.Row().Label("history machine status "+key).Style(s.Height(18), s.Padding(0, jui.Space4), s.Radius(jui.RadiusMD), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Align(s.Center), s.Gap(jui.Space4), s.NoShrink(true))
		pill.Children(func() {
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(func() s.Color { return a.machineHeaderColor(key) }), s.NoShrink(true))
			ui.Text(statusText).
				Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(func() s.Color { return a.machineHeaderColor(key) }), s.SingleLine(true), s.NoShrink(true))
		})
		pill.Tooltip(func() string { _, _, tip := a.machineHeaderInfo(key); return tip })
		ui.Spacer()
		// New general chat on this machine (chats bind to hosts, so
		// named hc machines use their projects' + instead).
		chatHere := key == "local" || strings.HasPrefix(key, "host:")
		iconButton(iconPlus, "history machine new chat "+key, i18n.T("New chat on this machine", "在这台机器上新建对话"), !chatHere, func() {
			a.newChatForHistoryGroup(historyGroup{key: "general:" + key, machine: key})
			a.publishUI()
		})
	})
}

func (a *App) historyGroupView(groupKey string, groups *ui.Memo[[]historyGroup], groupIDs *ui.Memo[[]string], activeSel *ui.Selector[string], tr s.Attr, historyHighlight *slidingListHighlight) {
	group := ui.NewMemoFunc(func() historyGroup {
		for _, g := range groups.Get() {
			if g.key == groupKey {
				return g
			}
		}
		return historyGroup{key: groupKey}
	}, sameHistoryGroup)
	collapsed := sel(a, func() bool { return a.sidebarView().collapsed[groupKey] })
	expanded := sel(a, func() bool {
		if cleanName(a.sidebarFilter) != "" || cleanName(a.workbenchChatFilter) != "" {
			return true
		}
		return !a.sidebarView().collapsed[groupKey]
	})
	name := sel(a, func() string { return group.Get().name })
	projID := sel(a, func() string { return group.Get().projectID })
	chats := selFunc(a, func() []*chatState { return group.Get().chats }, slices.Equal)
	bots := selFunc(a, func() []sidebarBotEntry { return group.Get().bots }, func(x, y []sidebarBotEntry) bool {
		return slices.EqualFunc(x, y, sameSidebarBot)
	})
	ui.Dynamic(func() {
		g := group.Get()
		isCollapsed := collapsed.Get()
		open := expanded.Get()
		ui.Row().Label("history project "+g.key).Style(s.Width(s.Fill), s.Height(32), s.Gap(jui.SpaceTight), s.Padding(0, jui.Space4, 0, jui.Space12), s.Align(s.Center)).Children(func() {
			toggle := ui.ButtonBase().Label("project toggle "+g.key).
				Tooltip(func() string {
					if isCollapsed {
						return i18n.Tf("Expand %s", "展开 %s", g.name)
					}
					return i18n.Tf("Collapse %s", "折叠 %s", g.name)
				}).
				Style(s.Position(s.Relative), s.Grow(1), s.MinWidth(0), s.Height(30), s.Padding(0, jui.Space4), s.Gap(jui.Space4), s.Radius(jui.RadiusSM), s.Align(s.Center), s.Justify(s.Start),
					s.Hover(s.Background(s.Palette.SurfaceHover)))
			toggle.Group()
			toggle.Children(func() {
				// Name at the row's beginning, collapse chevron at the
				// end of the name (after the count), not a leading slot.
				ui.Text(g.name).Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.MinWidth(0), s.MaxWidth(176), s.SingleLine(true), s.TextColor(s.Palette.TextMuted)).Tooltip(g.name)
				if len(g.chats) > 0 {
					ui.Text(strconv.Itoa(len(g.chats))).Style(s.FontSize(textSize(textInterface, 0)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
				}
				chevron := jui.IconChevronDown
				if !open {
					chevron = jui.IconChevronRight
				}
				ui.Icon(chevron).Label("project chevron "+g.key).Style(s.FontSize(11), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
				// Row-end actions stay hidden until this row is hovered/focused;
				// a gradient scrim in the hover color melts them into the row
				// instead of seating them in a solid block (same as chat rows).
				reveal := chatRowReveal(a.mobileMode)
				end := s.Palette.SurfaceHover
				fade := ui.LinearGradient{Angle: 90, Stops: []ui.GradientStop{
					{Color: end.Alpha(0), At: 0},
					{Color: end.Alpha(0), At: .35},
					{Color: end, At: .7},
					{Color: end, At: 1},
				}}
				ui.Box().Label("project row scrim "+g.key).Style(
					s.Position(s.Absolute), s.Right(0), s.Top(0), s.Bottom(0), s.Width(96), s.Radius(0, jui.RadiusSM, jui.RadiusSM, 0),
					ui.GradientFill(fade), reveal,
				).PassThrough(true).AccessHidden(true)
				ui.Row().Label("project row actions "+g.key).Style(
					s.Position(s.Absolute), s.Right(6), s.Top(0), s.Bottom(0),
					s.Align(s.Center), s.Gap(jui.SpaceTight), reveal,
				).Children(func() {
					if g.schedules {
						a.projectSchedulesButton(g.projectID)
					}
					a.historyChatActions(g, func() string { return name.Get() })
				})
			})
			toggle.OnClick(func() {
				sv := a.sidebarView()
				sv.collapsed[g.key] = !sv.collapsed[g.key]
				a.publishUI()
			})
		})
	})
	ui.Show(expanded, func() {
		a.webAssetProjectSection(projID.Get())
		ui.Dynamic(func() {
			entries := bots.Get()
			if len(entries) == 0 {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space4), s.Padding(0, 0, jui.Space4, 0)).Children(func() {
				for _, entry := range entries {
					a.workbenchBotRow(entry, s.Of(s.MaxWidth(historyWidth), s.Background(func() s.Color { return ui.Current().Theme().Text.Alpha(.04) })), historyHighlight)
				}
			})
		})
		ui.For(chats, func(chat *chatState) string { return chat.meta.ID }, func(chat *chatState) {
			index := slices.Index(chats.Peek(), chat)
			if index < 0 {
				index = 0
			}
			a.workbenchChatRow(chat, tr, historyHighlight, index, activeSel)
			a.webAssetChatSection(chat.meta.ID)
		})
	})
}

func (a *App) sidebarBotsTray(standalone *ui.Memo[[]sidebarBotEntry]) {
	collapsed := sel(a, func() bool { return a.sidebarView().collapsedBots["_standalone"] })
	highlight := newSlidingListHighlight("bots-tray", a.activeChatHighlightKey)
	ui.Column().Label("bots tray").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(jui.SpaceTight, 0, jui.Space16, 0)).Children(func() {
		ui.Dynamic(func() {
			highlight.begin()
			entries := standalone.Get()
			isCollapsed := collapsed.Get()
			ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Padding(0, jui.Space4, 0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Label("bots section").Children(func() {
				ui.Text(i18n.T("Bots", "Bot")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.TextMuted))
				if len(entries) > 0 {
					ui.Text(strconv.Itoa(len(entries))).Style(s.FontSize(textSize(textInterface, -1)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }))
				}
				ui.Spacer()
				if len(entries) > 0 {
					ic := jui.IconChevronDown
					tip := i18n.T("Hide Bots", "收起 Bot")
					if isCollapsed {
						ic = jui.IconChevronRight
						tip = i18n.T("Show Bots", "展开 Bot")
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

// newChatForHistoryGroup creates a chat in the group the user clicked:
// project-less groups create on their own machine instead of landing
// on the default host.
func (a *App) newChatForHistoryGroup(g historyGroup) {
	if g.projectID != "" {
		a.newChatForProject(g.projectID)
		return
	}
	if id, ok := strings.CutPrefix(g.machine, "host:"); ok {
		a.newChatWithHost("", id)
		return
	}
	if id := a.localExecutionHostID(); id != "" {
		a.newChatWithHost("", id)
		return
	}
	a.newChatForProject("")
}

func (a *App) historyChatActions(g historyGroup, name func() string) {
	projectID := g.projectID
	button := func(label string, tip func() string, icon *ui.SVG) ui.Element {
		b := ui.ButtonBase().Label(label).Tooltip(tip).Style(s.Width(24), s.Height(24), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover)))
		b.Children(func() {
			ui.Icon(icon).Style(s.FontSize(14), s.TextColor(s.Palette.TextMuted))
		})
		return b
	}
	key := projectID
	if projectID == "" {
		key = "general:" + g.machine
	}
	if projectID != "" {
		addDesktop := button("history add remote desktop "+key, func() string {
			return i18n.Tf("New desktop · %s", "新建桌面 · %s", name())
		}, jui.IconMonitor)
		addDesktop.OnClick(func() {
			a.openAssetInlineAddForProject(projectID, core.AssetKindRDP)
		})
		addWeb := button("history add web "+key, func() string {
			return i18n.Tf("New web · %s", "新建网页 · %s", name())
		}, jui.IconGlobe)
		addWeb.OnClick(func() {
			a.createQuickWebAssetForProject(projectID)
		})
	}
	plus := button("history new chat "+key, func() string {
		if projectID == "" {
			return i18n.T("New chat", "新建对话")
		}
		return i18n.Tf("New · %s", "新建 · %s", name())
	}, jui.IconPlus)
	plus.OnClick(func() {
		a.newChatForHistoryGroup(g)
		a.publishUI()
	})
}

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
				ui.Text(i18n.T("No bots", "暂无 Bot")).Style(s.FontSize(12), s.Padding(jui.Space8, jui.Space8), s.TextColor(s.Palette.TextMuted))
				return
			}
			for _, entry := range list {
				a.workbenchBotRow(entry, s.Width(s.Fill), nil)
			}
		})
	})
}

func selWidth(a *App, settings, chat float32) float32 {
	if a.settingsOpen {
		return settings
	}
	return chat
}
