package app

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type chatTurnMark struct {
	row    int
	chatID string
	text   string
}

type chatTurnMarkHover struct {
	On     bool
	ChatID string
	Text   string
	Anchor ui.Rect
}

func chatTurnPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return "（图片或空消息）"
	}
	const maxRunes = 110
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	return string([]rune(text)[:maxRunes]) + "…"
}

func (a *App) bindChatTurnMarks(list *ui.ListElement[chatListRow, string], chatID string) {
	ui.Effect(func() {
		rows := a.chatRows.Get()
		marks := make([]ui.ScrollMark, 0, len(rows))
		turns := make([]chatTurnMark, 0, len(rows))
		for i, row := range rows {
			if row.item.Kind != ChatUser {
				continue
			}
			rowIndex := i
			marks = append(marks, ui.ScrollMark{
				Pos:   func() float32 { top, _, _ := list.RowOffset(rowIndex); return top },
				Color: s.Palette.TextMuted.Alpha(0.55),
				Hover: s.Palette.Accent,
			})
			turns = append(turns, chatTurnMark{row: i, chatID: chatID, text: chatTurnPreview(row.item.Text)})
		}
		a.chatTurnMarks = turns
		list.ScrollMarks(marks)
		if a.chatMarkHover && a.chatMarkHoverChat != chatID {
			a.chatMarkHover = false
		}
	})
	list.OnScrollMarkHover(func(index int, anchor ui.Rect) {
		if index < 0 || index >= len(a.chatTurnMarks) || a.chatTurnMarks[index].chatID != a.activeChatID {
			if a.chatMarkHover {
				a.chatMarkHover = false
				a.publishUI()
			}
			return
		}
		tm := a.chatTurnMarks[index]
		a.chatMarkHover = true
		a.chatMarkHoverChat = tm.chatID
		a.chatMarkHoverText = tm.text
		a.chatMarkHoverAnchor = anchor
		a.publishUI()
	})
	list.OnScrollMarkClick(func(index int) {
		if index < 0 || index >= len(a.chatTurnMarks) {
			return
		}
		tm := a.chatTurnMarks[index]
		if tm.chatID != a.activeChatID || a.chatList == nil {
			return
		}
		a.chatMarkHover = false
		a.chatList.ScrollTo(tm.row, s.Start, ui.Smooth)
		a.publishUI()
	})
}

func (a *App) chatTurnMarkPreview() {
	current := func() chatTurnMarkHover {
		return chatTurnMarkHover{
			On:     a.chatMarkHover && a.chatMarkHoverChat == a.activeChatID,
			ChatID: a.chatMarkHoverChat,
			Text:   a.chatMarkHoverText,
			Anchor: a.chatMarkHoverAnchor,
		}
	}
	state := selFunc(a, current, func(x, y chatTurnMarkHover) bool { return x == y })
	ui.Show(sel(a, func() bool { return state.Get().On }), func() {
		ui.Overlay(func() {
			ui.Dynamic(func() {
				st := state.Get()
				if !st.On {
					return
				}
				c := ui.Current()
				t := c.Theme()
				sz := c.Size().Get()
				const cardW float32 = 280
				left := max(float32(12), st.Anchor.X-cardW-12)
				top := max(float32(12), min(st.Anchor.Y+st.Anchor.H/2-30, sz.Height-96))
				ui.Box().Label("turn mark preview").
					Style(s.Position(s.Absolute), s.Left(left), s.Top(top), s.Width(cardW),
						s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM),
						s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border),
						s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, 0.14)}),
					).Children(func() {
					ui.Text(st.Text).
						Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text), s.MaxLines(3))
				})
			})
		})
	})
}
