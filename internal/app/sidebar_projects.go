package app

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// Every sidebar row shares one geometry: a 16 DIP icon cell and a 32 DIP
// row. A chat's status slot sits in the same column as a run's status icon.
const (
	sidebarRowHeight float32 = 32
	sidebarIconCell  float32 = 16
)

type sidebarProjectGroup struct {
	project Project
	chats   []*chatState
}

// sidebarNavItem is one row the filter's arrow keys can open.
type sidebarNavItem struct {
	chatID string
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
		a.sidebarBotsSection(c, a.sidebarBotEntries())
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

		a.sidebarChatsHeader(c, len(ungrouped))
		for _, chat := range ungrouped {
			a.sidebarChatRow(c, chat)
		}
		if len(groups) == 0 {
			label, text := "no chats", "没有会话"
			if cleanName(a.sidebarFilter) != "" {
				label, text = "no matching chats", "无匹配会话"
			}
			ui.Text(c, text).Label(label).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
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

// sidebarProjectsHeader is the 项目 section: its mark, short label and
// count. The whole row opens the project manager, whose own panel carries
// the one create action, so the sidebar does not repeat a sheet icon here.
// The project tree is context for the chat list, so its head keeps the
// smallest label tier and the secondary ink.
func (a *App) sidebarProjectsHeader(c *ui.Context, count int) {
	t := c.Theme()
	var mark sidebarGlyphLayers
	row := ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 4).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label("project section row").Children(func() {
		b := ui.ButtonBase(c).Grow(1).Height(sidebarRowHeight).Label("project section").Tooltip("管理项目").
			Justify(ui.Start).Gap(6).AlignItems(ui.Center).Padding(0, 4).Radius(6).Children(func() {
			mark = sidebarGlyph(c, sbSectionProjects, 12, sidebarIconCell, t.TextMuted,
				"project section icon", "项目")
			ui.Text(c, "项目").FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).SingleLine()
			ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textCode, -2)).Font("monospace").TextColor(t.TextMuted).
				Tooltip(fmt.Sprintf("共 %d 个项目", count))
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.openProjectModal()
		}
	})
	mark.fade(row, "section-mark", row.Hovered())
}

// sidebarChatsHeader is the 会话 section: conversations that belong to no
// project. The stored state is "ungrouped"; the visible word is shorter.
// New conversations come from the title row, which follows the active
// project, so no second sheet icon sits here.
func (a *App) sidebarChatsHeader(c *ui.Context, count int) {
	t := c.Theme()
	var mark sidebarGlyphLayers
	row := ui.Row(c).FillWidth().Height(sidebarRowHeight).Padding(0, 8).Gap(6).
		AlignItems(ui.Center).Shrink(0).Label("chats section row").Children(func() {
		mark = sidebarGlyph(c, sbSectionChats, 14, sidebarIconCell, t.TextMuted,
			"chats section", "未分组会话")
		ui.Text(c, "会话").Label("未分组会话").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine().
			Tooltip("未分组会话；项目会话显示在各自项目下")
		ui.Text(c, fmt.Sprint(count)).FontSize(textSize(textCode, -1)).Font("monospace").TextColor(t.TextMuted).
			Tooltip(fmt.Sprintf("%d 个未分组会话", count))
	})
	mark.fade(row, "section-mark", row.Hovered())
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
func (a *App) sidebarProjectRow(c *ui.Context, p Project, expanded, hasChats bool) {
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
	// Only a project this device owns and runs here gets the local chip; a
	// remote binding always shows the host as plain text.
	localHost := strings.TrimSpace(p.Machine) == "" &&
		(strings.TrimSpace(p.HostID) == "" || strings.TrimSpace(p.HostID) == localID)
	row := ui.Row(c).FillWidth().Height(sidebarRowHeight).Gap(2).AlignItems(ui.Center)
	row.Children(func() {
		// The disclosure is its own small button beside the name, so folding
		// the group never selects the project and selecting it always opens.
		// A project without chats keeps an empty cell so every name starts at
		// the same place.
		if hasChats {
			a.sidebarProjectDisclosure(c, p, expanded)
		} else {
			ui.Box(c).Width(sidebarIconCell).Height(sidebarRowHeight).Shrink(0)
		}
		b := ui.ButtonBase(c).MinWidth(0).Grow(1).Height(sidebarRowHeight).Padding(0, 8).Radius(6).Gap(6).
			Label("sidebar project " + p.Name).Tooltip(rowTip).Children(func() {
			_, weight := sidebarRowLook(t, selected, false)
			ui.Text(c, p.Name).FontSize(textSize(textInterface, 0)).FontWeight(weight).TextColor(t.TextMuted).
				SingleLine().MinWidth(0).Grow(1)
			if a.sidebarWidth >= defaultSidebarWidth {
				if localHost {
					sidebarHostChip(c, hostLabel)
				} else {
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
				a.openProjectModal()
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
	b := ui.ButtonBase(c).Width(sidebarIconCell).Height(22).Radius(4).Center().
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
	b := sidebarIconButton(c, sbNew, 16, "new session sidebar", "新建会话（⌘N）", a.stopping, a.newChat)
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
		heading:   "新会话绑定 host",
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
func (a *App) sidebarChatRow(c *ui.Context, chat *chatState) {
	t := c.Theme()
	state := a.sidebarView()
	deleting := a.chatDeleting(chat.meta.ID)
	active := !deleting && chat.meta.ID == a.activeChatID
	title := sidebarChatTitle(chat.meta.Title)
	subtitle := a.sidebarChatStatusSubtitle(chat)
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
			Padding(0, 8).Radius(6).Gap(8).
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
				ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
					ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(weight).TextColor(titleColor).
						SingleLine().MinWidth(0)
					if subtitle != "" {
						ui.Text(c, subtitle).Label("chat subtitle " + chat.meta.ID + " " + subtitle).
							FontSize(textSize(textInterface, -1)).
							TextColor(a.chatStatusSubtitleColor(t, subtitle)).
							SingleLine().MinWidth(0).Tooltip(subtitle)
					}
				})
				if deleting {
					ui.Row(c).Label("chat deleting time " + chat.meta.ID).Shrink(0).
						Tooltip("正在删除").Children(func() {
						ui.Text(c, "删除中").FontSize(textSize(textCode, -2)).Font("monospace").
							TextColor(t.TextMuted).SingleLine()
					})
				} else if hostLabel != "" {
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
						ui.Text(c, hostLabel).FontSize(textSize(textCode, -2)).Font("monospace").
							TextColor(color).SingleLine()
					})
				} else if age != "" {
					ui.Row(c).Label("chat time " + chat.meta.ID).Shrink(0).
						Tooltip(sidebarChatAgeTip(chat)).Children(func() {
						ui.Text(c, age).FontSize(textSize(textCode, -2)).Font("monospace").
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
			if m.Item("更换 host…").Chosen() {
				a.openHostRebind(hostRebindChat, chat.meta.ID)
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
	if title != strings.TrimSpace(chat.meta.Title) {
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
	var search sidebarGlyphLayers
	row := ui.Row(c).Label("filter field").Height(30).Gap(7).
		Margin(8, 8, 4, 8).Padding(0, 8).Radius(6).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		AlignItems(ui.Center)
	var in ui.Element
	row.Children(func() {
		search = sidebarGlyph(c, sbSearch, 12, 12, t.TextMuted, "sidebar search", "过滤")
		in = ui.TextInput(c, &a.sidebarFilter).Label("filter").Grow(1).
			BorderWidth(0).Background(ui.Transparent).Padding(2, 0).FontSize(textSize(textInterface, 0)).
			Placeholder("过滤项目、Bot、聊天")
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
		// has room for it; a click moves the keyboard there.
		if a.sidebarFilter == "" && !in.Focused() && a.sidebarWidth >= 200 {
			key := ui.Text(c, "⌘K").Label("filter shortcut").
				Font("monospace").FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
				Padding(1, 4).Radius(4).Background(t.Surface).
				BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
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
	search.fade(row, "filter-search", row.Hovered())
	// The input paints no border of its own, so the row carries the focus
	// hint. Focus keeps the theme's accent, which sidebarAppearance leaves
	// alone while it neutralizes Accent for list selection.
	if in.Focused() {
		row.BorderColor(t.Focus)
	}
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
		}
	}
}
