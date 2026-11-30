package app

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// workbenchView is the new shell's root: a rail and one page. Settings and
// the archive replace the page area; the rail stays.
func (a *App) workbenchView(c *ui.Context) {
	a.sidebarWidth = workbenchRailWidth
	a.registerWorkbenchShortcuts(c)
	// The page follows the conversation's kind, so a bot opened from a
	// notification lands on the Bot page and a normal chat on Chat.
	switch {
	case a.workbenchPage == pageChat && a.activeBotChat() != nil:
		a.workbenchPage = pageBot
	case a.workbenchPage == pageBot && a.active() != nil && a.activeBotChat() == nil:
		a.workbenchPage = pageChat
	}
	ui.Row(c).FillWidth().FillHeight().Children(func() {
		if !a.sidebarCollapsed {
			a.workbenchRail(c)
		}
		ui.Column(c).Label("workbench page area").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
			if a.settingsOpen {
				a.settingsFrame(c)
				return
			}
			if a.archive.open {
				a.archiveFrame(c)
				return
			}
			a.workbenchPageView(c)
		})
	})
}

func (a *App) workbenchRail(c *ui.Context) {
	t := c.Theme()
	ui.Themed(c, sidebarAppearance(t)).Label("workbench rail").Width(workbenchRailWidth).Shrink(0).
		FillHeight().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
		a.windowCell(c)
		ui.Column(c).Padding(2, 8, 4, 8).Children(func() {
			a.sidebarProjectSwitcher(c)
		})
		ui.Scroll(c).Grow(1).MinHeight(0).Padding(2, 8).Label("workbench rail nav").Children(func() {
			a.workbenchRailNav(c)
		})
		a.sidebarFooter(c)
	})
}

func (a *App) workbenchRailNav(c *ui.Context) {
	a.workbenchRailRow(c, "rail bot", iconBot, "Bot", 0,
		a.workbenchPage == pageBot, func() { a.setWorkbenchPage(pageBot) })
	a.workbenchRailRow(c, "rail chat", iconChat, "Chat", len(a.workbenchChats()),
		a.workbenchPage == pageChat, func() { a.setWorkbenchPage(pageChat) })
	a.workbenchRailRow(c, "rail git", iconGit, "Git", len(a.git.data.Status.Entries),
		a.workbenchPage == pageGit, func() { a.setWorkbenchPage(pageGit) })
	a.workbenchRailRow(c, "rail terminal", iconTerminal, "终端", len(a.terminals.items),
		a.workbenchPage == pageTerminal, func() { a.setWorkbenchPage(pageTerminal) })
	a.workbenchRailRow(c, "rail files", iconFolder, "文件", 0,
		a.workbenchPage == pageFiles, func() { a.setWorkbenchPage(pageFiles) })

	if len(a.terminals.items) > 0 {
		ui.Column(c).Padding(2, 0, 2, 14).Gap(1).Label("rail terminals").Children(func() {
			for _, item := range a.terminals.items {
				a.sidebarTerminalRow(c, item, a.hc != nil)
			}
			a.workbenchNewTerminalRow(c)
		})
	}
}

func (a *App) workbenchRailRow(c *ui.Context, label string, ic *ui.SVG, text string, count int, active bool, fn func()) {
	t := c.Theme()
	color := t.TextMuted
	weight := 400
	if active {
		color, weight = t.Text, 600
	}
	b := ui.ButtonBase(c).Label(label).FillWidth().Height(30).Radius(6).Padding(0, 8).
		Gap(8).AlignItems(ui.Center)
	b.Children(func() {
		ui.Icon(c, ic).FontSize(15).TextColor(color).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).FontWeight(weight).
			TextColor(color).SingleLine().Grow(1).MinWidth(0)
		if count > 0 {
			ui.Text(c, strconv.Itoa(count)).Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(t.TextMuted).SingleLine().Shrink(0)
		}
	})
	switch {
	case active:
		b.Background(sidebarSelectedFill(t))
	case b.Hovered():
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

func (a *App) workbenchNewTerminalRow(c *ui.Context) {
	t := c.Theme()
	b := ui.ButtonBase(c).Label("rail new terminal").FillWidth().Height(26).Radius(6).
		Padding(0, 8).Gap(7).AlignItems(ui.Center).Tooltip("新建终端（⌘T）")
	b.Children(func() {
		ui.Icon(c, iconPlus).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, "新建终端").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
			SingleLine().Grow(1)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.newTerminalFromSidebar()
	}
}

func (a *App) workbenchPageView(c *ui.Context) {
	switch a.workbenchPage {
	case pageBot:
		a.workbenchBotPage(c)
	case pageGit:
		a.workbenchGitPage(c)
	case pageTerminal:
		a.workbenchTerminalPage(c)
	case pageFiles:
		a.workbenchFilesPage(c)
	default:
		a.workbenchChatPage(c)
	}
}

func (a *App) workbenchChatPage(c *ui.Context) {
	t := c.Theme()
	chats := a.workbenchChats()
	ui.Row(c).FillWidth().FillHeight().Children(func() {
		ui.Column(c).Label("workbench chat list").Width(workbenchChatListWidth).Shrink(0).
			FillHeight().BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
			ui.Row(c).Label("workbench chat list header").Height(44).Shrink(0).FillWidth().
				Padding(0, 14).Gap(8).AlignItems(ui.Center).
				BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
				ui.Text(c, "最近会话").FontSize(textSize(textInterface, 1)).FontWeight(600).
					TextColor(t.Text).SingleLine()
				ui.Spacer(c)
				ui.Text(c, strconv.Itoa(len(chats))).Font("monospace").
					FontSize(textSize(textCode, 0)).TextColor(t.TextMuted).SingleLine()
			})
			ui.Scroll(c).Grow(1).MinHeight(0).Padding(6, 8).Label("workbench chat list scroll").
				Children(func() {
					if len(chats) == 0 {
						ui.Text(c, "没有会话").FontSize(textSize(textInterface, 0)).
							TextColor(t.TextMuted).Padding(8, 8)
						return
					}
					for _, chat := range chats {
						a.sidebarChatRow(c, chat, "")
					}
				})
		})
		ui.Column(c).Label("chat pane").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
			a.chatHeader(c)
			a.chatColumnContent(c)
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
		ui.Column(c).Label("bot conversation").Grow(1).MinWidth(0).FillHeight().Clip().Children(func() {
			a.chatHeader(c)
			a.chatColumnContent(c)
		})
		ui.Column(c).Label("bot board column").Width(workbenchBotBoardWidth).Shrink(0).FillHeight().
			BorderWidth(0, 0.5, 0, 0).BorderColor(t.Border).Children(func() {
			a.botBoardCard(c, chat)
		})
	})
}

func (a *App) workbenchGitPage(c *ui.Context) {
	a.git.open = true
	ui.Column(c).Label("workbench git page").FillWidth().FillHeight().Clip().Children(func() {
		a.gitPanelHeader(c)
		a.gitPanelBody(c)
	})
}

func (a *App) workbenchFilesPage(c *ui.Context) {
	a.ensureFilesLoaded()
	ui.Column(c).Label("workbench files page").FillWidth().FillHeight().Clip().Children(func() {
		a.filesPanelView(c)
	})
}

func (a *App) workbenchTerminalPage(c *ui.Context) {
	if a.terminals.selected == nil {
		t := c.Theme()
		ui.Column(c).Label("terminal page empty").FillWidth().FillHeight().Center().Gap(8).
			Children(func() {
				ui.Icon(c, iconTerminal).FontSize(24).TextColor(t.TextMuted).Label("no terminal")
				ui.Text(c, "选择一个终端").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
				a.workbenchNewTerminalRow(c)
			})
		return
	}
	a.terminalPageView(c)
}
