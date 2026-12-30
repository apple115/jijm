package app

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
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
		return i18n.T("Interrupted · 1 left", "中断 · 剩 1 步")
	}
	return fmt.Sprintf(i18n.T("Interrupted · %d left", "中断 · 剩 %d 步"), unfinished)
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

func processTransition(c *ui.Context, enter, exit time.Duration, pose bool) *ui.Transition {
	if ui.Untrack(func() bool { return c.Preferences().ReduceMotion }) {
		return &ui.Transition{
			Animation: ui.Animation{Duration: 90 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}
	}
	tr := &ui.Transition{
		Animation:    ui.Animation{Duration: jui.SpeedScale(enter), Ease: jui.FastOut()},
		ExitDuration: jui.SpeedScale(exit),
		Opacity:      true,
	}
	if pose {
		tr.ExitEase = jui.EaseInLeave()
		tr.Pose = true
	}
	return tr
}

func processPresenceTransition(c *ui.Context, enter, exit time.Duration) *ui.Transition {
	return processTransition(c, enter, exit, false)
}

func processNodeTransition(c *ui.Context, enter, exit time.Duration) *ui.Transition {
	return processTransition(c, enter, exit, true)
}

func processExpandTransition(c *ui.Context) *ui.Transition {
	if ui.Untrack(func() bool { return c.Preferences().ReduceMotion }) {
		return &ui.Transition{
			Animation: ui.Animation{Duration: 90 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}
	}
	return &ui.Transition{
		Animation:    ui.Animation{Spring: jui.PanelSpring(jui.Motion().PanelDamping)},
		ExitDuration: jui.SpeedScale(165 * time.Millisecond),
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
					return i18n.T("Collapse", "收起")
				}
				return i18n.T("Expand", "展开")
			})
			chip.Children(func() {
				ui.Dynamic(func() {
					switch status.Get().kind {
					case processStatusRunning:
						processPulseDot(5, s.Palette.TextMuted)
					case processStatusInterrupted:
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(s.Palette.Danger), s.NoShrink(true))
					case processStatusDone:
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true))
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
					}).Style(s.FontSize(textSize(textInterface, 0)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.SingleLine(true))
				})
				ui.Icon(jui.IconDown).Style(s.FontSize(10), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true),
					s.Rotate(func() float32 { return chatDisclosureAngle(open.Get() && !failures.Get()) }),
					ui.Animate(processPoseTransition(190*time.Millisecond))).Label("turn process disclosure")
			})
			chip.OnClick(func() { toggle(false) })
			ui.Show(failedPositive, func() {
				btn := ui.ButtonBase().Label("View failed steps").Style(s.Padding(jui.Space4, jui.Space4), s.Radius(jui.RadiusXS), s.Hover(s.Background(s.Palette.SurfaceHover)))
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
					ui.Row().Style(
						s.Width(s.Fill), s.Padding(jui.SpaceTight, 0), s.Gap(jui.Space4), s.Align(s.Center), s.Overflow(s.Clip),
						s.Enter(s.Collapse(true), s.Opacity(0)),
						s.Exit(s.Collapse(true), s.Opacity(0)),
						ui.Animate(processPresenceTransition(rowC, 170*time.Millisecond, 170*time.Millisecond)),
					).Label(func() string { return line.Get().Text }).Children(func() {
						ui.DynamicOn(func() chatRowToolIconKind { return line.Get().Tool }, func(kind chatRowToolIconKind) {
							if glyph, brandColor, size, ok := chatToolGlyph(kind); ok {
								ui.Icon(glyph).Style(s.FontSize(size), s.NoShrink(true), s.TextColor(func() s.Color {
									rt := ui.Current().Theme()
									switch line.Get().Tone {
									case processToneFailed:
										return rt.Danger
									case processToneTertiary:
										return jui.InkTertiaryColor(rt)
									case processToneMuted:
										return rt.TextMuted
									}
									switch kind {
									case chatRowToolIconPython, chatRowToolIconGo, chatRowToolIconRust, chatRowToolIconSwift:
										return brandColor
									}
									return rt.Text
								}))
							}
						})
						ui.Text(func() string { return line.Get().Display }).Style(
							s.Width(s.Fill), s.FontSize(textSize(textInterface, 0)),
							s.TextColor(func() s.Color {
								rt := ui.Current().Theme()
								switch line.Get().Tone {
								case processToneFailed:
									return rt.Danger
								case processToneTertiary:
									return jui.InkTertiaryColor(rt)
								case processToneMuted:
									return rt.TextMuted
								default:
									return rt.Text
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

		// Tool screenshots are process frames, not images to inspect one by
		// one: a single horizontal filmstrip row (scrollable) replaces the
		// old one-full-image-per-step stack.
		ui.Dynamic(func() {
			items := toolImages.Get()
			if len(items) == 0 {
				return
			}
			if len(items) == 1 {
				a.toolImage(items[0])
				return
			}
			ui.ScrollView().Label("tool images filmstrip").Style(
				s.Width(s.Fill), s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
				s.Gap(jui.Space4), s.Padding(0, 0, jui.Space4, 0),
			).Children(func() {
				for _, item := range items {
					a.toolImage(item)
				}
			})
		})
	})
}

func (a *App) chatProcessEarlierNode(key, moreKey string, more *ui.Memo[bool], tools *ui.Memo[[]ChatItem]) {
	c := ui.Current()
	label := func() string {
		n := max(0, len(tools.Get())-processRecentLimit)
		if more.Get() {
			return fmt.Sprintf("Collapse %d earlier steps", n)
		}
		return fmt.Sprintf("View %d earlier steps", n)
	}
	tip := func() string {
		n := max(0, len(tools.Get())-processRecentLimit)
		if more.Get() {
			return fmt.Sprintf(i18n.T("Hide %d earlier", "收起 %d 步"), n)
		}
		return fmt.Sprintf(i18n.T("%d earlier", "前 %d 步"), n)
	}
	ui.Row().Style(
		s.Width(s.Fill), s.Justify(s.Start), s.Overflow(s.Clip),
		s.Enter(s.Collapse(true), s.Opacity(0), s.Y(-3)),
		s.Exit(s.Collapse(true), s.Opacity(0), s.Y(-3)),
		ui.Animate(processNodeTransition(c, 180*time.Millisecond, 150*time.Millisecond)),
	).Children(func() {
		btn := ui.ButtonBase().Key("process-earlier:"+key).Label(label).Tooltip(tip).Style(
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
				p.StrokePath(&path, 1, ui.Current().Theme().Border)
			})
			rail.Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(processDotCenterY-8, 0, 0, 0)).Children(func() {
					ui.Box().Style(
						s.Width(16), s.Height(16), s.Radius(jui.RadiusSM), s.NoShrink(true),
						s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
						s.Align(s.Center), s.Justify(s.Center),
					).Children(func() {
						ui.Icon(jui.IconUp).Style(
							s.FontSize(8), s.TextColor(func() s.Color { return jui.InkTertiaryColor(ui.Current().Theme()) }), s.NoShrink(true),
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
				s.Gap(6),
				s.Align(s.Center),
				s.Padding(jui.SpaceTight, jui.Space8),
				s.Radius(jui.RadiusSM),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(label).Tooltip(chatToolVerbName(item))
			btn.Children(func() {
				if glyph, glyphColor, glyphSize, ok := chatToolGlyph(chatToolIconKind(item)); ok {
					ui.Icon(glyph).Style(
						s.FontSize(glyphSize+2),
						s.TextColor(glyphColor),
						s.NoShrink(true),
					).Label(badge).Tooltip(badge)
				} else {
					ui.Text(badge).Style(
						s.Font("monospace"),
						s.FontSize(textSize(textCode, -1)),
						s.FontWeight(s.Medium),
						s.TextColor(s.Palette.TextMuted),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				}
				argColor := s.Palette.TextMuted
				if failed {
					argColor = s.Palette.Danger
				}
				ui.Dynamic(func() {
					if open.Get() {
						ui.Text(chatProcessToolFullArg(item, arg)).Style(
							s.FontSize(textSize(textCode, 0)),
							s.LineHeight(1.5),
							s.Font("monospace"),
							s.TextColor(argColor),
							s.Grow(1),
							s.MinWidth(0),
						)
					} else {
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
					}
				})
				add, del, lines := chatProcessToolCounts(item)
				metaSize := textSize(textCode, -1.5)
				if add+del > 0 {
					ui.Spans([]ui.Span{
						{Text: fmt.Sprintf("+%d ", add), Style: s.Of(s.Font("monospace"), s.FontSize(metaSize), s.TextColor(s.Palette.Success), s.SingleLine(true), s.NoShrink(true))},
						{Text: fmt.Sprintf("−%d", del), Style: s.Of(s.Font("monospace"), s.FontSize(metaSize), s.TextColor(s.Palette.Danger), s.SingleLine(true), s.NoShrink(true))},
					}).Style(s.NoShrink(true))
				} else if lines > 0 {
					ui.Text(fmt.Sprintf("%d lines", lines)).Style(
						s.Font("monospace"), s.FontSize(metaSize), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
				}
				if duration := chatToolDuration([]ChatItem{item}); duration != "" {
					ui.Text(duration).Style(
						s.Font("monospace"), s.FontSize(metaSize), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
				}
				ui.Icon(jui.IconChevronDown).Style(
					s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
					s.Rotate(func() float32 { return chatDisclosureAngle(open.Get()) }),
					ui.Animate(processPoseTransition(180*time.Millisecond)))
			})
			btn.OnClick(func() {
				a.toolFoldChanged(item.ID, toolFoldLone, !open.Peek())
				a.publishUI()
			})

			ui.Show(func() bool { return failed && !open.Get() }, func() {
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
			})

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

func chatProcessToolFullArg(item ChatItem, arg string) string {
	if core.IsShellTool(item.ToolName) {
		if command := strings.TrimSpace(chatToolCommand(item)); command != "" {
			return command
		}
	}
	if value, ok := chatToolInputString(item, "pattern", "query", "url", "description", "subject", "prompt"); ok && value != "" {
		return value
	}
	return arg
}

type processDiffLine struct {
	text string
	kind int8 // 0 context, 1 deleted, 2 added, 3 separator between edits
}

func chatProcessDiffLines(item ChatItem) []processDiffLine {
	object := chatToolInputObject(item)
	if object == nil {
		return nil
	}
	get := func(m map[string]any, keys ...string) string {
		for _, key := range keys {
			for name, raw := range m {
				if !strings.EqualFold(name, key) {
					continue
				}
				if value, ok := raw.(string); ok {
					return value
				}
			}
		}
		return ""
	}
	split := func(text string) []string {
		text = strings.TrimRight(text, "\n")
		if text == "" {
			return nil
		}
		return strings.Split(text, "\n")
	}
	var edits []any
	for name, raw := range object {
		if strings.EqualFold(name, "edits") {
			edits, _ = raw.([]any)
		}
	}
	var out []processDiffLine
	for _, raw := range edits {
		edit, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		oldText := get(edit, "oldText", "old_string", "oldString", "old")
		newText := get(edit, "newText", "new_string", "newString", "new")
		if oldText == "" && newText == "" {
			continue
		}
		if len(out) > 0 {
			out = append(out, processDiffLine{text: "⋯", kind: 3})
		}
		for _, line := range split(oldText) {
			out = append(out, processDiffLine{text: "-" + line, kind: 1})
		}
		for _, line := range split(newText) {
			out = append(out, processDiffLine{text: "+" + line, kind: 2})
		}
	}
	if len(out) > 0 {
		return out
	}
	switch chatFileTool(item.ToolName) {
	case "write":
		for _, line := range split(get(object, "content", "text", "body")) {
			out = append(out, processDiffLine{text: "+" + line, kind: 2})
		}
	case "edit", "patch":
		for _, line := range split(get(object, "oldText", "old_string", "oldString", "old")) {
			out = append(out, processDiffLine{text: "-" + line, kind: 1})
		}
		for _, line := range split(get(object, "newText", "new_string", "newString", "new")) {
			out = append(out, processDiffLine{text: "+" + line, kind: 2})
		}
	}
	return out
}

func chatProcessToolCounts(item ChatItem) (added, deleted, lines int) {
	if diff := chatProcessDiffLines(item); len(diff) > 0 {
		for _, line := range diff {
			switch line.kind {
			case 1:
				deleted++
			case 2:
				added++
			}
		}
		return added, deleted, 0
	}
	output := strings.TrimRight(strings.TrimSpace(item.ToolSummary), "\n")
	if output != "" {
		lines = len(strings.Split(output, "\n"))
	}
	return 0, 0, lines
}

func processInsetColor(t *ui.Theme) s.Color {
	if t.Dark {
		return s.Hex("#1B1B1B")
	}
	return s.Palette.SurfaceHover
}

func processInsetColumn(fill func()) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(7, jui.Space12),
		s.Radius(jui.RadiusSM),
		s.Background(func() s.Color { return processInsetColor(ui.Current().Theme()) }),
		s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.Hex("#000000").Alpha(0.10), Inset: true}),
		s.Enter(s.Collapse(true), s.Opacity(0)),
		s.Exit(s.Collapse(true), s.Opacity(0)),
		ui.Animate(processExpandTransition(ui.Current())),
	).Children(fill)
}

func (a *App) chatProcessStepDetail(item ChatItem) {
	if diff := chatProcessDiffLines(item); len(diff) > 0 {
		processInsetColumn(func() {
			for _, line := range diff {
				style := []s.Attr{
					s.Font("monospace"),
					s.FontSize(textSize(textCode, -0.5)),
					s.LineHeight(1.6),
					s.Padding(1, 6, 1, 6),
					s.Radius(jui.RadiusXS),
					s.Width(s.Fill),
				}
				switch line.kind {
				case 1:
					style = append(style, s.TextColor(s.Palette.Text), s.Background(s.Palette.Danger.Alpha(0.10)))
				case 2:
					style = append(style, s.TextColor(s.Palette.Text), s.Background(s.Palette.Success.Alpha(0.12)))
				case 3:
					style = append(style, s.TextColor(s.Palette.TextMuted))
				default:
					style = append(style, s.TextColor(s.Palette.TextMuted))
				}
				ui.Text(line.text).Style(style...).Selectable()
			}
		})
		return
	}

	output := strings.TrimRight(strings.TrimSpace(item.ToolSummary), "\n")
	processInsetColumn(func() {
		if output == "" {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				label := i18n.T("(no output)", "（无输出）")
				if live.Get() && !item.ToolDone {
					label = i18n.T("Waiting…", "等待中…")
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
			return
		}
		lines := strings.Split(output, "\n")
		moreKey := item.ID + "#more"
		more := a.foldSignal(moreKey, toolFoldSummary)
		ui.Dynamic(func() {
			expanded := more.Get()
			shown := lines
			if !expanded && len(lines) > 8 {
				shown = lines[:8]
			}
			ui.Text(strings.Join(shown, "\n")).Style(
				s.FontSize(textSize(textCode, 0)),
				s.Font("monospace"),
				s.TextColor(s.Palette.Text),
			).Selectable()
			if len(lines) > 8 {
				tip := fmt.Sprintf(i18n.T("+%d lines", "+%d 行"), len(lines)-8)
				if expanded {
					tip = i18n.T("Collapse", "收起")
				}
				btn := ui.ButtonBase().Label("process output more "+item.ID).Tooltip(tip).Style(
					s.Align(s.Start),
					s.Padding(1, 6, 1, 6),
					s.Radius(jui.RadiusXS),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				)
				btn.Children(func() {
					ui.Text("⋯").Style(
						s.FontSize(textSize(textCode, 0)),
						s.TextColor(s.Palette.TextMuted),
						s.SingleLine(true),
					)
					ui.Icon(jui.IconChevronDown).Style(
						s.FontSize(9),
						s.TextColor(s.Palette.TextMuted),
						s.NoShrink(true),
						s.When(expanded, s.Rotate(180)),
					)
				})
				btn.OnClick(func() {
					a.toolFoldChanged(moreKey, toolFoldSummary, !expanded)
					a.publishUI()
				})
			}
		})
	})
}
