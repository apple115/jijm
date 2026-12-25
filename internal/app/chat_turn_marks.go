package app

import (
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type chatTurnMark struct {
	row      int
	docIndex int
	docID    string
	chatID   string
	text     string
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
		a.uiRevStore().Get()
		rows := a.chatRows.Get()
		c := a.chatByID(chatID)
		offset := 0
		if a.activeBotChat() == nil && c != nil && c.docHasMoreBefore {
			offset = 1
		}
		loadedDocIDs := make(map[string]bool, len(rows))
		for _, row := range rows {
			if row.item.Kind == ChatUser && row.item.DocID != "" {
				loadedDocIDs[row.item.DocID] = true
			}
		}
		marks := make([]ui.ScrollMark, 0, len(rows))
		turns := make([]chatTurnMark, 0, len(rows))
		if c != nil && c.docTurnsLoaded && c.docHasMoreBefore && len(c.docTurns) > 0 {
			var olderTurns []chatTurnMark
			for _, t := range c.docTurns {
				if t.Index >= c.docLoadedStart || (t.DocID != "" && loadedDocIDs[t.DocID]) {
					continue
				}
				olderTurns = append(olderTurns, chatTurnMark{
					row:      -1,
					docIndex: t.Index,
					docID:    t.DocID,
					chatID:   chatID,
					text:     t.Preview,
				})
			}
			nOlder := len(olderTurns)
			for idx, tm := range olderTurns {
				uIdx := idx
				marks = append(marks, ui.ScrollMark{
					Pos: func() float32 {
						top, _, ok := list.RowOffset(offset)
						span := top
						if !ok || span < 8 {
							span = min(float32(24), list.ContentHeight()*0.1)
						}
						return span * float32(uIdx) / float32(max(nOlder, 1))
					},
					Color: s.Palette.TextMuted.Alpha(0.35),
					Hover: s.Palette.Accent,
				})
				turns = append(turns, tm)
			}
		}
		for i, row := range rows {
			if row.item.Kind != ChatUser {
				continue
			}
			listIndex := i + offset
			marks = append(marks, ui.ScrollMark{
				Pos:   func() float32 { top, _, _ := list.RowOffset(listIndex); return top },
				Color: s.Palette.TextMuted.Alpha(0.55),
				Hover: s.Palette.Accent,
			})
			turns = append(turns, chatTurnMark{
				row:      i,
				docIndex: -1,
				docID:    row.item.DocID,
				chatID:   chatID,
				text:     chatTurnPreview(row.item.Text),
			})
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
		if tm.row >= 0 {
			a.chatList.ScrollTo(a.chatListIndexForRow(tm.row), s.Start, ui.Smooth)
			a.publishUI()
			return
		}
		if tm.docIndex >= 0 {
			wantDocID := tm.docID
			a.loadChatThroughIndex(tm.chatID, tm.docIndex, func() {
				if a.activeChatID != tm.chatID || a.chatList == nil {
					return
				}
				rows, _ := a.activeChatRowsAndKeys()
				for i, row := range rows {
					if row.item.Kind == ChatUser && (row.item.DocID == wantDocID || liveRowKey(row.item) == wantDocID) {
						a.chatList.ScrollTo(a.chatListIndexForRow(i), s.Start, ui.Smooth)
						break
					}
				}
				a.publishUI()
			})
		}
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
