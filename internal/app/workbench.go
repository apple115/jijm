package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// The workbench shell: one 224 rail and one page. The legacy sidebar and
// inspector stay reachable through New for their tests while the new shell
// is selected by NewDesktop.
const (
	workbenchRailWidth     float32 = 224
	workbenchChatListWidth float32 = 288
	workbenchBotBoardWidth float32 = 330
)

const (
	workbenchDesk   = "#E8E7E3"
	workbenchCanvas = "#F4F4F1"
)

func workbenchHeadless() bool {
	c := ui.Current()
	return c.TitleBar().Peek() == (ui.TitleBar{})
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
		t.Background = s.Hex(workbenchCanvas)
		t.Surface = s.Hex(workbenchCanvas)
	}
	t.Accent, t.AccentText = base.SurfacePressed, base.Text
	return &t
}

// The rail's row language: one calm gray at rest, ink for the row that is
// open, and a paper pill with a hairline shadow that lifts it off the rail.
// The values are the sidebar's own, so the pages inside the surface keep
// their warmer paper palette.
const (
	sidebarRowRadius = float32(7)
	sidebarInkMuted  = "#6B6F76"
)

func sidebarRowInk(t *ui.Theme, active bool) s.Color {
	if active {
		return t.Text
	}
	if t.Dark {
		return t.TextMuted
	}
	return s.Hex(sidebarInkMuted)
}

func sidebarHoverFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfaceHover
	}
	return s.RGBA(27, 27, 24, 0.05)
}

func sidebarActiveFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.SurfacePressed
	}
	return s.Hex("#FFFFFF")
}

func sidebarActiveRow(t *ui.Theme) s.Attr {
	shadow := s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: s.RGBA(0, 0, 0, 0.06)}
	if t.Dark {
		shadow.Color = s.RGBA(0, 0, 0, 0.35)
	}
	return s.Of(s.Background(sidebarActiveFill(t)), s.Shadow(shadow))
}

func pickerAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = jui.RaisedSurface(base)
	return &t
}

func workbenchPopover(anchor ui.Element, open *ui.Signal[bool], build func(panel ui.Element)) {
	c := ui.Current()
	ui.Popover(anchor, open, func(panel ui.Element) {
		panel.Style(popoverIn, s.Width(228), s.Padding(6), s.Radius(12), s.Overflow(s.Clip), s.Background(jui.RaisedSurface(c.Theme())), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		build(panel)
	})
}

type workbenchPage uint8

const (
	pageChat workbenchPage = iota
	pageBot
	pageGit
	pageGitHub
	pageTerminal
	pageFiles
	pageSchedules
)

// setWorkbenchPage switches the page through the tab model: tool pages open
// or focus their singleton tab, and Chat returns to the active conversation's
// tab (or the newest ordinary chat's).
func (a *App) setWorkbenchPage(p workbenchPage) {
	a.retractWorkbenchPeek()
	if p == pageChat {
		if c := a.active(); c == nil || ChatRoleOf(c.meta) == ChatRoleBot {
			a.ensureWorkbenchChat()
		}
		if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot {
			if tab, ok := a.activeWorkbenchTab(); ok {
				tab.kind = workbenchTabChat
				tab.page = pageChat
				tab.settings = false
				a.workbenchTabs[a.workbenchActiveTab] = tab
			}
			a.settingsOpen = false
			a.applyWorkbenchPage(pageChat)
			a.focusWorkbenchChatTab(c.meta.ID)
			return
		}
		a.applyWorkbenchPage(pageChat)
		return
	}
	a.focusWorkbenchToolTab(p)
}

// applyWorkbenchPage makes p the page shown and runs the side effects its
// panel expects: Git opens its load, GitHub ensures its load, Files ensures a
// read, Terminal checks its panel, Chat and Bot settle on a compatible
// selection.
func (a *App) applyWorkbenchPage(p workbenchPage) {
	if a.workbenchPage == p {
		return
	}
	a.workbenchPage = p
	a.git.open = p == pageGit || p == pageFiles || p == pageGitHub || p == pageTerminal
	if p == pageGit {
		a.inspector.tab = inspectorGit
		a.git.historyTab = true
		a.loadGit()
		a.loadFiles()
	} else if p == pageFiles {
		a.inspector.tab = inspectorFiles
	} else if p == pageGitHub {
		a.inspector.tab = inspectorGitHub
	} else if p == pageTerminal {
		a.inspector.tab = inspectorTerminal
	}
	switch p {
	case pageChat:
		a.ensureWorkbenchChat()
	case pageBot:
		a.ensureWorkbenchBot()
	case pageGitHub:
		a.ensureGitHubLoaded()
	case pageFiles:
		a.ensureFilesLoaded()
	case pageTerminal:
		a.syncWorkbenchTerminalSelection()
		a.syncTerminalPanel()
	case pageSchedules:
		a.ensureSchedulesPage()
	}
}

// workbenchTerminals returns the terminals belonging to the active workbench
// project, or global terminals when no project is selected.
func (a *App) workbenchTerminals() []*terminalItem {
	if pid := strings.TrimSpace(a.selectedProjectID); pid != "" {
		return a.projectTerminalsFor(pid)
	}
	return a.globalTerminals()
}

// terminalInWorkbenchProject reports whether item belongs to the active
// workbench project.
func (a *App) terminalInWorkbenchProject(item *terminalItem) bool {
	if item == nil {
		return false
	}
	return strings.TrimSpace(item.projectID) == strings.TrimSpace(a.selectedProjectID)
}

// syncWorkbenchTerminalSelection keeps the selected terminal scoped to the
// active project: leaving another project's terminal on switch, and selecting
// the active project's first terminal when entering pageTerminal.
func (a *App) syncWorkbenchTerminalSelection() {
	if a.terminals.selected != nil && !a.terminalInWorkbenchProject(a.terminals.selected) {
		a.leaveTerminalPage()
	}
	if a.workbenchPage == pageTerminal && a.terminals.selected == nil {
		if terms := a.workbenchTerminals(); len(terms) > 0 {
			a.selectTerminal(terms[0])
		}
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

// registerWorkbenchShortcuts maps the tab strip: Cmd+1–9 activate by
// position and Cmd+W closes the active tab. Cmd+Shift+I folds the rail.
func (a *App) registerWorkbenchShortcuts() {
	for i := 1; i <= 9; i++ {
		n := i
		key := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}[i-1]
		ui.Shortcut(ui.Cmd, key, func() { a.activateWorkbenchTabNumber(n) })
	}
	ui.Shortcut(ui.Cmd, ui.KeyW, a.closeActiveWorkbenchTab)
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyT, a.reopenClosedWorkbenchTab)
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() { a.cycleWorkbenchTab(-1) })
	ui.Shortcut(ui.Ctrl, ui.KeyTab, func() { a.cycleWorkbenchTab(1) })
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyI, a.toggleSidebar)
}
