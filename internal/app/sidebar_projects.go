package app

import (
	"sort"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const sidebarRowHeight = jui.RowHeightDense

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

func (a *App) sidebarProjectGroups() []sidebarProjectGroup {
	// A BotHome row is a bot's storage, not a directory the person works in,
	// so it never gets a project group: its bot lives in the Bots rows.
	projects := core.WorkProjects(a.projects)
	groups := make([]sidebarProjectGroup, len(projects))
	indices := make(map[string]int, len(projects))
	matches := make([]bool, len(projects))
	for i, p := range projects {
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
	if len(ungrouped) > 0 || (len(projects) == 0 && cleanName(a.sidebarFilter) == "") {
		sortChatsByRecency(ungrouped)
		// General chats are the everyday ones, so their group leads the
		// list ahead of every project group.
		return append([]sidebarProjectGroup{{chats: ungrouped}}, out...)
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

type sidebarRunsData struct {
	runs      []Run
	total     int
	filtered  bool
	available bool
}

func sidebarRowLook(t *ui.Theme, selected, hovered bool) (s.Color, int) {
	switch {
	case selected:
		return jui.SidebarSelectedFill(t), 600
	case hovered:
		return t.SurfaceHover, 500
	default:
		return s.Transparent, 500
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
		HostID: localID, Name: i18n.T("This Mac", "本机"), Local: true, Online: true,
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

// hostPickerPanel lists every paired host with its online state. An offline
// host stays selectable because the chat and its messages only wait, they
// are not refused.
func (a *App) hostPickerPanel(picker hostPickerConfig) {
	localID := a.localExecutionHostID()
	panel := ui.Column().Label(picker.panel).Style(s.Width(228), s.Padding(jui.Space8))
	panel.Children(func() {
		ui.Text(picker.heading).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8))
		for _, option := range picker.options {
			option := option
			row := ui.ButtonBase().Key(picker.key+" "+option.HostID).Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8),
				s.Hover(s.Background(s.Palette.SurfaceHover))).
				Label(picker.key + " option " + option.Name)
			row.Children(func() {
				if chatHostOptionIsDefault(option, picker.checkedID, localID) {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.Accent), s.NoShrink(true))
				} else {
					ui.Box().Style(s.Width(12), s.NoShrink(true))
				}
				ui.Text(option.Name).Style(s.FontSize(textSize(textInterface, 0)), s.Grow(1), s.SingleLine(true), s.MinWidth(0))
				status, color := "在线", s.Palette.TextMuted
				if !option.Online {
					status, color = "离线", s.Palette.Warning
				}
				ui.Text(status).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(color), s.NoShrink(true))
			})
			row.OnClick(func() {
				picker.onChoose(option.HostID)
				a.publishUI()
			})
		}
		ui.Text("离线 host 的消息会在其上线后执行").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.
			TextMuted), s.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8))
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
func (a *App) hostRebindPopover(anchor ui.Element, kind, id string) {
	target := &a.sidebarState.rebind
	targetOpen := sel(a, func() bool { return target.open && target.kind == kind && target.id == id })
	ui.Show(targetOpen, func() {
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
		ui.Popover(anchor, a.bindBool(&target.open), func(panel ui.Element) {
			panel.Style(jui.PopoverMotion())
			a.hostPickerPanel(hostPickerConfig{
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
	})
}

// sidebarChatBotLabel returns the owning bot's display name for a work chat
// spawned by a bot, or empty for user-created chats and bot chats themselves.
func (a *App) botHomeForChat(chat *chatState) (projectID, botID string, bot Bot, ok bool) {
	if chat == nil {
		return "", "", Bot{}, false
	}
	botID = normalizeChatRef(chat.meta.BotID)
	if botID == "" {
		return "", "", Bot{}, false
	}
	projectID = strings.TrimSpace(chat.meta.ProjectID)
	if project, found := a.projectByID(projectID); found {
		if b, match := core.FindBot(project, botID); match {
			return project.ID, b.Key(), b, true
		}
		if parent := a.chatByID(chat.meta.ParentChat); parent != nil {
			if home, found := a.projectByID(strings.TrimSpace(parent.meta.ProjectID)); found {
				if b, match := core.FindBot(home, botID); match {
					return home.ID, b.Key(), b, true
				}
			}
		}
		homeID, ownerBotID := core.ProjectOwner(project)
		if ownerBotID == botID && homeID != "" {
			if home, found := a.projectByID(homeID); found {
				if b, match := core.FindBot(home, botID); match {
					return home.ID, b.Key(), b, true
				}
			}
		}
	}
	for _, p := range a.projects {
		if !p.BotHome {
			continue
		}
		if b, match := core.FindBot(p, botID); match {
			return p.ID, b.Key(), b, true
		}
	}
	return "", "", Bot{}, false
}

func (a *App) sidebarChatBotLabel(chat *chatState) string {
	if chat == nil || ChatRoleOf(chat.meta) == ChatRoleBot {
		return ""
	}
	if _, _, bot, ok := a.botHomeForChat(chat); ok {
		if name := strings.TrimSpace(bot.Name); name != "" {
			return name
		}
	}
	if normalizeChatRef(chat.meta.BotID) == "" {
		return ""
	}
	return BotDefaultName
}

// sidebarChatMenuItems is one chat's context menu: rename, host rebind,
// archive and delete. The waiting row and the recent row share it.
func (a *App) sidebarChatMenuItems(m *ui.Menu, chat *chatState) {
	m.Style(jui.MenuStyle())
	m.Item("重命名").Icon(jui.IconPencilMenu).OnClick(func() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		a.publishUI()
	})
	m.Item("更换 host…").Icon(jui.IconServerMenu).OnClick(func() {
		a.openHostRebind(hostRebindChat, chat.meta.ID)
		a.publishUI()
	})
	// Archiving is a person's reversible hide. The project's bot chat has its
	// own page and is never archived from here. A busy chat still offers the
	// entry: its status is shown beside it, and archiving puts its hc workers
	// away instead of refusing.
	if ChatRoleOf(chat.meta) != ChatRoleBot {
		item := m.Item("归档").Icon(jui.IconArchiveMenu)
		if status := a.chatArchiveStatusLabel(chat); status != "" {
			item.Trailing(status)
		}
		item.OnClick(func() {
			a.archiveChatFromSidebar(chat)
			a.publishUI()
		})
	}
	m.Separator()
	m.Item("删除").Icon(jui.IconTrashMenu).Danger().OnClick(func() {
		a.requestDeleteChatFrom(chat.meta.ID, confirmAnchorChatRow)
		a.publishUI()
	})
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

// openSidebarSearch shows the filter row and hands it the keyboard.
func (a *App) openSidebarSearch() {
	if a.chatDeskVisible() {
		if a.sidebarCollapsed {
			a.toggleSidebar()
		}
		if a.uiCtx != nil && a.historyHidden(a.uiCtx.Size().Peek().Width) {
			a.toggleGitPanel()
		}
		a.setWorkbenchActivity(false)
		a.workbenchChatFilterOpen = true
		a.publishUI()
		return
	}
	state := a.sidebarView()
	state.searchOpen = true
	state.filterFocus = true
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

// sidebarProjectPickerPanel is the switcher's menu: every project with its
// chat count, and a blue dot when the project is running something or holds
// something the person still has to read or handle.
func (a *App) sidebarProjectPickerPanel() {
	c := ui.Current()
	t := c.Theme()
	projects := selFunc(a, func() []Project { return core.WorkProjects(a.projects) }, sidebarSameProjectIDs)
	panel := ui.Column().Label("project picker").Style(s.Width(s.Fill))
	panel.Children(func() {
		ui.For(projects, func(project Project) string { return strings.TrimSpace(project.ID) }, func(project Project) {
			id := strings.TrimSpace(project.ID)
			if id == "" {
				return
			}
			active := sel(a, func() bool { return a.sidebarProjectID() == id })
			needs := sel(a, func() bool { return a.projectActivity(id) })
			name := sel(a, func() string {
				if project, ok := a.projectByID(id); ok {
					return project.Name
				}
				return ""
			})
			count := sel(a, func() int {
				for _, group := range a.sidebarGroupsForFrame() {
					if group.project.ID == id {
						return len(group.chats)
					}
				}
				return 0
			})
			row := ui.ButtonBase().Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
				s.When(func() bool { return active.Get() }, s.Background(s.Palette.SurfacePressed))).
				Label("project picker " + id)
			row.Children(func() {
				status := ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true),
					s.Background(func() s.Color {
						if needs.Get() {
							return jui.UnreadDotColor(t)
						}
						return s.Transparent
					})).Label("project reading status " + id).
					Tooltip(func() string {
						if needs.Get() {
							return i18n.T("Running or waiting for you", "正在运行或有待你处理的消息")
						}
						return ""
					})
				_ = status
				ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				ui.Textf("%d", count).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
					TextMuted), s.NoShrink(true))
			})
			row.OnClick(func() {
				a.selectSidebarProject(id)
				a.publishUI()
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Margin(6, 0, 6, 0), s.Background(s.Palette.Border))
		standalone := ui.ButtonBase().Label("sidebar new standalone bot").Style(
			s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space8), s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
			Tooltip(i18n.T("A Bot without a project, free to take on several projects", "不属于任何项目、可以负责多个项目的 Bot"))
		standalone.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("New standalone Bot", "新建独立 Bot")).Style(
				s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text), s.SingleLine(true))
		})
		standalone.OnClick(func() {
			a.openNewBotDialog("")
			a.publishUI()
		})
	})
}

func sidebarSameProjectIDs(a, b []Project) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID {
			return false
		}
	}
	return true
}

// projectActivity reports whether any chat in the project is running or
// holds something the person still has to look at: an unread reply, a
// blocked worker, a pending question or an approval. Archived chats stay
// quiet.
func (a *App) projectActivity(projectID string) bool {
	if projectID == "" {
		return false
	}
	for _, chat := range a.chats {
		if strings.TrimSpace(chat.meta.ProjectID) != projectID || chatArchived(chat) {
			continue
		}
		if a.chatUnread(chat.meta.ID) {
			return true
		}
		if activity, _ := a.chatActivityFor(chat); activity == chatRowWorking {
			return true
		}
		if attention, _ := a.chatAttention(chat); attention {
			return true
		}
		if a.remoteChatWorking(chat) {
			return true
		}
	}
	return false
}

// otherProjectActivity reports whether a project other than the selected
// one is running something or waiting for the person. The collapsed rail's
// band switcher uses it, so the one thing that changes the band control is
// activity the person cannot already see in the selected project.
func (a *App) otherProjectActivity() bool {
	selected := strings.TrimSpace(a.selectedProjectID)
	for _, project := range a.projects {
		id := strings.TrimSpace(project.ID)
		if id == "" || id == selected {
			continue
		}
		if a.projectActivity(id) {
			return true
		}
	}
	return false
}
