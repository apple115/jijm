package app

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	processCardMaxWidth  float32 = 560
	processCardMaxHeight float32 = 520
	processRailWidth     float32 = 20
	processDotCenterY    float32 = 12
)

type processCardMatch struct{ key string }

type processCardState struct {
	open     bool
	chatID   string
	key      string
	steps    []processStep
	stepsRev int
}

type processStep struct {
	item  ChatItem
	first bool
	last  bool
	line  bool
}

func chatProcessTools(steps []ChatItem) []ChatItem {
	tools := make([]ChatItem, 0, len(steps))
	for _, step := range steps {
		if step.Kind == ChatTool {
			tools = append(tools, step)
		}
	}
	return tools
}

func processStepTools(steps []processStep) []ChatItem {
	tools := make([]ChatItem, 0, len(steps))
	for _, step := range steps {
		if step.item.Kind == ChatTool {
			tools = append(tools, step.item)
		}
	}
	return tools
}

func chatProcessChipRunning(toolCount int) string {
	return fmt.Sprintf("执行中 · %d 步", toolCount)
}

func chatProcessChipLabel(toolCount, failed int) string {
	label := fmt.Sprintf("turn process 执行过程 %d 步", toolCount)
	if failed > 0 {
		label += fmt.Sprintf(" · %d 项失败", failed)
	}
	return label
}

func (a *App) openProcessCard(chatID, key string) {
	card := &a.processCard
	card.open, card.chatID, card.key = true, chatID, key
	card.steps, card.stepsRev = nil, -1
	a.publishUI()
}

func (a *App) closeProcessCard() {
	a.processCard.open = false
	a.publishUI()
}

func (a *App) syncProcessCard() {
	card := &a.processCard
	if !card.open {
		return
	}
	c := a.active()
	if c == nil || c.meta.ID != card.chatID {
		card.open = false
	}
}

func (a *App) processCardSteps(card *processCardState) []processStep {
	c := a.chatByID(card.chatID)
	if c != nil && c.meta.ID == a.activeChatID && sameChatItems(a.chat, c.items) {
		if card.stepsRev == c.itemsRev && card.steps != nil {
			return card.steps
		}
		rows, _ := c.rowsAndKeys()
		if steps := processStepsFromRows(rows, card.key); steps != nil {
			card.steps, card.stepsRev = steps, c.itemsRev
		}
		return card.steps
	}
	rows, _ := chatRowsAndKeys(a.chat)
	if steps := processStepsFromRows(rows, card.key); steps != nil {
		card.steps = steps
	}
	return card.steps
}

func processStepsFromRows(rows []chatRow, key string) []processStep {
	for _, row := range rows {
		if len(row.process) == 0 || row.key() != key {
			continue
		}
		steps := make([]processStep, len(row.process))
		seenTool := false
		lastTool := -1
		for i, item := range row.process {
			if item.Kind == ChatTool {
				lastTool = i
			}
		}
		for i, item := range row.process {
			steps[i] = processStep{item: item, line: seenTool || item.Kind == ChatTool}
			if item.Kind == ChatTool {
				steps[i].first = !seenTool
				steps[i].last = i == lastTool
				seenTool = true
			}
		}
		return steps
	}
	return nil
}

func processStepsEqual(a, b []processStep) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) > 0 && &a[0].item == &b[0].item {
		return true
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.first != y.first || x.last != y.last || x.line != y.line ||
			x.item.ID != y.item.ID || x.item.Kind != y.item.Kind ||
			x.item.Text != y.item.Text || x.item.ToolName != y.item.ToolName ||
			x.item.ToolDetail != y.item.ToolDetail || x.item.ToolSummary != y.item.ToolSummary ||
			x.item.ToolDone != y.item.ToolDone || x.item.ToolOK != y.item.ToolOK ||
			x.item.ToolUnknown != y.item.ToolUnknown || !x.item.ToolEnd.Equal(y.item.ToolEnd) {
			return false
		}
	}
	return true
}

func processPulseDot(size float32, color s.Color) {
	c := ui.Current()
	fade := func() float32 { return 1 }
	if !c.Preferences().ReduceMotion {
		breath := ui.Keyframes([]ui.Keyframe{
			{Value: 0.25},
			{At: 1100 * time.Millisecond, Value: 1, Ease: ui.EaseInOut},
		}, ui.KeyframeOptions{Repeat: ui.RepeatForever, Alternate: true})
		fade = func() float32 { return breath.Get() }
	}
	ui.Box().Style(
		s.Width(size), s.Height(size), s.Radius(size/2),
		s.Background(color), s.NoShrink(true),
		s.Opacity(fade),
	)
}

func turnProcessTimeline(t *ui.Theme, drawLine, first, last bool, dot func()) {
	rail := ui.Box().Style(s.Width(processRailWidth), s.AlignSelf(s.Stretch), s.NoShrink(true))
	rail.Draw(func(p *ui.Painter, r ui.Rect) {
		if !drawLine {
			return
		}
		x := r.X + r.W/2
		top, bottom := r.Y, r.Y+r.H
		if first {
			top = r.Y + processDotCenterY
		}
		if last {
			bottom = r.Y + processDotCenterY
		}
		if bottom <= top {
			return
		}
		var path ui.Path
		path.MoveTo(x, top)
		path.LineTo(x, bottom)
		p.StrokePath(&path, 1, t.Border)
	})
	if dot != nil {
		rail.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(processDotCenterY-3, 0, 0, 0)).Children(dot)
		})
	}
}

func (a *App) turnProcessWindow(row chatRow) {
	steps := row.process
	if len(steps) == 0 {
		return
	}
	tools := chatProcessTools(steps)
	if len(tools) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		a.turnProcessChip(steps)
		a.turnProcessLiveLine(tools)
		for _, step := range tools {
			a.toolImage(step)
		}
	})
}

// turnProcessLiveLine names the call the turn is on in one quiet line under
// the chip. It is the running step itself, not a log: each new call replaces
// the one before it, and the line goes when the turn settles.
func (a *App) turnProcessLiveLine(tools []ChatItem) {
	last := tools[len(tools)-1]
	live := sel(a, func() bool {
		return !last.ToolDone && !last.ToolUnknown && a.liveToolID() == last.ID
	})
	ui.Show(live, func() {
		c := ui.Current()
		t := c.Theme()
		line := chatToolFoldLine(last)
		if line == "" {
			return
		}
		ui.Text(line).Style(
			s.Width(s.Fill),
			s.Padding(2, 0, 1, 0),
			s.FontSize(textSize(textInterface, 0)),
			s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
			s.SingleLine(true),
			s.MinWidth(0),
		)
	})
}

func (a *App) turnProcessChip(steps []ChatItem) {
	c := ui.Current()
	t := c.Theme()
	key := steps[0].ID
	tools := chatProcessTools(steps)
	_, failed, _ := chatToolGroupCounts(tools)
	lastTool := tools[len(tools)-1]
	live := sel(a, func() bool {
		return !lastTool.ToolDone && !lastTool.ToolUnknown && a.liveToolID() == lastTool.ID
	})
	tip := "点击查看执行过程"
	if duration := chatToolDuration(tools); duration != "" {
		tip += "\n用时 " + duration
	}

	chip := ui.ButtonBase().Key("process-chip:"+key).Style(
		s.AlignSelf(s.Start),
		s.Margin(0, 0, 0, -6),
		s.Padding(3, 6),
		s.Gap(6),
		s.Align(s.Center),
		s.Radius(6),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 140 * time.Millisecond, Ease: ui.EaseOut},
			Colors:    true,
			Match:     processCardMatch{key: key},
			Fly:       true,
		}),
	).Label(chatProcessChipLabel(len(tools), failed)).Tooltip(tip)

	chip.Children(func() {
		ui.Dynamic(func() {
			if live.Get() {
				processPulseDot(5, s.Palette.TextMuted)
				ui.Text(chatProcessChipRunning(len(tools))).Style(
					s.FontSize(textSize(textInterface, 0)),
					s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
					s.SingleLine(true),
					s.NoShrink(true),
					s.GroupHover(s.TextColor(s.Palette.TextMuted)),
				)
				return
			}
			ui.Text(fmt.Sprintf("已执行 %d 个步骤", len(tools))).Style(
				s.FontSize(textSize(textInterface, 0)),
				s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
				s.SingleLine(true),
				s.NoShrink(true),
				s.GroupHover(s.TextColor(s.Palette.TextMuted)),
			)
			if failed > 0 {
				ui.Text(fmt.Sprintf("· %d 项失败", failed)).Style(
					s.FontSize(textSize(textInterface, 0)),
					s.TextColor(s.Palette.Danger),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
		})
		ui.Icon(jui.IconDown).Style(
			s.FontSize(10),
			s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
			s.NoShrink(true),
			s.Rotate(-90),
			s.GroupHover(s.TextColor(s.Palette.TextMuted)),
		).Label("turn process disclosure")
	})
	chip.OnClick(func() {
		a.openProcessCard(a.activeChatID, key)
	})
}

func (a *App) chatProcessCardView() {
	card := &a.processCard
	open := a.bindBool(&card.open)
	size := ui.Current().Size()
	steps := selFunc(a, func() []processStep {
		if !card.open {
			return card.steps
		}
		return a.processCardSteps(card)
	}, processStepsEqual)

	ui.DialogBase(open, func(back, panel ui.Element) {
		c := ui.Current()
		t := c.Theme()
		back.Style(
			s.Background(jui.DialogScrim(t)),
			s.Padding(32),
			s.Enter(s.Opacity(0)),
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut},
				Opacity:   true,
			}),
		)
		panel.Style(
			s.Width(func() float32 { return max(280, min(processCardMaxWidth, size.Get().Width-96)) }),
			s.MaxHeight(func() float32 { return max(240, min(processCardMaxHeight, size.Get().Height-96)) }),
			s.Background(jui.RaisedSurface(t)),
			s.Radius(14),
			s.BorderWidth(1),
			s.BorderColor(t.Border),
			s.Shadow(s.BoxShadow{Y: 18, Blur: 50, Color: s.RGBA(0, 0, 0, shadowAlpha(t))}),
			s.Overflow(s.Clip),
			ui.Animate(&ui.Transition{
				Animation:    ui.Animation{Duration: 280 * time.Millisecond, Ease: ui.EaseOut},
				Match:        processCardMatch{key: card.key},
				Fly:          true,
				ScaleContent: true,
				ExitDuration: 130 * time.Millisecond,
			}),
			s.Exit(s.Opacity(0)),
		)
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.chatProcessCardHeader(steps)
			jui.Hairline(t.Border, false)
			ui.ScrollView().Label("turn process card scroll").Style(
				s.Width(s.Fill),
				s.MaxHeight(func() float32 { return max(120, min(processCardMaxHeight-56, size.Get().Height-140)) }),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(10, 14, 12, 14)).Children(func() {
					ui.For(steps, func(step processStep) string { return step.item.ID }, func(step processStep) {
						a.chatProcessCardStep(step)
					})
				})
			})
		})
	})
}

func shadowAlpha(t *ui.Theme) float32 {
	if t.Dark {
		return 0.5
	}
	return 0.16
}

func (a *App) chatProcessCardHeader(steps *ui.Memo[[]processStep]) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(10, 14),
		s.Gap(8),
		s.Align(s.Center),
	).Children(func() {
		ui.Text("执行过程").Style(
			s.FontSize(textSize(textInterface, 1)),
			s.FontWeight(s.Semibold),
			s.TextColor(s.Palette.Text),
			s.SingleLine(true),
			s.NoShrink(true),
		)
		ui.Dynamic(func() {
			tools := processStepTools(steps.Get())
			meta := fmt.Sprintf("%d 步", len(tools))
			if duration := chatToolDuration(tools); duration != "" {
				meta += " · " + duration
			}
			ui.Text(meta).Style(
				s.FontSize(textSize(textCode, -1)),
				s.Font("monospace"),
				s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
				s.SingleLine(true),
				s.NoShrink(true),
			)
			_, failed, _ := chatToolGroupCounts(tools)
			if failed > 0 {
				ui.Text(fmt.Sprintf("· %d 项失败", failed)).Style(
					s.FontSize(textSize(textInterface, -1)),
					s.TextColor(s.Palette.Danger),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
		})
		ui.Spacer()
		jui.IconButton(jui.IconClose, "close process card", "关闭 (Esc)", false, a.closeProcessCard)
	})
}

func (a *App) chatProcessCardStep(step processStep) {
	switch step.item.Kind {
	case ChatAssistant:
		a.chatProcessNarration(step)
	case ChatTool:
		a.chatProcessToolStep(step)
	}
}

func (a *App) chatProcessNarration(step processStep) {
	c := ui.Current()
	t := c.Theme()
	text := strings.TrimSpace(step.item.Text)
	if text == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		turnProcessTimeline(t, step.line, step.first, step.last, nil)
		ui.Text(text).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(0, 0, 10, 7),
			s.FontSize(textSize(textInterface, 1)),
			s.TextColor(s.Palette.TextMuted),
		).Selectable()
	})
}

func (a *App) chatProcessToolStep(step processStep) {
	c := ui.Current()
	t := c.Theme()
	item := step.item
	failed := item.ToolDone && !item.ToolOK
	open := a.foldSignal(item.ID, toolFoldLone)
	arg, middle := chatProcessToolArg(item)
	badge := chatProcessToolBadge(item)
	label := "process step " + badge
	if arg != "" {
		label += " " + arg
	}

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		turnProcessTimeline(t, step.line, step.first, step.last, func() {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				switch {
				case failed:
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Danger), s.NoShrink(true))
				case live.Get() && !item.ToolDone && !item.ToolUnknown:
					processPulseDot(6, s.Palette.TextMuted)
				case item.ToolUnknown:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(jui.InkTertiaryColor(t)), s.NoShrink(true))
				default:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(jui.InkTertiaryColor(t)), s.NoShrink(true))
				}
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 0, 10, 0), s.Gap(4)).Children(func() {
			btn := ui.ButtonBase().Key("process-step:"+item.ID).Style(
				s.Width(s.Fill),
				s.Gap(7),
				s.Align(s.Center),
				s.Padding(2, 7),
				s.Radius(6),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(label).Tooltip("点击查看 Input / Output")
			btn.Children(func() {
				ui.Text(badge).Style(
					s.Font("monospace"),
					s.FontSize(textSize(textCode, -1.5)),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.Background(s.Palette.SurfaceHover),
					s.Padding(1, 5),
					s.Radius(4),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				argColor := s.Palette.TextMuted
				if failed {
					argColor = s.Palette.Danger
				}
				argText := ui.Text(arg).Style(
					s.FontSize(textSize(textCode, -0.5)),
					s.Font("monospace"),
					s.TextColor(argColor),
					s.SingleLine(true),
					s.Grow(1),
					s.MinWidth(0),
				)
				if middle {
					argText.TruncateMiddle()
				}
			})
			btn.OnClick(func() {
				a.toolFoldChanged(item.ID, toolFoldLone, !open.Peek())
				a.publishUI()
			})

			if failed && !open.Get() {
				if summary := strings.TrimSpace(item.ToolSummary); summary != "" {
					ui.Text(summary).Style(
						s.Width(s.Fill),
						s.Padding(0, 0, 0, 7),
						s.FontSize(textSize(textCode, -1)),
						s.Font("monospace"),
						s.TextColor(s.Palette.TextMuted),
						s.MaxLines(2),
					).Selectable()
				}
			}

			ui.Show(open, func() {
				a.chatProcessStepDetail(item)
			})
		})
	})
}

func chatProcessToolBadge(item ChatItem) string {
	name := strings.TrimSpace(item.ToolName)
	if name == "" {
		return "tool"
	}
	return truncate(name, 24)
}

func chatProcessToolArg(item ChatItem) (string, bool) {
	if path, ok := chatToolInputString(item, "file_path", "notebook_path", "path"); ok && path != "" {
		return path, true
	}
	if strings.EqualFold(item.ToolName, "Bash") {
		return chatOutboxFirstLine(chatToolCommand(item)), false
	}
	if value, ok := chatToolInputString(item, "pattern", "query"); ok && value != "" {
		return chatOutboxFirstLine(value), false
	}
	if value, ok := chatToolInputString(item, "url"); ok && value != "" {
		return value, false
	}
	if value, ok := chatToolInputString(item, "description", "subject", "prompt"); ok && value != "" {
		return chatOutboxFirstLine(value), false
	}
	if detail := chatOutboxFirstLine(item.ToolDetail); detail != "" && !strings.HasPrefix(detail, "{") {
		return detail, false
	}
	return chatToolTarget(item), false
}

func (a *App) chatProcessStepDetail(item ChatItem) {
	c := ui.Current()
	t := c.Theme()
	input := chatToolRawInput(item)
	output := strings.TrimSpace(item.ToolSummary)
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(7),
		s.Padding(9, 10),
		s.Radius(8),
		s.Background(t.Surface),
	).Children(func() {
		ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text("输入").Style(
				s.FontSize(textSize(textInterface, -1)),
				s.FontWeight(s.Semibold),
				s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
				s.SingleLine(true),
			)
			ui.Spacer()
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				if state := chatToolStateLabel(item, live.Get()); state != "" {
					ui.Text(state).Style(
						s.FontSize(textSize(textInterface, -1)),
						s.TextColor(chatToolStateColor(t, item)),
						s.SingleLine(true),
					)
				}
			})
		})
		if input != "" {
			ui.Text(input).Style(
				s.FontSize(textSize(textCode, -0.5)),
				s.Font("monospace"),
				s.TextColor(s.Palette.TextMuted),
				s.MaxLines(12),
			).Selectable()
		} else if command := strings.TrimSpace(chatToolCommand(item)); command != "" && strings.EqualFold(item.ToolName, "Bash") {
			ui.Text(command).Style(
				s.FontSize(textSize(textCode, -0.5)),
				s.Font("monospace"),
				s.TextColor(s.Palette.TextMuted),
				s.MaxLines(8),
			).Selectable()
		}
		if output != "" {
			ui.Text("输出").Style(
				s.FontSize(textSize(textInterface, -1)),
				s.FontWeight(s.Semibold),
				s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
				s.SingleLine(true),
			)
			ui.Text(output).Style(
				s.FontSize(textSize(textCode, -0.5)),
				s.Font("monospace"),
				s.TextColor(s.Palette.TextMuted),
				s.MaxLines(10),
			).Selectable()
		}
	})
}
