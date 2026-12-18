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

// chatHoverCardStatus is the hover card's status line. Idle and finished
// chats stay quiet; a sleeping engine says why the next message wakes it.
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
		return i18n.T("Waiting for approval", "等待批准"), s.Palette.Warning
	case chatRowQuestion:
		return i18n.T("Needs your answer", "需要你回答"), s.Palette.Danger
	case chatRowError:
		return i18n.T("Last run failed", "上次执行出错"), s.Palette.Danger
	}
	if hibernated {
		return i18n.T("Engine hibernated; the next message starts it again", "引擎已休眠，发送后会自动恢复"), s.Palette.TextMuted
	}
	return "", s.Color{}
}

// chatHoverCardSurface is a paper step off the page in light, and a lifted
// graphite in dark, so the card never shares the page's own fill.
func chatHoverCardSurface(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#242422")
	}
	return s.Hex("#F7F4ED")
}

// chatHoverCardStyle is the off-white paper detail card: rounded, entering
// with a short fade and leftward settle, then leaving faster.
func chatHoverCardStyle(t *ui.Theme) s.Attr {
	high := s.RGBA(27, 27, 24, 0.24)
	low := s.RGBA(27, 27, 24, 0.07)
	border := t.Border.Mix(t.TextMuted, 0.12)
	if t.Dark {
		high = s.RGBA(0, 0, 0, 0.60)
		low = s.RGBA(0, 0, 0, 0.35)
		border = t.Border.Mix(t.Text, 0.10)
	}
	return s.Of(
		s.Width(chatHoverCardWidth),
		s.Padding(14),
		s.Gap(0),
		s.Radius(12),
		s.Background(chatHoverCardSurface(t)),
		s.BorderWidth(0.5),
		s.BorderColor(border),
		s.Shadow(
			s.BoxShadow{Y: 14, Blur: 34, Spread: -10, Color: high},
			s.BoxShadow{Y: 3, Blur: 9, Color: low},
		),
		s.Origin(0, 0.5),
		s.Enter(s.Opacity(0), s.X(-8), s.Scale(0.985)),
		s.Exit(s.Opacity(0), s.X(-4), s.Scale(0.99)),
		ui.Animate(&ui.Transition{
			Animation:    ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:      true,
			Pose:         true,
			ExitDuration: 130 * time.Millisecond,
			ExitEase:     ui.EaseIn,
		}),
	)
}

// chatHoverCard fills the preview card beside a chat row with the row's
// details: full title, workspace, newest message, and any active state.
func (a *App) chatHoverCard(panel ui.Element, row *ui.Memo[workbenchChatRowKey]) {
	t := ui.Current().Theme()
	panel.Style(chatHoverCardStyle(t))
	ui.DynamicOn(row.Get, func(row workbenchChatRowKey) {
		chatHoverCardBody(row, t)
	})
}

func chatHoverCardBody(row workbenchChatRowKey, t *ui.Theme) {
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

	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Start)).Children(func() {
		ui.Text(row.title).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(3),
			s.FontSize(textSize(textInterface, 1.5)), s.FontWeight(600), s.LineHeight(1.4),
			s.TextColor(titleColor))
		if row.age != "" {
			ui.Text(row.age).Style(s.NoShrink(true), s.Margin(2.5, 0, 0, 0), s.SingleLine(true),
				s.Font("monospace"), s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.3),
				s.TextColor(jui.InkTertiaryColor(t)))
		}
		// Trailing the age, mirroring the row: only a state worth a glance
		// draws a mark; the status line below names the rest in words.
		if row.dot != (s.Color{}) {
			if row.ring {
				ui.Box().Label("chat hover status dot").Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Margin(6.5, 0, 0, 0),
					s.Background(s.Transparent), s.BorderWidth(1.2), s.BorderColor(row.dot))
			} else {
				ui.Box().Label("chat hover status dot").Style(s.Width(6), s.Height(6), s.Radius(3), s.NoShrink(true), s.Margin(6.5, 0, 0, 0),
					s.Background(row.dot))
			}
		}
	})

	if row.workspace != "" {
		ui.Row().Style(s.Width(s.Fill), s.Margin(8, 0, 0, 0), s.Gap(5), s.Align(s.Start)).Children(func() {
			ui.Icon(jui.IconBranch).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.Margin(1.5, 0, 0, 0))
			ui.Text(row.workspace).Style(s.Grow(1), s.MinWidth(0), s.Font("monospace"),
				s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.4), s.TextColor(t.TextMuted))
		})
	} else {
		ui.Text(i18n.T("No workspace", "未绑定工作区")).Style(s.Margin(8, 0, 0, 0), s.Font("monospace"),
			s.FontSize(textSize(textCode, -1.5)), s.LineHeight(1.4), s.TextColor(jui.InkTertiaryColor(t)))
	}

	ui.Text(row.preview).Style(s.Width(s.Fill), s.Margin(9, 0, 0, 0), s.MaxLines(3),
		s.FontSize(textSize(textInterface, 0)), s.LineHeight(1.5), s.TextColor(previewColor))

	if row.status != "" {
		ui.Row().Label("chat hover status").Style(s.Width(s.Fill), s.Margin(12, 0, 0, 0), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.NoShrink(true),
				s.Background(row.statusColor))
			ui.Text(row.status).Style(s.Grow(1), s.MinWidth(0), s.FontSize(textSize(textInterface, -1)), s.LineHeight(1.4), s.TextColor(row.statusColor))
		})
	}
}
