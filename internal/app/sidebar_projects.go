package app

import (
	"fmt"
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Every sidebar row shares one geometry: a 16 DIP icon cell, a 32 DIP
// row, and one indentation step for a chat under its project.
const (
	sidebarRowHeight float32 = 32
	sidebarIconCell  float32 = 16
	sidebarRowIndent float32 = 18
)

type sidebarProjectGroup struct {
	project Project
	chats   []*chatState
}

// sidebarNavItem is one row the filter's arrow keys can open.
type sidebarNavItem struct {
	chatID string
	runID  string
}

// sidebarViewState is the sidebar's transient state: which projects are
// folded, whether Cmd+K still has to hand the filter the keyboard, and
// where the filter's arrows have put the choice.
type sidebarViewState struct {
	collapsed   map[string]bool
	filterFocus bool
	nav         []sidebarNavItem
	navIdx      int
	navOn       bool
}

func (a *App) sidebarView() *sidebarViewState {
	if a.sidebarState.collapsed == nil {
		a.sidebarState.collapsed = make(map[string]bool)
		a.sidebarState.navIdx = -1
	}
	return &a.sidebarState
}

// resetNav starts a frame's visible list. Projects and runs append to it as
// they are built, so the arrows only ever move over rows the person sees.
func (s *sidebarViewState) resetNav() {
	s.nav = s.nav[:0]
}

// clampNav keeps the choice inside the list that was just built.
func (s *sidebarViewState) clampNav() {
	if !s.navOn {
		return
	}
	if len(s.nav) == 0 {
		s.navOn, s.navIdx = false, -1
		return
	}
	if s.navIdx < 0 || s.navIdx >= len(s.nav) {
		s.navOn, s.navIdx = false, -1
	}
}

// stepNav moves the filter's choice, wrapping at either end.
func (s *sidebarViewState) stepNav(delta int) {
	n := len(s.nav)
	if n == 0 {
		s.navOn, s.navIdx = false, -1
		return
	}
	if !s.navOn || s.navIdx < 0 || s.navIdx >= n {
		if delta < 0 {
			s.navIdx = n - 1
		} else {
			s.navIdx = 0
		}
		s.navOn = true
		return
	}
	s.navIdx = (s.navIdx + delta + n) % n
	s.navOn = true
}

func (s *sidebarViewState) currentNav() (sidebarNavItem, bool) {
	if !s.navOn || s.navIdx < 0 || s.navIdx >= len(s.nav) {
		return sidebarNavItem{}, false
	}
	return s.nav[s.navIdx], true
}

func (s *sidebarViewState) navAt(item sidebarNavItem) bool {
	cur, ok := s.currentNav()
	if !ok {
		return false
	}
	if item.chatID != "" {
		return cur.chatID == item.chatID
	}
	return item.runID != "" && cur.runID == item.runID
}

// Group only by the saved project ID. Missing project documents and removed
// projects share the ungrouped section without changing a chat's metadata.
func (a *App) sidebarProjectGroups() []sidebarProjectGroup {
	groups := make([]sidebarProjectGroup, len(a.projects))
	indices := make(map[string]int, len(a.projects))
	matches := make([]bool, len(a.projects))
	for i, p := range a.projects {
		groups[i].project = p
		indices[p.ID] = i
		matches[i] = filterMatch(a.sidebarFilter, p.Name, p.Host(), p.Path)
	}
	var ungrouped []*chatState
	for _, chat := range a.chats {
		i, known := indices[chat.meta.ProjectID]
		if chat.meta.ProjectID == "" || !known {
			if sidebarChatMatches(a.sidebarFilter, chat) {
				ungrouped = append(ungrouped, chat)
			}
			continue
		}
		p := groups[i].project
		if matches[i] || sidebarChatMatches(a.sidebarFilter, chat, p.Name, p.Host(), p.Path) {
			groups[i].chats = append(groups[i].chats, chat)
		}
	}
	out := groups[:0]
	for i, group := range groups {
		if matches[i] || len(group.chats) > 0 {
			sortChatsByRecency(group.chats)
			out = append(out, group)
		}
	}
	if len(ungrouped) > 0 || (len(a.projects) == 0 && cleanName(a.sidebarFilter) == "") {
		sortChatsByRecency(ungrouped)
		out = append(out, sidebarProjectGroup{chats: ungrouped})
	}
	return out
}

// sidebarChatMatches is the conversation's side of the sidebar filter:
// its saved title, the title shown for an automatic one, and the last
// prompt the person typed. extra carries the owning project's fields, so a
// project match keeps its conversations together.
func sidebarChatMatches(query string, chat *chatState, extra ...string) bool {
	fields := make([]string, 0, len(extra)+2)
	fields = append(fields, chat.meta.Title, sidebarChatTitle(chat.meta.Title))
	if prompt := chatLastUserPrompt(chat); prompt != "" {
		fields = append(fields, prompt)
	}
	fields = append(fields, extra...)
	return filterMatch(query, fields...)
}

// chatLastUserPrompt is the most recent turn the person typed, which the
// filter matches even while the conversation's title says something else.
func chatLastUserPrompt(chat *chatState) string {
	for i := len(chat.items) - 1; i >= 0; i-- {
		item := chat.items[i]
		if item.Kind == ChatUser && strings.TrimSpace(item.Text) != "" {
			return item.Text
		}
	}
	return ""
}

// sortChatsByRecency puts the most recently changed conversation first,
// without touching the saved chat list's own order.
func sortChatsByRecency(chats []*chatState) {
	sort.SliceStable(chats, func(i, j int) bool { return newerChat(chats[i], chats[j]) })
}

// projectChatsPane draws the project tree, the ungrouped conversations and
// their two section headers; the sidebar's single scroll owns overflow.
func (a *App) projectChatsPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	state.resetNav()
	groups := a.sidebarProjectGroups()
	projects := make([]sidebarProjectGroup, 0, len(groups))
	var ungrouped []*chatState
	for _, group := range groups {
		if group.project.ID == "" {
			ungrouped = group.chats
			continue
		}
		projects = append(projects, group)
	}
	ui.Column(c).FillWidth().Gap(2).Padding(0, 8, 0, 8).Children(func() {
		a.sidebarProjectsHeader(c, len(projects))
		if len(projects) == 0 {
			label, text := "", ""
			switch {
			case cleanName(a.sidebarFilter) != "":
				label, text = "no matching projects", "无匹配项目"
			case a.projectsLoaded && len(a.projects) == 0:
				label, text = "empty projects", "还没有项目"
			}
			if text != "" {
				ui.Text(c, text).Label(label).FontSize(11).TextColor(t.TextMuted).
					Padding(2, 8, 4, 8)
			}
		}
		for _, group := range projects {
			a.sidebarProjectGroup(c, group)
		}

		a.sidebarChatsHeader(c, len(ungrouped))
		for _, chat := range ungrouped {
			a.sidebarChatRow(c, chat)
		}
		if len(groups) == 0 {
			label, text := "no chats", "没有会话"
			if cleanName(a.sidebarFilter) != "" {
				label, text = "no matching chats", "无匹配会话"
			}
			ui.Text(c, text).Label(label).FontSize(11).TextColor(t.TextMuted).
				Padding(2, 8, 6, 8)
		}
	})
}

// sidebarProjectGroup draws one project row and, while it is open, its
// conversations one indent deeper. A filter hit inside a folded group
// opens it for that frame, so matching content is never hidden.
func (a *App) sidebarProjectGroup(c *ui.Context, group sidebarProjectGroup) {
	state := a.sidebarView()
	p := group.project
	projectMatches := filterMatch(a.sidebarFilter, p.Name, p.Host(), p.Path)
	forced := cleanName(a.sidebarFilter) != "" && !projectMatches && len(group.chats) > 0
	expanded := !state.collapsed[p.ID] || forced
	a.sidebarProjectRow(c, p, expanded, len(group.chats) > 0)
	if !expanded {
		return
	}
	for _, chat := range group.chats {
		a.sidebarChatRow(c, chat)
	}
}

// sidebarProjectsHeader is the 项目 section: its icon, short label, count,
// and the one entry that creates a project.
func (a *App) sidebarProjectsHeader(c *ui.Context, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 4).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label("project section row").Children(func() {
		b := ui.ButtonBase(c).Height(sidebarRowHeight).Label("project section").Tooltip("管理项目").
			Gap(6).AlignItems(ui.Center).Padding(0, 4).Radius(6).Children(func() {
			sidebarIconSlot(c, iconProjects, "project section icon", "项目", t.TextMuted)
			ui.Text(c, "项目").FontSize(11).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprint(count)).FontSize(11).Font("monospace").TextColor(t.TextMuted).
				Tooltip(fmt.Sprintf("共 %d 个项目", count))
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.openProjectModal()
		}
		ui.Spacer(c)
		iconButton(c, iconPlus, "new project sidebar", "新建项目", a.projectSaving, func() {
			a.openProjectModal()
			a.projectCreating = true
		})
	})
}

// sidebarChatsHeader is the 会话 section: conversations that belong to no
// project. The stored state is "ungrouped"; the visible word is shorter.
func (a *App) sidebarChatsHeader(c *ui.Context, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label("chats section row").Children(func() {
		sidebarIconSlot(c, iconChat, "chats section", "未分组会话", t.TextMuted)
		ui.Text(c, "会话").Label("未分组会话").FontSize(11).TextColor(t.TextMuted).SingleLine().
			Tooltip("未分组会话；项目会话显示在各自项目下")
		ui.Text(c, fmt.Sprint(count)).FontSize(11).Font("monospace").TextColor(t.TextMuted).
			Tooltip(fmt.Sprintf("%d 个未分组会话", count))
		ui.Spacer(c)
		iconButton(c, iconPlus, "new chat sidebar", "新建未分组聊天", a.stopping,
			func() { a.newChatForProject("") })
	})
}

// sidebarSectionHeader is the one shape every count-bearing section head
// shares: icon cell, 11 DIP label, total, then optional warning counts and
// trailing controls. Its tooltip explains what the total counts.
func (a *App) sidebarSectionHeader(c *ui.Context, label, text string, ic *ui.SVG, count int,
	countTip string, extra, trailing func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 16).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label(label + " row").Children(func() {
		sidebarIconSlot(c, ic, label, text, t.TextMuted)
		ui.Text(c, text).FontSize(11).TextColor(t.TextMuted).SingleLine().Tooltip(text)
		ui.Text(c, fmt.Sprint(count)).FontSize(11).Font("monospace").TextColor(t.TextMuted).
			Tooltip(countTip)
		if extra != nil {
			extra()
		}
		ui.Spacer(c)
		if trailing != nil {
			trailing()
		}
	})
}

// sidebarIconSlot keeps every row's leading glyph in the same 16 DIP cell,
// so icons line up across sections, projects, chats, runs and machines.
func sidebarIconSlot(c *ui.Context, ic *ui.SVG, label, tip string, color ui.Color) {
	ui.Box(c).Width(sidebarIconCell).Height(sidebarIconCell).Shrink(0).Center().
		Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(color)
	})
}

// sidebarRowLook is the one selection vocabulary: the same neutral fill
// and the same weight for a selected project, chat or run, and a lighter
// hover that never reads as a choice.
func sidebarRowLook(t *ui.Theme, selected, hovered bool) (ui.Color, int) {
	switch {
	case selected:
		return t.SurfacePressed, 600
	case hovered:
		return t.SurfaceHover, 500
	default:
		return ui.Transparent, 500
	}
}

// sidebarProjectRow is one project: a chevron that folds it, the row that
// selects it, and the button that starts a chat in it. Clicking the row
// selects the project and opens the group; only the chevron folds.
func (a *App) sidebarProjectRow(c *ui.Context, p Project, expanded, hasChats bool) {
	t := c.Theme()
	state := a.sidebarView()
	selected := p.ID == a.selectedProjectID
	ui.Row(c).FillWidth().Height(sidebarRowHeight).Gap(2).AlignItems(ui.Center).Children(func() {
		if hasChats {
			tip := "展开项目"
			if expanded {
				tip = "折叠项目"
			}
			b := ui.ButtonBase(c).Width(sidebarRowIndent).Height(sidebarRowHeight).Radius(4).
				Label("toggle project " + p.Name).Tooltip(tip).Children(func() {
				chevron := ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted)
				if !expanded {
					chevron.Rotate(-90)
				}
			})
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				state.collapsed[p.ID] = !state.collapsed[p.ID]
			}
		} else {
			ui.Box(c).Width(sidebarRowIndent).Height(sidebarRowHeight).Shrink(0)
		}
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Height(sidebarRowHeight).Padding(0, 6).Radius(6).Gap(6).
			Label("sidebar project " + p.Name).Tooltip(p.Name + "\n" + p.Host() + "\n" + p.Path).Children(func() {
			sidebarIconSlot(c, iconFolder, "project icon "+p.ID, p.Name, t.TextMuted)
			_, weight := sidebarRowLook(t, selected, false)
			ui.Text(c, p.Name).FontSize(13).FontWeight(weight).TextColor(t.Text).
				SingleLine().MinWidth(0).Grow(1)
			if a.sidebarWidth >= defaultSidebarWidth {
				ui.Text(c, p.Host()).FontSize(11).TextColor(t.TextMuted).SingleLine().
					MaxWidth(76).Tooltip(p.Host())
			}
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("新建聊天").Disabled(a.stopping).Chosen() {
				a.newChatForProject(p.ID)
			}
			m.Separator()
			if m.Item("编辑路径").Disabled(a.projectSaving).Chosen() {
				a.openProjectModal()
				a.openProjectPathEdit(p)
			}
			if m.Item("重命名").Disabled(a.projectSaving).Chosen() {
				a.openRename(renameProjectKind, p.ID, p.Name)
			}
			m.Separator()
			if m.Item("删除").Disabled(a.projectSaving).Chosen() {
				a.requestDeleteProject(p.ID)
			}
		})
		bg, _ := sidebarRowLook(t, selected, b.Hovered())
		if bg != ui.Transparent {
			b.Background(bg)
		}
		if b.Clicked() {
			state.collapsed[p.ID] = false
			a.selectProject(p.ID)
		}
		iconButton(c, iconPlus, "new chat project "+p.ID, "新建聊天\n"+p.Name, a.stopping,
			func() { a.newChatForProject(p.ID) })
	})
}

// sidebarChatRow is one conversation: a click switches to it, a double
// click or the context menu renames it. An automatic "chat N" reads as
// 新会话; the saved title stays the row's identity for assistive technology.
func (a *App) sidebarChatRow(c *ui.Context, chat *chatState) {
	t := c.Theme()
	state := a.sidebarView()
	active := chat.meta.ID == a.activeChatID
	title := sidebarChatTitle(chat.meta.Title)
	state.nav = append(state.nav, sidebarNavItem{chatID: chat.meta.ID})
	navCursor := state.navAt(sidebarNavItem{chatID: chat.meta.ID})
	// The project row spends one indent step on its chevron; a chat starts
	// past that row, under the project's own icon. A narrow sidebar takes
	// the smallest indent that still reads as nested and still leaves the
	// close button inside the column.
	indent := sidebarRowIndent + 6
	if a.sidebarWidth >= defaultSidebarWidth {
		indent = sidebarRowIndent * 2
	}
	row := ui.Row(c).FillWidth().Radius(6).
		Height(sidebarRowHeight).AlignItems(ui.Center)
	var b ui.Element
	row.Children(func() {
		// An indent inside the row keeps the close button inside the
		// sidebar; a left margin on a filled row would push it outside.
		ui.Box(c).Width(indent).Height(sidebarRowHeight).Shrink(0)
		b = ui.ButtonBase(c).Grow(1).MinWidth(0).Height(sidebarRowHeight).
			Padding(0, 8, 0, 20).Radius(6).Gap(8).
			Label("chat row " + chat.meta.Title).Tooltip(sidebarChatTip(chat)).
			Children(func() {
				sidebarIconSlot(c, iconChat, "chat icon "+chat.meta.ID, title, t.TextMuted)
				_, weight := sidebarRowLook(t, active, false)
				ui.Text(c, title).FontSize(13).FontWeight(weight).TextColor(t.Text).
					SingleLine().MinWidth(0).Grow(1)
				a.chatRowActivityIcon(c, chat)
				if tip, lost := chatOrchAlert(chat); lost {
					ui.Icon(c, iconAlert).FontSize(10).TextColor(t.Danger).
						Label("chat error " + chat.meta.Title).Tooltip(tip)
				}
			})
		closeBtn := iconButton(c, iconEsc, "close chat "+chat.meta.Title, "关闭聊天", false,
			func() { a.requestDeleteChat(chat.meta.ID, &chat.closeHandle) })
		closeBtn.Bind(&chat.closeHandle)
	})
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("重命名").Chosen() {
			a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		}
		m.Separator()
		if m.Item("删除").Chosen() {
			a.requestDeleteChat(chat.meta.ID, nil)
		}
	})
	bg, _ := sidebarRowLook(t, active, b.Hovered())
	if bg != ui.Transparent {
		row.Background(bg)
	}
	if navCursor {
		row.BorderWidth(0.5).BorderColor(t.Accent)
	}
	if b.DoubleClicked() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		return
	}
	if b.Clicked() {
		a.selectChat(chat.meta.ID)
	}
}

func sidebarChatTip(chat *chatState) string {
	title := sidebarChatTitle(chat.meta.Title)
	if title != strings.TrimSpace(chat.meta.Title) {
		return title + "\n" + chat.meta.Title
	}
	return title
}

// sidebarFilterPane is the sidebar's search box. Cmd+K hands it the
// keyboard; with a query in it, the arrows walk the visible conversations
// and runs, Enter opens one, and Esc clears and hands the keyboard back to
// the composer. An empty query keeps the arrows for text editing.
func (a *App) sidebarFilterPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	row := ui.Row(c).Label("filter field").Height(30).Gap(7).
		Margin(10, 10, 2, 10).Padding(0, 8).Radius(7).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		AlignItems(ui.Center)
	var in ui.Element
	row.Children(func() {
		ui.Icon(c, iconSearch).FontSize(12).TextColor(t.TextMuted).Tooltip("过滤")
		in = ui.TextInput(c, &a.sidebarFilter).Label("filter").Grow(1).
			BorderWidth(0).Background(ui.Transparent).Padding(2, 0).FontSize(12).
			Placeholder("过滤项目、聊天、运行")
		if state.filterFocus {
			if in.Focused() {
				state.filterFocus = false
			} else {
				in.Focus()
				in.SetTextSelection(0, len([]rune(a.sidebarFilter)))
			}
		}
		in.OnChange(func() {
			state.navOn, state.navIdx = false, -1
		})
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				k.SetText("")
				a.sidebarFilter = ""
				state.navOn, state.navIdx = false, -1
				state.filterFocus = false
				a.focusComposerFromSidebar()
				return true
			}
			if cleanName(a.sidebarFilter) == "" {
				return false
			}
			switch k.Key {
			case ui.KeyUp:
				state.stepNav(-1)
				return true
			case ui.KeyDown:
				state.stepNav(1)
				return true
			case ui.KeyEnter:
				a.openSidebarNav()
				return true
			}
			return false
		})
		if a.sidebarFilter != "" {
			iconButton(c, iconEsc, "clear filter", "清空过滤", false, func() {
				a.sidebarFilter = ""
				state.navOn, state.navIdx = false, -1
			})
		}
	})
	if in.Focused() {
		row.BorderColor(t.Accent)
	}
}

// focusComposerFromSidebar asks the active chat's composer to take the
// keyboard on this frame's build, which happens after the sidebar.
func (a *App) focusComposerFromSidebar() {
	if chat := a.active(); chat != nil {
		chat.composer.restoreFocus = true
	}
}

// openSidebarNav opens the row the filter's arrows chose: a chat becomes
// active, a run is revealed in its chat with its card open.
func (a *App) openSidebarNav() {
	state := a.sidebarView()
	item, ok := state.currentNav()
	if !ok {
		return
	}
	state.navOn, state.navIdx = false, -1
	state.filterFocus = false
	a.focusComposerFromSidebar()
	if item.chatID != "" {
		if chat := a.chatByID(item.chatID); chat != nil {
			state.collapsed[chat.meta.ProjectID] = false
			a.selectChat(item.chatID)
		}
		return
	}
	if item.runID != "" {
		a.revealRunInChat(item.runID)
	}
}
