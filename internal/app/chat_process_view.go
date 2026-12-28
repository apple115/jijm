package app

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

const (
	processRailWidth    float32 = 20
	processDotCenterY   float32 = 12
	processPreviewLimit         = 3
	processRecentLimit          = 5
)

func chatProcessTools(steps []ChatItem) []ChatItem {
	tools := make([]ChatItem, 0, len(steps))
	for _, step := range steps {
		if step.Kind == ChatTool {
			tools = append(tools, step)
		}
	}
	return tools
}

func chatProcessChipRunning(toolCount int) string {
	// The chip's dot already carries the state (pulsing is running, grey is
	// done); the word only repeats it, so the chip just counts the steps.
	return fmt.Sprintf(i18n.T("%d steps", "%d 步"), toolCount)
}

func chatProcessChipInterrupted(unfinished int) string {
	if unfinished == 1 {
		return i18n.T("Interrupted · 1 step unfinished", "执行已中断 · 1 步未完成")
	}
	return fmt.Sprintf(i18n.T("Interrupted · %d steps unfinished", "执行已中断 · %d 步未完成"), unfinished)
}

func chatProcessChipLabel(toolCount, failed int) string {
	label := fmt.Sprintf(i18n.T("turn process %d steps", "turn process 执行过程 %d 步"), toolCount)
	if failed > 0 {
		label += fmt.Sprintf(i18n.T(" · %d failed", " · %d 项失败"), failed)
	}
	return label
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

type processChipStatus struct {
	count      int
	failed     int
	unfinished int
	kind       uint8
	duration   string
}

const (
	processStatusRunning uint8 = iota + 1
	processStatusInterrupted
	processStatusDone
)

func processChipStatusFor(tools []ChatItem, liveID string) processChipStatus {
	st := processChipStatus{count: len(tools)}
	running, failed, _ := chatToolGroupCounts(tools)
	st.failed, st.unfinished = failed, running
	if len(tools) == 0 {
		return st
	}
	last := tools[len(tools)-1]
	if !last.ToolUnknown && liveID == last.ID {
		st.kind = processStatusRunning
		return st
	}
	if running > 0 {
		st.kind = processStatusInterrupted
		return st
	}
	st.kind = processStatusDone
	st.duration = chatToolDuration(tools)
	return st
}

func processPresenceTransition(c *ui.Context, enter, exit time.Duration) *ui.Transition {
	if c.Preferences().ReduceMotion {
		return &ui.Transition{
			Animation: ui.Animation{Duration: 90 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}
	}
	return &ui.Transition{
		Animation:    ui.Animation{Duration: jui.SpeedScale(enter), Ease: jui.FastOut()},
		ExitDuration: jui.SpeedScale(exit),
		Opacity:      true,
	}
}

func processNodeTransition(c *ui.Context, enter, exit time.Duration) *ui.Transition {
	if c.Preferences().ReduceMotion {
		return &ui.Transition{
			Animation: ui.Animation{Duration: 90 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}
	}
	return &ui.Transition{
		Animation:    ui.Animation{Duration: jui.SpeedScale(enter), Ease: jui.FastOut()},
		ExitDuration: jui.SpeedScale(exit),
		ExitEase:     jui.EaseInLeave(),
		Opacity:      true,
		Pose:         true,
	}
}

func processPoseTransition(d time.Duration) *ui.Transition {
	return &ui.Transition{
		Animation: ui.Animation{Duration: jui.SpeedScale(d), Ease: jui.FastOut()},
		Pose:      true,
	}
}

func sameProcessRow(a, b chatRow) bool {
	return reflect.DeepEqual(a, b)
}

func (a *App) processRowByKey(key string) chatRow {
	rows := a.chatRows.Get()
	for i := range rows {
		if len(rows[i].process) > 0 && rows[i].key() == key {
			return rows[i]
		}
	}
	return chatRow{}
}

func (a *App) turnProcessWindowLive(key string) {
	a.turnProcessWindowView(key, func() chatRow { return a.processRowByKey(key) })
}

func (a *App) turnProcessWindow(row chatRow) {
	a.turnProcessWindowView(row.key(), func() chatRow { return row })
}

func (a *App) turnProcessWindowView(key string, lookup func() chatRow) {
	c := ui.Current()
	t := c.Theme()
	proc := ui.NewMemoFunc(lookup, sameProcessRow)
	tools := ui.NewMemoFunc(func() []ChatItem {
		return chatProcessTools(proc.Get().process)
	}, sameChatItems)
	status := sel(a, func() processChipStatus {
		return processChipStatusFor(tools.Get(), a.liveToolID())
	})
	failedPositive := sel(a, func() bool { return status.Get().failed > 0 })
	foldKey := "proc:" + key
	moreKey, failedKey := "proc-more:"+key, "proc-failed:"+key
	open := a.foldSignal(foldKey, toolFoldGroup)
	failures := sel(a, func() bool { return status.Get().failed > 0 && a.toolGroups[failedKey] })
	more := sel(a, func() bool { return a.toolGroups[moreKey] })
	previewVisible := sel(a, func() bool { return !open.Get() && status.Get().kind == processStatusRunning })
	toggle := func(onlyFailed bool) {
		show := !open.Peek() || onlyFailed != failures.Peek()
		a.toolGroups[failedKey] = show && onlyFailed
		a.toolGroups[moreKey] = false
		a.toolFoldChanged(foldKey, toolFoldGroup, show)
		a.publishUI()
	}
	toolImages := ui.NewMemoFunc(func() []ChatItem {
		ts := tools.Get()
		var out []ChatItem
		for _, tool := range ts {
			if firstToolImagePath(tool) != "" {
				out = append(out, tool)
			}
		}
		return out
	}, sameChatItems)
	previewLines := ui.NewMemoFunc(func() []processPreviewLineItem {
		return chatProcessPreviewLines(tools.Get())
	}, func(x, y []processPreviewLineItem) bool { return reflect.DeepEqual(x, y) })
	stepItems := ui.NewMemoFunc(func() []processStepItem {
		return chatProcessStepItems(proc.Get().process, tools.Get(), more.Get(), failures.Get())
	}, func(x, y []processStepItem) bool { return reflect.DeepEqual(x, y) })
	previewKeys := ui.NewMemoFunc(func() []string {
		lines := previewLines.Get()
		keys := make([]string, len(lines))
		for i, line := range lines {
			keys[i] = line.Key
		}
		return keys
	}, func(x, y []string) bool { return reflect.DeepEqual(x, y) })
	stepKeys := ui.NewMemoFunc(func() []string {
		items := stepItems.Get()
		keys := make([]string, len(items))
		for i, item := range items {
			keys[i] = item.Key
		}
		return keys
	}, func(x, y []string) bool { return reflect.DeepEqual(x, y) })
	earlierVisible := sel(a, func() bool {
		return !failures.Get() && len(tools.Get()) > processRecentLimit
	})
	durationVisible := sel(a, func() bool {
		st := status.Get()
		return st.kind == processStatusDone && st.duration != ""
	})

	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.SpaceTight)).Children(func() {
			chip := ui.ButtonBase().Key("process-chip:"+key).Style(
				s.Margin(0, 0, 0, -6), s.Padding(jui.Space4, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
				s.Radius(jui.RadiusSM), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(func() string {
				st := status.Get()
				return chatProcessChipLabel(st.count, st.failed)
			}).Tooltip(func() string {
				if open.Get() && !failures.Get() {
					return i18n.T("Collapse process", "收起执行过程")
				}
				return i18n.T("View process", "查看执行过程")
			})
			chip.Children(func() {
				ui.Dynamic(func() {
					switch status.Get().kind {
					case processStatusRunning:
						processPulseDot(5, s.Palette.TextMuted)
					case processStatusInterrupted:
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(s.Palette.Danger), s.NoShrink(true))
					case processStatusDone:
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(jui.InkTertiaryColor(t)), s.NoShrink(true))
					}
				})
				ui.Text(func() string {
					st := status.Get()
					switch st.kind {
					case processStatusRunning:
						return chatProcessChipRunning(st.count)
					case processStatusInterrupted:
						return chatProcessChipInterrupted(st.unfinished)
					default:
						return fmt.Sprintf(i18n.T("%d steps", "%d 步"), st.count)
					}
				}).Style(s.FontSize(textSize(textInterface, 0)), s.FontFeatures("tnum"), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				ui.Show(durationVisible, func() {
					ui.Text(func() string {
						if st := status.Get(); st.duration != "" {
							return "· " + st.duration
						}
						return ""
					}).Style(s.FontSize(textSize(textInterface, 0)), s.FontFeatures("tnum"), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
				})
				ui.Icon(jui.IconDown).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
					s.Rotate(func() float32 { return chatDisclosureAngle(open.Get() && !failures.Get()) }),
					ui.Animate(processPoseTransition(190*time.Millisecond))).Label("turn process disclosure")
			})
			chip.OnClick(func() { toggle(false) })
			ui.Show(failedPositive, func() {
				btn := ui.ButtonBase().Label(i18n.T("View failed steps", "查看失败步骤")).Style(s.Padding(jui.Space4, jui.Space4), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover)))
				btn.Children(func() {
					ui.Text(func() string {
						return fmt.Sprintf(i18n.T("· %d failed", "· %d 项失败"), status.Get().failed)
					}).Style(s.FontSize(textSize(textInterface, 0)), s.FontFeatures("tnum"), s.TextColor(s.Palette.Danger), s.SingleLine(true))
				})
				btn.OnClick(func() { toggle(true) })
			})
		})

		ui.Show(previewVisible, func() {
			ui.Column().Label("turn process preview").Style(
				s.Width(s.Fill),
				s.Overflow(s.Clip),
				s.Enter(s.Collapse(true), s.Opacity(0)),
				s.Exit(s.Collapse(true), s.Opacity(0)),
				ui.Animate(processPresenceTransition(ui.Current(), 190*time.Millisecond, 165*time.Millisecond)),
			).Children(func() {
				ui.For(previewKeys, func(key string) string { return key }, func(key string) {
					last := processPreviewLineItem{Key: key}
					line := ui.NewMemoFunc(func() processPreviewLineItem {
						for _, it := range previewLines.Get() {
							if it.Key == key {
								last = it
								return it
							}
						}
						return last
					}, func(x, y processPreviewLineItem) bool { return x == y })
					rowC := ui.Current()
					rowTheme := rowC.Theme()
					ui.Row().Style(
						s.Width(s.Fill), s.Padding(jui.SpaceTight, 0), s.Gap(jui.Space4), s.Align(s.Center), s.Overflow(s.Clip),
						s.Enter(s.Collapse(true), s.Opacity(0)),
						s.Exit(s.Collapse(true), s.Opacity(0)),
						ui.Animate(processPresenceTransition(rowC, 170*time.Millisecond, 170*time.Millisecond)),
					).Label(func() string { return line.Get().Text }).Children(func() {
						if glyph, brandColor, size, ok := chatToolGlyph(line.Get().Tool); ok {
							kind := line.Get().Tool
							ui.Icon(glyph).Style(s.FontSize(size), s.NoShrink(true), s.TextColor(func() s.Color {
								switch line.Get().Tone {
								case processToneFailed:
									return rowTheme.Danger
								case processToneTertiary:
									return jui.InkTertiaryColor(rowTheme)
								case processToneMuted:
									return rowTheme.TextMuted
								}
								switch kind {
								case chatRowToolIconPython, chatRowToolIconGo, chatRowToolIconRust, chatRowToolIconSwift:
									return brandColor
								}
								return rowTheme.Text
							}))
						}
						ui.Text(func() string { return line.Get().Display }).Style(
							s.Width(s.Fill), s.FontSize(textSize(textInterface, 0)),
							s.TextColor(func() s.Color {
								switch line.Get().Tone {
								case processToneFailed:
									return rowTheme.Danger
								case processToneTertiary:
									return jui.InkTertiaryColor(rowTheme)
								case processToneMuted:
									return rowTheme.TextMuted
								default:
									return rowTheme.Text
								}
							}),
							s.MaxLines(1), s.SingleLine(true), s.MinWidth(0),
						)
					})
				})
			})
		})

		ui.Show(open, func() {
			ui.Column().Label("turn process steps").Style(
				s.Width(s.Fill),
				s.Overflow(s.Clip),
				s.Enter(s.Collapse(true), s.Opacity(0)),
				s.Exit(s.Collapse(true), s.Opacity(0)),
				ui.Animate(processPresenceTransition(ui.Current(), 220*time.Millisecond, 165*time.Millisecond)),
			).Children(func() {
				ui.Show(earlierVisible, func() {
					a.chatProcessEarlierNode(key, moreKey, more, tools)
				})
				ui.For(stepKeys, func(key string) string { return key }, func(key string) {
					last := processStepItem{Key: key}
					item := ui.NewMemoFunc(func() processStepItem {
						for _, it := range stepItems.Get() {
							if it.Key == key {
								last = it
								return it
							}
						}
						return last
					}, func(x, y processStepItem) bool { return reflect.DeepEqual(x, y) })
					rowC := ui.Current()
					ui.Row().Style(
						s.Width(s.Fill), s.Overflow(s.Clip),
						s.Enter(s.Collapse(true), s.Opacity(0)),
						s.Exit(s.Collapse(true), s.Opacity(0)),
						ui.Animate(processPresenceTransition(rowC, 180*time.Millisecond, 180*time.Millisecond)),
					).Children(func() {
						ui.Dynamic(func() {
							it := item.Get()
							if it.Tool {
								a.chatProcessToolStep(it.Item, it.First, it.Last)
							} else {
								chatProcessNarration(it.Item.Text, it.Line)
							}
						})
					})
				})
			})
		})

		ui.For(toolImages, func(item ChatItem) string { return item.ID }, func(item ChatItem) {
			a.toolImage(item)
		})
	})
}

func (a *App) chatProcessEarlierNode(key, moreKey string, more *ui.Memo[bool], tools *ui.Memo[[]ChatItem]) {
	c := ui.Current()
	t := c.Theme()
	label := func() string {
		n := max(0, len(tools.Get())-processRecentLimit)
		if more.Get() {
			return fmt.Sprintf(i18n.T("Collapse %d earlier steps", "收起更早的 %d 步"), n)
		}
		return fmt.Sprintf(i18n.T("View %d earlier steps", "查看更早的 %d 步"), n)
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Justify(s.Start), s.Overflow(s.Clip),
		s.Enter(s.Collapse(true), s.Opacity(0), s.Y(-3)),
		s.Exit(s.Collapse(true), s.Opacity(0), s.Y(-3)),
		ui.Animate(processNodeTransition(c, 180*time.Millisecond, 150*time.Millisecond)),
	).Children(func() {
		btn := ui.ButtonBase().Key("process-earlier:"+key).Label(label).Tooltip(label).Style(
			s.AlignSelf(s.Start), s.Height(26), s.Padding(0, jui.Space8, 0, 0), s.Gap(jui.Space8),
			s.Align(s.Center), s.Radius(jui.RadiusSM), s.Cursor(s.CursorPointer),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		)
		btn.Children(func() {
			rail := ui.Box().Style(s.Width(processRailWidth), s.Height(26), s.NoShrink(true))
			rail.Draw(func(p *ui.Painter, r ui.Rect) {
				x := r.X + r.W/2
				top := r.Y + processDotCenterY
				bottom := r.Y + r.H
				if bottom <= top {
					return
				}
				var path ui.Path
				path.MoveTo(x, top)
				path.LineTo(x, bottom)
				p.StrokePath(&path, 1, t.Border)
			})
			rail.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(processDotCenterY-8, 0, 0, 0)).Children(func() {
					ui.Box().Style(
						s.Width(16), s.Height(16), s.Radius(jui.RadiusSM), s.NoShrink(true),
						s.Background(t.Surface), s.BorderWidth(1), s.BorderColor(t.Border),
						s.Align(s.Center), s.Justify(s.Center),
					).Children(func() {
						ui.Icon(jui.IconUp).Style(
							s.FontSize(8), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
							s.Rotate(func() float32 {
								if more.Get() {
									return 180
								}
								return 0
							}),
							ui.Animate(processPoseTransition(180*time.Millisecond)),
						)
					})
				})
			})
			ui.Text(func() string {
				return fmt.Sprintf("%d", max(0, len(tools.Get())-processRecentLimit))
			}).Style(
				s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.FontWeight(s.Medium),
				s.TextColor(s.Palette.TextMuted), s.Background(s.Palette.SurfaceHover),
				s.Padding(jui.SpaceTight, jui.Space4), s.Radius(jui.RadiusXS), s.SingleLine(true), s.NoShrink(true),
			)
		})
		btn.OnClick(func() {
			a.toolGroups[moreKey] = !more.Peek()
			a.publishUI()
		})
	})
}

type processStepItem struct {
	Key         string
	Item        ChatItem
	Tool        bool
	First, Last bool
	Line        bool
}

func processStepItemKey(item ChatItem) string {
	if item.ID != "" {
		return item.ID
	}
	return fmt.Sprintf("%v:%s:%d", item.Kind, item.Text, item.Time.UnixNano())
}

func chatProcessStepItems(proc, tools []ChatItem, more, hideFailures bool) []processStepItem {
	var steps []ChatItem
	nodeVisible := !hideFailures && len(tools) > processRecentLimit
	if hideFailures {
		for _, tool := range tools {
			if tool.ToolDone && !tool.ToolOK {
				steps = append(steps, tool)
			}
		}
	} else {
		steps = proc
		if n := len(tools) - processRecentLimit; n > 0 && !more {
			for n > 0 && len(steps) > 0 {
				if steps[0].Kind == ChatTool {
					n--
				}
				steps = steps[1:]
			}
		}
	}
	items := make([]processStepItem, 0, len(steps))
	seenTool := false
	for i, item := range steps {
		key := processStepItemKey(item)
		if item.Kind == ChatTool {
			items = append(items, processStepItem{
				Key: key, Item: item, Tool: true,
				First: !seenTool && !nodeVisible,
				Last:  i == len(steps)-1,
			})
			seenTool = true
			continue
		}
		items = append(items, processStepItem{
			Key: key, Item: item, Line: seenTool || nodeVisible,
		})
	}
	return items
}

func processPreviewLine(item ChatItem) string {
	name := chatToolVerbName(item)
	if arg := chatToolTarget(item); arg != "" && !strings.EqualFold(arg, name) {
		return name + " " + arg
	}
	return name
}

type processPreviewLineItem struct {
	Key string
	// Text is the full "verb argument" line, kept as the row label;
	// Display is what the row actually shows: the argument on its own,
	// with the tool glyph (Tool) carrying the verb.
	Text    string
	Display string
	Tool    chatRowToolIconKind
	Tone    uint8
}

func processPreviewDisplay(item ChatItem) string {
	name := chatToolVerbName(item)
	if arg := chatToolTarget(item); arg != "" && !strings.EqualFold(arg, name) {
		return arg
	}
	return name
}

const (
	processToneTertiary uint8 = iota + 1
	processToneMuted
	processToneFailed
)

func chatProcessPreviewLines(tools []ChatItem) []processPreviewLineItem {
	if len(tools) == 0 {
		return nil
	}
	lines := make([]processPreviewLineItem, 0, processPreviewLimit)
	for i := max(0, len(tools)-processPreviewLimit); i < len(tools); i++ {
		item := tools[i]
		start := i
		line := processPreviewLine(item)
		switch item.ToolName {
		case "Read", "Grep", "Glob":
			for item.ToolDone && item.ToolOK && i+1 < len(tools)-1 {
				next := tools[i+1]
				if !next.ToolDone || !next.ToolOK || next.ToolName != item.ToolName {
					break
				}
				i++
			}
			if i > start {
				line = fmt.Sprintf("%s × %d", chatToolVerbName(item), i-start+1)
			}
		}
		tone := uint8(0)
		switch {
		case item.ToolDone && !item.ToolOK:
			tone = processToneFailed
		case i < len(tools)-2:
			tone = processToneTertiary
		case i < len(tools)-1:
			tone = processToneMuted
		}
		key := item.ID
		if key == "" {
			key = fmt.Sprintf("preview:%d", start)
		}
		display := processPreviewDisplay(item)
		if i > start {
			display = fmt.Sprintf("×%d", i-start+1)
		}
		lines = append(lines, processPreviewLineItem{Key: key, Text: line, Display: display, Tool: chatToolIconKind(item), Tone: tone})
	}
	return lines
}

func chatProcessNarration(text string, line bool) {
	c := ui.Current()
	t := c.Theme()
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		turnProcessTimeline(t, line, false, false, nil)
		ui.Text(text).Style(
			s.Grow(1),
			s.MinWidth(0),
			s.Padding(2, 0, jui.Space8, 6),
			s.FontSize(textSize(textInterface, 0.5)),
			s.LineHeight(1.5),
			s.TextColor(s.Palette.TextMuted),
		).Selectable()
	})
}

func (a *App) chatProcessToolStep(item ChatItem, first, last bool) {
	c := ui.Current()
	t := c.Theme()
	failed := item.ToolDone && !item.ToolOK
	open := a.foldSignal(item.ID, toolFoldLone)
	arg, middle := chatProcessToolArg(item)
	badge := chatProcessToolBadge(item)
	label := "process step " + badge
	if arg != "" {
		label += " " + arg
	}

	ui.Row().Style(s.Width(s.Fill), s.Align(s.Start)).Children(func() {
		turnProcessTimeline(t, true, first, last, func() {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				switch {
				case failed:
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(jui.RadiusXS), s.Background(s.Palette.Danger), s.NoShrink(true))
				case live.Get() && !item.ToolDone && !item.ToolUnknown:
					processPulseDot(6, s.Palette.TextMuted)
				case !item.ToolDone && !item.ToolUnknown:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(s.Palette.Danger), s.NoShrink(true))
				case item.ToolUnknown:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(jui.InkTertiaryColor(t)), s.NoShrink(true))
				default:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(jui.InkTertiaryColor(t)), s.NoShrink(true))
				}
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Padding(0, 0, 6, 0), s.Gap(jui.Space4)).Children(func() {
			btn := ui.ButtonBase().Key("process-step:"+item.ID).Style(
				s.Width(s.Fill),
				s.Gap(jui.Space8),
				s.Align(s.Center),
				s.Padding(jui.SpaceTight, jui.Space8),
				s.Radius(jui.RadiusSM),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(label).Tooltip(i18n.T("Click to view Input / Output", "点击查看 Input / Output"))
			btn.Children(func() {
				ui.Text(badge).Style(
					s.Font("monospace"),
					s.FontSize(textSize(textCode, -1)),
					s.FontWeight(s.Medium),
					s.TextColor(s.Palette.TextMuted),
					s.Background(s.Palette.SurfaceHover),
					s.Padding(jui.SpaceTight, jui.Space4),
					s.Radius(jui.RadiusXS),
					s.SingleLine(true),
					s.NoShrink(true),
				)
				argColor := s.Palette.TextMuted
				if failed {
					argColor = s.Palette.Danger
				}
				argText := ui.Text(arg).Style(
					s.FontSize(textSize(textCode, 0)),
					s.LineHeight(1.5),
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
						s.Padding(0, 0, 0, jui.Space8),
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
	return truncate(chatToolVerbName(item), 24)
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
	input := chatToolExpandedInput(item)
	output := strings.TrimSpace(item.ToolSummary)
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(jui.Space8),
		s.Padding(jui.Space8, jui.Space12),
		s.Radius(jui.RadiusSM),
		s.Background(t.Surface),
	).Children(func() {
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Text(i18n.T("Input", "输入")).Style(
				s.FontSize(textSize(textInterface, -1)),
				s.FontWeight(s.Semibold),
				s.LetterSpacing(0.4),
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
				s.FontSize(textSize(textCode, 0)),
				s.Font("monospace"),
				s.TextColor(s.Palette.Text),
				s.MaxLines(30),
			).Selectable()
		} else {
			ui.Text(i18n.T("(no parameters recorded)", "（未记录到参数）")).Style(
				s.FontSize(textSize(textCode, -1)),
				s.Font("monospace"),
				s.TextColor(s.Palette.TextMuted),
				s.SingleLine(true),
			)
		}
		ui.Text(i18n.T("Output", "输出")).Style(
			s.FontSize(textSize(textInterface, -1)),
			s.FontWeight(s.Semibold),
			s.LetterSpacing(0.4),
			s.Padding(jui.Space4, 0, 0, 0),
			s.TextColor(func() s.Color { return jui.InkTertiaryColor(t) }),
			s.SingleLine(true),
		)
		if output != "" {
			ui.Text(output).Style(
				s.FontSize(textSize(textCode, 0)),
				s.Font("monospace"),
				s.TextColor(s.Palette.Text),
				s.MaxLines(30),
			).Selectable()
		} else {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				label := i18n.T("(no output recorded)", "（未记录到输出）")
				if live.Get() && !item.ToolDone {
					label = i18n.T("Waiting for result…", "等待结果…")
				} else if item.ToolDone {
					label = i18n.T("(no output)", "（无输出）")
				}
				ui.Text(label).Style(
					s.FontSize(textSize(textCode, -1)),
					s.Font("monospace"),
					s.TextColor(s.Palette.TextMuted),
					s.SingleLine(true),
				)
			})
		}
	})
}
