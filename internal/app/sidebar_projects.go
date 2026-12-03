package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// Every sidebar row shares one geometry: a 16 DIP icon cell, a 28 DIP chat
// row, and the design's tighter 26 DIP bot and project rows under a 22 DIP
// section caption. A chat's status slot sits in the same column as a run's
// status icon.
const (
	sidebarRowHeight float32 = 28
	// sidebarChatRowHeight is the artboard's two-line conversation row: the
	// title and its age, then the state line under it.
	sidebarChatRowHeight float32 = 46
	sidebarIconCell      float32 = 16
	sidebarSectionHeight float32 = 22
	// sidebarDisclosureWidth is the project chevron's cell: the design keeps
	// the fold mark inside the name's leading edge, not on a full icon cell.
	sidebarDisclosureWidth float32 = 12
	// sidebarChatExpandLimit is how many of a project's conversations the
	// list shows before the quiet "展开其余 N 条…" row; a filter or the
	// active chat opens the rest.
	sidebarChatExpandLimit = 4
)

type sidebarProjectGroup struct {
	project Project
	chats   []*chatState
}

// sidebarNavItem is one row the filter's arrow keys can open.
type sidebarNavItem struct {
	chatID    string
	projectID string
	botID     string
}

// sidebarViewState is the sidebar's transient state: which projects are
// folded, whether Cmd+K still has to hand the filter the keyboard, and
// where the filter's arrows have put the choice.
type sidebarViewState struct {
	collapsed   map[string]bool
	filterFocus bool
	// searchOpen keeps the filter row out of the sidebar until the person
	// asks for it: the icon in the top band, or Cmd+K.
	searchOpen bool
	nav        []sidebarNavItem
	navIdx     int
	navOn      bool
	// project is the project switcher's choice: one project's bots and
	// chats at a time. Empty falls back to the active chat's project.
	project string
	// projectPicker is the switcher's ⋯ menu: every project, not only the
	// three segments the switcher shows.
	projectPicker bool
	// expandedChats names projects whose whole chat list the "展开其余"
	// row has opened.
	expandedChats map[string]bool
	// collapsedBots names projects whose BOTS section has been collapsed.
	collapsedBots map[string]bool
	// rebind names the row whose context menu asked for a new host; the
	// picker is anchored to that row's button.
	rebind hostRebindState
}

// host rebind targets: a chat row or a project row.
const (
	hostRebindChat    = "chat"
	hostRebindProject = "project"
)

// hostRebindState is the sidebar row choosing a new host.
type hostRebindState struct {
	open bool
	kind string
	id   string
}

func (a *App) sidebarView() *sidebarViewState {
	if a.sidebarState.collapsed == nil {
		a.sidebarState.collapsed = make(map[string]bool)
		a.sidebarState.navIdx = -1
	}
	if a.sidebarState.expandedChats == nil {
		a.sidebarState.expandedChats = make(map[string]bool)
	}
	if a.sidebarState.collapsedBots == nil {
		a.sidebarState.collapsedBots = make(map[string]bool)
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
	return item.chatID != "" && cur.chatID == item.chatID
}

// Group only by the saved project ID. Missing project documents and removed
// projects share the ungrouped section without changing a chat's metadata.
type sidebarFrameMemo struct {
	serial int
	valid  bool
	groups []sidebarProjectGroup
	bots   []sidebarBotEntry
}

func (a *App) sidebarMemoForFrame() {
	if a.sidebarMemo.valid && a.sidebarMemo.serial == a.viewSerial {
		return
	}
	a.sidebarMemo.groups = a.sidebarProjectGroups()
	a.sidebarMemo.bots = a.sidebarBotEntries()
	a.sidebarMemo.serial = a.viewSerial
	a.sidebarMemo.valid = true
}

func (a *App) sidebarGroupsForFrame() []sidebarProjectGroup {
	a.sidebarMemoForFrame()
	return a.sidebarMemo.groups
}

func (a *App) sidebarBotsForFrame() []sidebarBotEntry {
	a.sidebarMemoForFrame()
	return a.sidebarMemo.bots
}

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
		// A project's bot chat lives in the top-level Bots section, never as a
		// work row and never as a reason to show its project group.
		if ChatRoleOf(chat.meta) == ChatRoleBot {
			continue
		}
		// An archived chat is hidden from the ordinary list and its filter;
		// the archive page is the one place that lists it.
		if chatArchived(chat) {
			continue
		}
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
	if chat == nil {
		return ""
	}
	return chat.itemFacts().lastUserPrompt
}

// sortChatsByRecency puts the most recently changed conversation first,
// without touching the saved chat list's own order.
func sortChatsByRecency(chats []*chatState) {
	sort.SliceStable(chats, func(i, j int) bool { return newerChat(chats[i], chats[j]) })
}

// projectChatsPane draws one project at a time: its Bot card, the chats that
// wait on the person, then the rest, and the project's own terminals. Other
// projects are reached through the switcher, never by scrolling.
func (a *App) projectChatsPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	state.resetNav()
	pid := a.sidebarProjectID()
	groups := a.sidebarGroupsForFrame()
	var chats, ungrouped []*chatState
	for i := range groups {
		if groups[i].project.ID == "" {
			ungrouped = groups[i].chats
			continue
		}
		if groups[i].project.ID == pid {
			chats = groups[i].chats
		}
	}
	var project Project
	if pid != "" {
		project, _ = a.projectByID(pid)
	}
	var waiting, recent []*chatState
	var recentLimit int
	var recentOpen bool
	if pid != "" {
		waiting, recent = a.sidebarChatsBySection(chats)
		recentLimit, recentOpen = a.sidebarRecentLimit(project.ID, recent)
	}
	runsData := a.sidebarRunsFor(project)
	keys := make([]string, 0, len(waiting)+recentLimit+len(runsData.runs)+len(runsData.projectTerms)+len(runsData.globals)+len(ungrouped))
	for _, chat := range waiting {
		keys = append(keys, "sidebar-chat:"+chat.meta.ID)
	}
	if recentLimit > 0 {
		for _, chat := range recent[:recentLimit] {
			keys = append(keys, "sidebar-chat:"+chat.meta.ID)
		}
	}
	for i, r := range runsData.runs {
		keys = append(keys, "sidebar-run:"+sidebarRunKey(r, i))
	}
	for _, term := range runsData.projectTerms {
		keys = append(keys, "sidebar-pterm:"+terminalRowKey(term))
	}
	for _, item := range runsData.globals {
		keys = append(keys, "sidebar-term:"+terminalRowKey(item))
	}
	for _, chat := range ungrouped {
		keys = append(keys, "sidebar-chat:"+chat.meta.ID)
	}
	tr := a.listExitTransition(c, "project-pane:"+pid+":"+cleanName(a.sidebarFilter), keys, listRowExitTransition)

	ui.Column(c.Key("project-pane:"+pid)).FillWidth().Gap(2).Padding(0, 10, 8, 10).Children(func() {
		if pid == "" {
			ui.Text(c, "还没有项目").Label("empty projects").
				FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).Padding(2, 8, 4, 8)
		} else {
			a.sidebarBotsSection(c, pid)
			a.scheduleEntry(c, project)
			if len(waiting) > 0 {
				a.sidebarActivitySection(c, waiting, tr)
			}
			a.sidebarRecentSection(c, project, recent, recentLimit, recentOpen, tr)
		}
		a.sidebarRunsSection(c, runsData, tr)
		if len(ungrouped) > 0 {
			a.sidebarSectionCaption(c, "未分组", len(ungrouped))
			for _, chat := range ungrouped {
				a.sidebarChatRow(c, chat, "", tr)
			}
		}
	})
}

// sidebarChatsBySection splits one project's chats: the ones that wait on a
// person first, everything else in the recency order the group already has.
func (a *App) sidebarChatsBySection(chats []*chatState) (waiting, recent []*chatState) {
	for _, chat := range chats {
		activity, _ := a.chatActivityFor(chat)
		if activity == chatRowQuestion || activity == chatRowApproval {
			waiting = append(waiting, chat)
			continue
		}
		recent = append(recent, chat)
	}
	return waiting, recent
}

// sidebarSectionCaption is one section head in the artboard's words: the
// name at 12 DIP semibold and its total in mono at the far edge.
func (a *App) sidebarSectionCaption(c *ui.Context, text string, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarSectionHeight).Margin(10, 0, 2, 0).
		Padding(0, 8).AlignItems(ui.Center).Shrink(0).
		Label("sidebar section " + text).Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).FontWeight(600).
			TextColor(t.TextMuted).SingleLine().Grow(1)
		ui.Text(c, fmt.Sprint(count)).Font("monospace").
			FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).Shrink(0)
	})
}

// sidebarActivitySection is 动态: the chats that cannot move until the
// person answers or approves.
func (a *App) sidebarActivitySection(c *ui.Context, chats []*chatState, tr ui.ElementTransition) {
	a.sidebarSectionCaption(c, "动态", len(chats))
	for _, chat := range chats {
		a.sidebarActivityRow(c, chat, tr)
	}
}

// sidebarActivityRow is one waiting chat: the artboard's tinted tile, the
// title with its age, and the state line that says what it waits for.
func (a *App) sidebarActivityRow(c *ui.Context, chat *chatState, tr ui.ElementTransition) {
	t := c.Theme()
	state := a.sidebarView()
	deleting := a.chatDeleting(chat.meta.ID)
	if !deleting {
		state.nav = append(state.nav, sidebarNavItem{chatID: chat.meta.ID})
	}
	active := !deleting && chat.meta.ID == a.activeChatID
	navCursor := !deleting && state.navAt(sidebarNavItem{chatID: chat.meta.ID})
	title := sidebarChatTitle(chat.meta.Title)
	status := a.sidebarChatStatusSubtitle(chat)
	age := sidebarChatAge(chat, time.Now())
	activity, _ := a.chatActivityFor(chat)
	glyph, tileInk := iconHelp, t.Warning
	tileBg := t.Warning.Mix(t.Background, 0.90)
	if activity == chatRowApproval {
		glyph, tileInk = iconLock, t.Danger
		tileBg = t.Danger.Mix(t.Background, 0.92)
	}
	tip := sidebarChatTip(chat)
	if status != "" {
		tip += "\n" + status
	}
	row := ui.Row(c).Key("sidebar-chat:" + chat.meta.ID).Transition(tr).
		FillWidth().Radius(10).Height(sidebarChatRowHeight).AlignItems(ui.Center)
	row.Children(func() {
		label := "chat row " + title
		if deleting {
			label = "chat deleting " + chat.meta.Title
		}
		b := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(sidebarChatRowHeight).
			Padding(7, 8).Radius(10).Gap(10).Label(label).Tooltip(tip).
			Children(func() {
				if deleting {
					sidebarWorkingGlyph(c, sbWorking, 16, 26,
						t.TextMuted, "chat status "+chat.meta.ID, "正在删除", "del:"+chat.meta.ID)
				} else {
					tile := ui.Row(c).Width(26).Height(26).Radius(8).Center().Shrink(0).
						Background(tileBg).Label("activity tile " + chat.meta.ID)
					tile.Children(func() {
						ui.Icon(c, glyph).FontSize(14).TextColor(tileInk)
					})
				}
				titleColor := t.Text
				if deleting {
					titleColor = t.TextMuted
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(600).
							TextColor(titleColor).SingleLine().Grow(1).MinWidth(0)
						if deleting {
							ui.Text(c, "删除中").FontSize(textSize(textCode, -1)).Font("monospace").
								TextColor(t.TextMuted).SingleLine().Shrink(0)
						} else if age != "" {
							ui.Text(c, age).Font("monospace").FontSize(textSize(textCode, -1)).
								TextColor(inkTertiaryColor(t)).Shrink(0)
						}
					})
					if deleting {
						ui.Text(c, "正在删除").FontSize(textSize(textInterface, -1)).
							TextColor(t.TextMuted).SingleLine()
					} else if status != "" {
						ui.Text(c, status).FontSize(textSize(textInterface, -1)).
							TextColor(a.chatStatusSubtitleColor(t, status)).SingleLine().MinWidth(0)
					}
				})
			})
		bg, _ := sidebarRowLook(t, active, !deleting && b.Hovered())
		if bg != ui.Transparent {
			row.Background(bg)
		}
		if navCursor {
			row.BorderWidth(0.5).BorderColor(a.sidebarNavInk(t))
			ui.Box(c).Absolute().Width(1).Height(1).Opacity(0).Label("sidebar nav cursor")
		}
		if deleting {
			return
		}
		b.ContextMenu(func(m *ui.Menu) { a.sidebarChatMenuItems(m, chat) })
		a.hostRebindPopover(c, b, hostRebindChat, chat.meta.ID)
		if b.Clicked() {
			a.selectChat(chat.meta.ID)
		}
	})
}

func (a *App) sidebarRecentLimit(projectID string, chats []*chatState) (limit int, open bool) {
	limit = len(chats)
	open = cleanName(a.sidebarFilter) != "" || a.sidebarView().expandedChats[projectID]
	if !open && len(chats) > sidebarChatExpandLimit {
		limit = sidebarChatExpandLimit
		// The open conversation never hides behind the fold.
		for i := sidebarChatExpandLimit; i < len(chats); i++ {
			if chats[i].meta.ID == a.activeChatID {
				return len(chats), true
			}
		}
	}
	return limit, open
}

// sidebarRecentSection is 最近: every other chat of the project in recency
// order, with the quiet fold for a long list.
func (a *App) sidebarRecentSection(c *ui.Context, project Project, chats []*chatState, limit int, open bool, tr ui.ElementTransition) {
	t := c.Theme()
	a.sidebarSectionCaption(c, "最近", len(chats))
	if len(chats) == 0 {
		label, text := "no chats", "没有会话"
		if cleanName(a.sidebarFilter) != "" {
			label, text = "no matching chats", "无匹配会话"
		}
		ui.Text(c, text).Label(label).FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).Padding(2, 8, 4, 8)
		return
	}
	for _, chat := range chats[:limit] {
		a.sidebarChatRow(c, chat, project.HostID, tr)
	}
	if !open && limit < len(chats) {
		expandTr := tr
		expandTr.Exit = nil
		a.sidebarChatExpandRow(c, project, len(chats)-limit, expandTr)
	}
}

type sidebarRunsData struct {
	runs         []Run
	projectTerms []*terminalItem
	globals      []*terminalItem
	total        int
	filtered     bool
	available    bool
}

func (a *App) sidebarRunsFor(project Project) sidebarRunsData {
	filtered := cleanName(a.sidebarFilter) != ""
	projectMatches := filterMatch(a.sidebarFilter, project.Name, project.Host(), project.Path)
	var runs []Run
	for _, r := range a.runs {
		if strings.TrimSpace(r.Project) != strings.TrimSpace(project.ID) || r.State == "removed" {
			continue
		}
		if filtered && !projectMatches && !filterMatch(a.sidebarFilter, r.Title(), r.Terminal, r.Host) {
			continue
		}
		runs = append(runs, r)
	}
	runs = sidebarRuns(runs)
	allProjectTerms := a.projectTerminalsFor(project.ID)
	allGlobals := a.globalTerminals()
	projectTerms := make([]*terminalItem, 0, len(allProjectTerms))
	for _, term := range allProjectTerms {
		presetName := ""
		if term.presetID != "" {
			if pr, ok := a.terminalPresetByID(term.presetID); ok {
				presetName = pr.Name
			}
		}
		if filtered && !projectMatches && !filterMatch(a.sidebarFilter, term.name, presetName, term.machineLabel()) {
			continue
		}
		projectTerms = append(projectTerms, term)
	}
	globals := make([]*terminalItem, 0, len(allGlobals))
	for _, item := range allGlobals {
		if !filterMatch(a.sidebarFilter, item.name, item.machineLabel()) {
			continue
		}
		globals = append(globals, item)
	}
	return sidebarRunsData{
		runs:         runs,
		projectTerms: projectTerms,
		globals:      globals,
		total:        len(runs) + len(allProjectTerms) + len(allGlobals),
		filtered:     filtered,
		available:    a.terminalsAvailable(),
	}
}

func sidebarRunKey(r Run, idx int) string {
	if r.ID != "" {
		return r.ID
	}
	return fmt.Sprintf("%s:%s:%d", r.Host, r.Terminal, idx)
}

// sidebarRunsSection is 运行: the project's workers, then its own terminals
// and the person's shared ones. The + starts a terminal; an unreachable hc
// says so instead of pretending a row can be opened.
func (a *App) sidebarRunsSection(c *ui.Context, data sidebarRunsData, tr ui.ElementTransition) {
	t := c.Theme()
	state := a.terminalsView()
	available := data.available
	filtered := data.filtered
	total := data.total
	// The artboard's caption, with the one create control the section owns.
	ui.Row(c).FillWidth().Height(sidebarSectionHeight).Margin(10, 0, 2, 0).
		Padding(0, 8).AlignItems(ui.Center).Shrink(0).
		Label("sidebar section 运行").Children(func() {
		ui.Text(c, "运行").FontSize(textSize(textInterface, -1)).FontWeight(600).
			TextColor(t.TextMuted).SingleLine().Grow(1)
		ui.Text(c, fmt.Sprint(total)).Font("monospace").
			FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).Shrink(0)
		plus := ui.ButtonBase(c).Width(20).Height(18).Radius(4).Center().
			Label("new terminal").Tooltip("新建终端（⌘T）").Disabled(!available).Children(func() {
			ui.Text(c, "+").FontSize(textSize(textInterface, 1)).FontWeight(500).TextColor(t.TextMuted)
		})
		if !available {
			plus.Opacity(0.35)
		} else if plus.Hovered() {
			plus.Background(t.SurfaceHover)
		}
		if plus.Clicked() && available {
			a.newTerminalFromSidebar()
		}
		ui.Popover(c, plus, &state.picker, func() {
			a.terminalHostPickerPanel(c)
		})
	})
	shown := 0
	for i, r := range data.runs {
		a.sidebarRunRow(c, r, i, tr)
		shown++
	}
	for _, term := range data.projectTerms {
		a.sidebarProjectTerminalRow(c, term, available, tr)
		shown++
	}
	for _, item := range data.globals {
		a.sidebarTerminalRow(c, item, available, tr)
		shown++
	}
	if !available {
		ui.Text(c, "hc 未连接").FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).Padding(2, 8, 4, 8).Tooltip("在终端运行 hc server start 后重启 jijm")
	}
	if filtered && shown == 0 {
		ui.Text(c, "无匹配终端").FontSize(textSize(textInterface, -1)).
			TextColor(t.TextMuted).Padding(2, 8, 4, 8)
		return
	}
	if total == 0 {
		if available {
			a.sidebarTerminalsEmpty(c)
		} else if shown == 0 {
			ui.Text(c, "没有运行中的 worker 或终端").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted).Padding(2, 8, 4, 8)
		}
	}
}

// sidebarRunRow is one worker in 运行: its state glyph, its name and the
// host · terminal line the artboard prints under it.
func (a *App) sidebarRunRow(c *ui.Context, r Run, idx int, tr ui.ElementTransition) {
	t := c.Theme()
	title := r.Title()
	b := ui.ButtonBase(c.Key("sidebar-run:"+sidebarRunKey(r, idx))).Transition(tr).
		FillWidth().Height(38).Padding(0, 8).Radius(8).Gap(8).
		AlignItems(ui.Center).Label("sidebar run " + r.ID).Tooltip(statusTip(r))
	b.Children(func() {
		cell := ui.Box(c).Width(14).Height(14).Center().Shrink(0).Label("sidebar run mark " + r.ID)
		cell.Children(func() {
			switch r.Status {
			case "blocked":
				ui.Icon(c, iconClock).FontSize(13).TextColor(t.Warning)
			case "working":
				a.spinner(c, "sidebar-run:"+r.ID, t.Danger)
			case "done", "finished":
				ui.Icon(c, iconCheck).FontSize(13).TextColor(t.Success)
			default:
				ui.Box(c).Width(6).Height(6).Radius(3).Background(t.TextMuted)
			}
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, title).FontSize(textSize(textInterface, -0.5)).FontWeight(600).
				TextColor(t.Text).SingleLine().MinWidth(0)
			ui.Text(c, runHostLine(r)).Font("monospace").FontSize(textSize(textCode, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
		})
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		if r.ChatID != "" {
			if chat := a.chatByID(r.ChatID); chat != nil {
				a.selectChat(chat.meta.ID)
				return
			}
		}
		a.notify("worker "+title+" · "+runHostLine(r), false)
	}
}

// runHostLine is the run row's second line: the machine (or this one) and
// the terminal address.
func runHostLine(r Run) string {
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "local"
	}
	if term := strings.TrimSpace(r.Terminal); term != "" {
		return host + " · " + term
	}
	return host
}
func (a *App) sidebarProjectTerminalRow(c *ui.Context, item *terminalItem, hcActions bool, tr ui.ElementTransition) {
	t := c.Theme()
	selected := a.terminals.selected == item
	status := terminalStatusText(item)
	tip := item.name + "\n" + item.machineLabel()
	if item.cwd != "" {
		tip += "\n" + item.cwd
	}
	tip += "\n" + status
	b := ui.ButtonBase(c.Key("sidebar-pterm:"+terminalRowKey(item))).Transition(tr).
		FillWidth().Height(38).Padding(0, 8).
		Radius(8).Gap(8).AlignItems(ui.Center).
		Label("sidebar project terminal " + item.name).Tooltip(tip).Children(func() {
		a.sidebarTerminalStatusDot(c, item)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconTerminal).FontSize(11).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, item.name).FontSize(textSize(textInterface, -0.5)).FontWeight(600).
					TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
				if item.presetID != "" {
					if pr, ok := a.terminalPresetByID(item.presetID); ok && pr.Name != "" && pr.Name != item.name {
						ui.Text(c, pr.Name).Font("monospace").FontSize(textSize(textCode, -2)).
							TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
					}
				}
			})
			ui.Text(c, item.machineLabel()+" · "+terminalStatusText(item)).Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
		})
	})
	bg, _ := sidebarRowLook(t, selected, b.Hovered())
	if bg != ui.Transparent {
		b.Background(bg)
	}
	b.ContextMenu(func(m *ui.Menu) {
		if m.Item("重命名").Disabled(a.stopping || item.key() == "").Chosen() {
			a.openRename(renameTerminalKind, item.key(), item.name)
		}
		if m.Item("重启终端").Disabled(a.stopping || (item.jijmHost == "" && !hcActions)).Chosen() {
			a.restartProjectTerminal(item)
		}
		m.Separator()
		if m.Item("关闭终端").Disabled(a.stopping || (item.jijmHost == "" && !hcActions)).Chosen() {
			a.closeProjectTerminal(item)
		}
	})
	if b.Clicked() {
		a.selectTerminal(item)
	}
}

// sidebarChatExpandRow is the quiet row under a capped project group.
func (a *App) sidebarChatExpandRow(c *ui.Context, p Project, rest int, tr ui.ElementTransition) {
	t := c.Theme()
	b := ui.ButtonBase(c.Key("expand-chats:"+p.ID)).Transition(tr).
		FillWidth().Height(24).Padding(0, 10).Radius(6).
		Label("expand chats " + p.ID).Tooltip(fmt.Sprintf("展开 %s 的其余 %d 条会话", p.Name, rest)).
		Children(func() {
			ui.Text(c, fmt.Sprintf("展开其余 %d 条…", rest)).FontSize(textSize(textInterface, -1)).
				TextColor(inkTertiaryColor(t)).SingleLine()
		})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.sidebarView().expandedChats[p.ID] = true
	}
}

// sidebarNavInk is the arrow cursor's ink: the frame's pre-remap accent, so
// the border stays visible inside the sidebar theme.
func (a *App) sidebarNavInk(t *ui.Theme) ui.Color {
	if a.sidebarAccent != (ui.Color{}) {
		return a.sidebarAccent
	}
	return t.Text
}

func sidebarRowLook(t *ui.Theme, selected, hovered bool) (ui.Color, int) {
	switch {
	case selected:
		return sidebarSelectedFill(t), 600
	case hovered:
		return t.SurfaceHover, 500
	default:
		return ui.Transparent, 500
	}
}

func projectHostLabel(p Project, localID string, nameOf func(string) string) string {
	if machine := strings.TrimSpace(p.Machine); machine != "" {
		return machine
	}
	hostID := strings.TrimSpace(p.HostID)
	if hostID == "" || hostID == localID {
		return "local"
	}
	if nameOf != nil {
		if name := strings.TrimSpace(nameOf(hostID)); name != "" {
			return name
		}
	}
	return hostID
}

// projectHostUnpaired reports whether a project is bound to a remote host
// that is not in the local pairing list (hosts.json): the binding survived
// a host reinstall, and new chats in this project would queue forever.
func projectHostUnpaired(p Project, localID string, states []RemoteHostState) bool {
	if strings.TrimSpace(p.Machine) != "" {
		return false
	}
	hostID := strings.TrimSpace(p.HostID)
	if hostID == "" || hostID == localID {
		return false
	}
	for _, state := range states {
		if state.HostID == hostID {
			return false
		}
	}
	return true
}

// A project whose bound host is gone from hosts.json says so beside the
// host label; the tip explains the queueing and names the fix from the row
// that can perform it.
const (
	projectHostUnpairedSuffix     = " · 未配对"
	projectHostUnpairedSidebarTip = "绑定的 host 不在已配对列表中（可能已重装），新消息会一直排队；右键项目更换 host"
	projectHostUnpairedModalTip   = "绑定的 host 不在已配对列表中（可能已重装），新消息会一直排队；用侧边栏右键更换 host"
)

func (a *App) sidebarProjectMenuItems(m *ui.Menu, p Project, expanded, hasChats, fold bool) {
	state := a.sidebarView()
	// Any action taken here leaves the all-projects picker, so the next
	// click on the switcher opens it again instead of closing it.
	state.projectPicker = false
	if m.Item("新建聊天").Disabled(a.stopping).Chosen() {
		a.newChatForProject(p.ID)
	}
	if m.Item("新建终端（Shell）").Disabled(a.stopping).Chosen() {
		state.collapsed[p.ID] = false
		a.newProjectTerminal(p, nil)
	}
	for _, preset := range a.terminalPresets() {
		pr := preset
		if m.Item("一键启动 · " + pr.Name).Disabled(a.stopping).Tooltip(pr.ResolveCommand(p.HostID)).Chosen() {
			state.collapsed[p.ID] = false
			a.newProjectTerminal(p, &pr)
		}
	}
	if m.Item("新建 Bot…").Disabled(a.projectSaving).Tooltip("在这个项目创建一个新 bot").Chosen() {
		a.createBotInProject(p.ID)
	}
	if fold && hasChats {
		label := "折叠项目"
		if !expanded {
			label = "展开项目"
		}
		if m.Item(label).Chosen() {
			state.collapsed[p.ID] = expanded
		}
	}
	m.Separator()
	if m.Item("编辑路径").Disabled(a.projectSaving).Chosen() {
		a.openSettingsProjects()
		a.openProjectPathEdit(p)
	}
	if m.Item("重命名").Disabled(a.projectSaving).Chosen() {
		a.openRename(renameProjectKind, p.ID, p.Name)
	}
	if m.Item("更换 host…").Disabled(a.projectSaving).Chosen() {
		a.openHostRebind(hostRebindProject, p.ID)
	}
	m.Separator()
	if m.Item("删除").Disabled(a.projectSaving).Chosen() {
		a.requestDeleteProject(p.ID)
	}
}

// chatHostOption is one choice in the new-chat host picker.
type chatHostOption struct {
	HostID string
	Name   string
	Local  bool
	Online bool
}

func chatHostOptions(defaultID, localID string, states []RemoteHostState) []chatHostOption {
	options := make([]chatHostOption, 0, len(states)+1)
	options = append(options, chatHostOption{
		HostID: localID, Name: "本机", Local: true, Online: true,
	})
	seen := map[string]bool{localID: true}
	for _, state := range states {
		if state.HostID == "" || seen[state.HostID] {
			continue
		}
		seen[state.HostID] = true
		name := strings.TrimSpace(state.Name)
		if name == "" {
			name = state.HostID
		}
		options = append(options, chatHostOption{
			HostID: state.HostID, Name: name, Online: state.Connected,
		})
	}
	sort.SliceStable(options, func(i, j int) bool {
		return chatHostOptionIsDefault(options[i], defaultID, localID) &&
			!chatHostOptionIsDefault(options[j], defaultID, localID)
	})
	return options
}

// chatHostOptionIsDefault marks the host the next projectless chat binds to
// without a choice.
func chatHostOptionIsDefault(option chatHostOption, defaultID, localID string) bool {
	if defaultID == "" || defaultID == localID {
		return option.Local
	}
	return option.HostID == defaultID
}

// newChatButton is the sidebar's new-session control. While the host
// picker is open it anchors that popover: a panel inside the window, not
// another window.

func (a *App) newChatButton(c *ui.Context) ui.Element {
	t := c.Theme()
	// The artboard's second band circle: the same 28 DIP white button as
	// search, carrying the one always-present way to start a conversation.
	b := a.sidebarBandButton(c, "new session sidebar", "新建会话（⌘N）", func() {
		ui.Icon(c, iconPlus).FontSize(14).TextColor(t.Text)
	})
	b.Disabled(a.stopping)
	if a.stopping {
		b.Opacity(0.35)
	}
	if b.Clicked() {
		a.newChat()
	}
	ui.Popover(c, b, &a.newChatHostPicker, func() { a.newChatHostPanel(c) })
	return b
}

// hostPickerConfig is the shared shape of the new-chat and rebind host
// menus: the same rows, online/offline states and offline-is-selectable
// rule, differing only in the heading and what a choice does.
type hostPickerConfig struct {
	key       string
	panel     string
	heading   string
	checkedID string
	options   []chatHostOption
	onChoose  func(hostID string)
}

// newChatHostPanel is the small native host menu for a projectless chat.
func (a *App) newChatHostPanel(c *ui.Context) {
	a.hostPickerPanel(c, hostPickerConfig{
		key:       "new chat host",
		panel:     "new chat host picker",
		heading:   "无项目会话绑定 host",
		checkedID: a.defaultChatHostID(),
		options:   a.newChatHostOptions(),
		onChoose:  a.chooseNewChatHost,
	})
}

// hostPickerPanel lists every paired host with its online state. An offline
// host stays selectable because the chat and its messages only wait, they
// are not refused.
func (a *App) hostPickerPanel(c *ui.Context, picker hostPickerConfig) {
	t := c.Theme()
	localID := a.localExecutionHostID()
	panel := ui.Column(c).Label(picker.panel).Width(228).Padding(6)
	panel.Children(func() {
		ui.Text(c, picker.heading).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			Padding(6, 8, 4, 8)
		for _, option := range picker.options {
			row := ui.ButtonBase(c.Key(picker.key+" "+option.HostID)).FillWidth().
				Padding(7, 8).Radius(6).Gap(8).
				Label(picker.key + " option " + option.Name)
			if row.Hovered() {
				row.Background(t.SurfaceHover)
			}
			row.Children(func() {
				if chatHostOptionIsDefault(option, picker.checkedID, localID) {
					ui.Icon(c, iconCheck).FontSize(10).TextColor(t.Accent).Shrink(0)
				} else {
					ui.Box(c).Width(12).Shrink(0)
				}
				ui.Text(c, option.Name).FontSize(textSize(textInterface, 0)).Grow(1).SingleLine().MinWidth(0)
				status, color := "在线", t.TextMuted
				if !option.Online {
					status, color = "离线", t.Warning
				}
				ui.Text(c, status).FontSize(textSize(textInterface, -2)).TextColor(color).Shrink(0)
			})
			if row.Clicked() {
				picker.onChoose(option.HostID)
			}
		}
		ui.Text(c, "离线 host 的消息会在其上线后执行").FontSize(textSize(textInterface, -2)).
			TextColor(t.TextMuted).Padding(6, 8, 4, 8)
	})
}

// openHostRebind anchors the host picker on one sidebar row.
func (a *App) openHostRebind(kind, id string) {
	a.sidebarState.rebind = hostRebindState{open: true, kind: kind, id: id}
}

// closeHostRebind dismisses the picker. The row keeps the last target; no
// panel is built while it is closed.
func (a *App) closeHostRebind() {
	a.sidebarState.rebind.open = false
}

// hostRebindPopover builds the picker under the row that asked for it. The
// check marks the row's current host, and an offline choice stays valid.
func (a *App) hostRebindPopover(c *ui.Context, anchor ui.Element, kind, id string) {
	target := &a.sidebarState.rebind
	if !target.open || target.kind != kind || target.id != id {
		return
	}
	current := ""
	switch kind {
	case hostRebindChat:
		if chat := a.chatByID(id); chat != nil {
			current = chat.meta.HostID
		}
	case hostRebindProject:
		if a.localDocs != nil {
			current = a.localDocs.ProjectHostBinding(id)
		}
	}
	heading := "更换聊天 host"
	if kind == hostRebindProject {
		heading = "更换项目 host"
	}
	ui.Popover(c, anchor, &target.open, func() {
		a.hostPickerPanel(c, hostPickerConfig{
			key:       "rebind " + kind + " host",
			panel:     "host rebind picker",
			heading:   heading,
			checkedID: current,
			options:   a.chatHostOptions(current),
			onChoose: func(hostID string) {
				a.closeHostRebind()
				if kind == hostRebindProject {
					a.rebindProjectHost(id, hostID)
					return
				}
				a.rebindChatHost(id, hostID)
			},
		})
	})
}

// sidebarChatBotLabel returns the owning bot's display name for a work chat
// spawned by a bot, or empty for user-created chats and bot chats themselves.
func (a *App) sidebarChatBotLabel(chat *chatState) string {
	if chat == nil || ChatRoleOf(chat.meta) == ChatRoleBot {
		return ""
	}
	botID := normalizeChatRef(chat.meta.BotID)
	if botID == "" {
		return ""
	}
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if project, ok := a.projectByID(projectID); ok {
		if bot, found := botByKeyFold(project, botID); found {
			if name := strings.TrimSpace(bot.Name); name != "" {
				return name
			}
		}
	}
	return BotDefaultName
}

// sidebarChatRow is one conversation in 最近: the artboard's two-line row —
// the title and its age on the first line, the deterministic status under
// it, and the leading state glyph only when the chat has a state to show.
func (a *App) sidebarChatRow(c *ui.Context, chat *chatState, projectHostID string, tr ui.ElementTransition) {
	t := c.Theme()
	state := a.sidebarView()
	deleting := a.chatDeleting(chat.meta.ID)
	active := !deleting && chat.meta.ID == a.activeChatID
	title := sidebarChatTitle(chat.meta.Title)
	subtitle := a.sidebarChatStatusSubtitle(chat)
	rowTipStatus := subtitle
	if !deleting {
		state.nav = append(state.nav, sidebarNavItem{chatID: chat.meta.ID})
	}
	navCursor := !deleting && state.navAt(sidebarNavItem{chatID: chat.meta.ID})
	now := time.Now()
	age := sidebarChatAge(chat, now)
	hostLabel, hostTip, hostOffline := sidebarChatHostLabel(chat, age, a.localDeviceID(), a.remoteHostStates())
	rowTip := sidebarChatTip(chat)
	if rowTipStatus != "" {
		rowTip += "\n" + rowTipStatus
	}
	if hostTip != "" {
		rowTip += "\n" + hostTip
	}
	var status sidebarGlyphLayers
	statusFade := false
	row := ui.Row(c).Key("sidebar-chat:" + chat.meta.ID).Transition(tr).
		FillWidth().Radius(10).Height(sidebarChatRowHeight).AlignItems(ui.Center)
	row.Children(func() {
		label := "chat row " + chat.meta.Title
		if deleting {
			label = "chat deleting " + chat.meta.Title
		}
		b := ui.ButtonBase(c).Grow(1).MinWidth(0).Height(sidebarChatRowHeight).
			Padding(7, 8).Radius(10).Gap(8).
			Label(label).Tooltip(rowTip).
			Children(func() {
				if deleting {
					status = sidebarGlyphLayers{box: sidebarWorkingGlyph(c, sbWorking, 16, sidebarIconCell,
						t.TextMuted, "chat status "+chat.meta.ID, "正在删除", "del:"+chat.meta.ID)}
				} else {
					var empty bool
					status, statusFade, empty = a.chatRowStatusGlyph(c, chat)
					// An idle row keeps the slot: titles stay on one left
					// edge as spinners come and go.
					if empty {
						ui.Box(c).Width(sidebarIconCell).Height(sidebarIconCell).Shrink(0).
							Label("chat status " + chat.meta.ID)
					}
				}
				_, weight := sidebarRowLook(t, active, false)
				titleColor := t.Text
				if deleting {
					titleColor = t.TextMuted
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(weight).
							TextColor(titleColor).SingleLine().Grow(1).MinWidth(0)
						if deleting {
							ui.Text(c, "删除中").FontSize(textSize(textCode, -1)).Font("monospace").
								TextColor(t.TextMuted).SingleLine().Shrink(0)
						} else if hostLabel != "" && strings.TrimSpace(chat.meta.HostID) != strings.TrimSpace(projectHostID) {
							color := t.TextMuted
							if hostOffline {
								color = t.Warning
							}
							tip := hostTip
							if at := sidebarChatAgeTip(chat); at != "" {
								tip += "\n" + at
							}
							slot := ui.Row(c).Shrink(0).Label("chat host " + chat.meta.ID).Tooltip(tip)
							slot.Children(func() {
								ui.Text(c, hostLabel).Font("monospace").
									FontSize(textSize(textCode, -1)).TextColor(color).SingleLine()
							})
						} else if age != "" {
							slot := ui.Row(c).Shrink(0).Label("chat time " + chat.meta.ID).
								Tooltip(sidebarChatAgeTip(chat))
							slot.Children(func() {
								ui.Text(c, age).Font("monospace").
									FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine()
							})
						}
					})
					botTag := a.sidebarChatBotLabel(chat)
					if deleting {
						ui.Text(c, "正在删除").FontSize(textSize(textInterface, -1)).
							TextColor(t.TextMuted).SingleLine()
					} else if subtitle != "" || botTag != "" {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							if botTag != "" {
								ui.Row(c).Padding(1, 5).Radius(4).Background(t.SurfaceHover).Shrink(0).
									Label("chat bot tag " + botTag).Children(func() {
									ui.Text(c, botTag).FontSize(textSize(textInterface, -2)).
										TextColor(t.TextMuted).SingleLine()
								})
							}
							if subtitle != "" {
								ui.Text(c, subtitle).FontSize(textSize(textInterface, -1)).
									TextColor(a.chatStatusSubtitleColor(t, subtitle)).SingleLine().Grow(1).MinWidth(0)
							}
						})
					}
				})
			})
		bg, _ := sidebarRowLook(t, active, b.Hovered())
		if bg != ui.Transparent {
			row.Background(bg)
		}
		if navCursor {
			row.BorderWidth(0.5).BorderColor(a.sidebarNavInk(t))
			ui.Box(c).Absolute().Width(1).Height(1).Opacity(0).Label("sidebar nav cursor")
		}
		if statusFade {
			status.fade(row, "chat-status", row.Hovered())
		}
		if !deleting {
			b.ContextMenu(func(m *ui.Menu) {
				a.sidebarChatMenuItems(m, chat)
			})
			a.hostRebindPopover(c, b, hostRebindChat, chat.meta.ID)
		}
		if deleting {
			return
		}
		if b.DoubleClicked() {
			a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
			return
		}
		if b.Clicked() {
			a.selectChat(chat.meta.ID)
		}
	})
}

// sidebarChatMenuItems is one chat's context menu: rename, host rebind,
// archive and delete. The waiting row and the recent row share it.
func (a *App) sidebarChatMenuItems(m *ui.Menu, chat *chatState) {
	if m.Item("重命名").Chosen() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
	}
	if m.Item("更换 host…").Chosen() {
		a.openHostRebind(hostRebindChat, chat.meta.ID)
	}
	// Archiving is a person's reversible hide. The project's bot chat has its
	// own page and is never archived from here, and a chat that can still
	// move on its own stays visible.
	if ChatRoleOf(chat.meta) != ChatRoleBot {
		reason := a.chatArchiveBlockedReason(chat)
		item := m.Item("归档").Disabled(reason != "")
		if reason != "" {
			item.Trailing(chatArchiveReasonLabel(reason))
		}
		if item.Chosen() {
			a.archiveChatFromSidebar(chat)
		}
	}
	m.Separator()
	if m.Item("删除").Chosen() {
		a.requestDeleteChat(chat.meta.ID)
	}
}

func (a *App) chatRowStatusGlyph(c *ui.Context, chat *chatState) (sidebarGlyphLayers, bool, bool) {
	t := c.Theme()
	title := chat.meta.Title
	activity, run := a.chatActivityFor(chat)
	if activity == chatRowQuestion {
		return sidebarAttentionGlyph(c, "chat needs answer "+title, "需要你回答"), true, false
	}
	if activity == chatRowApproval {
		return sidebarAttentionGlyph(c, "chat needs approval "+title, "等待批准"), true, false
	}
	if tip, lost := chatOrchAlert(chat); lost {
		return sidebarAttentionGlyph(c, "chat error "+title, tip), true, false
	}
	switch activity {
	case chatRowBlocked:
		tip := runDetail(run)
		if tip == "" {
			tip = "worker 被阻塞"
		}
		return sidebarAttentionGlyph(c, "chat blocked "+title, tip), true, false
	case chatRowWorking:
		return sidebarGlyphLayers{box: sidebarWorkingGlyph(c, sbWorking, 16, sidebarIconCell,
			t.TextMuted, "chat working "+title, "worker 正在运行", "chat:"+chat.meta.ID)}, false, false
	}
	if a.remoteChatWorking(chat) {
		// The host runs the turn; the row spins for it the same way a local
		// working chat does, but names the host rather than the orchestrator.
		return sidebarGlyphLayers{box: sidebarWorkingGlyph(c, sbWorking, 16, sidebarIconCell,
			t.TextMuted, "chat working "+title, "host 正在运行", "host:"+chat.meta.ID)}, false, false
	}
	if chat.orchWorking {
		return sidebarGlyphLayers{box: sidebarWorkingGlyph(c, sbWorking, 16, sidebarIconCell,
			t.TextMuted, "chat working "+title, "编排器正在运行", "side:"+chat.meta.ID)}, false, false
	}
	return sidebarGlyphLayers{}, false, true
}

// sidebarAttentionGlyph is the shared red attention dot in a chat row's
// leading cell. It is the same glyph and ink as the chat header and the
// failure rows; the tooltip names the reason.
func sidebarAttentionGlyph(c *ui.Context, label, tip string) sidebarGlyphLayers {
	return sidebarGlyph(c, sidebarIconFrames{rest: iconDot, hover: iconDot},
		6, sidebarIconCell, c.Theme().Danger, label, tip)
}

// sidebarChatAge is the row's compact age: now, 12m, 1h, 2d. It follows the
// saved last-change stamp, then the creation stamp, then the last row's own
// timestamp for transcripts restored before the metadata carried one.
func sidebarChatAge(chat *chatState, now time.Time) string {
	at := sidebarChatActivity(chat)
	if at.IsZero() {
		return ""
	}
	return relativeTime(at.Unix(), now)
}

func sidebarChatAgeTip(chat *chatState) string {
	at := sidebarChatActivity(chat)
	if at.IsZero() {
		return ""
	}
	return at.Local().Format("2006-01-02 15:04")
}

func sidebarChatActivity(chat *chatState) time.Time {
	if chat == nil {
		return time.Time{}
	}
	if chat.meta.Updated > 0 {
		return time.UnixMilli(chat.meta.Updated)
	}
	if chat.meta.Created > 0 {
		return time.Unix(chat.meta.Created, 0)
	}
	for i := len(chat.items) - 1; i >= 0; i-- {
		if !chat.items[i].Time.IsZero() {
			return chat.items[i].Time
		}
	}
	return time.Time{}
}

// sidebarChatHostLabel is the trailing slot of a remote chat row: the host
// name beside the age, and the tooltip naming the host and its online
// state. A local chat returns empty strings and keeps today's look (the
// local host is the default). An unpaired host reads offline.
func sidebarChatHostLabel(chat *chatState, age, localHostID string, states []RemoteHostState) (label, tip string, offline bool) {
	if chat == nil {
		return "", "", false
	}
	hostID := strings.TrimSpace(chat.meta.HostID)
	if hostID == "" || hostID == localHostID {
		return "", "", false
	}
	name := strings.TrimSpace(chat.meta.Host)
	if name == "" {
		name = hostID
	}
	online := false
	for _, state := range states {
		if state.HostID != hostID {
			continue
		}
		online = state.Connected
		if stateName := strings.TrimSpace(state.Name); stateName != "" {
			name = stateName
		}
		break
	}
	label = name
	if age != "" {
		label += " · " + age
	}
	status := "在线"
	if !online {
		status = "离线"
	}
	return label, name + " · " + status, !online
}

func sidebarChatTip(chat *chatState) string {
	title := sidebarChatTitle(chat.meta.Title)
	if !isDefaultChatTitle(chat.meta.Title) && title != chat.meta.Title {
		return title + "\n" + chat.meta.Title
	}
	return title
}

// openSidebarSearch shows the filter row and hands it the keyboard.
func (a *App) openSidebarSearch() {
	state := a.sidebarView()
	state.searchOpen = true
	state.filterFocus = true
}

// closeSidebarSearch hides the filter row, clears the query and returns the
// list to its normal rows.
func (a *App) closeSidebarSearch() {
	state := a.sidebarView()
	state.searchOpen = false
	state.filterFocus = false
	a.sidebarFilter = ""
	state.navOn, state.navIdx = false, -1
}

// sidebarTopControls is the band under the window cell: the project switcher
// always, and the filter row only while the person has opened it from the
// search icon or Cmd+K. Closing returns the row's space to the list.
func (a *App) sidebarTopControls(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	ui.Column(c).FillWidth().Shrink(0).Gap(8).Padding(6, 12, 6, 12).Children(func() {
		if state.searchOpen {
			// A washi field, not a card: no border, no glyph, the sand of a
			// filled control, and the one shortcut it answers to at its right
			// edge.
			row := ui.Row(c).Label("filter field").Height(rowHeightDense).Gap(7).
				Padding(0, 9).Radius(6).
				Background(t.SurfaceHover).
				AlignItems(ui.Center)
			a.sidebarFilterField(c, row, t, state)
		}
		a.sidebarProjectSwitcher(c)
	})
}

// sidebarFilterField fills the search row and draws the focus ring around a
// field that paints none itself.
func (a *App) sidebarFilterField(c *ui.Context, row ui.Element, t *ui.Theme, state *sidebarViewState) {
	var in ui.Element
	row.Children(func() {
		in = ui.TextInput(c, &a.sidebarFilter).Label("filter").Grow(1).
			BorderWidth(0).Background(ui.Transparent).Padding(2, 0).FontSize(textSize(textInterface, 0)).
			Placeholder("搜索项目、Bot、会话")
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
				a.closeSidebarSearch()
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
			clear := ui.ButtonBase(c).Padding(2, 6).Radius(5).Label("clear filter").
				Tooltip("清空过滤").Children(func() {
				ui.Text(c, "清空").FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted)
			})
			if clear.Hovered() {
				clear.Background(t.SurfaceHover)
			}
			if clear.Clicked() {
				a.sidebarFilter = ""
				state.navOn, state.navIdx = false, -1
			}
		}
	})
	// The input paints no border of its own, so the row carries the focus
	// hint as a ring inside the washi.
	if in.Focused() {
		row.BorderWidth(1).BorderColor(t.Focus)
	}
}

// sidebarProjectID is the one project the sidebar shows. An explicit
// switcher choice wins; otherwise the active chat's project, then the first
// project in read order.
func (a *App) sidebarProjectID() string {
	state := a.sidebarView()
	if id := strings.TrimSpace(state.project); id != "" {
		if _, ok := a.projectByID(id); ok {
			return id
		}
	}
	if chat := a.active(); chat != nil {
		if id := strings.TrimSpace(chat.meta.ProjectID); id != "" {
			if _, ok := a.projectByID(id); ok {
				return id
			}
		}
	}
	for _, project := range a.projects {
		if id := strings.TrimSpace(project.ID); id != "" {
			return id
		}
	}
	return ""
}

// selectSidebarProject switches the whole sidebar to one project and opens
// its most recent conversation, or its Bot when the project has none.
func (a *App) selectSidebarProject(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	state := a.sidebarView()
	state.project = id
	state.projectPicker = false
	state.navOn, state.navIdx = false, -1
	a.selectedProjectID = id
	if a.workbenchShell {
		a.syncWorkbenchTerminalSelection()
	}
	if project, ok := a.projectByID(id); ok && a.projectOnRemoteHost(project) {
		a.refreshRemoteProjectTerminals(project)
	}
	var target *chatState
	for _, chat := range a.chats {
		if strings.TrimSpace(chat.meta.ProjectID) != id ||
			ChatRoleOf(chat.meta) == ChatRoleBot || chatArchived(chat) {
			continue
		}
		if target == nil || newerChat(chat, target) {
			target = chat
		}
	}
	if target != nil {
		a.selectChat(target.meta.ID)
		return
	}
	if project, ok := a.projectByID(id); ok {
		for _, bot := range ProjectBots(project) {
			if chat := a.botChatForEntry(id, bot); chat != nil {
				a.selectChat(chat.meta.ID)
				return
			}
		}
	}
}

// sidebarProjectSwitcher replaces the old 全部/项目/Bots views with the
// projects themselves: three segments (the active one always among them)
// and a ⋯ menu for the rest. It sits under the search field on the same
// sand track.
func (a *App) sidebarProjectSwitcher(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	active := a.sidebarProjectID()
	groups := a.sidebarGroupsForFrame()
	counts := make(map[string]int, len(groups))
	for _, group := range groups {
		counts[group.project.ID] = len(group.chats)
	}
	if a.sidebarWidth < 236 {
		// Too narrow for three readable segments: one button carries the
		// active project and opens the same menu.
		name := ""
		if project, ok := a.projectByID(active); ok {
			name = project.Name
		}
		b := ui.ButtonBase(c.Key("sidebar all projects")).FillWidth().Height(32).Radius(9).
			Padding(0, 8).Label("sidebar all projects").Tooltip("切换项目").
			Background(t.SurfaceHover)
		b.Children(func() {
			ui.Text(c, name).FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
				SingleLine().Grow(1).MinWidth(0)
			ui.Text(c, "⋯").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if project, ok := a.projectByID(active); ok {
			b.ContextMenu(func(m *ui.Menu) {
				a.sidebarProjectMenuItems(m, project, true, counts[active] > 0, false)
			})
		}
		if b.Hovered() || state.projectPicker {
			b.Background(t.Surface)
		}
		if b.Clicked() {
			state.projectPicker = !state.projectPicker
		}
		ui.Popover(c, b, &state.projectPicker, func() { a.sidebarProjectPickerPanel(c) })
		return
	}
	ids := make([]string, 0, len(a.projects))
	names := make(map[string]string, len(a.projects))
	for _, project := range a.projects {
		id := strings.TrimSpace(project.ID)
		if id == "" {
			continue
		}
		ids = append(ids, id)
		names[id] = project.Name
	}
	shown := ids
	if len(shown) > 3 {
		shown = append([]string{}, ids[:3]...)
		found := false
		for _, id := range shown {
			if id == active {
				found = true
			}
		}
		if !found && active != "" {
			shown = append([]string{}, ids[:2]...)
			shown = append(shown, active)
		}
	}
	// The artboard's switcher: a 32 DIP sand track, 26 DIP segments, and the
	// chosen one lifted onto paper with a hairline and a soft shadow.
	ui.Row(c).Label("sidebar project switcher").FillWidth().Height(32).Padding(3).
		Radius(9).Gap(2).AlignItems(ui.Center).Background(t.SurfaceHover).Children(func() {
		for _, id := range shown {
			selected := id == active
			seg := ui.ButtonBase(c.Key("sidebar project "+id)).Grow(1).MinWidth(0).Height(26).Radius(7).
				Center().Padding(0, 6).Label("sidebar project segment " + id).Tooltip(names[id]).
				Children(func() {
					weight := 400
					ink := t.TextMuted
					if selected {
						weight, ink = 500, t.Text
					}
					ui.Row(c).Gap(3).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, names[id]).FontSize(textSize(textInterface, -1.5)).FontWeight(weight).
							TextColor(ink).SingleLine().Shrink(1).MinWidth(0)
						ui.Text(c, fmt.Sprint(counts[id])).Font("monospace").
							FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).Shrink(0)
					})
				})
			switch {
			case selected:
				seg.Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
					Shadow(0, 1, 3, 0, ui.RGBA(31, 30, 28, 0.08))
			case seg.Hovered():
				seg.Background(t.Surface)
			}
			if project, ok := a.projectByID(id); ok {
				seg.ContextMenu(func(m *ui.Menu) {
					a.sidebarProjectMenuItems(m, project, true, counts[id] > 0, false)
				})
			}
			if seg.Clicked() {
				a.selectSidebarProject(id)
			}
		}
		if len(ids) > 0 {
			more := ui.ButtonBase(c.Key("sidebar all projects")).Width(22).Height(26).Radius(6).
				Center().Label("sidebar all projects").Tooltip("全部项目")
			more.Children(func() {
				ui.Text(c, "⋯").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			})
			if more.Hovered() || state.projectPicker {
				more.Background(t.Surface)
			}
			if more.Clicked() {
				state.projectPicker = !state.projectPicker
			}
			ui.Popover(c, more, &state.projectPicker, func() {
				a.sidebarProjectPickerPanel(c)
			})
		}
	})
}

// sidebarProjectPickerPanel is the switcher's ⋯ menu: every project with
// its chat count, then the project manager.
func (a *App) sidebarProjectPickerPanel(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	active := a.sidebarProjectID()
	groups := a.sidebarGroupsForFrame()
	counts := make(map[string]int, len(groups))
	for _, group := range groups {
		counts[group.project.ID] = len(group.chats)
	}
	panel := ui.Column(c).Label("project picker").Width(228).Padding(6)
	panel.Children(func() {
		ui.Text(c, "项目").Label("project picker heading").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(6, 8, 4, 8)
		for _, project := range a.projects {
			id := strings.TrimSpace(project.ID)
			if id == "" {
				continue
			}
			row := ui.ButtonBase(c).FillWidth().Padding(7, 8).Radius(6).
				Label("project picker " + id)
			row.Children(func() {
				ui.Text(c, project.Name).FontSize(textSize(textInterface, 0)).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0)
				ui.Text(c, fmt.Sprint(counts[id])).Font("monospace").
					FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).Shrink(0)
			})
			switch {
			case id == active:
				row.Background(t.SurfacePressed)
			case row.Hovered():
				row.Background(t.SurfaceHover)
			}
			if row.Clicked() {
				a.selectSidebarProject(id)
			}
		}
		hairline(c, t.SurfacePressed, false).Margin(4, 0, 2, 0)
		manage := ui.ButtonBase(c).FillWidth().Padding(7, 8).Radius(6).
			Label("manage projects").Children(func() {
			ui.Text(c, "管理项目…").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if manage.Hovered() {
			manage.Background(t.SurfaceHover)
		}
		if manage.Clicked() {
			state.projectPicker = false
			a.openSettingsProjects()
		}
	})
}

// focusComposerFromSidebar asks the active chat's composer to take the
// keyboard on this frame's build, which happens after the sidebar.
func (a *App) focusComposerFromSidebar() {
	if chat := a.active(); chat != nil {
		chat.composer.restoreFocus = true
	}
}

// openSidebarNav opens the row the filter's arrows chose: its chat becomes
// active.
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
			return
		}
	}
	if item.projectID != "" && item.botID != "" {
		a.openBot(item.projectID, item.botID)
	}
}
