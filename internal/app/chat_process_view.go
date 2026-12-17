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
	return fmt.Sprintf("执行中 · %d 步", toolCount)
}

func chatProcessChipInterrupted(unfinished int) string {
	if unfinished == 1 {
		return "执行已中断 · 1 步未完成"
	}
	return fmt.Sprintf("执行已中断 · %d 步未完成", unfinished)
}

func chatProcessChipLabel(toolCount, failed int) string {
	label := fmt.Sprintf("turn process 执行过程 %d 步", toolCount)
	if failed > 0 {
		label += fmt.Sprintf(" · %d 项失败", failed)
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

func (a *App) turnProcessWindow(row chatRow) {
	tools := chatProcessTools(row.process)
	// A finished call can still be the latest step of a running turn.
	last := tools[len(tools)-1]
	live := sel(a, func() bool {
		return !last.ToolUnknown && a.liveToolID() == last.ID
	})
	// A call with no result is only "running" while the chat has a live
	// engine. After a host restart or crash the same row is a dead step, not
	// a finished one: say so instead of letting the turn look quietly done.
	unfinished := 0
	for _, tool := range tools {
		if !tool.ToolDone && !tool.ToolUnknown {
			unfinished++
		}
	}
	key := "proc:" + row.key()
	moreKey, failedKey := "proc-more:"+row.key(), "proc-failed:"+row.key()
	open := a.foldSignal(key, toolFoldGroup)
	_, failed, _ := chatToolGroupCounts(tools)
	failures := sel(a, func() bool { return failed > 0 && a.toolGroups[failedKey] })
	more := sel(a, func() bool { return a.toolGroups[moreKey] })
	toggle := func(onlyFailed bool) {
		show := !open.Peek() || onlyFailed != failures.Peek()
		a.toolGroups[failedKey] = show && onlyFailed
		a.toolGroups[moreKey] = false
		a.toolFoldChanged(key, toolFoldGroup, show)
		a.publishUI()
	}
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		ui.Dynamic(func() {
			if !open.Get() {
				if live.Get() {
					processPreview(tools)
				}
				return
			}
			steps := row.process
			if failures.Get() {
				steps = nil
				for _, tool := range tools {
					if tool.ToolDone && !tool.ToolOK {
						steps = append(steps, tool)
					}
				}
			} else if n := len(tools) - processRecentLimit; n > 0 && !more.Get() {
				label := fmt.Sprintf("查看更早的 %d 步", n)
				btn := ui.ButtonBase().Label(label).Style(s.Padding(4, 7), s.Radius(4), s.Hover(s.Background(s.Palette.SurfaceHover)))
				btn.Children(func() {
					ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				})
				btn.OnClick(func() {
					a.toolGroups[moreKey] = true
					a.publishUI()
				})
				// Keep narration between the hidden call and the next visible one.
				for n > 0 {
					if steps[0].Kind == ChatTool {
						n--
					}
					steps = steps[1:]
				}
			}
			seenTool := false
			for i, item := range steps {
				if item.Kind == ChatTool {
					a.chatProcessToolStep(item, !seenTool, i == len(steps)-1)
					seenTool = true
				} else {
					chatProcessNarration(item.Text, seenTool)
				}
			}
		})
		t := ui.Current().Theme()
		ui.Row().Style(s.Align(s.Center), s.Gap(2)).Children(func() {
			chip := ui.ButtonBase().Key("process-chip:"+key).Style(
				s.Margin(0, 0, 0, -6), s.Padding(3, 6), s.Gap(6), s.Align(s.Center),
				s.Radius(6), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
			).Label(chatProcessChipLabel(len(tools), failed)).Tooltip(func() string {
				if open.Get() && !failures.Get() {
					return "收起执行过程"
				}
				return "查看执行过程"
			})
			chip.Children(func() {
				ui.Dynamic(func() {
					label := fmt.Sprintf("已执行 %d 个步骤", len(tools))
					labelColor := s.Palette.TextMuted
					duration := ""
					if live.Get() {
						processPulseDot(5, s.Palette.TextMuted)
						label = chatProcessChipRunning(len(tools))
					} else if unfinished > 0 {
						ui.Box().Style(s.Width(5), s.Height(5), s.Radius(2.5), s.Background(s.Palette.Danger), s.NoShrink(true))
						label = chatProcessChipInterrupted(unfinished)
					} else {
						duration = chatToolDuration(tools)
					}
					ui.Text(label).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(labelColor), s.SingleLine(true))
					if duration != "" {
						ui.Text("· "+duration).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(jui.InkTertiaryColor(t)), s.SingleLine(true))
					}
				})
				ui.Icon(jui.IconDown).Style(s.FontSize(10), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true),
					s.Rotate(func() float32 { return chatDisclosureAngle(open.Get() && !failures.Get()) })).Label("turn process disclosure")
			})
			chip.OnClick(func() { toggle(false) })
			if failed > 0 {
				btn := ui.ButtonBase().Label("查看失败步骤").Style(s.Padding(3, 4), s.Radius(4), s.Hover(s.Background(s.Palette.SurfaceHover)))
				btn.Children(func() {
					ui.Text(fmt.Sprintf("· %d 项失败", failed)).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.SingleLine(true))
				})
				btn.OnClick(func() { toggle(true) })
			}
		})
		for _, step := range tools {
			a.toolImage(step)
		}
	})
}

// Keep the latest call distinct. Consecutive successful reads and searches
// share a preview line, but each original call remains available inline.
//
// Every line carries its tool name: read at a glance, "run_command go test
// ./internal/app" says more than the bare command, and a step that has no
// argument still shows what ran.
func processPreviewLine(item ChatItem) string {
	name := chatToolVerbName(item)
	if arg := chatToolTarget(item); arg != "" && !strings.EqualFold(arg, name) {
		return name + " " + arg
	}
	return name
}

func processPreview(tools []ChatItem) {
	t := ui.Current().Theme()
	for i := max(0, len(tools)-processPreviewLimit); i < len(tools); i++ {
		item := tools[i]
		line := processPreviewLine(item)
		switch item.ToolName {
		case "Read", "Grep", "Glob":
			start := i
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
		color := t.Text
		switch {
		case item.ToolDone && !item.ToolOK:
			color = t.Danger
		case i < len(tools)-2:
			color = jui.InkTertiaryColor(t)
		case i < len(tools)-1:
			color = t.TextMuted
		}
		ui.Text(line).Style(s.Width(s.Fill), s.Padding(2, 0), s.FontSize(textSize(textInterface, 0)), s.TextColor(color), s.MaxLines(1), s.MinWidth(0))
	}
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
			s.Padding(0, 0, 10, 7),
			s.FontSize(textSize(textInterface, 1)),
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
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(s.Palette.Danger), s.NoShrink(true))
				case live.Get() && !item.ToolDone && !item.ToolUnknown:
					processPulseDot(6, s.Palette.TextMuted)
				case !item.ToolDone && !item.ToolUnknown:
					ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(s.Palette.Danger), s.NoShrink(true))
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
				s.FontSize(textSize(textCode, 0)),
				s.Font("monospace"),
				s.TextColor(s.Palette.Text),
				s.MaxLines(30),
			).Selectable()
		} else {
			ui.Text("（未记录到参数）").Style(
				s.FontSize(textSize(textCode, -1)),
				s.Font("monospace"),
				s.TextColor(s.Palette.TextMuted),
				s.SingleLine(true),
			)
		}
		ui.Text("输出").Style(
			s.FontSize(textSize(textInterface, -1)),
			s.FontWeight(s.Semibold),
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
				label := "（未记录到输出）"
				if live.Get() && !item.ToolDone {
					label = "等待结果…"
				} else if item.ToolDone {
					label = "（无输出）"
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
