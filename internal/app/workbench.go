package app

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	workbenchRailWidth     float32 = 224
	workbenchBotBoardWidth float32 = 330
)

const (
	workbenchDesk   = jui.HairlineSand
	workbenchCanvas = jui.SandSubtle
)

func workbenchHeadless() bool {
	c := ui.Current()
	return c.TitleBar().Peek() == (ui.TitleBar{})
}

func workbenchPageAppearance(base *ui.Theme) *ui.Theme {
	t := *base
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

const (
	sidebarInkMuted = "#6B6F76"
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

func sidebarBackdrop(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#111110")
	}
	return s.Hex("#EFEEE9")
}

func sidebarActiveRow(t *ui.Theme) s.Attr {
	return s.Of(s.Background(sidebarActiveFill(t)), s.BorderWidth(0.5), s.BorderColor(t.Border))
}

func pickerAppearance(base *ui.Theme) *ui.Theme {
	t := *base
	t.Background = jui.RaisedSurface(base)
	return &t
}

func workbenchPopover(anchor ui.Element, open *ui.Signal[bool], build func(panel ui.Element)) {
	c := ui.Current()
	ui.Popover(anchor, open, func(panel ui.Element) {
		panel.Style(jui.PopoverMotion(), s.Width(228), s.Padding(jui.Space8), s.Radius(jui.RadiusMD), s.Overflow(s.Clip), s.Background(jui.RaisedSurface(c.Theme())), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border))
		build(panel)
	})
}

type workbenchPage uint8

const (
	pageChat workbenchPage = iota
	pageGit
	pageSchedules
)

func (a *App) setWorkbenchPage(p workbenchPage) {
	a.retractWorkbenchPeek()
	a.settingsOpen = false
	if a.archive.open {
		a.closeArchive()
	}
	a.applyWorkbenchPage(p)
}

func (a *App) openChatInWorkbench(id string) {
	if c := a.chatByID(id); c != nil && !a.chatDeleting(id) {
		a.selectChat(id)
		if ChatRoleOf(c.meta) != ChatRoleBot {
			a.setWorkbenchPage(pageChat)
		}
	}
}

func historyChatMatches(query string, c *chatState) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	if c == nil {
		return false
	}
	fields := []string{c.meta.Title, sidebarChatTitle(c.meta.Title), workbenchChatPreview(c)}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func (a *App) applyWorkbenchPage(p workbenchPage) {
	if a.workbenchPage == p {
		return
	}
	a.workbenchPage = p
	switch p {
	case pageSchedules:
		a.ensureSchedulesPage()
	case pageGit:
		a.git.open = true
		a.inspector.tab = inspectorGit
		a.loadGit()
		a.loadFiles()
	default:
		a.ensureWorkbenchChat()
	}
}

func (a *App) workbenchChats() []*chatState {
	pid := a.selectedProjectID
	for _, group := range a.sidebarGroupsForFrame() {
		if group.project.ID == pid {
			return group.chats
		}
	}
	return nil
}

func (a *App) ensureWorkbenchChat() {
	if c := a.active(); c != nil && ChatRoleOf(c.meta) != ChatRoleBot &&
		!chatArchived(c) && c.meta.ProjectID == a.selectedProjectID {
		return
	}
	if chats := a.workbenchChats(); len(chats) > 0 {
		a.selectChat(chats[0].meta.ID)
	}
}

func (a *App) registerWorkbenchShortcuts() {
	ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyI, a.toggleSidebar)
}
