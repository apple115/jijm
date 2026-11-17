package app

import (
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
	// botBoardPaneWidth is the bot page's left pane. The conversation takes
	// the rest of the chat column, with one hairline between them.
	botBoardPaneWidth float32 = 300
	// botBoardHeaderHeight is the board's one title row.
	botBoardHeaderHeight float32 = 34
	// botBoardGroupHeight is one group heading: the four groups stay visible
	// even when they are empty.
	botBoardGroupHeight float32 = 24
	// botBoardRowHeight is one board row. Three columns share it: title,
	// deterministic status, last activity.
	botBoardRowHeight float32 = 28
	// botBoardStatusWidth and botBoardActivityWidth keep the three columns
	// aligned across groups; the title takes the rest.
	botBoardStatusWidth   float32 = 112
	botBoardActivityWidth float32 = 38
	// sidebarBotRowHeight is the pinned project bot entry above a group's
	// work chats. It is taller than a chat row because it carries the bot's
	// name and its own status line as one entry.
	sidebarBotRowHeight float32 = 44
	// sidebarBotLabelHeight is the Bot area's caption row: the 12pt label
	// that separates the project's bot from its chat list.
	sidebarBotLabelHeight float32 = 20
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

// botProjectBoard builds one project's board from the same chat and run facts
// the bot tools read. It is a pure projection of live state and calls no model.
func (a *App) botProjectBoard(projectID string) ProjectBoard {
	chats := make([]BoardChat, 0, len(a.chats))
	for _, chat := range a.chats {
		if chat == nil {
			continue
		}
		chats = append(chats, botToolBoardChat(chat))
	}
	return BuildBoard(projectID, chats, botToolBoardRuns(a.runs))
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

// botBoardPane is the bot page's left pane: the four groups in the design's
// order, every row one click away from its chat. It fills the column's height
// so the board and the conversation share the page as two real panes.
func (a *App) botBoardPane(c *ui.Context, projectID string) {
	if projectID == "" {
		return
	}
	board := a.botProjectBoard(projectID)
	t := c.Theme()
	now := time.Now()
	ui.Column(c).Label("bot board").Width(botBoardPaneWidth).Shrink(0).
		FillHeight().Background(raisedSurface(t)).Children(func() {
		ui.Row(c).FillWidth().Height(botBoardHeaderHeight).Padding(0, 12).Gap(8).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBot).FontSize(14).TextColor(t.TextMuted).Label("bot board icon")
			ui.Text(c, "项目看板").FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text)
			ui.Text(c, strconv.Itoa(len(board.Rows()))).Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(t.TextMuted)
		})
		ui.Scroll(c).Label("bot board scroll").FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 8, 6, 8).Gap(2).Children(func() {
				for _, group := range board.Groups {
					a.botBoardGroup(c, group, now)
				}
			})
		})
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
	name := botEntryName(project, chat)
	a.botHeaderAvatar(c)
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
	ui.Column(c).Gap(1).MinWidth(0).Shrink(1).Children(func() {
		ui.Text(c, name).Label("bot header name " + name).
			FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
			SingleLine().Tooltip(name)
		if subtitle != "" {
			tip := hostTip
			if projectName != "" {
				if tip != "" {
					tip += "\n"
				}
				tip += "项目：" + projectName
			}
			ui.Text(c, subtitle).Label("bot header subtitle " + subtitle).
				FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
				SingleLine().Tooltip(tip)
		}
	})
	ui.Spacer(c)
	a.botHeaderPill(c, "目标", "open goals", "查看项目目标", func() {
		a.openBotGoals(projectID)
	})
	a.botHeaderPill(c, "记忆", "open memory", "查看项目记忆", func() {
		a.openBotMemory(projectID)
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

// botHeaderPill is one quiet page control in the bot header. It is a pill,
// not a second tab strip: the board and the conversation stay the page's
// only split.
func (a *App) botHeaderPill(c *ui.Context, text, label, tip string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label(label).Tooltip(tip).Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
	b.BorderWidth(0.5).BorderColor(t.Border)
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
	ui.Row(c).FillWidth().Height(botBoardGroupHeight).Padding(0, 6).Gap(6).
		AlignItems(ui.Center).Label("board group " + group.Key).Children(func() {
		ui.Text(c, group.Title).FontSize(textSize(textInterface, -1)).FontWeight(600).
			TextColor(headingColor).SingleLine()
		ui.Text(c, strconv.Itoa(len(group.Rows))).Font("monospace").
			FontSize(textSize(textCode, -2)).TextColor(headingColor).SingleLine()
		if len(group.Rows) == 0 {
			ui.Text(c, "—").FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
		}
	})
	for _, row := range group.Rows {
		a.botBoardRow(c, group.Key, row, now)
	}
}

// botBoardRow is one board line: title, deterministic status and last activity
// in three columns, the whole row a jump target for its chat.
func (a *App) botBoardRow(c *ui.Context, groupKey string, row BoardRow, now time.Time) {
	t := c.Theme()
	prominent := botBoardGroupProminent(groupKey)
	b := ui.ButtonBase(c).FillWidth().Height(botBoardRowHeight).Padding(0, 6).
		Radius(5).Gap(8).Label("board row " + row.ChatID).Tooltip(botBoardRowTip(row, now)).
		Children(func() {
			ui.Text(c, row.Title).Label("board title " + row.ChatID + " " + row.Title).
				FontSize(textSize(textInterface, 0)).TextColor(t.Text).SingleLine().
				Grow(1).MinWidth(0).Tooltip(row.Title)
			ui.Text(c, row.Status).Label("board status " + row.ChatID + " " + row.Status).
				FontSize(textSize(textInterface, -1)).TextColor(botBoardStatusColor(t, groupKey)).
				SingleLine().Width(botBoardStatusWidth).Shrink(0).Tooltip(row.Status)
			if label := botBoardActivityLabel(row.LastActivity, now); label != "" {
				ui.Text(c, label).Label("board activity " + row.ChatID + " " + label).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).SingleLine().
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

// botEntryName is the name the sidebar shows for a project's bot: the stored
// record's name, falling back to the bot chat's title so a project whose
// record carries no name still names its own bot. The default name is the
// last resort, so the Bot area is never blank.
func botEntryName(project Project, chat *chatState) string {
	if bot, ok := project.ProjectBot(); ok {
		if name := strings.TrimSpace(bot.Name); name != "" {
			return name
		}
	}
	if chat != nil {
		if title := sidebarChatTitle(chat.meta.Title); title != "" {
			return title
		}
	}
	return BotDefaultName
}

// sidebarBotArea is the project's own Bot area at the top of its group: a
// short caption and one entry, set apart from the chat list below by the
// caption, the taller entry and a small gap. It always names the project's
// own bot, whether or not that bot's chat is loaded yet.
func (a *App) sidebarBotArea(c *ui.Context, project Project) {
	t := c.Theme()
	projectID := strings.TrimSpace(project.ID)
	if projectID == "" {
		return
	}
	chat := a.botChatForProject(projectID)
	name := botEntryName(project, chat)
	if cleanName(a.sidebarFilter) != "" &&
		!filterMatch(a.sidebarFilter, name) &&
		(chat == nil || !sidebarChatMatches(a.sidebarFilter, chat, project.Name, project.Host(), project.Path)) {
		return
	}
	ui.Column(c).Label("bot area "+projectID).FillWidth().Shrink(0).Gap(2).
		Margin(0, 0, 6, 0).Children(func() {
		ui.Row(c).Label("bot section "+projectID).FillWidth().Height(sidebarBotLabelHeight).
			Padding(0, 8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Bot").Label("bot section label " + projectID).
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
		})
		a.sidebarBotRow(c, projectID, name, chat)
	})
}

// sidebarBotRow is the project bot entry inside its own area. It is
// deliberately unlike a chat row: the bot glyph, the record's name, the
// surface and the border say "this is the project's bot", while a work chat
// keeps its status slot and its one-line subtitle. It stays the project's bot
// even when its chat is not loaded yet: the click opens that chat.
func (a *App) sidebarBotRow(c *ui.Context, projectID, name string, chat *chatState) {
	t := c.Theme()
	state := a.sidebarView()
	entryID := projectID
	subtitle := ""
	if chat != nil {
		entryID = chat.meta.ID
		subtitle = a.sidebarChatStatusSubtitle(chat)
		state.nav = append(state.nav, sidebarNavItem{chatID: chat.meta.ID})
	}
	active := chat != nil && chat.meta.ID == a.activeChatID
	tip := name + "\n项目 bot"
	if subtitle != "" {
		tip += "\n" + subtitle
	}
	b := ui.ButtonBase(c).FillWidth().Height(sidebarBotRowHeight).Padding(0, 8).
		Radius(6).Gap(8).Label("bot entry " + entryID).Tooltip(tip).Children(func() {
		ui.Icon(c, iconBot).FontSize(14).TextColor(t.TextMuted).
			Label("bot entry icon " + entryID)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, name).Label("bot entry name " + entryID + " " + name).
				FontSize(textSize(textInterface, 0)).FontWeight(600).
				TextColor(t.Text).SingleLine().MinWidth(0)
			if subtitle != "" {
				ui.Text(c, subtitle).Label("bot entry subtitle " + entryID + " " + subtitle).
					FontSize(textSize(textInterface, -1)).
					TextColor(a.chatStatusSubtitleColor(t, subtitle)).SingleLine().Tooltip(subtitle)
			}
		})
	})
	b.BorderWidth(0.5).BorderColor(t.Border)
	if active {
		b.Background(t.SurfaceHover)
	} else {
		b.Background(raisedSurface(t))
	}
	if chat != nil && state.navAt(sidebarNavItem{chatID: chat.meta.ID}) {
		b.BorderColor(t.Accent)
	}
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openProjectBot(projectID)
	}
}

// openProjectBot opens the project's bot chat, creating it first when the
// project has a record but no chat yet.
func (a *App) openProjectBot(projectID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	if chat := a.botChatForProject(projectID); chat != nil {
		a.selectChat(chat.meta.ID)
		return
	}
	meta, _, err := a.EnsureProjectBotChat(projectID)
	if err != nil {
		return
	}
	a.selectChat(meta.ID)
}
