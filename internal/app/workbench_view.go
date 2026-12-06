package app

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/mobilehost"
	jui "jijm/internal/ui"
)

// workbenchView is the shell's root: one continuous title band above the
// rail and one page. Settings and the archive replace the page area; the
// band and the rail stay.
func (a *App) workbenchView(c *ui.Context) {
	a.sidebarWidth = workbenchRailWidth
	if a.sidebarCollapsed {
		a.sidebarWidth = 0
	}
	if a.holdChatList {
		a.chatList.HoldPlace()
		a.holdChatList = false
	}
	if chat := a.active(); chat != nil {
		chat.composer.questionComposing = false
	}
	// The page follows the conversation's kind, so a bot opened from a
	// notification lands on the Bot page and a normal chat on Chat.
	switch {
	case a.workbenchPage == pageChat && a.activeBotChat() != nil:
		a.workbenchPage = pageBot
	case a.workbenchPage == pageBot && a.active() != nil && a.activeBotChat() == nil:
		a.workbenchPage = pageChat
	}
	a.initWorkbenchTabs()
	a.pruneWorkbenchTabs()
	a.reconcileWorkbenchTab()
	a.registerWorkbenchShortcuts(c)
	t := c.Theme()
	toggleHovered := false
	ui.Column(c).Label("workbench base").FillWidth().FillHeight().
		Background(ui.Hex(workbenchCanvas)).Children(func() {
		ui.Column(c).FillWidth().FillHeight().Children(func() {
			a.workbenchBand(c, &toggleHovered)
			a.updateWorkbenchPeek(c, toggleHovered)
			a.workbenchBody(c, t)
		})
	})
}

// workbenchBody is the rail and the page beneath the band. Collapsed, the
// page fills the window and the rail becomes a hover drawer above it.
func (a *App) workbenchBody(c *ui.Context, base *ui.Theme) {
	if !a.sidebarCollapsed {
		ui.Row(c).FillWidth().FillHeight().Children(func() {
			if a.settingsOpen {
				a.settingsRail(c, base)
			} else {
				a.workbenchRail(c, base)
			}
			a.workbenchPageSurface(c, base)
		})
		return
	}
	ui.Column(c).FillWidth().FillHeight().Children(func() {
		a.workbenchPageSurface(c, base)
		a.workbenchPeekDrawer(c, base)
	})
}

// workbenchPageSurface is the one paper page below the band: a rounded card
// with 4 DIP of canvas around its left, right and bottom edges.
func (a *App) workbenchPageSurface(c *ui.Context, base *ui.Theme) {
	_, windowH := c.Size()
	ui.Column(c).Grow(1).MinWidth(0).Height(windowH-workbenchBandHeight).
		Padding(0, workbenchPageInset, workbenchPageInset, workbenchPageInset).Children(func() {
		ui.Themed(c, workbenchPageAppearance(base)).Label("workbench surface").Grow(1).FillHeight().
			Background(base.Background).Radius(12).BorderWidth(0.5).BorderColor(base.Border).Clip().
			Children(func() {
				if a.settingsOpen {
					a.settingsFrame(c)
					return
				}
				if a.archive.open {
					a.archiveFrame(c)
					return
				}
				if _, ok := a.activeWorkbenchTab(); !ok && a.workbenchTabsEmpty {
					workbenchEmptyPage(c)
					return
				}
				a.workbenchPageView(c)
			})
	})
}

// workbenchEmptyPage is what remains after every tab closed: an invitation
// to start a conversation, not an error.
func workbenchEmptyPage(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).FillWidth().FillHeight().Center().Gap(8).Label("workbench empty page").Children(func() {
		ui.Icon(c, iconChat).FontSize(24).TextColor(t.TextMuted)
		ui.Text(c, "No open pages").FontSize(textSize(textInterface, 1)).TextColor(t.TextMuted)
		ui.Text(c, "Press ⌘N for a new chat").FontSize(textSize(textInterface, -0.5)).TextColor(inkTertiaryColor(t))
	})
}

func (a *App) workbenchRail(c *ui.Context, base *ui.Theme) {
	ui.Themed(c, workbenchRailAppearance(base)).Label("workbench rail").
		Width(workbenchRailWidth).Shrink(0).FillHeight().
		Children(func() {
			ui.Column(c).FillWidth().FillHeight().Padding(10).Children(func() {
				a.workbenchRailBody(c)
			})
		})
}

// workbenchRailBody is the rail's content without its frame: the open rail
// and the collapsed peek drawer share it.
func (a *App) workbenchRailBody(c *ui.Context) {
	a.workbenchProjectCard(c)
	ui.Scroll(c).Grow(1).MinHeight(0).Padding(14, 0, 0, 0).
		Label("workbench rail nav").Children(func() {
		a.workbenchRailNav(c)
	})
	a.workbenchRailFooter(c)
	ui.Box(c).FillWidth().Height(10).Shrink(0)
}

// workbenchBand is the one 38 DIP title band above the rail and the page. It
// carries the window controls' room, the sidebar toggle, and the tab strip.
// The strip's left edge is the page surface's: 224 rail + 4 inset when the
// rail is out, and 126 after the collapsed toggle.
func (a *App) workbenchBand(c *ui.Context, toggleHovered *bool) {
	t := c.Theme()
	headless := workbenchHeadless(c)
	bar := c.TitleBar()
	band := ui.Row(c).Label("workbench band").Height(workbenchBandHeight).Shrink(0).
		FillWidth().Padding(0, 12, 0, 16).AlignItems(ui.Center).
		Background(ui.Hex(workbenchCanvas)).DragWindow()
	band.Children(func() {
		// Reserve the native window controls; headless renders the same
		// rhythm so screenshots match the artboard.
		reserve := float32(52)
		if !headless {
			reserve = max(reserve, bar.Left+6-16)
			ui.Box(c).Width(reserve).Shrink(0)
		} else {
			ui.Row(c).Gap(8).Shrink(0).Children(func() {
				for _, def := range []struct {
					label string
					color ui.Color
				}{
					{"window close", ui.Hex("#FF5F57")},
					{"window minimize", ui.Hex("#FEBC2E")},
					{"window zoom", ui.Hex("#28C840")},
				} {
					ui.Box(c).Size(12, 12).Radius(6).Background(def.color).
						BorderWidth(0.5).BorderColor(ui.RGBA(31, 30, 28, 0.12)).Label(def.label)
				}
			})
		}
		ui.Box(c).Width(20).Shrink(0)
		toggle := ui.ButtonBase(c).Size(28, 28).Radius(7).Center().
			Label("workbench sidebar toggle").
			Tooltip("Collapse sidebar")
		if a.sidebarCollapsed {
			toggle.Tooltip("Pin sidebar")
		}
		toggle.Children(func() {
			icon := iconPanelLeftClose
			if a.sidebarCollapsed {
				icon = iconPanelLeftOpen
			}
			ui.Icon(c, icon).FontSize(15).TextColor(t.TextMuted)
		})
		*toggleHovered = toggle.Hovered()
		if toggle.Hovered() {
			toggle.Background(ui.RGBA(33, 32, 28, 0.07))
		}
		if toggle.Clicked() {
			if a.sidebarCollapsed {
				a.toggleSidebar()
				a.peek = workbenchPeekState{}
			} else {
				a.toggleSidebar()
				a.peek = workbenchPeekState{suppress: true}
			}
		}
		stripStart := workbenchTabStart
		if a.sidebarCollapsed {
			stripStart = workbenchTabStartCollapsed
		}
		spacer := stripStart - (16 + reserve + 20 + 28)
		ui.Box(c).Width(max(8, spacer)).Shrink(0)
		ui.ScrollHorizontal(c.Key("workbench tab strip")).Shrink(1).MinWidth(0).
			Height(workbenchBandHeight).Children(func() {
			ui.Row(c).Gap(workbenchTabGap).AlignItems(ui.Center).Children(func() {
				for i := range a.workbenchTabs {
					a.workbenchTabView(c, i)
				}
			})
		})
		search := ui.ButtonBase(c).Size(24, 24).Radius(5).Center().Margin(4, 0, 0, 0).
			Label("sidebar search").Tooltip("搜索（⌘K）").Children(func() {
			ui.Icon(c, jui.IconSearch).FontSize(15).TextColor(t.TextMuted)
		})
		if search.Hovered() {
			search.Background(t.SurfaceHover)
		}
		if search.Clicked() {
			a.openSidebarSearch()
		}
		add := ui.ButtonBase(c).Size(28, 28).Radius(7).Center().Margin(2, 0, 0, 0).
			Label("new tab").Tooltip("New chat")
		add.Children(func() {
			ui.Icon(c, iconPlus).FontSize(14).TextColor(inkTertiaryColor(t))
		})
		if add.Hovered() {
			add.Background(ui.RGBA(33, 32, 28, 0.055))
		}
		if add.Clicked() {
			a.newWorkbenchTab()
		}
	})
}

// workbenchTabView is one equal 170×26 tab: paper while active, quiet sand
// at rest, its close × on hover, and a crimson dot only when a person's
// answer is waiting.
func (a *App) workbenchTabView(c *ui.Context, index int) {
	t := c.Theme()
	tab := a.workbenchTabs[index]
	active := index == a.workbenchActiveTab
	row := ui.Row(c).Width(workbenchTabWidth).
		Height(workbenchTabHeight).Shrink(0).Radius(8).Padding(0, 10).Gap(7).
		AlignItems(ui.Center).Label("workbench tab " + a.workbenchTabLabel(tab)).
		Tooltip(a.workbenchTabLabel(tab))
	bg := ui.Hex("#F3F2F0")
	border := ui.Transparent
	labelColor, iconColor := t.TextMuted, inkTertiaryColor(t)
	if active {
		bg, border = t.Background, t.Border
		labelColor, iconColor = t.Text, t.TextMuted
		row.Shadow(0, 1, 2, 0, ui.RGBA(31, 30, 28, 0.07))
	} else if row.Hovered() {
		bg = ui.RGBA(33, 32, 28, 0.06)
		labelColor = t.Text
	}
	row.Background(bg).BorderWidth(0.5).BorderColor(border)
	label := a.workbenchTabLabel(tab)
	row.Children(func() {
		ui.Icon(c, a.workbenchTabIcon(tab)).FontSize(13).TextColor(iconColor).Shrink(0)
		ui.Text(c, label).FontSize(13).FontWeight(500).TextColor(labelColor).
			SingleLine().Grow(1).MinWidth(0)
		if attention, tip := a.workbenchTabAttention(tab); attention {
			ui.Box(c).Size(5, 5).Radius(2.5).Background(t.Danger).Shrink(0).
				Label("tab attention " + label).Tooltip(tip)
		}
		if row.Hovered() {
			close := ui.ButtonBase(c).Size(16, 16).Radius(4).Center().
				Label("close tab " + label).Tooltip("Close tab")
			close.Children(func() {
				ui.Icon(c, iconClose).FontSize(10).TextColor(inkTertiaryColor(t))
			})
			if close.Hovered() {
				close.Background(ui.RGBA(33, 32, 28, 0.08))
			}
			if close.Clicked() {
				a.closeWorkbenchTab(index)
			}
		}
	})
	if row.Clicked() {
		a.activateWorkbenchTab(index)
	}
}

func (a *App) workbenchProjectCard(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	project, ok := a.selectedProject()
	name := "Ungrouped"
	sub := ""
	count := 0
	if ok {
		name = project.Name
		count = len(a.workbenchChats())
		host := strings.TrimSpace(project.Machine)
		if host == "" {
			host = "Local"
		}
		base := filepath.Base(strings.TrimSpace(project.Path))
		if base == "." || base == "/" {
			base = ""
		}
		sub = host
		if base != "" {
			sub += " · " + base
		}
	}
	b := ui.ButtonBase(c).Label("workbench project card").FillWidth().Height(40).
		Radius(8).Padding(5, 8).Gap(8).AlignItems(ui.Center).
		Background(jui.RaisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 1, 2, 0, ui.RGBA(31, 30, 28, 0.05))
	b.Children(func() {
		ui.Box(c).Size(28, 28).Radius(7).Background(t.Text).Center().Shrink(0).
			Children(func() {
				ui.Icon(c, jui.IconCode).FontSize(15).TextColor(t.Background)
			})
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(textSize(textInterface, 0)).FontWeight(600).
					TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
				if count > 0 {
					ui.Text(c, strconv.Itoa(count)).FontSize(textSize(textInterface, -1)).
						TextColor(jui.InkTertiaryColor(t)).Shrink(0)
				}
			})
			if sub != "" {
				ui.Text(c, sub).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Tooltip(project.Path)
			}
		})
		ui.Icon(c, jui.IconChevronDown).FontSize(11).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
	})
	if b.Hovered() || state.projectPicker {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		state.projectPicker = !state.projectPicker
	}
	workbenchPopover(c, b, &state.projectPicker, func() { a.sidebarProjectPickerPanel(c) })
}

func (a *App) workbenchRailFooter(c *ui.Context) {
	t := c.Theme()
	archived := len(a.archivedChats())
	ui.Column(c).Label("workbench rail footer").FillWidth().Shrink(0).
		Gap(1).Padding(8, 0, 0, 0).Children(func() {
		ui.Box(c).Height(1).FillWidth().Background(t.Border).Margin(0, 8, 8, 8)
		footRow := func(label, text string, icon *ui.SVG, trailing string, fn func()) {
			b := ui.ButtonBase(c).Label(label).FillWidth().Height(26).Radius(6).
				Padding(0, 8).Gap(8).AlignItems(ui.Center)
			b.Children(func() {
				if icon != nil {
					ui.Icon(c, icon).FontSize(14).TextColor(t.TextMuted).Shrink(0)
				}
				ui.Text(c, text).FontSize(12.5).TextColor(t.Text).SingleLine().Grow(1)
				if trailing != "" {
					ui.Text(c, trailing).Font("monospace").FontSize(10.5).
						TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
				}
			})
			if b.Hovered() {
				b.Background(ui.RGBA(33, 32, 28, 0.055))
			}
			if b.Clicked() {
				fn()
			}
		}
		trailing := ""
		if archived > 0 {
			trailing = strconv.Itoa(archived)
		}
		footRow("archive entry", "Archive", iconArchive, trailing, a.openArchive)
		footRow("sidebar settings", "Settings", iconGear, "⌘,", a.openSettings)
		state := "Disconnected · This Mac"
		dot := t.Warning
		if a.conn.Connected() {
			state, dot = "Connected · This Mac", t.Success
		} else if a.conn.Err != nil {
			dot = t.Danger
		}
		_, hint := a.connHint()
		row := ui.Row(c).Label("hc status").Height(24).FillWidth().
			Padding(0, 8).Gap(8).AlignItems(ui.Center).Tooltip(hint)
		row.Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
			ui.Text(c, state).FontSize(12.5).TextColor(t.Text).SingleLine().Grow(1)
			ui.Text(c, a.runningVersion()).Font("monospace").FontSize(10.5).
				TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0).
				Tooltip("jijm " + a.runningVersion())
		})
	})
}

func (a *App) workbenchRailNav(c *ui.Context) {
	a.workbenchRailRow(c, "rail whiteboard", iconGroup, "白板", 0,
		false, false, false, a.openWhiteboard)
	project, hasProject := a.selectedProject()
	a.workbenchBotRailSection(c, project, hasProject)
	a.workbenchRailRow(c, "rail group", iconGroup, "主群组", len(a.group.items),
		a.workbenchPage == pageGroup, false, false, func() { a.setWorkbenchPage(pageGroup) })
	a.workbenchRailRow(c, "rail chat", jui.IconChat, "Chat", len(a.workbenchChats()),
		a.workbenchPage == pageChat, false, true, func() { a.setWorkbenchPage(pageChat) })
	if hasProject {
		a.scheduleEntry(c, project)
	}
	a.workbenchGitRail(c)
	a.workbenchRailRow(c, "rail github", jui.IconGitHub, "GitHub", 0,
		a.workbenchPage == pageGitHub, false, true, func() { a.setWorkbenchPage(pageGitHub) })
	a.workbenchTerminalRailRow(c)
	if terms := a.workbenchTerminals(); len(terms) > 0 {
		keys := make([]string, len(terms))
		for i, item := range terms {
			keys[i] = "sidebar-term:" + terminalRowKey(item)
		}
		tr := a.listExitTransition(c, "rail-terminals:"+a.selectedProjectID, keys, jui.ListRowExitTransition)
		ui.Column(c).Padding(2, 0, 2, 8).Gap(1).Label("rail terminals").Children(func() {
			for _, item := range terms {
				a.sidebarTerminalRow(c, item, a.hc != nil || item.jijmHost != "", tr)
			}
		})
	}
	a.workbenchRailRow(c, "rail files", iconFolder, "Files", 0,
		a.workbenchPage == pageFiles, false, false, func() { a.setWorkbenchPage(pageFiles) })
}

func (a *App) workbenchBotRailSection(c *ui.Context, project Project, hasProject bool) {
	t := c.Theme()
	var entries []sidebarBotEntry
	if hasProject {
		entries = a.sidebarBotEntriesForProject(project.ID)
	}
	active := a.workbenchPage == pageBot
	color := t.TextMuted
	weight := 400
	if active {
		color, weight = t.Text, 600
	}
	row := ui.Row(c).Label("rail bot row").FillWidth().Height(30).Radius(6).
		AlignItems(ui.Center).Gap(2)
	if active && len(entries) == 0 {
		row.Background(t.SurfacePressed)
	}
	row.Children(func() {
		b := ui.ButtonBase(c).Label("rail bot").Grow(1).Height(30).Radius(6).
			Padding(0, 8).Gap(9).AlignItems(ui.Center)
		b.Children(func() {
			ui.Icon(c, jui.IconBot).FontSize(16).TextColor(color).Shrink(0)
			ui.Text(c, "Bot").FontSize(textSize(textInterface, 0)).FontWeight(weight).
				TextColor(color).SingleLine().Grow(1).MinWidth(0)
			if len(entries) > 0 {
				ui.Text(c, strconv.Itoa(len(entries))).Font("monospace").
					FontSize(textSize(textCode, -1)).TextColor(jui.InkTertiaryColor(t)).
					SingleLine().Shrink(0)
			}
			ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
		})
		if b.Hovered() && !(active && len(entries) == 0) {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !active {
			a.setWorkbenchPage(pageBot)
		}
		plus := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().
			Label("rail new bot").Tooltip("新建 Bot").Disabled(a.projectSaving || !hasProject)
		plus.Children(func() {
			ui.Icon(c, jui.IconPlus).FontSize(12).TextColor(t.TextMuted)
		})
		if plus.Hovered() && !a.projectSaving && hasProject {
			plus.Background(t.SurfaceHover)
		}
		if plus.Clicked() {
			a.openNewBotDialog(project.ID)
		}
	})
	if len(entries) == 0 {
		return
	}
	ui.Column(c).Padding(2, 0, 2, 8).Gap(1).Label("rail bots").Children(func() {
		for _, entry := range entries {
			a.workbenchBotRow(c, project.ID, entry)
		}
	})
}

func (a *App) workbenchBotRow(c *ui.Context, projectID string, entry sidebarBotEntry) {
	t := c.Theme()
	bot := entry.bot
	chat := entry.chat
	name := entry.name
	active := a.workbenchPage == pageBot && chat != nil && chat.meta.ID == a.activeChatID
	status, statusInk := a.sidebarBotCardState(t, entry.project, chat)
	if chat != nil && status == "空闲" && a.chatUnread(chat.meta.ID) {
		statusInk = jui.UnreadDotColor(t)
	}
	tip := name
	if status != "" {
		tip += " · " + status
	}
	if instr := strings.TrimSpace(strings.Join(strings.Fields(bot.Instructions), " ")); instr != "" {
		tip += "\n" + botCapRunes(instr, 36)
	}
	nameColor := t.Text
	weight := 400
	if active {
		nameColor, weight = t.Text, 600
	}
	b := ui.ButtonBase(c.Key("wb-bot:"+bot.Key())).Label("bot row "+name).
		FillWidth().Height(28).Radius(6).Padding(0, 8).Gap(7).
		AlignItems(ui.Center).Tooltip(tip)
	b.Children(func() {
		ui.Box(c).Size(20, 20).Radius(6).Shrink(0).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Center().
			Label("bot row avatar " + bot.Key()).Children(func() {
			src, custom := a.botAvatarSource(t, projectID, bot.Key())
			botAvatarGlyph(c, 20, 6, 11, src, custom)
		})
		ui.Text(c, name).FontSize(textSize(textInterface, -0.5)).FontWeight(weight).
			TextColor(nameColor).SingleLine().Grow(1).MinWidth(0)
		if status != "" {
			ui.Box(c).Size(6, 6).Radius(3).Background(statusInk).Shrink(0)
		}
	})
	if active {
		b.Background(jui.SidebarSelectedFill(t))
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("打开").Icon(jui.IconBotMenu).Chosen() {
			a.openBot(projectID, bot.Key())
			a.setWorkbenchPage(pageBot)
		}
		if m.Item("新建 Bot…").Icon(jui.IconPlusMenu).Disabled(a.projectSaving).Chosen() {
			a.openNewBotDialog(projectID)
		}
		m.Separator()
		if m.Item(botAvatarPickLabel).Icon(jui.IconImageMenu).Chosen() {
			a.pickBotAvatar(projectID, bot.Key())
		}
		if a.botAvatarFileExists(projectID, bot.Key()) {
			if m.Item(botAvatarResetLabel).Icon(jui.IconRefreshMenu).Chosen() {
				a.resetBotAvatar(projectID, bot.Key())
			}
		}
		m.Separator()
		if m.Item("重命名 Bot…").Icon(jui.IconPencilMenu).Disabled(a.projectSaving).Chosen() {
			a.openBotRename(projectID, bot.Key(), name)
		}
		m.Separator()
		delBot := m.Item("删除 Bot").Icon(jui.IconTrashMenu).Danger().Disabled(a.projectSaving || bot.Key() == normalizeChatRef(projectID))
		if bot.Key() == normalizeChatRef(projectID) {
			delBot.Tooltip("The project default Bot cannot be deleted")
		}
		if delBot.Chosen() {
			a.requestDeleteBot(projectID, bot.Key())
		}
	})
	if b.Clicked() {
		a.openBot(projectID, bot.Key())
		a.setWorkbenchPage(pageBot)
	}
}

func (a *App) workbenchRailRow(c *ui.Context, label string, ic *ui.SVG, text string, count int,
	active, dot, chevron bool, fn func()) {
	t := c.Theme()
	iconColor := t.TextMuted
	weight := 400
	if active {
		iconColor, weight = t.Text, 600
	}
	b := ui.ButtonBase(c).Label(label).FillWidth().Height(30).Radius(6).Padding(0, 8).
		Gap(9).AlignItems(ui.Center)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(16).TextColor(iconColor).Shrink(0)
		ui.Text(c, text).FontSize(13).FontWeight(weight).
			TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
		if dot {
			ui.Box(c).Size(6, 6).Radius(3).Background(t.Success).Shrink(0)
		}
		if count > 0 {
			ui.Text(c, strconv.Itoa(count)).Font("monospace").FontSize(11).
				TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
		}
		if chevron {
			ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
		}
	})
	switch {
	case active:
		b.Background(t.SurfacePressed)
	case b.Hovered():
		b.Background(ui.RGBA(33, 32, 28, 0.055))
	}
	if b.Clicked() && !active {
		fn()
	}
}

func (a *App) workbenchGitRail(c *ui.Context) {
	a.ensureRailGitRepositories()
	repos := a.gitRailRepositories()
	worktrees := workbenchWorktrees(a.gitRailWorktrees())
	hasWorktrees := len(worktrees) > 0
	multiple := len(repos) > 1 || hasWorktrees
	folded := multiple && a.gitRailFolded()
	a.workbenchGitRailRow(c, multiple, folded)
	if !multiple || folded {
		return
	}
	if len(repos) > 1 {
		for _, path := range repos {
			a.workbenchGitRepoRailRow(c, path, hasWorktrees && samePath(path, a.git.repositories.base.cwd))
			if hasWorktrees && samePath(path, a.git.repositories.base.cwd) {
				a.workbenchGitWorktreeTree(c, worktrees)
			}
		}
		return
	}
	if hasWorktrees {
		mainPath := a.git.repositories.base.cwd
		if mainPath == "" {
			if base, ok := a.gitBaseTarget(); ok {
				mainPath = base.cwd
			}
		}
		a.workbenchGitRepoRailRow(c, mainPath, true)
		a.workbenchGitWorktreeTree(c, worktrees)
	}
}

func (a *App) workbenchGitRailRow(c *ui.Context, multiple, folded bool) {
	t := c.Theme()
	active := a.workbenchPage == pageGit
	color := t.TextMuted
	weight := 400
	if active {
		color, weight = t.Text, 600
	}
	row := ui.Row(c).Label("rail git row").FillWidth().Height(30).Radius(6).
		AlignItems(ui.Center).Gap(2)
	if active {
		row.Background(t.SurfacePressed)
	}
	row.Children(func() {
		b := ui.ButtonBase(c).Label("rail git").Grow(1).Height(30).Radius(6).
			Padding(0, 8).Gap(9).AlignItems(ui.Center)
		b.Children(func() {
			ui.Icon(c, iconGit).FontSize(16).TextColor(color).Shrink(0)
			ui.Text(c, "Git").FontSize(13).FontWeight(weight).
				TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
			if count := len(a.git.data.Status.Entries); count > 0 {
				ui.Text(c, strconv.Itoa(count)).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(jui.InkTertiaryColor(t)).SingleLine().Shrink(0)
			}
			if !multiple {
				ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
			}
		})
		if b.Hovered() && !active {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !active {
			a.setWorkbenchPage(pageGit)
		}
		refresh := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().Label("rail git refresh").
			Tooltip("刷新 Git")
		refresh.Children(func() {
			ui.Icon(c, jui.IconRefresh).FontSize(12).TextColor(t.TextMuted)
		})
		if refresh.Hovered() {
			refresh.Background(t.SurfaceHover)
		}
		if refresh.Clicked() {
			a.refreshGitPanel()
		}
		if !multiple {
			return
		}
		fold := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().Label("rail git fold").
			Tooltip("展开或收起仓库列表")
		fold.Children(func() {
			icon := jui.IconChevronRight
			if !folded {
				icon = jui.IconChevronDown
			}
			ui.Icon(c, icon).FontSize(9).TextColor(jui.InkTertiaryColor(t))
		})
		if fold.Hovered() {
			fold.Background(t.SurfaceHover)
		}
		if fold.Clicked() {
			a.toggleGitRailFold()
		}
	})
}

func (a *App) workbenchGitRepoRailRow(c *ui.Context, path string, hasWorktrees bool) {
	t := c.Theme()
	curWt, hasCurWt := a.currentWorktree()
	inLinkedWt := hasCurWt && !samePath(curWt.Path, path)
	active := a.workbenchPage == pageGit && !inLinkedWt &&
		(a.git.repositories.selected == "" || samePath(a.git.repositories.selected, path))
	color := t.TextMuted
	weight := 400
	if active {
		color, weight = t.Text, 600
	}
	row := ui.Row(c).FillWidth().Height(26).Radius(6).AlignItems(ui.Center).Gap(2)
	if active {
		row.Background(jui.SidebarSelectedFill(t))
	}
	row.Children(func() {
		b := ui.ButtonBase(c).Label("rail repo "+path).Grow(1).Height(26).Radius(6).
			Padding(0, 8, 0, 22).Gap(7).AlignItems(ui.Center).Tooltip(path)
		b.Children(func() {
			ui.Icon(c, jui.IconGitRepo).FontSize(14).TextColor(color).Shrink(0)
			ui.Text(c, gitRailRepoLabel(a.git.repositories.base.cwd, path)).
				FontSize(textSize(textInterface, -0.5)).FontWeight(weight).
				TextColor(color).SingleLine().Grow(1).MinWidth(0)
		})
		if b.Hovered() && !active {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.selectGitRepository(path)
			a.setWorkbenchPage(pageGit)
		}
		if !hasWorktrees {
			return
		}
		wtFolded := a.gitWorktreesFolded()
		fold := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().Label("rail worktrees fold").
			Tooltip("展开或收起 worktree")
		fold.Children(func() {
			ic := jui.IconChevronDown
			if wtFolded {
				ic = jui.IconChevronRight
			}
			ui.Icon(c, ic).FontSize(9).TextColor(jui.InkTertiaryColor(t))
		})
		if fold.Hovered() {
			fold.Background(t.SurfaceHover)
		}
		if fold.Clicked() {
			a.toggleGitWorktreesFold()
		}
	})
}

func (a *App) workbenchGitWorktreeTree(c *ui.Context, worktrees []workbenchWorktree) {
	if a.gitWorktreesFolded() {
		return
	}
	t := c.Theme()
	curWt, hasCurWt := a.currentWorktree()
	ui.Row(c).Label("rail worktree tree").FillWidth().Padding(2, 0, 2, 28).Gap(6).Children(func() {
		ui.Box(c).Width(1).FillHeight().Background(t.Border).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			for _, w := range worktrees {
				w := w
				active := a.workbenchPage == pageGit && hasCurWt && samePath(curWt.Path, w.Path)
				color := t.TextMuted
				weight := 400
				if active {
					color, weight = t.Text, 600
				}
				label := strings.TrimSpace(w.Branch)
				if label == "" {
					label = filepath.Base(filepath.Clean(w.Path))
				}
				b := ui.ButtonBase(c).Label("rail worktree "+w.Path).FillWidth().Height(26).Radius(6).
					Padding(0, 8).Gap(7).AlignItems(ui.Center).Tooltip(w.Path)
				b.Children(func() {
					ui.Icon(c, jui.IconBranch).FontSize(13).TextColor(color).Shrink(0)
					ui.Text(c, label).FontSize(textSize(textInterface, -0.5)).FontWeight(weight).
						TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				})
				switch {
				case active:
					b.Background(jui.SidebarSelectedFill(t))
				case b.Hovered():
					b.Background(t.SurfaceHover)
				}
				if b.Clicked() {
					a.selectGitWorktree(w.Path)
					a.setWorkbenchPage(pageGit)
				}
			}
		})
	})
}

func (a *App) gitWorktreesFolded() bool {
	return a.git.worktreesFolded[gitRailFoldKey(a)]
}

func (a *App) toggleGitWorktreesFold() {
	key := gitRailFoldKey(a)
	if key == "" {
		return
	}
	if a.git.worktreesFolded == nil {
		a.git.worktreesFolded = map[string]bool{}
	}
	a.git.worktreesFolded[key] = !a.git.worktreesFolded[key]
}

func gitRailRepoLabel(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return filepath.Base(path)
}

func (a *App) gitRailFolded() bool {
	return a.git.railFolded[gitRailFoldKey(a)]
}

func (a *App) toggleGitRailFold() {
	key := gitRailFoldKey(a)
	if key == "" {
		return
	}
	if a.git.railFolded == nil {
		a.git.railFolded = map[string]bool{}
	}
	a.git.railFolded[key] = !a.git.railFolded[key]
}

func gitRailFoldKey(a *App) string {
	if a.selectedProjectID != "" {
		return a.selectedProjectID
	}
	return a.git.repositories.base.runID
}

func (a *App) workbenchTerminalRailRow(c *ui.Context) {
	t := c.Theme()
	active := a.workbenchPage == pageTerminal
	color := t.TextMuted
	weight := 400
	if active {
		color, weight = t.Text, 600
	}
	row := ui.Row(c).Label("rail terminal row").FillWidth().Height(30).Radius(6).
		AlignItems(ui.Center).Gap(2)
	if active {
		row.Background(t.SurfacePressed)
	}
	row.Children(func() {
		b := ui.ButtonBase(c).Label("rail terminal").Grow(1).Height(30).Radius(6).
			Padding(0, 8).Gap(9).AlignItems(ui.Center)
		b.Children(func() {
			ui.Icon(c, iconTerminal).FontSize(16).TextColor(color).Shrink(0)
			ui.Text(c, "Terminal").FontSize(13).FontWeight(weight).
				TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
			if count := len(a.workbenchTerminals()); count > 0 {
				ui.Text(c, strconv.Itoa(count)).Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(jui.InkTertiaryColor(t)).SingleLine().Shrink(0)
			}
			ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
		})
		if b.Hovered() && !active {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !active {
			a.setWorkbenchPage(pageTerminal)
		}
		plus := ui.ButtonBase(c).Size(20, 20).Radius(4).Center().
			Label("rail new terminal").Tooltip("New terminal (⌘T)")
		plus.Children(func() {
			ui.Icon(c, jui.IconPlus).FontSize(12).TextColor(t.TextMuted)
		})
		if plus.Hovered() {
			plus.Background(t.SurfaceHover)
		}
		if plus.Clicked() {
			a.newTerminalFromSidebar()
		}
		workbenchPopover(c, plus, &a.terminalsView().picker, func() { a.terminalHostPickerPanel(c) })
	})
}

func (a *App) workbenchPageView(c *ui.Context) {
	switch a.workbenchPage {
	case pageBot:
		a.workbenchBotPage(c)
	case pageGroup:
		a.workbenchGroupPage(c)
	case pageGit:
		a.workbenchGitPage(c)
	case pageGitHub:
		a.workbenchGitHubPage(c)
	case pageTerminal:
		a.workbenchTerminalPage(c)
	case pageFiles:
		a.workbenchFilesPage(c)
	default:
		a.workbenchChatPage(c)
	}
}

func (a *App) workbenchChatRow(c *ui.Context, chat *chatState, tr ui.ElementTransition) {
	t := c.Theme()
	deleting := a.chatDeleting(chat.meta.ID)
	active := !deleting && a.active() == chat
	label := "chat row " + chat.meta.ID
	if deleting {
		label = "chat deleting " + chat.meta.ID
	}
	b := ui.ButtonBase(c.Key("wb-chat:"+chat.meta.ID)).Transition(tr).
		Label(label).FillWidth().Height(46).
		Radius(7).Padding(5, 8).Gap(7).AlignItems(ui.Center)
	b.Children(func() {
		activity, _ := a.chatActivityFor(chat)
		dot := jui.InkTertiaryColor(t)
		attention := false
		switch activity {
		case chatRowWorking:
			dot = t.Success
		case chatRowBlocked, chatRowApproval:
			dot = t.Warning
			attention = true
		case chatRowQuestion:
			dot = t.Danger
			attention = true
		}
		if _, lost := chatOrchAlert(chat); lost {
			dot = t.Danger
			attention = true
		}
		if activity == chatRowIdle && !attention {
			switch {
			case a.remoteChatWorking(chat):
				dot = t.Success
			case a.chatUnread(chat.meta.ID):
				dot = jui.UnreadDotColor(t)
			}
		}
		ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0).
			Label("chat status " + chat.meta.ID)
		title := sidebarChatTitle(chat.meta.Title)
		titleColor := t.Text
		if deleting {
			titleColor = t.TextMuted
		}
		botTag := a.sidebarChatBotLabel(chat)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(400).
					TextColor(titleColor).SingleLine().Shrink(1).MinWidth(0).Tooltip(title)
				if botTag != "" && !deleting {
					a.workbenchChatBotTag(c, chat, botTag)
				}
				ui.Box(c).Grow(1)
				if deleting {
					ui.Text(c, "Deleting").Font("monospace").FontSize(textSize(textCode, -2)).
						TextColor(t.TextMuted).SingleLine().Shrink(0)
				} else if age := sidebarChatAge(chat, time.Now()); age != "" {
					ui.Text(c, age).Font("monospace").FontSize(textSize(textCode, -2)).
						TextColor(jui.InkTertiaryColor(t)).SingleLine().Shrink(0)
				}
			})
			if deleting {
				ui.Text(c, "Deleting…").FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).SingleLine()
			} else {
				ui.Text(c, workbenchChatPreview(chat)).FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
			}
		})
	})
	if deleting {
		b.Opacity(0.55)
		return
	}
	if active {
		b.Background(jui.SidebarSelectedFill(t))
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.ContextMenu(func(m *ui.Menu) { a.sidebarChatMenuItems(m, chat) })
	a.hostRebindPopover(c, b, hostRebindChat, chat.meta.ID)
	if b.Clicked() {
		a.selectChat(chat.meta.ID)
	}
}

// workbenchChatPreview is the row's second line: the newest message. A chat
// with no text yet keeps the line with a placeholder, so the two-line rhythm
// never collapses.
func workbenchChatPreview(chat *chatState) string {
	if chat != nil {
		if text := strings.TrimSpace(mobilehost.ChatPreview(chat.items)); text != "" {
			return text
		}
	}
	return "No messages yet"
}

// workbenchChatBotTag draws the source of a work chat the bot opened: the
// owning bot's face and name, on the title line after the title.
func (a *App) workbenchChatBotTag(c *ui.Context, chat *chatState, name string) {
	t := c.Theme()
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	botID := normalizeChatRef(chat.meta.BotID)
	src, custom := a.botAvatarSource(t, projectID, botID)
	ui.Row(c).Gap(4).Padding(1, 5).Radius(4).Background(t.SurfaceHover).Shrink(0).
		AlignItems(ui.Center).Label("chat bot tag " + name).Children(func() {
		face := ui.Row(c).Width(12).Height(12).Shrink(0)
		face.Children(func() {
			switch {
			case src == nil:
				ui.Icon(c, jui.IconBot).FontSize(8).TextColor(t.TextMuted)
			case custom:
				ui.Image(c, src).Width(11).Height(11).Fit(ui.Cover).Radius(1.5)
			default:
				ui.Image(c, src).Width(10).Height(10).Fit(ui.Contain).Radius(1)
			}
		})
		ui.Text(c, botCapRunes(name, 8)).FontSize(textSize(textInterface, -2)).
			TextColor(t.TextMuted).SingleLine()
	})
}

func (a *App) workbenchChatPage(c *ui.Context) {
	t := c.Theme()
	chats := a.workbenchChats()
	visible := a.workbenchVisibleChats(chats)
	ui.Row(c).FillWidth().FillHeight().Children(func() {
		ui.Column(c).Label("workbench chat list").Width(workbenchChatListWidth).Shrink(0).
			FillHeight().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
			ui.Row(c).Label("workbench chat list header").Height(44).Shrink(0).FillWidth().
				Padding(0, 14).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
				ui.Text(c, "Recent").FontSize(13).FontWeight(600).
					TextColor(t.Text).SingleLine()
				ui.Text(c, strconv.Itoa(len(chats))).Font("monospace").
					FontSize(11).TextColor(inkTertiaryColor(t)).SingleLine()
				ui.Spacer(c)
				filterIcon := iconFilter
				if a.workbenchChatFilterOpen || a.workbenchChatFilter != "" {
					filterIcon = iconClose
				}
				filter := ui.ButtonBase(c).Size(24, 24).Radius(6).Center().
					Label("workbench chat filter button").Tooltip("Filter chats")
				filter.Children(func() {
					ui.Icon(c, filterIcon).FontSize(13).TextColor(t.TextMuted)
				})
				if filter.Hovered() {
					filter.Background(t.SurfaceHover)
				}
				if filter.Clicked() {
					a.workbenchChatFilterOpen = !a.workbenchChatFilterOpen
					if !a.workbenchChatFilterOpen {
						a.workbenchChatFilter = ""
					}
				}
				chip := ui.ButtonBase(c).Height(22).Radius(6).Padding(0, 7).Gap(5).
					AlignItems(ui.Center).Label("unread filter").Tooltip("Show only unread chats")
				chip.BorderWidth(0.5).BorderColor(t.Border)
				chip.Children(func() {
					ui.Box(c).Size(5, 5).Radius(2.5).Background(t.Danger).Shrink(0)
					ui.Text(c, "Unread").FontSize(10.5).TextColor(t.TextMuted).SingleLine()
				})
				if a.workbenchUnreadOnly {
					chip.Background(t.Surface)
				} else if chip.Hovered() {
					chip.Background(t.SurfaceHover)
				}
				if chip.Clicked() {
					a.workbenchUnreadOnly = !a.workbenchUnreadOnly
				}
			})
			if a.workbenchChatFilterOpen {
				ui.Row(c).FillWidth().Height(36).Shrink(0).Padding(4, 10).
					BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
					box := ui.Row(c).FillWidth().Height(26).Radius(6).Padding(0, 8).
						Gap(6).AlignItems(ui.Center).Background(t.SurfaceHover).Children(func() {
						ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
						ui.TextInputBase(c, &a.workbenchChatFilter).Grow(1).MinWidth(0).
							FontSize(12).TextColor(t.Text).Placeholder("Filter chats").
							Label("workbench chat filter").AutoFocus()
					})
					_ = box
				})
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8, 0, 8).Margin(0, 0, 6, 0).Label("workbench chat list scroll").
				Children(func() {
					if len(visible) == 0 {
						ui.Text(c, "No chats").FontSize(13).
							TextColor(t.TextMuted).Padding(8, 8)
						return
					}
					keys := make([]string, len(visible))
					for i, chat := range visible {
						keys[i] = "wb-chat:" + chat.meta.ID
					}
					tr := a.listExitTransition(c, "wb-chat-list:"+a.selectedProjectID, keys, jui.ListRowExitTransition)
					ui.Column(c.Key("wb-chat-list:" + a.selectedProjectID)).FillWidth().Children(func() {
						for _, chat := range visible {
							a.workbenchChatRow(c, chat, tr)
						}
					})
				})
		})
		ui.Column(c).Label("chat pane").Grow(1).MinWidth(0).FillHeight().Clip().
			ObserveInput(a.observeActiveChatInput).Children(func() {
			a.chatHeader(c)
			a.chatColumnContent(c)
		})
	})
}

// workbenchVisibleChats applies the chat list header's own filter and unread
// toggle without touching the rail's project filter.
func (a *App) workbenchVisibleChats(chats []*chatState) []*chatState {
	if a.workbenchChatFilter == "" && !a.workbenchUnreadOnly {
		return chats
	}
	out := make([]*chatState, 0, len(chats))
	for _, chat := range chats {
		if a.workbenchUnreadOnly && !a.chatUnread(chat.meta.ID) {
			continue
		}
		if !workbenchTabMatch(a.workbenchChatFilter, chat) {
			continue
		}
		out = append(out, chat)
	}
	return out
}

func (a *App) workbenchBotBoard(c *ui.Context, chat *chatState) {
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if projectID == "" {
		return
	}
	botID := botChatScopeID(chat)
	project, _ := a.projectByID(projectID)
	projectName := botHeaderProjectName(project, projectID)
	board := a.botProjectBoard(projectID, botID)
	now := time.Now()
	t := c.Theme()
	rows := board.Rows()
	latest := int64(0)
	for _, row := range rows {
		if row.LastActivity > latest {
			latest = row.LastActivity
		}
	}
	ui.Column(c).Label("bot board card").FillWidth().FillHeight().MinHeight(0).Children(func() {
		ui.Row(c).Label("bot board head").FillWidth().Height(52).Padding(0, 14).
			Gap(7).AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
			Children(func() {
				ui.Text(c, "Board").FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text)
				ui.Text(c, projectName).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
					SingleLine().Grow(1).MinWidth(0)
				jui.IconButton(c, jui.IconRefresh, "refresh board", "Refresh board", false, a.refresh)
				jui.IconButton(c, jui.IconGear, "settings", "Settings", false, a.openSettings)
			})
		ui.Row(c).Label("bot board sub").FillWidth().Height(24).Padding(0, 14).
			AlignItems(ui.Center).Children(func() {
			ui.Text(c, strconv.Itoa(len(rows))+" items").FontSize(textSize(textInterface, -2)).
				TextColor(t.TextMuted).SingleLine()
			ui.Spacer(c)
			if latest > 0 {
				ui.Text(c, "Updated "+time.UnixMilli(latest).Local().Format("15:04")).
					FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).SingleLine()
			}
		})
		ui.Scroll(c).Label("bot board scroll").FillWidth().Grow(1).MinHeight(0).
			Padding(4, 10, 8, 10).Children(func() {
			ui.Column(c).FillWidth().Gap(10).Children(func() {
				for _, group := range board.Groups {
					ui.Column(c).FillWidth().Children(func() {
						ui.Row(c).Height(24).Padding(0, 4).Gap(6).AlignItems(ui.Center).
							Label("board group " + group.Key).Children(func() {
							ui.Text(c, group.Title).FontSize(textSize(textInterface, -1.5)).
								TextColor(t.TextMuted).SingleLine()
							ui.Text(c, strconv.Itoa(len(group.Rows))).FontSize(textSize(textInterface, -1.5)).
								TextColor(jui.InkTertiaryColor(t)).SingleLine()
						})
						if len(group.Rows) == 0 {
							ui.Row(c).Height(24).Padding(0, 9).Label("board group empty " + group.Key).
								Children(func() {
									ui.Text(c, "—").FontSize(textSize(textInterface, -1.5)).
										TextColor(jui.InkTertiaryColor(t)).SingleLine()
								})
							return
						}
						for _, row := range group.Rows {
							b := ui.ButtonBase(c).FillWidth().Height(38).Radius(7).
								Padding(0, 9).Gap(7).Label("board row " + row.ChatID).
								Tooltip(botBoardRowTip(row, now)).Children(func() {
								ui.Box(c).Size(6, 6).Radius(3).Shrink(0).
									Background(botBoardDotColor(t, group.Key)).Label("board dot " + row.ChatID)
								ui.Text(c, row.Title).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
									SingleLine().Grow(1).MinWidth(0).Tooltip(row.Title)
								state := row.Status
								if age := botBoardActivityLabel(row.LastActivity, now); age != "" {
									state += " · " + age
								}
								ui.Text(c, state).FontSize(textSize(textInterface, -1.5)).
									TextColor(botBoardStatusColor(t, group.Key)).SingleLine().Shrink(0)
							})
							if botBoardGroupProminent(group.Key) {
								bg := ui.Hex("#FEFBE9")
								if t.Dark {
									bg = t.Warning.Mix(t.Background, 0.90)
								}
								b.Background(bg)
							}
							if b.Hovered() {
								b.Background(t.SurfaceHover)
							}
							if b.Clicked() {
								a.selectChat(row.ChatID)
							}
						}
					})
				}
			})
		})
		ui.Row(c).Label("bot board foot").FillWidth().Height(42).Shrink(0).
			Padding(0, 14).Gap(7).AlignItems(ui.Center).
			BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
			ui.Icon(c, iconTarget).FontSize(13).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "Goals").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
			ui.Spacer(c)
			ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
		})
	})
}

func (a *App) workbenchBotPage(c *ui.Context) {
	chat := a.activeBotChat()
	if chat == nil {
		chatEmptyState(c, "没有 Bot")
		return
	}
	if a.botMemoryVisible(chat) {
		ui.Column(c).Label("bot page").FillWidth().FillHeight().Clip().Children(func() {
			a.chatHeader(c)
			ui.Column(c).Label("bot memory body").Grow(1).MinHeight(0).Children(func() {
				a.botMemorySubview(c)
			})
		})
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().FillHeight().Children(func() {
		ui.Column(c).Label("bot conversation").Grow(1).MinWidth(0).FillHeight().Clip().
			ObserveInput(a.observeActiveChatInput).Children(func() {
			a.chatHeader(c)
			a.chatColumnContent(c)
		})
		ui.Column(c).Label("bot board column").Width(workbenchBotBoardWidth).Shrink(0).FillHeight().
			Background(jui.InspectorSurface(t)).BorderWidth(0, 0, 0, 0.5).BorderColor(t.Border).
			Children(func() {
				a.workbenchBotBoard(c, chat)
			})
	})
}

func (a *App) workbenchGitHeader(c *ui.Context) {
	t := c.Theme()
	st := a.git.data.Status
	branch := strings.TrimSpace(st.Branch)
	if branch == "" {
		branch = "main"
	}
	ui.Row(c).Label("git panel header").Height(44).FillWidth().Padding(0, 16).
		Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			if len(a.git.data.Branches) > 0 {
				a.gitBranchSelector(c)
			} else {
				ui.Icon(c, jui.IconBranch).FontSize(13).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, branch).FontSize(textSize(textInterface, 0)).FontWeight(600).
					TextColor(t.Text).SingleLine().Tooltip("当前分支")
			}
			if len(a.git.data.Worktrees) > 1 {
				a.gitWorktreeSelector(c)
			}
			if st.Ahead > 0 || st.Behind > 0 {
				ui.Text(c, "↑"+strconv.Itoa(st.Ahead)+" ↓"+strconv.Itoa(st.Behind)).
					Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
					SingleLine().Shrink(0)
			}
			ui.Spacer(c)
			a.workbenchGitViewControls(c)
			a.gitSyncControl(c)
			jui.IconButton(c, jui.IconRefresh, "refresh git", "刷新 (⌘R)", false, a.refreshGitPanel)
			more := ui.ButtonBase(c).Size(26, 26).Radius(5).Center().Label("git more").
				Tooltip("更多 Git 操作")
			more.Children(func() { ui.Icon(c, jui.IconMore).FontSize(13).TextColor(t.TextMuted) })
			if more.Hovered() || a.git.moreOpen {
				more.Background(t.SurfaceHover)
			}
			if more.Clicked() {
				a.git.moreOpen = !a.git.moreOpen
			}
			ui.Popover(c, more, &a.git.moreOpen, func() { a.gitMorePanel(c) })
		})
}

func (a *App) workbenchGitHistory(c *ui.Context) {
	t := c.Theme()
	allCommits := a.git.data.Log.Commits
	if len(allCommits) == 0 {
		ui.Text(c, "没有历史").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Padding(10, 12)
		return
	}
	if a.git.historyFilterOpen || a.git.historyFilter != "" {
		ui.Row(c).FillWidth().Height(34).Padding(4, 10).Gap(6).AlignItems(ui.Center).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Height(24).Padding(0, 7).Gap(5).AlignItems(ui.Center).
				Radius(5).Background(t.SurfaceHover).Children(func() {
				ui.Icon(c, jui.IconSearch).FontSize(11).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
				ui.TextInputBase(c, &a.git.historyFilter).Grow(1).MinWidth(0).
					FontSize(textSize(textInterface, -1.5)).TextColor(t.Text).
					Placeholder("搜索提交 (⌘P)").Label("git history filter").AutoFocus()
			})
			gitRowAction(c, jui.IconEsc, "close history filter", "关闭搜索", false, func() {
				a.git.historyFilter = ""
				a.git.historyFilterOpen = false
			})
		})
	}
	commits := a.filteredGitCommits(allCommits)
	if len(commits) == 0 {
		ui.Text(c, "没有匹配的提交").FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).Padding(12, 12)
		return
	}
	now := time.Now()
	ui.Scroll(c).Label("workbench git log").FillWidth().Grow(1).MinHeight(0).
		Padding(6, 8).Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			for i, commit := range commits {
				if day := commitDayLabel(commit.Time, now); day != "" &&
					(i == 0 || day != commitDayLabel(commits[i-1].Time, now)) {
					gitDayCaption(c, day)
				}
				selected := commit.Hash == a.git.selectedCommit.Hash
				row := ui.ButtonBase(c).FillWidth().Height(44).Radius(7).Padding(6, 9).
					Gap(8).AlignItems(ui.Center).Label("commit " + commit.Hash).
					Tooltip(commit.Hash + "\n" + commitTimeTip(commit)).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, commit.Subject).FontSize(textSize(textInterface, -0.5)).
							TextColor(t.Text).SingleLine().MinWidth(0).Tooltip(commit.Subject)
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, commit.Short).Font("monospace").
								FontSize(textSize(textCode, -1.5)).TextColor(jui.InkTertiaryColor(t)).SingleLine()
							ui.Text(c, relativeTime(commit.Time, now)).FontSize(textSize(textInterface, -2)).
								TextColor(jui.InkTertiaryColor(t)).SingleLine()
						})
					})
				})
				switch {
				case selected:
					row.Background(jui.SidebarSelectedFill(t))
				case row.Hovered():
					row.Background(t.SurfaceHover)
				}
				if row.Clicked() {
					a.selectGitCommit(commit)
				}
			}
		})
	})
}

func (a *App) workbenchGitHubPage(c *ui.Context) {
	a.ensureGitHubLoaded()
	ui.Column(c).Label("workbench github page").FillWidth().FillHeight().MinHeight(0).Children(func() {
		a.githubPanelView(c)
	})
}

func (a *App) workbenchGitPage(c *ui.Context) {
	a.git.open = true
	a.workbenchGitShortcuts(c)
	t := c.Theme()
	opsWidth := float32(336)
	ui.Row(c).Label("workbench git page").FillWidth().FillHeight().Children(func() {
		ui.Column(c).Label("git ops").Width(opsWidth).Shrink(0).FillHeight().
			BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).
			Background(jui.InspectorSurface(t)).Children(func() {
			a.workbenchGitTabs(c)
			a.git.split = true
			if a.git.historyTab {
				a.workbenchGitHistory(c)
			} else {
				a.workbenchGitChangesPane(c)
			}
			a.git.split = false
		})
		ui.Column(c).Label("git main").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
			a.workbenchGitHeader(c)
			a.gitActionNotice(c)
			a.workbenchGitFindBar(c)
			ui.Scroll(c).Label("git main scroll").FillWidth().Grow(1).MinHeight(0).
				Padding(12, 16).Children(func() {
				if a.git.historyTab {
					commits := a.git.data.Log.Commits
					if len(commits) == 0 {
						ui.Text(c, "没有历史").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
						return
					}
					commit := a.git.selectedCommit
					if commit.Hash == "" {
						commit = commits[0]
					}
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						ui.Text(c, commit.Subject).FontSize(textSize(textInterface, 3)).FontWeight(600).
							TextColor(t.Text).FillWidth().Tooltip(commit.Subject)
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Text(c, commit.Short).Font("monospace").FontSize(textSize(textCode, -1)).
								TextColor(jui.InkTertiaryColor(t)).SingleLine()
							ui.Text(c, gitAuthor(commit)).FontSize(textSize(textInterface, -1)).
								TextColor(t.TextMuted).SingleLine()
							if commit.Time > 0 {
								ui.Text(c, time.Unix(commit.Time, 0).Format("2006-01-02 15:04")).
									Font("monospace").FontSize(textSize(textCode, -1)).
									TextColor(jui.InkTertiaryColor(t)).SingleLine()
							}
							if commit.Refs != "" {
								ui.Text(c, commit.Refs).FontSize(textSize(textInterface, -1)).
									TextColor(t.TextMuted).SingleLine()
							}
						})
						a.gitPatchSections(c, "")
					})
					return
				}
				entries := a.git.data.Status.Entries
				switch {
				case a.git.allChanges:
					a.gitChangeInlinePatch(c, "全部改动", "")
				case a.git.selectedPath != "":
					a.gitChangeInlinePatch(c, a.git.selectedPath, a.git.selectedPath)
				case len(entries) == 0:
					ui.Text(c, "没有变更").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
				default:
					a.gitChangeInlinePatch(c, entries[0].Path, entries[0].Path)
				}
			})
		})
	})
}

func (a *App) workbenchGitTabs(c *ui.Context) {
	t := c.Theme()
	entries := len(a.git.data.Status.Entries)
	ui.Row(c).Label("git ops tabs").Height(38).FillWidth().Padding(6, 8).
		Gap(2).AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			ui.Row(c).FillWidth().Height(28).Padding(2).Radius(7).
				Background(t.SurfaceHover).Gap(2).Children(func() {
				tab := func(label, text string, count int, selected bool, fn func()) {
					b := ui.ButtonBase(c).Label(label).Grow(1).Height(24).Radius(5).
						Center().Padding(0, 6)
					b.Children(func() {
						ui.Text(c, text).FontSize(textSize(textInterface, -1.5)).SingleLine()
						if count > 0 {
							ui.Text(c, " "+strconv.Itoa(count)).FontSize(textSize(textInterface, -1.5)).
								TextColor(jui.InkTertiaryColor(t)).SingleLine()
						}
					})
					if selected {
						b.Background(jui.RaisedSurface(t)).TextColor(t.Text)
					} else {
						b.TextColor(t.TextMuted)
					}
					if b.Hovered() && !selected {
						b.Background(t.SurfaceHover)
					}
					if b.Clicked() {
						fn()
					}
				}
				tab("git tab changes", "Changes", entries, !a.git.historyTab, func() {
					a.closeGitReview()
					a.git.historyTab = false
				})
				tab("git tab history", "History", 0, a.git.historyTab, func() {
					a.closeGitReview()
					a.git.historyTab = true
				})
			})
		})
}

func (a *App) workbenchFilesPage(c *ui.Context) {
	a.ensureFilesLoaded()
	t := c.Theme()
	ui.Column(c).Label("workbench files page").FillWidth().FillHeight().Children(func() {
		ui.Row(c).Label("files panel").FillWidth().FillHeight().Children(func() {
			ui.Column(c).Label("files tree").Width(260).Shrink(0).FillHeight().
				BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
				a.workbenchFilesTreeHeader(c)
				a.workbenchFilesSearch(c)
				a.workbenchFilesTree(c)
			})
			ui.Column(c).Label("files editor pane").Grow(1).MinWidth(0).FillHeight().Clip().
				Children(func() {
					a.workbenchFilesEditor(c)
				})
		})
	})
}

func (a *App) workbenchFilesTreeHeader(c *ui.Context) {
	t := c.Theme()
	target := a.files.req.target
	root := filepath.Base(target.Root)
	if root == "." || root == "/" {
		root = target.Root
	}
	ui.Row(c).Label("files tree header").Height(44).FillWidth().Padding(0, 14).
		Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			ui.Text(c, "Files").FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text)
			if root != "" {
				ui.Text(c, root).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Shrink(1).Tooltip(target.Root)
			}
			ui.Spacer(c)
			if a.files.loading {
				a.spinner(c, "files tree", t.TextMuted)
			}
			jui.IconButton(c, jui.IconRefresh, "refresh files", "刷新", false, a.retryFiles)
		})
}

func (a *App) workbenchFilesSearch(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(38).Shrink(0).Padding(6, 10).Children(func() {
		box := ui.Row(c).FillWidth().Height(26).Radius(6).Background(t.SurfaceHover).
			Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			ui.Text(c, "Go to file…").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
				SingleLine().Grow(1)
		})
		if box.Hovered() {
			box.Background(t.SurfacePressed)
		}
	})
}

func (a *App) workbenchFilesTree(c *ui.Context) {
	t := c.Theme()
	entries := a.files.data.entries
	dir := a.files.data.dir
	if a.files.data.file != "" && a.files.navigation.dir != "" {
		dir = a.files.navigation.dir
		entries = a.files.navigation.entries
	}
	if dir == "" {
		return
	}
	current := filepath.Dir(a.files.req.file)
	rows := make([]pathEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Name == ".." {
			continue
		}
		rows = append(rows, entry)
	}
	ui.Scroll(c).Label("files tree scroll").FillWidth().Grow(1).MinHeight(0).
		Padding(4, 6).Children(func() {
		ui.Column(c).FillWidth().Gap(1).Children(func() {
			for _, entry := range rows {
				entry := entry
				path := filepath.Join(dir, entry.Name)
				active := !entry.Dir && path == a.files.req.file
				b := ui.ButtonBase(c).Label("files tree row "+entry.Name).FillWidth().
					Height(26).Radius(5).Padding(0, 8).Gap(7).AlignItems(ui.Center).
					Tooltip(path)
				b.Children(func() {
					if entry.Dir {
						ui.Icon(c, jui.IconChevronRight).FontSize(9).TextColor(t.TextMuted).Shrink(0)
						ui.Icon(c, jui.IconFolder).FontSize(13).TextColor(t.TextMuted).Shrink(0)
					} else {
						ui.Box(c).Width(9).Shrink(0)
						ui.Icon(c, jui.IconFile).FontSize(13).TextColor(t.TextMuted).Shrink(0)
					}
					ui.Text(c, entry.Name).Font("monospace").FontSize(textSize(textCode, -0.5)).
						TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				})
				switch {
				case active:
					b.Background(jui.SidebarSelectedFill(t))
				case b.Hovered():
					b.Background(t.SurfaceHover)
				}
				if b.Clicked() {
					if entry.Dir {
						a.enterFilesDir(entry.Name)
					} else {
						a.openFilesFile(entry.Name)
					}
				}
			}
		})
	})
	_ = current
}

func (a *App) workbenchFilesPathBar(c *ui.Context) {
	t := c.Theme()
	path := a.files.req.file
	if path == "" {
		return
	}
	dir := filepath.Dir(path)
	name := filepath.Base(path)
	ui.Row(c).Label("files document head").Height(44).FillWidth().Padding(0, 14).
		Gap(6).AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).
		Children(func() {
			ui.Text(c, filepath.Base(dir)).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
				SingleLine().Shrink(1).MinWidth(0).Tooltip(dir)
			ui.Text(c, "/").FontSize(textSize(textInterface, 0)).TextColor(jui.InkTertiaryColor(t)).Shrink(0)
			ui.Text(c, name).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
				SingleLine().Shrink(1).MinWidth(0).Tooltip(path)
			ui.Spacer(c)
			w := &a.files.workspace
			if w.document.revision != "" {
				if w.dirty() {
					ui.Text(c, "未保存").FontSize(textSize(textInterface, -1.5)).TextColor(t.Warning).SingleLine()
				} else {
					ui.Text(c, "已保存").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).SingleLine()
				}
				jui.IconButton(c, jui.IconCheck, "save file", "保存", !w.dirty() || w.saving, a.saveFilesDocument)
			}
		})
}

func (a *App) workbenchFilesEditor(c *ui.Context) {
	t := c.Theme()
	if a.files.req.target.Root == "" {
		a.filesEmptyState(c)
		return
	}
	if a.files.loading {
		a.filesLoadingView(c)
		return
	}
	if a.files.data.err != "" {
		a.filesErrorState(c)
		return
	}
	if a.files.req.file == "" || a.files.data.file == "" {
		ui.Column(c).FillWidth().FillHeight().Center().Gap(6).Children(func() {
			ui.Icon(c, iconFile).FontSize(24).TextColor(t.TextMuted).Label("files editor empty")
			ui.Text(c, "Select a file").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		return
	}
	a.workbenchFilesPathBar(c)
	a.filesNotices(c)
	if a.files.data.diff != nil {
		a.chatFileDiffView(c)
		return
	}
	if a.files.workspace.document.revision != "" {
		a.filesDocumentView(c)
		return
	}
	a.filesPreviewView(c)
}

func (a *App) workbenchTerminalPage(c *ui.Context) {
	if a.terminals.selected == nil || !a.terminalInWorkbenchProject(a.terminals.selected) {
		t := c.Theme()
		ui.Column(c).Label("terminal page empty").FillWidth().FillHeight().Center().Gap(8).
			Children(func() {
				ui.Icon(c, iconTerminal).FontSize(24).TextColor(t.TextMuted).Label("no terminal")
				ui.Text(c, "Select a terminal").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
		return
	}
	a.terminalPageView(c)
}
