package app

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	jui "jijm/internal/ui"
)

const (
	chatHoverCardDelay      = 320 * time.Millisecond
	chatHoverCardCloseDelay = 240 * time.Millisecond
	chatHoverCardWidth      = float32(304)
)

func chatHoverCardStatus(activity chatRowActivity, run Run, hibernated bool) (string, s.Color) {
	switch activity {
	case chatRowWorking:
		return i18n.T("Running", "运行中"), s.Palette.Success
	case chatRowBlocked:
		if detail := runDetail(run); detail != "" {
			return i18n.T("Worker blocked", "worker 被阻塞") + " · " + detail, s.Palette.Warning
		}
		return i18n.T("Worker blocked", "worker 被阻塞"), s.Palette.Warning
	case chatRowApproval:
		return i18n.T("Approval", "待批准"), s.Palette.Warning
	case chatRowQuestion:
		return i18n.T("Needs reply", "待回答"), s.Palette.Danger
	case chatRowError:
		return i18n.T("Failed", "失败"), s.Palette.Danger
	}
	if hibernated {
		return i18n.T("Hibernated · auto-wakes", "已休眠，发消息恢复"), s.Palette.TextMuted
	}
	return "", s.Color{}
}

func chatHoverCardSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#242422")
	}
	return s.Hex("#F7F4ED")
}

func chatHoverCardStyle(t *ui.Theme) s.Attr {
	return hoverCardStyle(t, chatHoverCardWidth)
}

func hoverCardStyle(t *ui.Theme, width float32) s.Attr {
	high := s.RGBA(27, 27, 24, 0.24)
	low := s.RGBA(27, 27, 24, 0.07)
	border := t.Border.Mix(t.TextMuted, 0.12)
	if t.Dark {
		high = s.RGBA(0, 0, 0, 0.60)
		low = s.RGBA(0, 0, 0, 0.35)
		border = t.Border.Mix(t.Text, 0.10)
	}
	return s.Of(
		s.Width(width),
		s.Padding(jui.Space16),
		s.Gap(0),
		s.Radius(jui.RadiusMD),
		s.Background(chatHoverCardSurface(t)),
		s.BorderWidth(0.5),
		s.BorderColor(border),
		s.Shadow(
			s.BoxShadow{Y: 14, Blur: 34, Spread: -10, Color: high},
			s.BoxShadow{Y: 3, Blur: 9, Color: low},
		),
		jui.HoverCardMotion(),
	)
}

type chatHoverDetails struct {
	preview     string
	botTag      string
	workspace   string
	status      string
	statusColor s.Color
}

func (a *App) chatHoverCard(panel ui.Element, chat *chatState, row *ui.Memo[workbenchChatRowKey]) {
	t := ui.Current().Theme()
	panel.Style(chatHoverCardStyle(t))
	ui.DynamicOn(row.Get, func(row workbenchChatRowKey) {
		details := chatHoverDetails{
			preview:   workbenchChatPreview(chat),
			botTag:    a.sidebarChatBotLabel(chat),
			workspace: a.chatHoverWorkspaceLabel(chat),
		}
		if !row.deleting {
			activity, run := a.chatActivityFor(chat)
			details.status, details.statusColor = chatHoverCardStatus(activity, run, row.hibernated)
		}
		chatHoverCardBody(row, details, t)
	})
}

func chatHoverCardBody(row workbenchChatRowKey, details chatHoverDetails, t *ui.Theme) {
	titleColor := t.Text
	switch {
	case row.deleting:
		titleColor = t.TextMuted
	case row.hibernated:
		titleColor = jui.HibernatedInkColor(t)
	}
	previewColor := t.TextMuted.Mix(t.Text, 0.25)
	if row.hibernated {
		previewColor = jui.HibernatedMutedColor(t)
	}

	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Start)).Children(func() {
		ui.Text(row.title).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(3),
			s.FontSize(textSize(textInterface, 1.5)), s.FontWeight(600), s.LineHeight(1.4),
			s.TextColor(titleColor))
		if row.age != "" {
			ui.Text(row.age).Style(s.NoShrink(true), s.Margin(2.5, 0, 0, 0), s.SingleLine(true),
				s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.3),
				s.TextColor(jui.InkTertiaryColor(t)))
		}

		if row.ring {
			ui.Box().Label("chat hover status dot").Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.NoShrink(true), s.Margin(6.5, 0, 0, 0),
				s.Background(s.Transparent), s.BorderWidth(1.2), s.BorderColor(row.dot))
		} else {
			chatStatusIndicator("chat hover status dot", chatStatusView{activity: row.activity, working: row.working, tool: row.toolIcon}, row.subText)
		}
	})

	if details.workspace != "" {
		ui.Row().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Gap(jui.Space4), s.Align(s.Start)).Children(func() {
			ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.Margin(1.5, 0, 0, 0))
			ui.Text(details.workspace).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"),
				s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.4), s.TextColor(t.TextMuted))
		})
	} else {
		ui.Text(i18n.T("No workspace", "无工作区")).Style(s.Margin(8, 0, 0, 0), s.Font("monospace"),
			s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.4), s.TextColor(jui.InkTertiaryColor(t)))
	}

	if details.botTag != "" {
		ui.Row().Label("chat hover bot "+details.botTag).Style(s.Width(s.Fill), s.Margin(6, 0, 0, 0), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
			ui.Icon(jui.IconBot).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
			ui.Text(details.botTag).Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1.5)), s.LineHeight(1.4), s.TextColor(t.TextMuted), s.SingleLine(true))
		})
	}

	ui.Text(details.preview).Style(s.Width(s.Fill), s.Margin(9, 0, 0, 0), s.MaxLines(3),
		s.FontSize(textSize(textInterface, 0)), s.LineHeight(1.5), s.TextColor(previewColor))

	if details.status != "" {
		ui.Row().Label("chat hover status").Style(s.Width(s.Fill), s.Margin(12, 0, 0, 0), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			if glyph, _, ok := chatStatusGlyph(row.activity); ok && !row.working {
				ui.Icon(glyph).Style(s.FontSize(12), s.TextColor(details.statusColor), s.NoShrink(true))
			} else if row.working {
				ui.Icon(jui.IconLoader).Style(s.FontSize(12), s.TextColor(details.statusColor), s.NoShrink(true))
			} else {
				ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.NoShrink(true),
					s.Background(details.statusColor))
			}
			ui.Text(details.status).Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1)), s.LineHeight(1.4), s.TextColor(details.statusColor))
		})
	}
}
