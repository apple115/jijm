package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// The project bot's two native surfaces: the board pinned above its chat, and
// the Goals dialog it opens. Both read only deterministic data — BuildBoard,
// ChatStatusSubtitle and the project's goals.md — so neither calls a model and
// neither can disagree with the sidebar (docs/project-bot.md 4, 9.3).
const (
	// botBoardHeaderHeight is the board's one title row.
	botBoardHeaderHeight float32 = 34
	// botBoardGroupHeight is one group heading: the four groups stay visible
	// even when they are empty.
	botBoardGroupHeight float32 = 24
	// botBoardRowHeight is one board row. Three columns share it: title,
	// deterministic status, last activity.
	botBoardRowHeight float32 = 28
	// botBoardScrollMax bounds the part above the transcript, so the board
	// cannot take the conversation's room. It scrolls past this height.
	botBoardScrollMax float32 = 266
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
func chatStatusSubtitleColor(t *ui.Theme, subtitle string) ui.Color {
	switch {
	case strings.HasPrefix(subtitle, "异常"):
		return t.Danger
	case strings.HasPrefix(subtitle, "等你"):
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

// botBoardView is the board pinned at the top of the project bot's chat. It
// draws the four groups in the design's order; every row is one click away
// from its chat.
func (a *App) botBoardView(c *ui.Context) {
	chat := a.activeBotChat()
	if chat == nil {
		return
	}
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	if projectID == "" {
		return
	}
	board := a.botProjectBoard(projectID)
	t := c.Theme()
	now := time.Now()
	ui.Column(c).Label("bot board").FillWidth().Shrink(0).
		Background(raisedSurface(t)).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().Height(botBoardHeaderHeight).Padding(0, 14).Gap(8).
			AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconBot).FontSize(14).TextColor(t.TextMuted).Label("bot board icon")
			ui.Text(c, "项目看板").FontSize(textSize(textInterface, 0)).FontWeight(600).TextColor(t.Text)
			ui.Text(c, strconv.Itoa(len(board.Rows()))).Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(t.TextMuted)
			ui.Spacer(c)
			a.botGoalsButton(c, projectID)
		})
		ui.Scroll(c).Label("bot board scroll").FillWidth().Shrink(0).
			MaxHeight(botBoardScrollMax).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 8, 6, 8).Gap(2).Children(func() {
				for _, group := range board.Groups {
					a.botBoardGroup(c, group, now)
				}
			})
		})
	})
}

// botGoalsButton is the one control on the board's title row: it opens the
// project's Goals. It is a quiet pill, not a second tab strip, so the board
// keeps its single job.
func (a *App) botGoalsButton(c *ui.Context, projectID string) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("open goals").Tooltip("查看项目目标").
		Children(func() {
			ui.Icon(c, iconMemory).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, "目标").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
	b.BorderWidth(0.5).BorderColor(t.Border)
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.openBotGoals(projectID)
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
					TextColor(chatStatusSubtitleColor(t, subtitle)).SingleLine().Tooltip(subtitle)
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
