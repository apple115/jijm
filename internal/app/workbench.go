package app

import "github.com/egoist/mygo/ui"

// The workbench shell: one 224 rail and one page. The legacy sidebar and
// inspector stay reachable through New for their tests while the new shell
// is selected by NewDesktop.
const (
	workbenchRailWidth     float32 = 224
	workbenchChatListWidth float32 = 272
	workbenchBotBoardWidth float32 = 330
	workbenchOuterInset    float32 = 12
	workbenchSurfaceInset  float32 = 10
)

const (
	workbenchDesk   = "#DAD9D6" // Radix Sand 6
	workbenchCanvas = "#E9E8E6" // Radix Sand 4
)

func workbenchHeadless(c *ui.Context) bool {
	return c.TitleBar() == (ui.TitleBar{})
}

func workbenchDeskAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	if !base.Dark {
		t.Background = ui.Hex(workbenchDesk)
		t.Surface = ui.Hex(workbenchDesk)
	}
	return &t
}

func workbenchWindowAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	if !base.Dark {
		t.Background = ui.Hex(workbenchCanvas)
		t.Surface = ui.Hex(workbenchCanvas)
	}
	return &t
}

func workbenchPageAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Scrollbar = base.Border.Mix(base.Background, 0.35)
	t.ScrollbarWidth = 4
	return &t
}

func workbenchRailAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	if !base.Dark {
		t.Background = ui.Hex(workbenchCanvas)
		t.Surface = ui.Hex(workbenchCanvas)
	}
	t.Accent, t.AccentText = base.SurfacePressed, base.Text
	return &t
}

type workbenchPage uint8

const (
	pageChat workbenchPage = iota
	pageBot
	pageGit
	pageTerminal
	pageFiles
)

func (p workbenchPage) label() string {
	switch p {
	case pageBot:
		return "Bot"
	case pageGit:
		return "Git"
	case pageTerminal:
		return "终端"
	case pageFiles:
		return "文件"
	default:
		return "Chat"
	}
}

// setWorkbenchPage switches the page and runs the side effects its panel
// expects: Git opens its load, Files ensures a read, Terminal checks its
// panel, Chat and Bot settle on a compatible selection.
func (a *App) setWorkbenchPage(p workbenchPage) {
	if a.workbenchPage == p {
		return
	}
	a.workbenchPage = p
	if p == pageGit {
		a.git.open = true
		a.git.historyTab = true
		a.loadGit()
		a.loadFiles()
	} else {
		a.git.open = false
	}
	switch p {
	case pageChat:
		a.ensureWorkbenchChat()
	case pageBot:
		a.ensureWorkbenchBot()
	case pageFiles:
		a.ensureFilesLoaded()
	case pageTerminal:
		a.syncTerminalPanel()
	}
}

// workbenchChats is the selected project's ordinary conversations, newest
// first. Bot chats belong to the Bot page.
func (a *App) workbenchChats() []*chatState {
	pid := a.selectedProjectID
	for _, group := range a.sidebarGroupsForFrame() {
		if group.project.ID == pid {
			return group.chats
		}
	}
	return nil
}

// ensureWorkbenchChat leaves a compatible conversation alone, otherwise
// selects the project's newest one. A Bot chat never occupies the Chat page.
func (a *App) ensureWorkbenchChat() {
	if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot &&
		!chatArchived(c) && c.meta.ProjectID == a.selectedProjectID {
		return
	}
	if chats := a.workbenchChats(); len(chats) > 0 {
		a.selectChat(chats[0].meta.ID)
	}
}

// ensureWorkbenchBot opens the selected project's primary bot when the
// active conversation is not one of that project's bot chats.
func (a *App) ensureWorkbenchBot() {
	if c := a.activeBotChat(); c != nil && c.meta.ProjectID == a.selectedProjectID {
		return
	}
	entries := a.sidebarBotEntriesForProject(a.selectedProjectID)
	if len(entries) > 0 {
		a.openBot(entries[0].project.ID, entries[0].bot.Key())
	}
}

// registerWorkbenchShortcuts maps the five pages and the rail fold. The old
// inspector chords are not registered in this shell.
func (a *App) registerWorkbenchShortcuts(c *ui.Context) {
	c.OnWindowShortcut(ui.Cmd, ui.Key1, func() { a.setWorkbenchPage(pageChat) })
	c.OnWindowShortcut(ui.Cmd, ui.Key2, func() { a.setWorkbenchPage(pageBot) })
	c.OnWindowShortcut(ui.Cmd, ui.Key3, func() { a.setWorkbenchPage(pageGit) })
	c.OnWindowShortcut(ui.Cmd, ui.Key4, func() { a.setWorkbenchPage(pageTerminal) })
	c.OnWindowShortcut(ui.Cmd, ui.Key5, func() { a.setWorkbenchPage(pageFiles) })
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyI, a.toggleSidebar)
}
