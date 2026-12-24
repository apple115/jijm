package app

import (
	"fmt"
	"reflect"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// chatBtwViewState is the /btw card's own view state, kept on the chat.
type chatBtwViewState struct{}

const (
	btwMinHeight     float32 = 160
	btwDefaultFrac   float32 = 0.44
	btwExpandedFrac  float32 = 0.74
	btwMaxHeightFrac float32 = 0.78
)

// chatBtwSnapshot is what the card draws: the active chat's aside, its turns
// and its presentation, copied so a change in any of them re-makes the card.
type chatBtwSnapshot struct {
	chatID   string
	open     bool
	working  bool
	err      string
	expanded bool
	height   float32
	version  uint64
	turns    []chatBtwTurn
}

// chatBtwCard renders the ephemeral /btw floating card directly above the
// composer (approved design: A + A1 + L1).
func (a *App) chatBtwCard() {
	snap := selFunc(a, func() chatBtwSnapshot {
		var out chatBtwSnapshot
		chat := a.active()
		if chat == nil {
			return out
		}
		btw := &chat.btw
		out = chatBtwSnapshot{
			chatID:   chat.meta.ID,
			open:     btw.open,
			working:  btw.working,
			err:      btw.err,
			expanded: btw.expanded,
			height:   btw.height,
			version:  btw.version,
			turns:    append([]chatBtwTurn(nil), btw.turns...),
		}
		return out
	}, func(x, y chatBtwSnapshot) bool { return reflect.DeepEqual(x, y) })
	// The drag outlives a re-made card, so it lives in signals of its own.
	dragStart := ui.NewSignal(float32(0))
	dragBase := ui.NewSignal(float32(0))
	dragHeight := ui.NewSignal(float32(0))
	// The aside streams from a goroutine that changes no signal: a frame that
	// finds it moved publishes, so the card follows it.
	var lastSig string
	ui.OnFrame(func(ui.Frame) bool {
		if sig := a.chatBtwSignature(); sig != lastSig {
			lastSig = sig
			a.publishUI()
		}
		return true
	})
	ui.Dynamic(func() {
		v := snap.Get()
		if !v.open {
			return
		}
		a.chatBtwCardBody(v, dragStart, dragBase, dragHeight)
	})
}

// chatBtwSignature is what the card shows of the active aside, as one
// comparable string a frame compares.
func (a *App) chatBtwSignature() string {
	chat := a.active()
	if chat == nil {
		return ""
	}
	btw := &chat.btw
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%t|%t|%s|%t|%v|%d|%d", chat.meta.ID, btw.open, btw.working, btw.err, btw.expanded, btw.height, btw.version, len(btw.turns))
	for _, turn := range btw.turns {
		fmt.Fprintf(&b, "|%t:%d:%d:%d", turn.Collapsed, len(turn.Tools), len(turn.Question), len(turn.Answer))
	}
	return b.String()
}

func (a *App) chatBtwCardBody(snap chatBtwSnapshot, dragStart, dragBase, dragHeight *ui.Signal[float32]) {
	c := ui.Current()
	t := c.Theme()
	chat := a.chatByID(snap.chatID)
	if chat == nil || !chat.btw.open {
		return
	}
	btw := &chat.btw

	size := c.Size()
	winH := func() float32 {
		h := size.Get().Height
		if h <= 0 {
			h = 760
		}
		return h
	}
	maxH := func() float32 {
		h := winH() * btwMaxHeightFrac
		if h < btwMinHeight {
			h = btwMinHeight
		}
		return h
	}
	targetMax := func() float32 {
		h := winH() * btwDefaultFrac
		switch {
		case snap.expanded:
			h = winH() * btwExpandedFrac
		case snap.height > 0:
			h = snap.height
		}
		if h < btwMinHeight {
			h = btwMinHeight
		}
		if limit := maxH(); h > limit {
			h = limit
		}
		return h
	}
	bodyMax := func() float32 {
		h := targetMax()
		if dragged := dragHeight.Get(); dragged > 0 {
			h = dragged
		}
		h -= 48
		if h < 110 {
			h = 110
		}
		return h
	}

	cardBg := jui.InspectorSurface(t)
	headBg := s.Palette.Surface
	borderColor := t.Border.Mix(t.TextMuted, 0.25)

	card := ui.Column().Label("btw card").Style(
		s.Width(func() float32 { return a.chatColumnWidth() }),
		s.Radius(jui.RadiusMD),
		s.NoShrink(true),
		s.Background(cardBg),
		s.BorderWidth(1),
		s.BorderColor(borderColor),
		// Centered on the chat column, like the status bar and composer:
		// a side margin alone left-flushes the card on a phone pane.
		s.AlignSelf(s.Center),
		s.Margin(0, 0, 8, 0),
	)

	card.Children(func() {
		// Top drag handle for vertical resizing (L1).
		clamp := func(h float32) float32 {
			if h < btwMinHeight {
				h = btwMinHeight
			}
			if limit := maxH(); h > limit {
				h = limit
			}
			return h
		}
		drag := ui.Row().Key("btw drag handle").Label("btw resize handle").
			Style(s.Width(s.Fill), s.Height(12), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(headBg), s.Cursor(s.CursorResizeNS)).
			Tooltip("拖动调整旁白高度")
		drag.Children(func() {
			ui.Box().Style(s.Width(34), s.Height(3), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border))
		})
		drag.OnPointer(func(ev ui.PointerEvent) {
			switch ev.Kind {
			case ui.PointerPress:
				dragStart.Set(ev.Window.Y)
				dragBase.Set(targetMax())
				dragHeight.Set(targetMax())
			case ui.PointerMove:
				if dragHeight.Peek() == 0 {
					return
				}
				next := clamp(dragBase.Peek() - (ev.Window.Y - dragStart.Peek()))
				dragHeight.Set(next)
			case ui.PointerRelease, ui.PointerCancel:
				if dragHeight.Peek() == 0 {
					return
				}
				btw.height, btw.expanded = dragHeight.Peek(), false
				dragHeight.Set(0)
				a.publishUI()
			}
		})

		// Header: /btw badge, turn count, expand/restore, insert, stop, close.
		ui.Row().Label("btw header").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(jui.SpaceTight, jui.Space12, jui.Space8, jui.Space12), s.Gap(jui.Space8), s.Align(s.Center), s.Background(headBg), s.BorderColor(s.Palette.
			Border), s.BorderWidth(0, 0, 1, 0)).
			Children(func() {
				// /btw pill
				ui.Row().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Background(s.Palette.SurfaceHover), s.NoShrink(true)).Children(func() {
					ui.Text("/btw").Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.FontWeight(s.Bold), s.TextColor(s.Palette.
						Text), s.SingleLine(true))
				})

				meta := "临时旁白 · 不进入主上下文"
				if len(snap.turns) > 1 {
					meta = fmt.Sprintf("临时旁白 · %d 轮 · 不进入主上下文", len(snap.turns))
				}
				if snap.working {
					meta = "旁白思考中…"
				}
				ui.Text(meta).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
					TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))

				// Expand / restore toggle (L1)
				expandLabel := "展开"
				expandTip := "展开旁白高度以便阅读长内容"
				if snap.expanded {
					expandLabel = "还原"
					expandTip = "还原旁白默认高度"
				}
				btwHeaderAction("btw expand", expandLabel, expandTip, s.Palette.TextMuted, func() {
					btw.expanded = !btw.expanded
					if !btw.expanded {
						btw.height = 0
					}
					a.publishUI()
				})

				// Insert into main composer draft
				if len(snap.turns) > 0 && strings.TrimSpace(snap.turns[len(snap.turns)-1].Answer) != "" {
					btwHeaderAction("btw insert", "插入主对话", "把当前旁白结论填入主输入框草稿", s.Palette.Text, func() {
						a.insertBtwIntoComposer(chat)
						a.publishUI()
					})
				}

				if snap.working {
					btwHeaderAction("btw stop", "停止", "中断当前旁白回复（Esc）", s.Palette.Danger, func() {
						a.interruptBtw(chat)
						a.publishUI()
					})
				}

				btwHeaderAction("btw close", "关闭", "关闭旁白并清理临时进程（Esc）", s.Palette.TextMuted, func() {
					a.closeBtw(chat)
					a.publishUI()
				})
			})

		// Scrollable turns area (older turns auto-collapsed to 1-line summaries).
		ui.ScrollView().Label("btw scroll").Style(s.Width(s.Fill), s.MaxHeight(bodyMax), s.MinHeight(0)).
			Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space16), s.Gap(jui.Space8)).Children(func() {
					if snap.err != "" && len(snap.turns) == 0 {
						ui.Text(snap.err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger))
						return
					}
					for i := range snap.turns {
						a.chatBtwTurnView(chat, snap.turns, i)
					}
				})
			})
	})
}

func btwHeaderAction(label, text, tip string, ink s.Color, onClick func()) {
	btn := ui.ButtonBase().Key(label).KeepFocus().Label(label).
		Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Hover(s.Background(s.Palette.SurfaceHover))).
		Tooltip(tip)
	btn.Children(func() {
		ui.Text(text).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(ink), s.SingleLine(true))
	})
	btn.OnClick(func() {
		onClick()
	})
}

func (a *App) chatBtwTurnView(chat *chatState, turns []chatBtwTurn, idx int) {
	c := ui.Current()
	t := c.Theme()
	turn := &chat.btw.turns[idx]

	// Collapsed summary row for earlier turns (L1).
	if turn.Collapsed {
		row := ui.ButtonBase().Key("btw turn toggle "+turn.ID).KeepFocus().
			Label("btw collapsed turn").Style(s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Background(s.Palette.
			Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
			Border), s.Hover(s.Background(s.Palette.SurfaceHover)))
		row.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
				ui.Textf("#%d", idx+1).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.SingleLine(true))
				ui.Text(truncate(strings.Join(strings.Fields(turn.Question), " "), 64)).
					Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
				summary := "展开 ▸"
				if len(turn.Tools) > 0 {
					summary = strings.Join(turn.Tools, ", ") + " ▸"
				}
				ui.Text(summary).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.SingleLine(true))
			})
		})
		row.OnClick(func() {
			turn.Collapsed = false
			a.publishUI()
		})
		return
	}

	// Expanded turn: question + tool chips + markdown answer / working / error.
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
		qRow := ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center))
		qRow.Children(func() {
			if len(turns) > 1 {
				ui.Textf("#%d", idx+1).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true), s.SingleLine(true))
			}
			ui.Text(turn.Question).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(s.Bold), s.TextColor(s.Palette.
				Text), s.Grow(1), s.MinWidth(0))
			if len(turns) > 1 && idx < len(turns)-1 {
				btwHeaderAction("btw fold "+turn.ID, "收起", "折叠这一轮旁白", s.Palette.TextMuted, func() {
					turn.Collapsed = true
					a.publishUI()
				})
			}
		})

		if len(turn.Tools) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space4), s.Align(s.Center)).Children(func() {
				for _, tool := range turn.Tools {
					ui.Row().Style(s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Background(s.Palette.Surface), s.BorderWidth(0.5), s.BorderColor(s.Palette.
						Border), s.NoShrink(true)).Children(func() {
						ui.Text(tool).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
							TextMuted), s.SingleLine(true))
					})
				}
			})
		}

		if strings.TrimSpace(turn.Answer) != "" {
			a.chatMarkdown(turn.Answer)
		} else if turn.Working {
			ui.Text("正在读取上下文并生成回复…").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
				TextMuted))
		}
		if strings.TrimSpace(turn.Error) != "" {
			ui.Text(turn.Error).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Danger))
		}
	})
}
