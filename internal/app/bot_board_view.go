package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	botBoardCardHeadHeight float32 = 40

	botBoardGroupHeight float32 = 24

	botBoardRowHeight float32 = 30

	botBoardStatusWidth   float32 = 72
	botBoardActivityWidth float32 = 30

	botBoardCardFootHeight float32 = 26
)

func (a *App) activeBotChat() *chatState {
	chat := a.active()
	if chat == nil || ChatRoleOf(chat.meta) != ChatRoleBot {
		return nil
	}
	return chat
}

func botChatScopeID(chat *chatState) string {
	if chat == nil {
		return ""
	}
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	botID := normalizeChatRef(chat.meta.BotID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	return botID
}

func (a *App) botProjectBoard(projectID, botID string) ProjectBoard {
	chats := make([]BoardChat, 0, len(a.chats))
	for _, chat := range a.chats {
		if chat == nil {
			continue
		}
		chats = append(chats, a.botToolBoardChat(chat))
	}
	return BuildBotBoard(a.projects, projectID, botID, chats, botToolBoardRuns(a.runs))
}

func botBoardGroupProminent(key string) bool {
	return key == BoardGroupWaiting
}

func botBoardStatusColor(t *ui.Theme, groupKey string) s.Color {
	switch groupKey {
	case BoardGroupAnomaly:
		return t.Danger
	case BoardGroupWaiting:
		return t.Accent
	}
	return t.TextMuted
}

func botBoardActivityLabel(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	return relativeTime(ms/1000, now)
}

func botBoardActivityTip(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04")
}

func botBoardRowTip(row BoardRow, now time.Time) string {
	tip := row.Title + "\n" + row.Status
	if at := botBoardActivityTip(row.LastActivity); at != "" {
		tip += "\n最近活动 " + at + "（" + botBoardActivityLabel(row.LastActivity, now) + "）"
	}
	return tip + "\n点击打开会话"
}

func botHeaderProjectName(project Project, projectID string) string {

	if project.BotHome {
		return ""
	}
	if name := strings.TrimSpace(project.Name); name != "" {
		return name
	}
	return projectID
}

func (a *App) botHeaderHostLabel(chat *chatState) (label, tip string) {
	label, tip = a.composerHostLabel(chat)
	if label == "local" {
		label = "Local"
	}
	return label, tip
}

type botHeaderRowState struct {
	memory        bool
	projectName   string
	name          string
	subtitle      string
	tip           string
	status        string
	statusColor   s.Color
	assignedCount int
	canDelete     bool
}

func (a *App) botChatHeaderContent(chat *chatState) {
	c := ui.Current()
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	state := sel(a, func() botHeaderRowState {
		t := c.Theme()
		project, _ := a.projectByID(projectID)
		projectName := botHeaderProjectName(project, projectID)
		if a.botMemoryVisible(chat) {
			return botHeaderRowState{memory: true, projectName: projectName}
		}
		botID := botChatScopeID(chat)
		bot, _ := botByKey(project, botID)

		host, hostTip := a.botHeaderHostLabel(chat)
		subtitle := host
		tip := hostTip
		assignedCount := 0
		if project.BotHome {
			assigned := core.BotProjects(a.projects, projectID, botID)
			names := make([]string, 0, len(assigned))
			for _, p := range assigned {
				n := strings.TrimSpace(p.Name)
				if n == "" {
					n = p.ID
				}
				names = append(names, n)
			}
			assignedCount = len(names)
			var summary string
			switch len(names) {
			case 0:
				summary = i18n.T("No assigned projects", "未分配项目")
			case 1, 2:
				summary = strings.Join(names, " · ")
			default:
				summary = fmt.Sprintf("%s · %s +%d", names[0], names[1], len(names)-2)
			}
			if subtitle != "" {
				subtitle += " · "
			}
			subtitle += summary
			if tip != "" {
				tip += "\n"
			}
			if len(names) == 0 {
				tip += i18n.T("Projects: none assigned", "负责项目：未分配")
			} else {
				tip += i18n.T("Projects: ", "负责项目：") + strings.Join(names, "、")
			}
		} else if projectName != "" {
			if subtitle != "" {
				subtitle += " · "
			}
			subtitle += projectName
			if tip != "" {
				tip += "\n"
			}
			tip += "项目：" + projectName
		}
		status, statusColor := a.sidebarBotCardState(t, project, chat)
		return botHeaderRowState{
			projectName: projectName, name: botEntryName(bot, chat),
			subtitle: subtitle, tip: tip, status: status, statusColor: statusColor,
			assignedCount: assignedCount,
			canDelete:     project.BotHome || botID != normalizeChatRef(projectID),
		}
	})
	memory := sel(a, func() bool { return state.Peek().memory })
	ui.Show(memory, func() {
		a.botMemoryHeaderContent(chat, state.Peek().projectName)
	}, func() {
		botID := botChatScopeID(chat)
		a.botHeaderAvatar(projectID, botID)
		ui.Column().Style(s.Gap(jui.SpaceTight), s.MinWidth(0), s.Shrink(1)).Children(func() {
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(func() string { return state.Get().name }).Label(func() string { return "bot header name " + state.Get().name }).
					Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true)).Tooltip(func() string { return state.Get().name })
				ui.Text(func() string { return botStatusEnglish(state.Get().status) }).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(func() s.Color { return state.Get().statusColor }), s.SingleLine(true))
			})
			ui.Show(func() bool { return state.Get().subtitle != "" }, func() {
				ui.Text(func() string { return state.Get().subtitle }).Label(func() string { return "bot header subtitle " + state.Get().subtitle }).
					Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(func() string { return state.Get().tip })
			})
		})
		ui.Spacer()
		projectsBtn := ui.ButtonBase().Style(s.Height(24), s.Radius(200), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Background(s.Palette.
			SurfaceHover), s.Hover(s.Background(s.Palette.SurfacePressed))).Label("bot projects header").Tooltip(i18n.T("Manage projects", "管理项目")).
			Children(func() {
				ui.Icon(iconFolder).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text(func() string {
					if n := state.Get().assignedCount; n > 0 {
						return i18n.Tf("Projects %d", "项目 %d", n)
					}
					return i18n.T("Projects", "项目")
				}).Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		projectsBtn.OnClick(func() {
			a.openBotProjects(projectID, botID)
		})
		mem := ui.ButtonBase().Style(s.Height(24), s.Radius(200), s.Padding(0, jui.Space8), s.Gap(jui.Space4), s.Background(s.Palette.
			SurfaceHover), s.Hover(s.Background(s.Palette.SurfacePressed))).Label("open memory").Tooltip("View project memory").
			Children(func() {
				ui.Icon(iconMemory).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				ui.Text("Memory").Style(s.FontSize(textSize(textInterface, -1.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		mem.OnClick(func() {
			a.openBotMemory(projectID, botID)
		})
		iconButton(iconRefresh, "restart orchestrator", "Restart orchestrator", false, func() { a.restartRemoteChatOrchestrator(chat) })
		ui.Show(func() bool { return state.Get().canDelete }, func() {
			del := iconButton(jui.IconTrash, "delete bot header", i18n.T("Delete Bot", "删除 Bot"), a.projectSaving, func() {
				a.requestDeleteBotFrom(projectID, botID, confirmAnchorBotBoard)
				a.publishUI()
			})
			gateID := botID
			if project, ok := a.projectByID(projectID); ok {
				if bot, found := botByKey(project, botID); found {
					gateID = bot.Key()
				}
			}
			a.confirmDeletePopover(del, confirmAnchorBotBoard, deleteBotKind, gateID, projectID, ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 8})
		})
		iconButton(iconGear, "settings", "Settings", false, a.openSettings)
		iconButton(iconPlus, "new bot", i18n.T("New Bot", "新建 Bot"), false, func() { a.openNewBotDialog(""); a.publishUI() })
	})
}

func (a *App) botMemoryHeaderContent(chat *chatState, projectName string) {
	back := ui.ButtonBase().Style(s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusSM), s.Gap(jui.Space4), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Label("memory back").Tooltip("Back to conversation").Children(func() {
		ui.Icon(iconArrowLeft).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		ui.Text("Back").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
	})
	back.OnClick(func() {
		a.closeBotMemory()
	})
	ui.Icon(iconMemory).Style(s.FontSize(13), s.TextColor(s.Palette.TextMuted)).Label("memory header icon")
	ui.Text("Memory").Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.
		Text), s.SingleLine(true), s.NoShrink(true))
	a.botMemoryTabControl()
	ui.Spacer()
	jui.IconButton(jui.IconRefresh, "refresh memory", "重新读取记忆", false, func() {
		a.loadBotMemory(a.botSurface.memoryProjectID, a.botSurface.memoryBotID)
	})
}

func botBoardDotColor(t *ui.Theme, groupKey string) s.Color {
	switch groupKey {
	case BoardGroupRunning:
		return t.Success
	case BoardGroupWaiting:
		return t.Warning
	case BoardGroupAnomaly:
		return t.Danger
	}
	return s.Color{}
}

func botEntryName(bot Bot, chat *chatState) string {
	if name := strings.TrimSpace(bot.Name); name != "" {
		return name
	}
	if chat != nil {
		if title := sidebarChatTitle(chat.meta.Title); title != "" {
			return title
		}
	}
	return BotDefaultName
}

type sidebarBotEntry struct {
	project  Project
	bot      Bot
	chat     *chatState
	name     string
	projects []string
}

func (a *App) botChatForEntry(projectID string, bot Bot) *chatState {
	projectID = strings.TrimSpace(projectID)
	key := bot.Key()
	if chat := a.botChatForBot(projectID, key); chat != nil {
		return chat
	}
	if normalizeChatRef(key) == normalizeChatRef(projectID) {
		return a.legacyBotChat(projectID)
	}
	return nil
}

func (a *App) sidebarBotEntries() []sidebarBotEntry {
	entries := make([]sidebarBotEntry, 0, len(a.projects))
	localID := a.localDeviceID()
	filter := cleanName(a.sidebarFilter)
	for _, project := range a.projects {
		projectID := strings.TrimSpace(project.ID)
		if projectID == "" {
			continue
		}
		host := projectHostLabel(project, localID, a.hostDisplayName)
		for _, bot := range ProjectBots(project) {
			chat := a.botChatForEntry(projectID, bot)
			name := botEntryName(bot, chat)
			if filter != "" && !filterMatch(a.sidebarFilter,
				name, project.Name, host, project.Path) {
				continue
			}
			entries = append(entries, sidebarBotEntry{
				project: project, bot: bot, chat: chat, name: name,
			})
		}
	}
	return entries
}

func (a *App) createBotInProject(projectID string) {
	a.openNewBotDialog(projectID)
}

func (a *App) standaloneBotEntries() []sidebarBotEntry {
	var entries []sidebarBotEntry
	sidebarFilter := cleanName(a.sidebarFilter)
	chatFilter := cleanName(a.workbenchChatFilter)
	active := a.active()
	for _, project := range a.projects {
		if !project.BotHome {
			continue
		}
		projectID := strings.TrimSpace(project.ID)
		for _, bot := range ProjectBots(project) {
			chat := a.botChatForEntry(projectID, bot)
			name := botEntryName(bot, chat)
			assigned := core.BotProjects(a.projects, projectID, bot.Key())
			projectNames := make([]string, 0, len(assigned))
			for _, p := range assigned {
				n := strings.TrimSpace(p.Name)
				if n == "" {
					n = p.ID
				}
				projectNames = append(projectNames, n)
			}
			if active == nil || chat != active {
				fields := make([]string, 0, 2+len(projectNames))
				fields = append(fields, name, project.Name)
				fields = append(fields, projectNames...)
				if sidebarFilter != "" && !filterMatch(a.sidebarFilter, fields...) {
					continue
				}
				if chatFilter != "" && !filterMatch(a.workbenchChatFilter, fields...) {
					continue
				}
			}
			entries = append(entries, sidebarBotEntry{
				project: project, bot: bot, chat: chat, name: name, projects: projectNames,
			})
		}
	}
	return entries
}

func (a *App) openBot(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	botID = normalizeChatRef(botID)
	if botID == "" {
		botID = normalizeChatRef(projectID)
	}
	if projectID == "" || botID == "" {
		return
	}
	if chat := a.botChatForBot(projectID, botID); chat != nil {
		a.selectChat(chat.meta.ID)
		return
	}
	meta, _, err := a.EnsureBotChat(projectID, botID)
	if err != nil {
		a.notify("打开 Bot 失败："+err.Error(), true)
		return
	}
	a.selectChat(meta.ID)
}

func (a *App) sidebarBotEntriesForProject(projectID string) []sidebarBotEntry {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	project, ok := a.projectByID(projectID)
	if !ok {
		return nil
	}
	bots := ProjectBots(project)
	entries := make([]sidebarBotEntry, 0, len(bots))
	for _, bot := range bots {
		chat := a.botChatForEntry(projectID, bot)
		entries = append(entries, sidebarBotEntry{
			project: project, bot: bot, chat: chat, name: botEntryName(bot, chat),
		})
	}
	return entries
}

func (a *App) sidebarBotCardState(t *ui.Theme, project Project, chat *chatState) (string, s.Color) {
	if a.sidebarBotHostOffline(project) {
		return "离线", jui.InkTertiaryColor(t)
	}
	if chat != nil {
		activity, _ := a.chatActivityFor(chat)
		switch activity {
		case chatRowQuestion, chatRowApproval:
			return "等你", t.Warning
		case chatRowBlocked:
			return "被阻塞", t.Warning
		case chatRowWorking:
			return "运行中", t.Danger
		}
		if a.remoteChatWorking(chat) {
			return "运行中", t.Danger
		}
	}
	return "空闲", t.Success
}

func botStatusEnglish(status string) string {
	switch status {
	case "空闲":
		return "Idle"
	case "运行中":
		return "Running"
	case "等你":
		return "Waiting"
	case "被阻塞":
		return "Blocked"
	case "离线":
		return "Offline"
	}
	return status
}

func (a *App) sidebarBotHostOffline(project Project) bool {
	localID := a.localDeviceID()
	if projectHostUnpaired(project, localID, a.remoteHostStates()) {
		return true
	}
	if id := strings.TrimSpace(project.HostID); id != "" && id != localID {
		for _, state := range a.remoteHostStates() {
			if state.HostID == id {
				return !state.Connected
			}
		}
		return false
	}
	machine := strings.TrimSpace(project.Machine)
	if machine == "" || machine == "local" {
		return false
	}
	for _, m := range a.machines {
		if m.Name == machine {
			return m.State != "connected"
		}
	}
	return false
}
