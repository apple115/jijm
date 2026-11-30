package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The project bot's native surfaces: the board pane on the left of its own
// page, the conversation on the right, the Goals dialog, and the read-only
// Memory page its header opens. The board reads only deterministic data —
// BuildBoard and ChatStatusSubtitle — so it calls no model and cannot
// disagree with the sidebar (docs/project-bot.md 4, 9.3).
const (
	// botBoardCardHeadHeight is the card's one row: the bot's picture, its
	// name and the machine and project it works for.
	botBoardCardHeadHeight float32 = 40
	// botBoardGroupHeight is one group heading: the four groups stay visible
	// even when they are empty.
	botBoardGroupHeight float32 = 24
	// botBoardRowHeight is one board row. Three columns share it: title,
	// deterministic status, last activity.
	botBoardRowHeight float32 = 30
	// botBoardStatusWidth and botBoardActivityWidth keep the three columns
	// aligned across groups; the title takes the rest and truncates with a
	// tooltip.
	botBoardStatusWidth   float32 = 72
	botBoardActivityWidth float32 = 30
	// botBoardCardFootHeight is the one summary line at the card's bottom.
	botBoardCardFootHeight float32 = 26
)

// activeBotChat is the project bot's own chat when it is the one on screen.
// The board belongs to that chat and to no other.
func (a *App) activeBotChat() *chatState {
	chat := a.active()
	if chat == nil || ChatRoleOf(chat.meta) != ChatRoleBot {
		return nil
	}
	return chat
}

// botChatScopeID is the bot a chat belongs to. A legacy bot chat with no
// BotID is the primary's, whose key is the project id.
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

// botProjectBoard builds one bot's board from the same chat and run facts the
// bot tools read. It is a pure projection of live state and calls no model.
func (a *App) botProjectBoard(projectID, botID string) ProjectBoard {
	chats := make([]BoardChat, 0, len(a.chats))
	for _, chat := range a.chats {
		if chat == nil {
			continue
		}
		chats = append(chats, botToolBoardChat(chat))
	}
	return BuildBoard(projectID, botID, chats, botToolBoardRuns(a.runs))
}

// sidebarChatStatusSubtitle is one chat's deterministic one-line status for
// the sidebar row. It is exactly the board's status vocabulary; only the runs
// belonging to this chat are handed to ChatStatusSubtitle so drawing a sidebar
// costs one pass over this chat's work, not over every chat's.
func (a *App) sidebarChatStatusSubtitle(chat *chatState) string {
	if chat == nil || a.chatDeleting(chat.meta.ID) {
		return ""
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	runs := make([]BoardRun, 0, 4)
	for _, run := range a.runs {
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		runs = append(runs, botToolBoardRun(run))
	}
	return ChatStatusSubtitle(botToolBoardChat(chat), runs)
}

// chatStatusSubtitleColor gives the status line its only emphasis: waiting is
// the one state that asks the person to act, so it takes the accent; a broken
// chat keeps the failure ink. Everything else stays secondary.
func (a *App) chatStatusSubtitleColor(t *ui.Theme, subtitle string) ui.Color {
	switch {
	case strings.HasPrefix(subtitle, "异常"):
		return t.Danger
	case strings.HasPrefix(subtitle, "等你"):
		// The sidebar remaps Accent to a neutral selection fill, so waiting
		// ink reads the base accent recorded before that remap.
		if a.sidebarAccent != (ui.Color{}) {
			return a.sidebarAccent
		}
		return t.Accent
	}
	return t.TextMuted
}

// botBoardGroupProminent marks the group that must not be missed. 等你 is the
// only group a person has to act on, so it is the one tinted and accented.
func botBoardGroupProminent(key string) bool {
	return key == BoardGroupWaiting
}

// botBoardStatusColor is the status column's ink, following the group rather
// than re-deriving the state from the words.
func botBoardStatusColor(t *ui.Theme, groupKey string) ui.Color {
	switch groupKey {
	case BoardGroupAnomaly:
		return t.Danger
	case BoardGroupWaiting:
		return t.Accent
	}
	return t.TextMuted
}

// botBoardActivityLabel is the row's third column: relative last activity,
// the same vocabulary as the sidebar's age. Unknown time stays empty rather
// than inventing "now".
func botBoardActivityLabel(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	return relativeTime(ms/1000, now)
}

// botBoardActivityTip is the column's absolute time for the pointer.
func botBoardActivityTip(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).Local().Format("2006-01-02 15:04")
}

// botBoardRowTip is a row's tooltip: everything the three columns carry, plus
// the jump the click makes. It is a description of data, not prose.
func botBoardRowTip(row BoardRow, now time.Time) string {
	tip := row.Title + "\n" + row.Status
	if at := botBoardActivityTip(row.LastActivity); at != "" {
		tip += "\n最近活动 " + at + "（" + botBoardActivityLabel(row.LastActivity, now) + "）"
	}
	return tip + "\n点击打开会话"
}

// botBoardCard is the project board page in the inspector column: the bot's
// identity, the four groups in the design's order, and one summary line.
func (a *App) botBoardCard(c *ui.Context, chat *chatState) {
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if projectID == "" {
		return
	}
	botID := botChatScopeID(chat)
	project, _ := a.projectByID(projectID)
	bot, _ := botByKey(project, botID)
	name := botEntryName(bot, chat)
	projectName := botHeaderProjectName(project, projectID)
	host, _ := a.botHeaderHostLabel(chat)
	board := a.botProjectBoard(projectID, botID)
	now := time.Now()
	t := c.Theme()
	_, winH := c.Size()
	bodyMax := max(float32(120),
		float32(winH)-bandHeight-2*toolRailInset-botBoardCardHeadHeight-botBoardCardFootHeight-14)
	ui.Column(c).Label("bot board card").FillWidth().FillHeight().MinHeight(0).Children(func() {
		ui.Row(c).Label("bot board head").FillWidth().Height(botBoardCardHeadHeight).
			Padding(0, 8, 0, 12).Gap(7).AlignItems(ui.Center).
			BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
			src, _ := a.botAvatarSource(t, projectID, botID)
			ui.Box(c).Size(16, 16).Shrink(0).Radius(8).Label("bot board icon").Children(func() {
				if src == nil {
					ui.Icon(c, iconBot).FontSize(11).TextColor(t.TextMuted)
					return
				}
				ui.Image(c, src).Width(16).Height(16).Fit(ui.Cover).Radius(8)
			})
			ui.Text(c, name).Label("bot board name " + name).
				FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
				SingleLine().Tooltip(name)
			sub := host
			if projectName != "" {
				if sub != "" {
					sub += " · "
				}
				sub += projectName
			}
			if sub != "" {
				ui.Text(c, sub).Label("bot board subtitle " + sub).
					FontSize(textSize(textInterface, -2)).TextColor(inkTertiaryColor(t)).
					SingleLine().Grow(1).MinWidth(0).Tooltip(sub)
			} else {
				ui.Spacer(c)
			}
		})
		ui.Scroll(c).Label("bot board scroll").FillWidth().Grow(1).MaxHeight(bodyMax).MinHeight(0).
			Padding(8, 8, 6, 8).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				for _, group := range board.Groups {
					a.botBoardGroup(c, group, now)
				}
			})
		})
		a.botBoardCardFoot(c, board, now)
	})
}

// botBoardCardFoot is the card's one summary line: when the board last
// changed and how many items it carries.
func (a *App) botBoardCardFoot(c *ui.Context, board ProjectBoard, now time.Time) {
	rows := board.Rows()
	latest := int64(0)
	for _, row := range rows {
		if row.LastActivity > latest {
			latest = row.LastActivity
		}
	}
	t := c.Theme()
	ui.Row(c).Label("bot board foot").FillWidth().Height(botBoardCardFootHeight).
		Shrink(0).Padding(0, 12).Gap(6).AlignItems(ui.Center).
		BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
		if latest > 0 {
			updated := "更新于 " + time.UnixMilli(latest).Local().Format("15:04")
			ui.Text(c, updated).Label("bot board updated " + updated).
				FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine()
		}
		ui.Spacer(c)
		count := strconv.Itoa(len(rows)) + " 项"
		ui.Text(c, count).Label("bot board count " + count).Font("monospace").
			FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine()
	})
}

// botHeaderProjectName is the name the bot page's header chip carries for a
// project: its stored name, or the id when the loaded row has none.
func botHeaderProjectName(project Project, projectID string) string {
	if name := strings.TrimSpace(project.Name); name != "" {
		return name
	}
	return projectID
}

// botHeaderHostLabel is the bot page's host label: the composer's host label
// with this machine named 本机, as the rest of the app names it.
func (a *App) botHeaderHostLabel(chat *chatState) (label, tip string) {
	label, tip = a.composerHostLabel(chat)
	if label == "local" {
		label = "本机"
	}
	return label, tip
}

// botChatHeaderContent replaces the plain chat title on the bot page. The
// bot names itself, the quiet chip says which machine and project it works
// for, and the two pills open the pages that belong to it. On the Memory page
// the same row becomes that page's header: back, its name, its project.
func (a *App) botChatHeaderContent(c *ui.Context, chat *chatState) {
	t := c.Theme()
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	project, _ := a.projectByID(projectID)
	projectName := botHeaderProjectName(project, projectID)
	if a.botMemoryVisible(chat) {
		a.botMemoryHeaderContent(c, chat, projectName)
		return
	}
	botID := botChatScopeID(chat)
	bot, _ := botByKey(project, botID)
	name := botEntryName(bot, chat)
	a.botHeaderAvatar(c, projectID, botID)
	// The name and the quiet line under it are one block: who this bot is
	// and which machine and project it works for.
	host, hostTip := a.botHeaderHostLabel(chat)
	subtitle := host
	if projectName != "" {
		if subtitle != "" {
			subtitle += " · "
		}
		subtitle += projectName
	}
	status, statusColor := a.sidebarBotCardState(t, project, chat)
	ui.Column(c).Gap(1).MinWidth(0).Shrink(1).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).Label("bot header name " + name).
				FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text).
				SingleLine().Tooltip(name)
			if a.workbenchShell {
				ui.Text(c, status).FontSize(textSize(textInterface, -1.5)).TextColor(statusColor).SingleLine()
			}
		})
		if subtitle != "" {
			tip := hostTip
			if projectName != "" {
				if tip != "" {
					tip += "\n"
				}
				tip += "项目：" + projectName
			}
			ui.Text(c, subtitle).Label("bot header subtitle " + subtitle).
				FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).
				SingleLine().Tooltip(tip)
		}
	})
	ui.Spacer(c)
	if a.workbenchShell {
		mem := ui.ButtonBase(c).Height(24).Radius(200).Padding(0, 9).Gap(5).
			Label("open memory").Tooltip("查看项目记忆").Background(t.SurfaceHover).
			Children(func() {
				ui.Icon(c, iconMemory).FontSize(12).TextColor(t.TextMuted).Shrink(0)
				ui.Text(c, "记忆").FontSize(textSize(textInterface, -1.5)).TextColor(t.TextMuted).SingleLine()
			})
		if mem.Hovered() {
			mem.Background(t.SurfacePressed)
		}
		if mem.Clicked() {
			a.openBotMemory(projectID, botID)
		}
		iconButton(c, iconRefresh, "restart orchestrator", "重启编排器", false, a.forceRestartOrchestrator)
		iconButton(c, iconGear, "settings", "设置", false, a.openSettings)
		iconButton(c, iconPlus, "new bot", "新建 Bot", false, func() { a.createBotInProject(projectID) })
		return
	}
	a.botHeaderIconButton(c, iconTarget, "open goals", "查看项目目标", func() {
		a.openBotGoals(projectID, botID)
	})
	a.botHeaderIconButton(c, iconMemory, "open memory", "查看项目记忆", func() {
		a.openBotMemory(projectID, botID)
	})
}

// botMemoryHeaderContent is the Memory page's header row: the way back to the
// conversation, the page's name, its project and the same host chip.
func (a *App) botMemoryHeaderContent(c *ui.Context, chat *chatState, projectName string) {
	t := c.Theme()
	back := ui.ButtonBase(c).Padding(3, 8).Radius(6).Gap(5).AlignItems(ui.Center).
		Label("memory back").Tooltip("返回对话").Children(func() {
		ui.Icon(c, iconArrowLeft).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, "返回").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
	if back.Hovered() {
		back.Background(t.SurfaceHover)
	}
	if back.Clicked() {
		a.closeBotMemory()
	}
	ui.Icon(c, iconMemory).FontSize(13).TextColor(t.TextMuted).Label("memory header icon")
	ui.Text(c, "记忆").FontSize(textSize(textInterface, 0)).
		FontWeight(600).TextColor(t.Text).SingleLine().Shrink(0)
	a.botMemoryTabControl(c)
	if a.workbenchShell {
		ui.Spacer(c)
		iconButton(c, iconRefresh, "refresh memory", "重新读取记忆", false, func() {
			a.loadBotMemory(a.botSurface.memoryProjectID, a.botSurface.memoryBotID)
		})
		return
	}
	ui.Text(c, "·").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
	ui.Text(c, projectName).FontSize(textSize(textInterface, 0)).
		TextColor(t.TextMuted).SingleLine().MinWidth(0).Shrink(1).Tooltip(projectName)
	a.botHeaderHostChip(c, chat, projectName)
	ui.Spacer(c)
}

// botHeaderHostChip is the header's one quiet chip: where the bot runs and
// which project it belongs to. It is data, not a control, so it carries a
// tooltip instead of a click.
func (a *App) botHeaderHostChip(c *ui.Context, chat *chatState, projectName string) {
	label, tip := a.botHeaderHostLabel(chat)
	if label == "" {
		return
	}
	text := label
	if projectName != "" {
		text += " · " + projectName
	}
	t := c.Theme()
	ui.Row(c).Label("bot header host").Padding(2, 8).Radius(5).
		BorderWidth(0.5).BorderColor(t.Border).Shrink(0).AlignItems(ui.Center).
		Tooltip(tip).Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(textSize(textCode, -2)).
			TextColor(t.TextMuted).SingleLine()
	})
}

// botHeaderIconButton is one quiet page control in the bot header. It is a
// square icon target, not a second tab strip: the board and the conversation
// stay the page's only split.
func (a *App) botHeaderIconButton(c *ui.Context, ic *ui.SVG, label, tip string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(28).Height(28).Radius(6).Center().
		Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

// botBoardGroup draws one heading and its rows. An empty group still shows its
// heading and a quiet dash, so the four-group shape is stable frame to frame.
func (a *App) botBoardGroup(c *ui.Context, group BoardGroup, now time.Time) {
	t := c.Theme()
	prominent := botBoardGroupProminent(group.Key) && len(group.Rows) > 0
	headingColor := t.TextMuted
	if prominent {
		headingColor = t.Accent
	}
	ui.Row(c).FillWidth().Height(botBoardGroupHeight).Padding(0, 7).Gap(6).
		AlignItems(ui.Center).Label("board group " + group.Key).Children(func() {
		ui.Text(c, group.Title).FontSize(textSize(textInterface, -1)).FontWeight(600).
			TextColor(headingColor).SingleLine()
		ui.Text(c, strconv.Itoa(len(group.Rows))).Font("monospace").
			FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine()
	})
	if len(group.Rows) == 0 {
		ui.Row(c).FillWidth().Height(botBoardGroupHeight).Padding(0, 13).
			AlignItems(ui.Center).Label("board group empty " + group.Key).Children(func() {
			ui.Text(c, "—").FontSize(textSize(textInterface, -1)).TextColor(inkTertiaryColor(t)).SingleLine()
		})
		return
	}
	for _, row := range group.Rows {
		a.botBoardRow(c, group.Key, row, now)
	}
}

// botBoardRow is one board line: a state dot, the title, its deterministic
// status and last activity in three columns, the whole row a jump target for
// its chat.
func (a *App) botBoardRow(c *ui.Context, groupKey string, row BoardRow, now time.Time) {
	t := c.Theme()
	prominent := botBoardGroupProminent(groupKey)
	b := ui.ButtonBase(c).FillWidth().Height(botBoardRowHeight).Padding(0, 7).
		Radius(6).Gap(7).Label("board row " + row.ChatID).Tooltip(botBoardRowTip(row, now)).
		Children(func() {
			ui.Box(c).Width(6).Height(6).Radius(3).Shrink(0).
				Background(botBoardDotColor(t, groupKey)).Label("board dot " + row.ChatID)
			ui.Text(c, row.Title).Label("board title " + row.ChatID + " " + row.Title).
				FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().
				Grow(1).MinWidth(0).Tooltip(row.Title)
			ui.Text(c, row.Status).Label("board status " + row.ChatID + " " + row.Status).
				FontSize(textSize(textInterface, -1)).TextColor(botBoardStatusColor(t, groupKey)).
				SingleLine().Width(botBoardStatusWidth).Shrink(0).Tooltip(row.Status)
			if label := botBoardActivityLabel(row.LastActivity, now); label != "" {
				ui.Text(c, label).Label("board activity " + row.ChatID + " " + label).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(inkTertiaryColor(t)).SingleLine().
					Width(botBoardActivityWidth).Shrink(0).
					Tooltip(botBoardActivityTip(row.LastActivity))
			}
		})
	if prominent {
		b.Background(t.Accent.Mix(t.Background, 0.92))
	}
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.selectChat(row.ChatID)
	}
}

// botBoardDotColor is the row's leading 6 DIP state mark, following the
// group rather than re-deriving the state from the words.
func botBoardDotColor(t *ui.Theme, groupKey string) ui.Color {
	switch groupKey {
	case BoardGroupRunning:
		return t.Success
	case BoardGroupWaiting:
		return t.Warning
	case BoardGroupAnomaly:
		return t.Danger
	}
	return inkTertiaryColor(t)
}

// botEntryName is the name the sidebar shows for one bot: the stored record's
// name, falling back to that bot's own chat title, so a bot whose record
// carries no name still names itself. The default name is the last resort, so
// a Bots row is never blank. It never reads the project's first record.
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

// sidebarBotEntry is one bot of one loaded project in the top-level Bots
// section. The chat may be nil before that bot's chat exists; the row still
// names the bot and its click creates that chat.
type sidebarBotEntry struct {
	project Project
	bot     Bot
	chat    *chatState
	name    string
}

// botChatForEntry finds the bot chat a Bots row points at. The primary keeps
// its legacy chat with no BotID as a fallback; another bot's absent chat is
// nil and the click creates it.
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

// sidebarBotEntries is the Bots section's only source: every project in
// project order, and every bot of each project in its read order (primary
// first). A filter keeps a row when the bot's name, the project's name, its
// host or its path matches.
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
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	_, chat, err := a.CreateBot(projectID, "")
	if err != nil {
		a.notify("新建 Bot 失败："+err.Error(), true)
		return
	}
	a.selectChat(chat.ID)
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

// openProjectBot opens the project's primary bot chat. It is the
// compatibility entry point for callers that predate per-bot rows.
func (a *App) openProjectBot(projectID string) {
	a.openBot(projectID, projectID)
}

// sidebarBotEntriesForProject is the Bot card's source: the project's bots
// regardless of the sidebar filter. The card is fixed project context, not a
// search hit, so a chat-only query must not turn it into its empty state.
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

// sidebarBotCard is the sidebar's fixed Bot entry: the selected project's
// primary bot, with its picture, its state and the board's own summary. It
// replaces the old BOTS section; the card's menu reaches the project's other
// bots and the create action.
func (a *App) sidebarBotCard(c *ui.Context, projectID string, entries []sidebarBotEntry) {
	t := c.Theme()
	project, _ := a.projectByID(projectID)
	// The card follows the open bot when the active chat is one of this
	// project's bot chats; otherwise it settles on the primary record.
	var entry *sidebarBotEntry
	for i := range entries {
		if entries[i].chat != nil && entries[i].chat.meta.ID == a.activeChatID {
			entry = &entries[i]
			break
		}
	}
	if entry == nil && len(entries) > 0 {
		entry = &entries[0]
	}
	if entry == nil {
		b := ui.ButtonBase(c).FillWidth().Height(56).Radius(12).Padding(0, 12).Gap(10).
			Label("bot card").Tooltip("在这个项目新建 Bot").Background(raisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border)
		b.Children(func() {
			av := ui.Row(c).Width(36).Height(36).Radius(10).Center().Shrink(0).
				Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Label("bot card avatar")
			av.Children(func() {
				ui.Icon(c, iconBot).FontSize(16).TextColor(t.TextMuted)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, "Bot").FontSize(textSize(textInterface, 0.5)).FontWeight(600).
					TextColor(t.Text).SingleLine()
				line := ui.Row(c).Gap(4).AlignItems(ui.Center).MinWidth(0)
				line.Children(func() {
					ui.Text(c, "还没有 Bot · 点击新建").FontSize(textSize(textInterface, -1.5)).
						TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
					if hostText := a.sidebarBotCardHost(project); hostText != "" {
						ui.Text(c, hostText).Label("bot card host " + hostText).
							FontSize(textSize(textInterface, -1.5)).
							TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
					}
				})
			})
		})
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		b.ContextMenu(func(m *ui.Menu) {
			a.sidebarProjectSectionMenuItems(m, project)
		})
		if b.Clicked() {
			a.createBotInProject(projectID)
		}
		return
	}
	bot, name, chat := entry.bot, entry.name, entry.chat
	status, statusInk := a.sidebarBotCardState(t, project, chat)
	summary := a.sidebarBotCardSummary(projectID, bot)
	hostText := a.sidebarBotCardHost(project)
	active := chat != nil && chat.meta.ID == a.activeChatID
	tip := name
	if project.Name != "" {
		tip += "\n项目：" + project.Name
	}
	if chat != nil {
		if extra := a.sidebarChatStatusSubtitle(chat); extra != "" && extra != status {
			tip += "\n" + extra
		}
	}
	b := ui.ButtonBase(c).FillWidth().Height(56).Radius(12).Padding(0, 12).Gap(10).
		Label("bot card").Tooltip(tip).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border)
	if active {
		b.Shadow(0, 3, 10, 0, ui.RGBA(31, 30, 28, 0.07))
	}
	b.Children(func() {
		av := ui.Row(c).Width(36).Height(36).Radius(10).Center().Shrink(0).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).Label("bot card avatar")
		av.Children(func() {
			if src, _ := a.botAvatarSource(t, projectID, bot.Key()); src != nil {
				ui.Image(c, src).Width(24).Height(24).Fit(ui.Cover).Radius(6)
				return
			}
			ui.Icon(c, iconBot).FontSize(16).TextColor(t.TextMuted)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(textSize(textInterface, 0.5)).FontWeight(600).
					TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
				state := ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Label("bot card state")
				state.Children(func() {
					ui.Box(c).Width(6).Height(6).Radius(3).Shrink(0).Background(statusInk).
						Label("bot card dot")
					ui.Text(c, status).FontSize(textSize(textInterface, -1.5)).
						TextColor(t.TextMuted).SingleLine()
				})
			})
			line := ui.Row(c).Gap(4).AlignItems(ui.Center).MinWidth(0)
			line.Children(func() {
				if summary != "" {
					ui.Text(c, summary).FontSize(textSize(textInterface, -1.5)).
						TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
				}
				if hostText != "" {
					// The label carries the words too: the settings dialog
					// prints the same host name, and each copy keeps its own
					// handle.
					ui.Text(c, hostText).Label("bot card host " + hostText).
						FontSize(textSize(textInterface, -1.5)).
						TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
				}
			})
		})
		ui.Icon(c, iconChevronRight).FontSize(12).TextColor(inkTertiaryColor(t)).Shrink(0)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	b.ContextMenu(func(m *ui.Menu) {
		for _, e := range entries {
			if m.Item("打开 · " + e.name).Chosen() {
				a.openBot(projectID, e.bot.Key())
			}
		}
		if m.Item("新建 Bot…").Disabled(a.projectSaving).Chosen() {
			a.createBotInProject(projectID)
		}
		m.Separator()
		if m.Item("重命名 Bot").Disabled(a.projectSaving).Chosen() {
			a.openBotRename(projectID, bot.Key(), name)
		}
		delBot := m.Item("删除 Bot").Danger().Disabled(a.projectSaving || bot.Key() == normalizeChatRef(projectID))
		if bot.Key() == normalizeChatRef(projectID) {
			delBot.Tooltip("主 bot 不能删除：旧聊天都指向它")
		}
		if delBot.Chosen() {
			a.requestDeleteBot(projectID, bot.Key())
		}
		// The card is the project's context at every width, so its menu also
		// carries the project actions the switcher segment offers.
		a.sidebarProjectSectionMenuItems(m, project)
	})
	if b.Clicked() {
		a.openBot(projectID, bot.Key())
	}
}

// sidebarProjectSectionMenuItems is the project's action block on the Bot
// card's menu: the same actions the switcher segment offers, reachable at
// every sidebar width.
func (a *App) sidebarProjectSectionMenuItems(m *ui.Menu, project Project) {
	projectID := strings.TrimSpace(project.ID)
	if projectID == "" {
		return
	}
	m.Separator()
	if m.Item("新建聊天").Disabled(a.stopping).Chosen() {
		a.newChatForProject(projectID)
	}
	if m.Item("新建聊天（LayerFS Beta）").Disabled(!a.canCreateLayerFSChat(project)).Tooltip("从项目的 Git 基线创建独立工作区").Chosen() {
		a.newLayerFSChat(project)
	}
	if m.Item("新建终端（Shell）").Disabled(a.stopping).Chosen() {
		a.newProjectTerminal(project, nil)
	}
	for _, preset := range a.terminalPresets() {
		pr := preset
		if m.Item("一键启动 · " + pr.Name).Disabled(a.stopping).Tooltip(pr.ResolveCommand(project.HostID)).Chosen() {
			a.newProjectTerminal(project, &pr)
		}
	}
	m.Separator()
	if m.Item("编辑路径").Disabled(a.projectSaving).Chosen() {
		a.openSettingsProjects()
		a.openProjectPathEdit(project)
	}
	if m.Item("重命名").Disabled(a.projectSaving).Chosen() {
		a.openRename(renameProjectKind, projectID, project.Name)
	}
	if m.Item("更换 host…").Disabled(a.projectSaving).Chosen() {
		a.openHostRebind(hostRebindProject, projectID)
	}
	m.Separator()
	if m.Item("删除").Disabled(a.projectSaving).Chosen() {
		a.requestDeleteProject(projectID)
	}
}

// sidebarBotCardState is the card's one status word and dot: jade while the
// bot is idle, crimson while it works, amber when it waits on a person, and
// faint when the project's host cannot be reached at all.
func (a *App) sidebarBotCardState(t *ui.Theme, project Project, chat *chatState) (string, ui.Color) {
	if a.sidebarBotHostOffline(project) {
		return "离线", inkTertiaryColor(t)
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
		if a.remoteChatWorking(chat) || chat.orchWorking {
			return "运行中", t.Danger
		}
	}
	return "空闲", t.Success
}

// sidebarBotHostOffline reports a project whose host cannot answer: an
// unpaired binding, a paired host that is not connected, or a listed hc
// machine that is not connected. A machine absent from the list makes no
// claim, so its project keeps its chat state.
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

// sidebarBotCardSummary is the card's board line. When the board is empty it
// falls back to the project's name, so the card never shows a bare label.
func (a *App) sidebarBotCardSummary(projectID string, bot Bot) string {
	board := a.botProjectBoard(projectID, bot.Key())
	if total := len(board.Rows()); total > 0 {
		return fmt.Sprintf("看板 %d · %d 个异常", total, len(board.Group(BoardGroupAnomaly).Rows))
	}
	if project, ok := a.projectByID(projectID); ok {
		return project.Name
	}
	return ""
}

// sidebarBotCardHost is the card's host note: the machine name only when the
// project lives somewhere other than this device, with the unpaired warning
// the old project row carried. A local project says nothing.
func (a *App) sidebarBotCardHost(project Project) string {
	if strings.TrimSpace(project.ID) == "" {
		return ""
	}
	localID := a.localDeviceID()
	remote := strings.TrimSpace(project.Machine) != "" && strings.TrimSpace(project.Machine) != "local"
	if id := strings.TrimSpace(project.HostID); id != "" && id != localID {
		remote = true
	}
	if !remote {
		return ""
	}
	host := projectHostLabel(project, localID, a.hostDisplayName)
	if projectHostUnpaired(project, localID, a.remoteHostStates()) {
		host += projectHostUnpairedSuffix
	}
	return host
}
