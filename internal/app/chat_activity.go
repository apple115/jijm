package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

// chatActivityGroup is where a chat appears in the Activity inbox. Every
// chat belongs to at most one group, ordered by what the person has to do.
type chatActivityGroup int

const (
	activityQuiet chatActivityGroup = iota
	activityNeedYou
	activityUpdates
	activityRunning
)

type workbenchActivityRow struct {
	chatID  string
	group   chatActivityGroup
	active  bool
	dot     s.Color
	ring    bool
	title   string
	age     string
	preview string
}

func sameWorkbenchActivityRows(x, y []workbenchActivityRow) bool {
	return slices.Equal(x, y)
}

// workbenchActivityGroupFor mirrors the chat row's state precedence: a
// pending prompt wins over running, running wins over unread, and an unread
// idle chat is an update. The dot follows the existing row palette; updates
// are a hollow ring instead of a solid unread blue.
func (a *App) workbenchActivityGroupFor(chat *chatState) (chatActivityGroup, s.Color, bool) {
	activity, _ := a.chatActivityFor(chat)
	switch activity {
	case chatRowWorking:
		return activityRunning, s.Palette.Success, false
	case chatRowBlocked, chatRowApproval:
		return activityNeedYou, s.Palette.Warning, false
	case chatRowQuestion, chatRowError:
		return activityNeedYou, s.Palette.Danger, false
	}
	if a.remoteChatWorking(chat) {
		return activityRunning, s.Palette.Success, false
	}
	if a.chatUnread(chat.meta.ID) {
		return activityUpdates, s.Color{}, true
	}
	return activityQuiet, s.Color{}, false
}

// workbenchActivityNeedCount is the chip's count: only the chats waiting on
// a decision or an answer, never routine updates or running work.
func (a *App) workbenchActivityNeedCount() int {
	n := 0
	for _, chat := range a.chats {
		if chat == nil || chatArchived(chat) || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if group, _, _ := a.workbenchActivityGroupFor(chat); group == activityNeedYou {
			n++
		}
	}
	return n
}

func (a *App) workbenchActivityFeed(t *ui.Theme) []workbenchActivityRow {
	chats := make([]*chatState, 0, len(a.chats))
	for _, chat := range a.chats {
		if chat == nil || chatArchived(chat) || a.chatDeleting(chat.meta.ID) {
			continue
		}
		chats = append(chats, chat)
	}
	sortChatsByRecency(chats)
	now := time.Now()
	active := a.active()
	rows := make([]workbenchActivityRow, 0, len(chats))
	for _, chat := range chats {
		group, dot, ring := a.workbenchActivityGroupFor(chat)
		if group == activityQuiet {
			continue
		}
		if ring {
			dot = jui.InkTertiaryColor(t)
		}
		rows = append(rows, workbenchActivityRow{
			chatID:  chat.meta.ID,
			group:   group,
			active:  active == chat,
			dot:     dot,
			ring:    ring,
			title:   sidebarChatTitle(chat.meta.Title),
			age:     sidebarChatAge(chat, now),
			preview: a.workbenchActivityPreview(chat, group),
		})
	}
	return rows
}

func (a *App) workbenchActivityPreview(chat *chatState, group chatActivityGroup) string {
	if chat == nil {
		return ""
	}
	if group == activityNeedYou {
		activity, run := a.chatActivityFor(chat)
		facts := chat.itemFacts()
		switch activity {
		case chatRowQuestion:
			if len(facts.pendingQuestion.Questions) > 0 {
				if text := activityPreviewText(questionSummary(facts.pendingQuestion.Questions)); text != "" {
					return text
				}
			}
		case chatRowApproval:
			if text := activityPreviewText(facts.pendingPermission.ToolDetail); text != "" {
				return text
			}
			if text := activityPreviewText(facts.pendingPermission.ToolName); text != "" {
				return text
			}
		case chatRowError:
			if text := activityPreviewText(facts.boardError); text != "" {
				return text
			}
		case chatRowBlocked:
			if text := activityPreviewText(runDetail(run)); text != "" {
				return text
			}
		}
	}
	if text := activityPreviewText(core.ChatPreview(chat.items)); text != "" {
		return text
	}
	switch group {
	case activityNeedYou:
		return i18n.T("Needs your attention", "需要你处理")
	case activityUpdates:
		return i18n.T("New reply", "有新回复")
	case activityRunning:
		return i18n.T("Working…", "正在处理…")
	default:
		return ""
	}
}

func activityPreviewText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return ""
	}
	return truncate(text, 120)
}

func activityRowsIn(rows []workbenchActivityRow, group chatActivityGroup) []workbenchActivityRow {
	out := make([]workbenchActivityRow, 0)
	for _, row := range rows {
		if row.group == group {
			out = append(out, row)
		}
	}
	return out
}

// workbenchActivityView is the Activity inbox: Needs you, Updates, Running.
// It replaces the project list while the header chip is active.
func (a *App) workbenchActivityView() {
	t := ui.Current().Theme()
	rows := selFunc(a, func() []workbenchActivityRow { return a.workbenchActivityFeed(t) }, sameWorkbenchActivityRows)
	highlight := newSlidingListHighlight("activity", t, a.activeChatHighlightKey)
	ui.ScrollView().Label("activity scroll").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(jui.SpaceTight, historyScrollGutter, 0, 0)).Children(func() {
		ui.Dynamic(func() {
			highlight.begin()
			all := rows.Get()
			list := ui.Column().Label("activity feed").Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.SpaceTight, jui.Space4, jui.Space12, jui.Space4))
			highlight.setContainer(list)
			list.Children(func() {
				a.workbenchActivityGroup("needs", i18n.T("Needs you", "待你处理"), activityRowsIn(all, activityNeedYou), activityNeedYou, t, highlight)
				a.workbenchActivityGroup("updates", i18n.T("Updates", "新回复"), activityRowsIn(all, activityUpdates), activityUpdates, t, highlight)
				a.workbenchActivityGroup("running", i18n.T("Running", "运行中"), activityRowsIn(all, activityRunning), activityRunning, t, highlight)
				highlight.box()
			})
		})
	})
}

func (a *App) workbenchActivityGroup(key, title string, rows []workbenchActivityRow, group chatActivityGroup, t *ui.Theme, hl *slidingListHighlight) {
	ui.Column().Label("activity group " + key).Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(25), s.Padding(jui.Space4, jui.Space8, 0, jui.Space8), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			ui.Text(title).Style(s.FontSize(textSize(textInterface, -1.5)), s.FontWeight(550), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			ui.Text(strconv.Itoa(len(rows))).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
			if group == activityUpdates {
				ui.Spacer()
				if len(rows) > 0 {
					a.workbenchActivitySeenButton()
				} else {
					ui.Text(i18n.T("All seen", "全部已看")).Style(s.FontSize(textSize(textInterface, -2.5)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
				}
			}
		})
		if len(rows) == 0 && group != activityRunning {
			text := i18n.T("No new replies.", "没有新回复。")
			if group == activityNeedYou {
				text = i18n.T("Nothing needs you.", "没有待你处理的事。")
			}
			ui.Text(text).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.Padding(jui.Space4, jui.Space8, jui.Space8, jui.Space8), s.SingleLine(true))
			return
		}
		for _, row := range rows {
			a.drawWorkbenchActivityRow(row, t, hl)
		}
	})
}

func (a *App) workbenchActivitySeenButton() {
	b := ui.ButtonBase().Label("activity mark all seen").
		Tooltip(i18n.T("Mark all new replies as seen", "把所有新回复标为已看")).
		Style(s.Height(21), s.Padding(0, jui.Space4), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Hover(s.Background(s.Palette.SurfaceHover)))
	b.Children(func() {
		ui.Text(i18n.T("Mark all seen", "全部已看")).Style(s.FontSize(textSize(textInterface, -2.5)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	b.OnClick(func() {
		a.markWorkbenchActivitySeen()
		a.publishUI()
	})
}

// setWorkbenchActivity opens or closes the Activity inbox. Closing it is
// the moment deferred read marks land: while the inbox is on screen a
// looked-at row keeps its state and its place; once the person leaves,
// the rows they opened settle to read all at once, off-screen.
func (a *App) setWorkbenchActivity(open bool) {
	was := a.workbenchActivity
	a.workbenchActivity = open
	if was && !open {
		a.flushActivityPendingRead()
	}
}

func (a *App) flushActivityPendingRead() {
	if len(a.activityPendingRead) == 0 {
		return
	}
	pending := a.activityPendingRead
	a.activityPendingRead = nil
	for id := range pending {
		a.clearChatUnreadNow(id)
	}
}

func (a *App) markWorkbenchActivitySeen() {
	for _, chat := range a.chats {
		if chat == nil || chatArchived(chat) || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if group, _, _ := a.workbenchActivityGroupFor(chat); group == activityUpdates {
			// "Mark all seen" is the explicit finish: apply now, not deferred.
			delete(a.activityPendingRead, chat.meta.ID)
			a.clearChatUnreadNow(chat.meta.ID)
		}
	}
}

func (a *App) drawWorkbenchActivityRow(row workbenchActivityRow, t *ui.Theme, hl *slidingListHighlight) {
	rowStyle := s.Of(s.Width(s.Fill), s.Radius(jui.RadiusSM), s.Padding(jui.Space8, jui.Space8, jui.Space8, jui.Space8), s.Align(s.Start))
	if hl == nil && row.active {
		rowStyle = s.Of(rowStyle, sidebarActiveRow(t))
	} else if hl == nil && !row.active {
		rowStyle = s.Of(rowStyle, s.Hover(s.Background(s.Palette.SurfaceHover)))
	}
	b := ui.ButtonBase().Key("wb-activity:" + row.chatID).Label("activity row " + row.chatID).Style(rowStyle)
	b.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(jui.SpaceTight)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Text(row.title).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(550), s.TextColor(s.Palette.Text),
					s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.LineHeight(1.35))
				if row.age != "" {
					ui.Text(row.age).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2.5)),
						s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true), s.NoShrink(true))
				}
				if row.dot != (s.Color{}) {
					if row.ring {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Margin(0, 0, 0, 1),
							s.Background(s.Transparent), s.BorderWidth(1.2), s.BorderColor(row.dot)).
							Label("activity status " + row.chatID)
					} else {
						ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Margin(0, 0, 0, 1),
							s.Background(row.dot)).Label("activity status " + row.chatID)
					}
				}
			})
			ui.Text(row.preview).Style(s.FontSize(textSize(textInterface, -1.5)), s.LineHeight(1.45), s.TextColor(t.TextMuted),
				s.SingleLine(true), s.Width(s.Fill), s.MinWidth(0))
		})
	})
	if hl != nil {
		hl.register(chatHighlightKey(row.chatID), b)
	}
	// Selecting the chat moves the sidebar highlight to this row (the
	// sliding highlight is keyed to the active chat) but stays in the
	// Activity inbox: clicking through Needs you should not bounce the
	// person back to the ordinary chat list on every row.
	b.OnClick(func() {
		a.selectChat(row.chatID)
		a.publishUI()
	})
}
