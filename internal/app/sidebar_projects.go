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
	sidebarRowHeight        float32 = 28
	sidebarIconCell         float32 = 16
	sidebarSectionHeight    float32 = 22
	sidebarBotRowHeight     float32 = 26
	sidebarProjectRowHeight float32 = 26
	// sidebarDisclosureWidth is the project chevron's cell: the design keeps
	// the fold mark inside the name's leading edge, not on a full icon cell.
	sidebarDisclosureWidth float32 = 12
	// sidebarChatExpandLimit is how many of a project's conversations the
	// list shows before the quiet "展开其余 N 条…" row; a filter or the
	// active chat opens the rest.
	sidebarChatExpandLimit = 4
)

// The sidebar's three views, as the segmented control names them.
const (
	sidebarModeAll      = "all"
	sidebarModeProjects = "projects"
	sidebarModeBots     = "bots"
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
	nav         []sidebarNavItem
	navIdx      int
	navOn       bool
	// mode is the segmented control's choice: 全部, 项目 or Bots. An empty
	// mode is 全部, so saved/old state keeps the whole list.
	mode string
	// expandedChats names projects whose whole chat list the "展开其余"
	// row has opened.
	expandedChats map[string]bool
	// rebind names the row whose context menu asked for a new host; the
	// picker is anchored to that row's button.
	rebind hostRebindState
	// botCreatePicker is the Bots + control's project chooser, used when no
	// project is selected.
	botCreatePicker bool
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

// projectChatsPane draws the project tree, the ungrouped conversations and
// their two section headers; the sidebar's single scroll owns overflow. The
// segmented control above narrows the pane to 项目 or Bots, as the design's
// three views do.
func (a *App) projectChatsPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	mode := state.mode
	if mode == "" {
		mode = sidebarModeAll
	}
	state.resetNav()
	groups := a.sidebarGroupsForFrame()
	projects := make([]sidebarProjectGroup, 0, len(groups))
	var ungrouped []*chatState
	for _, group := range groups {
		if group.project.ID == "" {
			ungrouped = group.chats
			continue
		}
		projects = append(projects, group)
	}
	bots := a.sidebarBotsForFrame()
	showBots := mode != sidebarModeProjects
	showProjects := mode != sidebarModeBots
	showChats := mode == sidebarModeAll
	ui.Column(c).FillWidth().Gap(2).Padding(0, 10, 8, 10).Children(func() {
		if showBots {
			a.sidebarBotsSection(c, bots)
			// An empty Bots list is only worth a word when the person asked
			// for it — the Bots view or a filter — not on every new install.
			if len(bots) == 0 && (mode == sidebarModeBots || cleanName(a.sidebarFilter) != "") {
				label, text := "no bots", "还没有项目 Bot"
				if cleanName(a.sidebarFilter) != "" {
					label, text = "no matching bots", "无匹配 Bot"
				}
				ui.Text(c, text).Label(label).FontSize(textSize(textInterface, -1)).TextColor(inkTertiaryColor(t)).
					Padding(2, 8, 4, 8)
			}
		}
		if showProjects {
			if showBots && len(bots) > 0 {
				// The design rules the project tree off from the bots above
				// it: one hairline and 6 DIP of air.
				hairline(c, t.SurfacePressed, false).Margin(6, 0, 4, 0).Label("sidebar section rule")
			}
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
					ui.Text(c, text).Label(label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
						Padding(2, 8, 4, 8)
				}
			}
			for _, group := range projects {
				a.sidebarProjectGroup(c, group)
			}

			if showChats {
				a.sidebarChatsHeader(c, len(ungrouped))
				for _, chat := range ungrouped {
					a.sidebarChatRow(c, chat, "")
				}
			}
		}
		if len(groups) == 0 && mode == sidebarModeAll {
			label, text := "no chats", "没有会话"
			if cleanName(a.sidebarFilter) != "" {
				label, text = "no matching chats", "无匹配会话"
			}
			ui.Text(c, text).Label(label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				Padding(2, 8, 6, 8)
		}
		// The 终端 section closes the list, after projects and chats: it is
		// the person's own workspace, not a chat's, so it never belongs to a
		// group above it.
		hairline(c, t.SurfacePressed, false).Margin(6, 0, 6, 0).Label("terminals section rule")
		a.sidebarTerminalsSection(c)
	})
}

// sidebarProjectGroup draws one project row and, while it is open, its
// conversations one indent deeper. A filter hit inside a folded group
// opens it for that frame, so matching content is never hidden. A long
// list keeps the design's four rows and one quiet "展开其余" row until the
// person opens it.
func (a *App) sidebarProjectGroup(c *ui.Context, group sidebarProjectGroup) {
	state := a.sidebarView()
	p := group.project
	projectMatches := filterMatch(a.sidebarFilter, p.Name, p.Host(), p.Path)
	filtered := cleanName(a.sidebarFilter) != ""
	forced := filtered && !projectMatches && len(group.chats) > 0
	expanded := !state.collapsed[p.ID] || forced
	a.sidebarProjectRow(c, p, expanded, len(group.chats))
	if !expanded {
		return
	}
	limit := len(group.chats)
	open := filtered || state.expandedChats[p.ID]
	if !open && len(group.chats) > sidebarChatExpandLimit {
		limit = sidebarChatExpandLimit
		// The open conversation never hides behind the fold: a chat chosen
		// from the filter or the board keeps its row visible.
		for i := sidebarChatExpandLimit; i < len(group.chats); i++ {
			if group.chats[i].meta.ID == a.activeChatID {
				open, limit = true, len(group.chats)
				break
			}
		}
	}
	for _, chat := range group.chats[:limit] {
		a.sidebarChatRow(c, chat, p.HostID)
	}
	if !open && limit < len(group.chats) {
		a.sidebarChatExpandRow(c, p, len(group.chats)-limit)
	}
	available := a.terminalsAvailable()
	for _, term := range a.projectTerminalsFor(p.ID) {
		presetName := ""
		if term.presetID != "" {
			if pr, ok := a.terminalPresetByID(term.presetID); ok {
				presetName = pr.Name
			}
		}
		if filtered && !projectMatches && !filterMatch(a.sidebarFilter, term.name, presetName, term.machineLabel()) {
			continue
		}
		a.sidebarProjectTerminalRow(c, term, available)
	}
}

// sidebarProjectTerminalRow renders one project-scoped terminal under its
// project in the sidebar, indented to align with the project's chats and marked
// with a terminal icon + status dot.
func (a *App) sidebarProjectTerminalRow(c *ui.Context, item *terminalItem, hcActions bool) {
	t := c.Theme()
	selected := a.terminals.selected == item
	status := terminalStatusText(item)
	tip := item.name + "\n" + item.machineLabel()
	if item.cwd != "" {
		tip += "\n" + item.cwd
	}
	tip += "\n" + status
	b := ui.ButtonBase(c).FillWidth().Height(sidebarRowHeight).Padding(0, 8, 0, sidebarDisclosureWidth+10).
		Radius(6).Gap(6).AlignItems(ui.Center).
		Label("sidebar project terminal " + item.name).Tooltip(tip).Children(func() {
		ui.Icon(c, iconTerminal).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		a.sidebarTerminalStatusDot(c, item)
		ui.Text(c, item.name).FontSize(textSize(textInterface, 0)).
			TextColor(t.Text).SingleLine().MinWidth(0).Grow(1)
		if item.presetID != "" {
			if pr, ok := a.terminalPresetByID(item.presetID); ok && pr.Name != "" && pr.Name != item.name {
				ui.Text(c, pr.Name).Font("monospace").FontSize(textSize(textCode, -2)).
					TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
			}
		}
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
func (a *App) sidebarChatExpandRow(c *ui.Context, p Project, rest int) {
	t := c.Theme()
	b := ui.ButtonBase(c).FillWidth().Height(24).Padding(0, 10).Radius(6).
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

// sidebarProjectsHeader is the 项目 section: its mark, short label and
// count. The whole row opens the project manager, whose own panel carries
// the one create action, so the sidebar does not repeat a sheet icon here.
// The project tree is context for the chat list, so its head keeps the
// smallest label tier and the secondary ink.
func (a *App) sidebarProjectsHeader(c *ui.Context, count int) {
	t := c.Theme()
	// The design's section caption: one uppercase word in the quietest ink
	// on a 22 DIP row; the count lives in the segmented control above. The
	// whole row still opens the project manager.
	b := ui.ButtonBase(c).FillWidth().Height(sidebarSectionHeight).Padding(0, 8).
		AlignItems(ui.Center).Shrink(0).Label("project section row").
		Tooltip(fmt.Sprintf("管理项目 · 共 %d 个", count))
	b.Children(func() {
		ui.Text(c, "PROJECTS").FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(inkTertiaryColor(t)).SingleLine()
		ui.Spacer(c)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openSettingsProjects()
	}
}

// sidebarChatsHeader is the 会话 section: conversations that belong to no
// project. The stored state is "ungrouped"; the visible word is shorter.
// New conversations come from the title row, which follows the active
// project, so no second sheet icon sits here.
func (a *App) sidebarChatsHeader(c *ui.Context, count int) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(sidebarSectionHeight).Padding(0, 8).
		AlignItems(ui.Center).Shrink(0).Label("chats section row").
		Tooltip(fmt.Sprintf("未分组会话 · %d 个；项目会话显示在各自项目下", count)).Children(func() {
		ui.Text(c, "CHATS").FontSize(textSize(textInterface, -2)).FontWeight(600).
			TextColor(inkTertiaryColor(t)).SingleLine().
			Tooltip("未分组会话；项目会话显示在各自项目下")
	})
}

// sidebarSectionHeader is the one shape every count-bearing section head
// shares: mark cell, 11 DIP label, total, then optional warning counts and
// trailing controls. Its tooltip explains what the total counts.
func (a *App) sidebarSectionHeader(c *ui.Context, label, text string, frames sidebarIconFrames,
	count int, countTip string, extra, trailing func(), onClick func(), tip string) {
	t := c.Theme()
	var mark sidebarGlyphLayers
	body := func() {
		mark = sidebarGlyph(c, frames, 14, sidebarIconCell, t.TextMuted, label, text)
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().Tooltip(text)
		ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
			Tooltip(countTip)
		if extra != nil {
			extra()
		}
		ui.Spacer(c)
		if trailing != nil {
			trailing()
		}
	}
	if onClick != nil {
		// A toggleable head is one button: the whole row takes the click
		// and the hover fill, like a row, without a chevron.
		b := ui.ButtonBase(c).FillWidth().Height(sidebarRowHeight).Padding(0, 16).Gap(6).
			AlignItems(ui.Center).Shrink(0).Label(label + " row").Tooltip(tip).Children(body)
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			onClick()
		}
		mark.fade(b, "section-mark", b.Hovered())
		return
	}
	row := ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 16).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label(label + " row").Children(body)
	mark.fade(row, "section-mark", row.Hovered())
}

// sidebarRowLook is the selection vocabulary for chats and runs: the same
// neutral fill and the same weight, and a lighter hover that never reads as a
// choice. A project row keeps the selected weight but takes its own quieter
// fill from sidebarProjectRowLook.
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

// sidebarProjectRowLook is the quieter selection vocabulary for the project
// tree: the chosen project is context for the chat list, so its fill stays
// lighter than a chosen chat's SurfacePressed. Hover is lighter still.
func sidebarProjectRowLook(t *ui.Theme, selected, hovered bool) ui.Color {
	switch {
	case selected:
		return t.SurfaceHover
	case hovered:
		return t.SurfaceHover.Mix(t.Background, 0.55)
	default:
		return ui.Transparent
	}
}

// projectHostLabel names the machine a project lives on for its sidebar
// row. A named hc machine wins because it says where the path lives for the
// local hc-machine case. Otherwise the project is either this device or the
// jijm host its workspace row is bound to; a remote binding must never read
// "local", even when an older row left Machine empty. nameOf resolves a
// remote host id to its display name.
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

// sidebarProjectRow is one project: the row that selects it. A row with
// chats carries its own disclosure at the leading edge; the rest of the row
// selects the project and opens the group, and a new chat in it lives in the
// row's context menu (and Cmd+N follows the active project), so the sidebar
// keeps one sheet icon on its title row instead of one per project.
func (a *App) sidebarProjectRow(c *ui.Context, p Project, expanded bool, chats int) {
	t := c.Theme()
	state := a.sidebarView()
	selected := p.ID == a.selectedProjectID
	localID := a.localDeviceID()
	hostLabel := projectHostLabel(p, localID, a.hostDisplayName)
	unpaired := projectHostUnpaired(p, localID, a.remoteHostStates())
	rowTip := p.Name + "\n" + hostLabel
	if unpaired {
		rowTip += "\n" + projectHostUnpairedSidebarTip
	}
	rowTip += "\n" + p.Path
	// The row is the name and its total: a machine this device owns needs no
	// label at all. Only a binding to another host says so, in plain text,
	// because that is the one case a person must not misread.
	remoteHost := strings.TrimSpace(p.HostID) != "" && strings.TrimSpace(p.HostID) != localID
	projectTerms := a.projectTerminalsFor(p.ID)
	hasChats := chats > 0 || len(projectTerms) > 0
	row := ui.Row(c).FillWidth().Height(sidebarProjectRowHeight).Gap(2).AlignItems(ui.Center)
	row.Children(func() {
		// The disclosure is its own small button beside the name, so folding
		// the group never selects the project and selecting it always opens.
		// A project without chats keeps an empty cell so every name starts at
		// the same place.
		if hasChats {
			a.sidebarProjectDisclosure(c, p, expanded)
		} else {
			ui.Box(c).Width(sidebarDisclosureWidth).Height(sidebarProjectRowHeight).Shrink(0)
		}
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Height(sidebarProjectRowHeight).Padding(0, 8).Radius(6).Gap(6).
			Label("sidebar project " + p.Name).Tooltip(rowTip).Children(func() {
			// The design's project row is the tree's one strong line: the
			// name in the body ink at semibold, the chat total mono beside it.
			ui.Text(c, p.Name).FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
				SingleLine().MinWidth(0).Grow(1)
			if chats > 0 {
				ui.Text(c, fmt.Sprint(chats)).Font("monospace").
					FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).
					SingleLine().Shrink(0).Tooltip(fmt.Sprintf("%d 个会话", chats))
			}
			if a.sidebarWidth >= defaultSidebarWidth && remoteHost {
				{
					hostText, hostTip, maxWidth := hostLabel, hostLabel, float32(76)
					if unpaired {
						hostText += projectHostUnpairedSuffix
						hostTip = hostText + "\n" + projectHostUnpairedSidebarTip
						maxWidth = 120
					}
					ui.Text(c, hostText).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
						MaxWidth(maxWidth).Tooltip(hostTip)
				}
			}
		})
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("新建聊天").Disabled(a.stopping).Chosen() {
				a.newChatForProject(p.ID)
			}
			if m.Item("新建聊天（LayerFS Beta）").Disabled(!a.canCreateLayerFSChat(p)).Tooltip("从项目的 Git 基线创建独立工作区").Chosen() {
				a.newLayerFSChat(p)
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
			if hasChats {
				fold := "折叠项目"
				if !expanded {
					fold = "展开项目"
				}
				if m.Item(fold).Chosen() {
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
		})
		a.hostRebindPopover(c, b, hostRebindProject, p.ID)
		bg := sidebarProjectRowLook(t, selected, b.Hovered())
		if bg != ui.Transparent {
			b.Background(bg)
		}
		if b.Clicked() {
			state.collapsed[p.ID] = false
			a.selectProject(p.ID)
			a.refreshRemoteProjectTerminals(p)
		}
	})
}

// sidebarProjectDisclosure is the project row's leading fold control: one
// small chevron, down while the group is open and right while it is folded,
// in the row's muted ink. It is a separate button from the row itself, so a
// click folds the group without selecting the project.
func (a *App) sidebarProjectDisclosure(c *ui.Context, p Project, expanded bool) {
	t := c.Theme()
	state := a.sidebarView()
	tip := "折叠项目"
	if !expanded {
		tip = "展开项目"
	}
	b := ui.ButtonBase(c).Width(sidebarDisclosureWidth).Height(22).Radius(4).Center().
		Label("sidebar project disclosure " + p.Name).Tooltip(tip).Children(func() {
		// The one glyph turns rather than swapping, so the control keeps its
		// position and reads the same open and closed.
		ui.Icon(c, iconChevronDown).FontSize(10).TextColor(t.TextMuted).Shrink(0).
			Rotate(chatDisclosureAngle(expanded))
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		state.collapsed[p.ID] = expanded
	}
}

// sidebarHostChip is the project row's local-machine chip: the plug and the
// word "local" in one quiet pill, as the artboard draws it. The pill keeps
// only a hairline and the secondary ink, so it annotates the project row
// instead of pulling the eye away from the chat list.
func sidebarHostChip(c *ui.Context, host string) {
	t := c.Theme()
	ui.Row(c).Shrink(0).Gap(3).Padding(2, 6, 2, 4).Radius(999).
		BorderWidth(0.5).BorderColor(t.Border).
		Children(func() {
			ui.Icon(c, sbPlugIcon.rest).FontSize(10).TextColor(t.TextMuted)
			ui.Text(c, host).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).SingleLine()
		})
}

// chatHostOption is one choice in the new-chat host picker.
type chatHostOption struct {
	HostID string
	Name   string
	Local  bool
	Online bool
}

// chatHostOptions builds the picker's list: this machine, then every paired
// host, with the default host moved to the front. Pairing order is kept
// otherwise.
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
	// The design's one square in the band: 28 DIP of sand with a plus, the
	// same control at every width.
	b := ui.ButtonBase(c).Width(28).Height(28).Radius(6).Center().
		Label("new session sidebar").Tooltip("新建会话（⌘N）").
		Disabled(a.stopping).Background(t.SurfaceHover).Children(func() {
		ui.Text(c, "+").FontSize(textSize(textInterface, 3)).FontWeight(500).TextColor(t.Text)
	})
	if a.stopping {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfacePressed)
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
	localID := a.localDeviceID()
	panel := ui.Column(c).Label(picker.panel).Width(228).Padding(6).Radius(10).
		Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.16))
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
			options:   chatHostOptions(current, a.localDeviceID(), a.remoteHostStates()),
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

// sidebarChatRow is one conversation: a click switches to it, a double
// click or the context menu renames it. The leading 16 DIP slot is the
// worker's state, never the conversation glyph; the right end is when the
// conversation last moved. Deleting stays in the context menu.
func (a *App) sidebarChatRow(c *ui.Context, chat *chatState, projectHostID string) {
	t := c.Theme()
	state := a.sidebarView()
	deleting := a.chatDeleting(chat.meta.ID)
	active := !deleting && chat.meta.ID == a.activeChatID
	title := sidebarChatTitle(chat.meta.Title)
	// The state word is the row's tooltip now; the row itself stays one
	// line, so the status rides on the leading dot.
	subtitle := a.sidebarChatStatusSubtitle(chat)
	rowTipStatus := subtitle
	// A deleting row is visible but not openable: the filter's arrows and
	// Enter never land on a sidecar that is already closing.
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
	statusFade, statusEmpty := false, false
	row := ui.Row(c).FillWidth().Radius(6).
		Height(sidebarRowHeight).AlignItems(ui.Center)
	var b ui.Element
	row.Children(func() {
		label := "chat row " + chat.meta.Title
		if deleting {
			label = "chat deleting " + chat.meta.Title
		}
		b = ui.ButtonBase(c).Grow(1).MinWidth(0).Height(sidebarRowHeight).
			Padding(0, 10).Radius(6).Gap(8).
			Label(label).Tooltip(rowTip).
			Children(func() {
				if deleting {
					status = sidebarGlyphLayers{box: sidebarWorkingGlyph(c, sbWorking, 16, sidebarIconCell,
						t.TextMuted, "chat status "+chat.meta.ID, "正在删除", "del:"+chat.meta.ID)}
				} else {
					status, statusFade, statusEmpty = a.chatRowStatusGlyph(c, chat)
				}
				if statusEmpty {
					ui.Box(c).Width(sidebarIconCell).Height(sidebarIconCell).Shrink(0).
						Label("chat status " + chat.meta.ID)
				}
				_, weight := sidebarRowLook(t, active, false)
				titleColor := t.Text
				if deleting {
					titleColor = t.TextMuted
				}
				// One line: the title, and at the far edge its age. The
				// state is the leading dot and the tooltip; a second line of
				// prose would turn every row into a card. The title keeps a
				// growing column so it, not the age, takes the spare width.
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, title).FontSize(textSize(textInterface, 0)).FontWeight(weight).TextColor(titleColor).
						SingleLine().MinWidth(0).Grow(1)
				})
				if deleting {
					ui.Row(c).Label("chat deleting time " + chat.meta.ID).Shrink(0).
						Tooltip("正在删除").Children(func() {
						ui.Text(c, "删除中").FontSize(textSize(textCode, -1)).Font("monospace").
							TextColor(t.TextMuted).SingleLine()
					})
				} else if hostLabel != "" && strings.TrimSpace(chat.meta.HostID) != strings.TrimSpace(projectHostID) {
					// A remote chat's trailing slot names its host beside
					// the age; an offline host uses the warning ink.
					color := t.TextMuted
					if hostOffline {
						color = t.Warning
					}
					tip := hostTip
					if at := sidebarChatAgeTip(chat); at != "" {
						tip += "\n" + at
					}
					ui.Row(c).Label("chat host " + chat.meta.ID).Shrink(0).
						Tooltip(tip).Children(func() {
						ui.Text(c, hostLabel).FontSize(textSize(textCode, -1)).Font("monospace").
							TextColor(color).SingleLine()
					})
				} else if age != "" {
					ui.Row(c).Label("chat time " + chat.meta.ID).Shrink(0).
						Tooltip(sidebarChatAgeTip(chat)).Children(func() {
						ui.Text(c, age).FontSize(textSize(textCode, -1)).Font("monospace").
							TextColor(t.TextMuted).SingleLine()
					})
				}
			})
	})
	if !deleting {
		b.ContextMenu(func(m *ui.Menu) {
			if m.Item("重命名").Chosen() {
				a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
			}
			if chat.meta.LayerFSProject != "" && m.Item("保存 LayerFS 工作区").Disabled(!a.canSaveLayerFSChat(chat)).Chosen() {
				a.saveLayerFSChat(chat)
			}
			if m.Item("更换 host…").Disabled(chat.meta.LayerFSProject != "").Chosen() {
				a.openHostRebind(hostRebindChat, chat.meta.ID)
			}
			// Archiving is a person's reversible hide. The project's bot
			// chat has its own page and is never archived from here, and a
			// chat that can still move on its own stays visible.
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
		})
		a.hostRebindPopover(c, b, hostRebindChat, chat.meta.ID)
	}
	bg, _ := sidebarRowLook(t, active, b.Hovered())
	if bg != ui.Transparent {
		row.Background(bg)
	}
	if navCursor {
		row.BorderWidth(0.5).BorderColor(t.Accent)
	}
	if statusFade {
		status.fade(row, "chat-status", row.Hovered())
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
}

// chatRowStatusGlyph selects the one state the row's leading slot shows.
// A waiting person outranks a failure, a failure outranks a worker, and a
// quiet conversation leaves the slot empty rather than filling it with a
// chat glyph.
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

// sidebarFilterPane is the sidebar's search box. Cmd+K hands it the
// keyboard; with a query in it, the arrows walk the visible conversations
// and runs, Enter opens one, and Esc clears and hands the keyboard back to
// the composer. An empty query keeps the arrows for text editing. Idle, a
// ⌘K keycap at its right end takes a click too, and keeps the keyboard
// reachable while the field is empty; while the field has the keyboard the
// row's border takes the theme's focus color, since the input itself has no
// border to ring.
func (a *App) sidebarFilterPane(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	var row ui.Element
	// The design's filter block: the search field and the three-view
	// segmented control on one 12 DIP inset, with the list below.
	ui.Column(c).FillWidth().Shrink(0).Gap(8).Padding(6, 12, 6, 12).Children(func() {
		// A washi field, not a card: no border, no glyph, the sand of a filled
		// control, and the one shortcut it answers to at its right edge.
		row = ui.Row(c).Label("filter field").Height(rowHeightDense).Gap(7).
			Padding(0, 9).Radius(6).
			Background(t.SurfaceHover).
			AlignItems(ui.Center)
		a.sidebarFilterField(c, row, t, state)
		if a.sidebarWidth >= 180 {
			a.sidebarFilterSegments(c)
		}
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
		// The shortcut stays in reach while the field is idle and the pane
		// has room for it; a click moves the keyboard there. The design
		// prints it as plain mono ink, not as a keycap.
		if a.sidebarFilter == "" && !in.Focused() && a.sidebarWidth >= 200 {
			key := ui.Text(c, "⌘K").Label("filter shortcut").
				Font("monospace").FontSize(textSize(textCode, -1)).TextColor(inkTertiaryColor(t)).
				Shrink(0)
			key.OnClick(func() { state.filterFocus = true })
		}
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

// sidebarMode is the segmented control's current view; unset is 全部.
func (a *App) sidebarMode() string {
	if mode := a.sidebarView().mode; mode != "" {
		return mode
	}
	return sidebarModeAll
}

// sidebarFilterSegments is the design's three-view control: 全部, 项目 and
// Bots, each label carrying the total it would show. It sits under the
// search field on the same sand track.
func (a *App) sidebarFilterSegments(c *ui.Context) {
	t := c.Theme()
	state := a.sidebarView()
	projects := 0
	for _, group := range a.sidebarGroupsForFrame() {
		if group.project.ID != "" {
			projects++
		}
	}
	bots := len(a.sidebarBotsForFrame())
	ui.Row(c).Label("sidebar filter segments").FillWidth().Height(26).Padding(2, 6).
		Radius(6).Gap(0).AlignItems(ui.Center).Background(t.SurfaceHover).Children(func() {
		segment := func(mode, label, tip string) {
			selected := a.sidebarMode() == mode
			b := ui.ButtonBase(c.Key("sidebar filter " + mode)).Grow(1).Height(22).Radius(4).
				Center().Label("sidebar filter " + mode).Tooltip(tip)
			b.Children(func() {
				weight := 400
				if selected {
					weight = 500
				}
				ui.Text(c, label).FontSize(textSize(textInterface, -1)).FontWeight(weight).
					TextColor(t.TextMuted).SingleLine()
			})
			switch {
			case selected:
				b.Background(t.Background)
			case b.Hovered():
				b.Background(t.Surface)
			}
			if b.Clicked() {
				state.mode = mode
				state.navOn, state.navIdx = false, -1
			}
		}
		segment(sidebarModeAll, "全部", "项目、Bot 和会话都在一列")
		segment(sidebarModeProjects, fmt.Sprintf("项目 %d", projects), "只看项目")
		segment(sidebarModeBots, fmt.Sprintf("Bots %d", bots), "只看每个项目的 Bot")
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
