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

type sidebarNavItem struct {
	chatID    string
	projectID string
	botID     string
}

type sidebarViewState struct {
	collapsed   map[string]bool
	filterFocus bool

	searchOpen bool
	nav        []sidebarNavItem
	navIdx     int
	navOn      bool

	project string

	projectPicker bool

	expandedChats map[string]bool

	collapsedBots map[string]bool

	rebind hostRebindState
}

const (
	hostRebindChat    = "chat"
	hostRebindProject = "project"
)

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

type sidebarFrameMemo struct {
	serial           int
	valid            bool
	frameNow         time.Time
	groups           []sidebarProjectGroup
	bots             []sidebarBotEntry
	history          []historyGroup
	historyValid     bool
	historyFilter    string
	historyInlineKey string
}

func (a *App) sidebarMemoForFrame() {
	if a.sidebarMemo.valid && a.sidebarMemo.serial == a.viewSerial {
		return
	}
	a.sidebarMemo.groups = a.sidebarProjectGroups()
	a.sidebarMemo.bots = a.sidebarBotEntries()
	a.sidebarMemo.frameNow = time.Now()
	a.sidebarMemo.historyValid = false
	a.sidebarMemo.serial = a.viewSerial
	a.sidebarMemo.valid = true
}

func (a *App) frameTime() time.Time {
	a.sidebarMemoForFrame()
	return a.sidebarMemo.frameNow
}

func (a *App) sidebarGroupsForFrame() []sidebarProjectGroup {
	a.sidebarMemoForFrame()
	return a.sidebarMemo.groups
}

func (a *App) sidebarProjectGroups() []sidebarProjectGroup {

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

		if ChatRoleOf(chat.meta) == ChatRoleBot {
			continue
		}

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

		return append([]sidebarProjectGroup{{chats: ungrouped}}, out...)
	}
	return out
}

func sidebarChatMatches(query string, chat *chatState, extra ...string) bool {
	fields := make([]string, 0, len(extra)+2)
	fields = append(fields, chat.meta.Title, sidebarChatTitle(chat.meta.Title))
	if prompt := chatLastUserPrompt(chat); prompt != "" {
		fields = append(fields, prompt)
	}
	fields = append(fields, extra...)
	return filterMatch(query, fields...)
}

func chatLastUserPrompt(chat *chatState) string {
	if chat == nil {
		return ""
	}
	return chat.itemFacts().lastUserPrompt
}

func sortChatsByRecency(chats []*chatState) {
	sort.SliceStable(chats, func(i, j int) bool { return newerChat(chats[i], chats[j]) })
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

const (
	projectHostUnpairedSuffix     = " · 未配对"
	projectHostUnpairedSidebarTip = "绑定的 host 不在已配对列表中（可能已重装），新消息会一直排队；右键项目更换 host"
	projectHostUnpairedModalTip   = "绑定的 host 不在已配对列表中（可能已重装），新消息会一直排队；用侧边栏右键更换 host"
)

type chatHostOption struct {
	HostID string
	Name   string
	Local  bool
	Online bool
}

func chatHostOptions(defaultID, localID string, states []RemoteHostState) []chatHostOption {
	options := make([]chatHostOption, 0, len(states)+1)
	options = append(options, chatHostOption{
		HostID: localID, Name: i18n.T("Local", "本机"), Local: true, Online: true,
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

func chatHostOptionIsDefault(option chatHostOption, defaultID, localID string) bool {
	if defaultID == "" || defaultID == localID {
		return option.Local
	}
	return option.HostID == defaultID
}

type hostPickerConfig struct {
	key       string
	panel     string
	heading   string
	checkedID string
	options   []chatHostOption
	onChoose  func(hostID string)
}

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

func (a *App) openHostRebind(kind, id string) {
	a.sidebarState.rebind = hostRebindState{open: true, kind: kind, id: id}
}

func (a *App) closeHostRebind() {
	a.sidebarState.rebind.open = false
}

type hostRebindSelKey struct {
	open bool
	kind string
	id   string
}

func (a *App) hostRebindSelector() *ui.Selector[hostRebindSelKey] {
	c := ui.Current()
	if a.rebindSel == nil || a.rebindSelCtx != c {
		a.rebindSelCtx = c
		a.rebindSel = ui.NewSelector(sel(a, func() hostRebindSelKey {
			r := a.sidebarState.rebind
			return hostRebindSelKey{open: r.open, kind: r.kind, id: r.id}
		}))
	}
	return a.rebindSel
}

func (a *App) hostRebindPopover(anchor ui.Element, kind, id string) {
	target := &a.sidebarState.rebind
	rebindSel := a.hostRebindSelector()
	key := hostRebindSelKey{open: true, kind: kind, id: id}
	ui.Show(func() bool { return rebindSel.Is(key) }, func() {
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
	if chat == nil || chat.meta.BotID == "" || ChatRoleOf(chat.meta) == ChatRoleBot {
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

func (a *App) sidebarChatMenuItems(m *ui.Menu, chat *chatState) {
	m.Style(jui.MenuStyle())
	m.Item("重命名").Icon(jui.IconPencilMenu).OnClick(func() {
		a.openRename(renameChatKind, chat.meta.ID, chat.meta.Title)
		a.publishUI()
	})
	m.Item(i18n.T("New web", "新建网页")).Icon(jui.MenuIcon(jui.IconGlobe)).OnClick(func() {
		a.createQuickWebAssetForChat(chat.meta.ID)
	})
	m.Item(i18n.T("New RDP…", "新建 RDP…")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() {
		a.openAssetInlineAddForChat(chat.meta.ID, core.AssetKindRDP)
	})
	m.Item(i18n.T("New VNC…", "新建 VNC…")).Icon(jui.MenuIcon(jui.IconMonitor)).OnClick(func() {
		a.openAssetInlineAddForChat(chat.meta.ID, core.AssetKindVNC)
	})
	m.Item("更换 host…").Icon(jui.IconServerMenu).OnClick(func() {
		a.openHostRebind(hostRebindChat, chat.meta.ID)
		a.publishUI()
	})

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
							return i18n.T("Live", "有动态")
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
			Tooltip(i18n.T("Multi-project Bot", "可管多项目的 Bot"))
		standalone.Children(func() {
			ui.Icon(jui.IconPlus).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
			ui.Text(i18n.T("Standalone Bot", "独立 Bot")).Style(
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

func (a *App) projectActivity(projectID string) bool {
	if projectID == "" {
		return false
	}
	for _, chat := range a.chats {
		if strings.TrimSpace(chat.meta.ProjectID) != projectID || chatArchived(chat) {
			continue
		}
		if a.chatUnreadState(chat) {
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
