package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type chatBtwViewState struct {
	list ui.ListState
}

const (
	btwMinHeight     float32 = 160
	btwDefaultFrac   float32 = 0.44
	btwExpandedFrac  float32 = 0.74
	btwMaxHeightFrac float32 = 0.78
)

// chatBtwCard renders the ephemeral /btw floating card directly above the
// composer (approved design: A + A1 + L1).
func (a *App) chatBtwCard(c *ui.Context) {
	chat := a.active()
	if chat == nil || !chat.btw.open {
		return
	}
	t := c.Theme()
	btw := &chat.btw

	_, winH := c.Size()
	if winH <= 0 {
		winH = 760
	}
	maxH := winH * btwMaxHeightFrac
	if maxH < btwMinHeight {
		maxH = btwMinHeight
	}
	targetMax := winH * btwDefaultFrac
	if btw.expanded {
		targetMax = winH * btwExpandedFrac
	} else if btw.height > 0 {
		targetMax = btw.height
	}
	if targetMax < btwMinHeight {
		targetMax = btwMinHeight
	}
	if targetMax > maxH {
		targetMax = maxH
	}

	cardBg := jui.InspectorSurface(t)
	headBg := t.Surface
	borderColor := t.Border.Mix(t.TextMuted, 0.25)

	card := ui.Column(c).Label("btw card").Width(a.chatColumnWidth(c)).
		Margin(a.chatColumnMargin(c, 8)...).Radius(12).Shrink(0).
		Background(cardBg).BorderWidth(1).BorderColor(borderColor)

	card.Children(func() {
		// Top drag handle for vertical resizing (L1).
		drag := ui.Row(c.Key("btw drag handle")).Label("btw resize handle").
			FillWidth().Height(12).Shrink(0).Center().
			Background(headBg).Cursor(ui.CursorResizeNS).
			Tooltip("拖动调整旁白高度")
		drag.Children(func() {
			ui.Box(c).Width(34).Height(3).Radius(2).Background(t.Border)
		})
		if _, dy, held := drag.Dragged(); held {
			if btw.dragBase == 0 {
				btw.dragBase = targetMax
			}
			next := btw.dragBase - dy
			if next < btwMinHeight {
				next = btwMinHeight
			}
			if next > maxH {
				next = maxH
			}
			btw.height = next
			btw.expanded = false
		} else {
			btw.dragBase = 0
		}

		// Header: /btw badge, turn count, expand/restore, insert, stop, close.
		ui.Row(c).Label("btw header").FillWidth().Shrink(0).
			Padding(2, 12, 8, 12).Gap(8).AlignItems(ui.Center).
			Background(headBg).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).
			Children(func() {
				// /btw pill
				ui.Row(c).Padding(1, 6).Radius(4).Background(t.SurfaceHover).Shrink(0).Children(func() {
					ui.Text(c, "/btw").Font("monospace").FontSize(textSize(textCode, -1)).
						Bold().TextColor(t.Text).SingleLine()
				})

				meta := "临时旁白 · 不进入主上下文"
				if len(btw.turns) > 1 {
					meta = fmt.Sprintf("临时旁白 · %d 轮 · 不进入主上下文", len(btw.turns))
				}
				if btw.working {
					meta = "旁白思考中…"
				}
				ui.Text(c, meta).FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)

				// Expand / restore toggle (L1)
				expandLabel := "展开"
				expandTip := "展开旁白高度以便阅读长内容"
				if btw.expanded {
					expandLabel = "还原"
					expandTip = "还原旁白默认高度"
				}
				btwHeaderAction(c, "btw expand", expandLabel, expandTip, t.TextMuted, func() {
					btw.expanded = !btw.expanded
					if !btw.expanded {
						btw.height = 0
					}
				})

				// Insert into main composer draft
				if len(btw.turns) > 0 && strings.TrimSpace(btw.turns[len(btw.turns)-1].Answer) != "" {
					btwHeaderAction(c, "btw insert", "插入主对话", "把当前旁白结论填入主输入框草稿", t.Text, func() {
						a.insertBtwIntoComposer(chat)
					})
				}

				if btw.working {
					btwHeaderAction(c, "btw stop", "停止", "中断当前旁白回复（Esc）", t.Danger, func() {
						a.interruptBtw(chat)
					})
				}

				btwHeaderAction(c, "btw close", "关闭", "关闭旁白并清理临时进程（Esc）", t.TextMuted, func() {
					a.closeBtw(chat)
				})
			})

		// Scrollable turns area (older turns auto-collapsed to 1-line summaries).
		bodyMax := targetMax - 48
		if bodyMax < 110 {
			bodyMax = 110
		}
		ui.Scroll(c).Label("btw scroll").FillWidth().MaxHeight(bodyMax).MinHeight(0).
			Children(func() {
				ui.Column(c).FillWidth().Padding(10, 14).Gap(8).Children(func() {
					if btw.err != "" && len(btw.turns) == 0 {
						ui.Text(c, btw.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger)
						return
					}
					for i := range btw.turns {
						a.chatBtwTurnView(c, chat, i)
					}
				})
			})
	})
}

func btwHeaderAction(c *ui.Context, label, text, tip string, ink ui.Color, onClick func()) {
	t := c.Theme()
	btn := ui.ButtonBase(c.Key(label)).KeepFocus().Label(label).
		Padding(2, 7).Radius(5).BorderWidth(0.5).BorderColor(t.Border).
		Tooltip(tip)
	btn.Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(ink).SingleLine()
	})
	if btn.Hovered() {
		btn.Background(t.SurfaceHover)
	}
	if btn.Clicked() {
		onClick()
	}
}

func (a *App) chatBtwTurnView(c *ui.Context, chat *chatState, idx int) {
	t := c.Theme()
	turn := &chat.btw.turns[idx]

	// Collapsed summary row for earlier turns (L1).
	if turn.Collapsed {
		row := ui.ButtonBase(c.Key("btw turn toggle "+turn.ID)).KeepFocus().
			Label("btw collapsed turn").FillWidth().
			Padding(6, 10).Radius(7).Background(t.Surface).
			BorderWidth(0.5).BorderColor(t.Border)
		row.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("#%d", idx+1)).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(jui.InkTertiaryColor(t)).Shrink(0).SingleLine()
				ui.Text(c, truncate(strings.Join(strings.Fields(turn.Question), " "), 64)).
					FontSize(textSize(textInterface, -1)).TextColor(t.Text).
					Grow(1).MinWidth(0).SingleLine()
				summary := "展开 ▸"
				if len(turn.Tools) > 0 {
					summary = strings.Join(turn.Tools, ", ") + " ▸"
				}
				ui.Text(c, summary).FontSize(textSize(textInterface, -2)).
					TextColor(jui.InkTertiaryColor(t)).Shrink(0).SingleLine()
			})
		})
		if row.Hovered() {
			row.Background(t.SurfaceHover)
		}
		if row.Clicked() {
			turn.Collapsed = false
		}
		return
	}

	// Expanded turn: question + tool chips + markdown answer / working / error.
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		qRow := ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center)
		qRow.Children(func() {
			if len(chat.btw.turns) > 1 {
				ui.Text(c, fmt.Sprintf("#%d", idx+1)).Font("monospace").
					FontSize(textSize(textCode, -2)).TextColor(jui.InkTertiaryColor(t)).Shrink(0).SingleLine()
			}
			ui.Text(c, turn.Question).FontSize(textSize(textInterface, 0)).Bold().
				TextColor(t.Text).Grow(1).MinWidth(0)
			if len(chat.btw.turns) > 1 && idx < len(chat.btw.turns)-1 {
				btwHeaderAction(c, "btw fold "+turn.ID, "收起", "折叠这一轮旁白", t.TextMuted, func() {
					turn.Collapsed = true
				})
			}
		})

		if len(turn.Tools) > 0 {
			ui.Row(c).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
				for _, tool := range turn.Tools {
					ui.Row(c).Padding(1, 6).Radius(4).Background(t.Surface).
						BorderWidth(0.5).BorderColor(t.Border).Shrink(0).Children(func() {
						ui.Text(c, tool).Font("monospace").FontSize(textSize(textCode, -2)).
							TextColor(t.TextMuted).SingleLine()
					})
				}
			})
		}

		if strings.TrimSpace(turn.Answer) != "" {
			a.chatMarkdown(c, turn.Answer)
		} else if turn.Working {
			ui.Text(c, "正在读取上下文并生成回复…").FontSize(textSize(textInterface, -1)).
				TextColor(t.TextMuted)
		}
		if strings.TrimSpace(turn.Error) != "" {
			ui.Text(c, turn.Error).FontSize(textSize(textInterface, -1)).TextColor(t.Danger)
		}
	})
}
