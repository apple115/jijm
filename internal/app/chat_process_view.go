package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

// chatProcessMaxHeight caps an expanded turn-process window so a long run of
// interleaved narration and tool calls stays a compact scrollable box rather
// than pushing the conversation thread down by dozens of rows.
const chatProcessMaxHeight float32 = 200

func chatProcessTools(steps []ChatItem) []ChatItem {
	tools := make([]ChatItem, 0, len(steps))
	for _, step := range steps {
		if step.Kind == ChatTool {
			tools = append(tools, step)
		}
	}
	return tools
}

func chatProcessHeaderLabel(toolCount, failed int) string {
	label := fmt.Sprintf("执行过程 · %d 步", toolCount)
	if failed > 0 {
		label += fmt.Sprintf(" · %d 项失败", failed)
	}
	return label
}

// turnProcessWindow renders one turn's execution process (interleaved
// assistant narration and tool calls up to the last tool call): collapsed to
// a single quiet header line by default, and opening into a bounded scrollable
// window when clicked.
func (a *App) turnProcessWindow(row chatRow) {
	c := ui.Current()
	t := c.Theme()
	steps := row.process
	if len(steps) == 0 {
		return
	}
	key := steps[0].ID
	foldKey := "proc:" + key
	tools := chatProcessTools(steps)
	running, failed, unknown := chatToolGroupCounts(tools)
	duration := chatToolDuration(tools)
	headerLabel := chatProcessHeaderLabel(len(tools), failed)
	open := a.foldSignal(foldKey, toolFoldGroup)

	var lastTool ChatItem
	if len(tools) > 0 {
		lastTool = tools[len(tools)-1]
	}

	headerBg := s.Palette.Surface
	if failed > 0 {
		headerBg = jui.ChatFailureSurface(t)
	}

	ui.Column().Key("process:"+key).Style(
		s.Width(s.Fill),
		s.MaxWidth(jui.ChatContentWidth),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(0.5),
		s.BorderColor(s.Palette.Border),
		s.Overflow(s.Clip),
	).Children(func() {
		// Compact 1-line clickable header: collapsed by default, opens the bounded scroll window.
		hdr := ui.ButtonBase().Key("process-hdr:"+key).Label("turn process "+headerLabel).Tooltip(func() string {
			if open.Get() {
				return "点击收起执行过程"
			}
			return "点击展开执行过程"
		}).Style(
			s.Width(s.Fill),
			s.Padding(6, 10),
			s.Gap(6),
			s.Align(s.Center),
			s.Background(headerBg),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		)
		hdr.Children(func() {
			ui.Icon(jui.IconDown).Style(
				s.FontSize(11),
				s.TextColor(s.Palette.TextMuted),
				s.NoShrink(true),
				s.Rotate(func() float32 { return chatDisclosureAngle(open.Get()) }),
			).Label("turn process disclosure")
			live := sel(a, func() bool { return lastTool.ID != "" && a.liveToolID() == lastTool.ID })
			ui.Dynamic(func() {
				switch {
				case failed > 0:
					ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(s.Palette.Danger), s.NoShrink(true))
				case live.Get() && !lastTool.ToolDone && !lastTool.ToolUnknown:
					a.spinner("process:"+key, s.Palette.TextMuted)
				case running > 0 || unknown > 0:
					ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				default:
					ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				}
			})
			ui.Text(fmt.Sprintf("执行过程 · %d 步", len(tools))).Style(
				s.FontSize(textSize(textInterface, -1)),
				s.FontWeight(500),
				s.TextColor(s.Palette.TextMuted),
				s.SingleLine(true),
				s.NoShrink(true),
			)
			if failed > 0 {
				ui.Text(fmt.Sprintf("· %d 项失败", failed)).Style(
					s.FontSize(textSize(textInterface, -1)),
					s.FontWeight(500),
					s.TextColor(s.Palette.Danger),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
			ui.Spacer()
			if duration != "" {
				ui.Text(duration).Style(
					s.FontSize(textSize(textCode, -1)),
					s.Font("monospace"),
					s.TextColor(jui.InkTertiaryColor(t)),
					s.SingleLine(true),
					s.NoShrink(true),
				)
			}
		})
		hdr.OnClick(func() {
			a.toolFoldChanged(foldKey, toolFoldGroup, !open.Peek())
			a.publishUI()
		})

		// Expanded bounded scrollable viewport.
		ui.Show(open, func() {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.Background(s.Palette.Border))
			ui.ScrollView().Key("process-scroll:"+key).Label("turn process scroll").Style(
				s.Width(s.Fill),
				s.MaxHeight(chatProcessMaxHeight),
				s.MinHeight(0),
			).Children(func() {
				ui.Column().Style(
					s.Width(s.Fill),
					s.Padding(6, 10),
					s.Gap(5),
				).Children(func() {
					for _, step := range steps {
						switch step.Kind {
						case ChatAssistant:
							a.turnProcessNarration(step)
						case ChatTool:
							a.turnProcessToolStep(step)
						}
					}
				})
			})
		})
	})
	// Pictures produced by tools stay visible outside the collapsed process
	// window so output images do not require opening the fold.
	ui.Show(func() bool { return !open.Get() }, func() {
		for _, step := range tools {
			a.toolImage(step)
		}
	})
}

func (a *App) turnProcessNarration(item ChatItem) {
	text := strings.TrimSpace(item.Text)
	if text == "" {
		return
	}
	ui.Text(text).Style(
		s.Width(s.Fill),
		s.FontSize(textSize(textInterface, -1)),
		s.TextColor(s.Palette.TextMuted),
	).Selectable()
}

func (a *App) turnProcessToolStep(item ChatItem) {
	c := ui.Current()
	t := c.Theme()
	failed := item.ToolDone && !item.ToolOK
	line := chatToolRowFoldLine(item)
	open := a.foldSignal(item.ID, toolFoldLone)

	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		btn := ui.ButtonBase().Key("proc-tool:"+item.ID).Style(
			s.Width(s.Fill),
			s.Gap(6),
			s.Padding(2, 4),
			s.Radius(4),
			s.Align(s.Center),
			s.Hover(s.Background(s.Palette.SurfaceHover)),
		).Label("process tool " + line).Tooltip("点击查看完整命令与输出")
		btn.Children(func() {
			live := sel(a, func() bool { return a.liveToolID() == item.ID })
			ui.Dynamic(func() {
				switch {
				case failed:
					ui.Icon(jui.IconDot).Style(s.FontSize(6), s.TextColor(s.Palette.Danger), s.NoShrink(true))
				case !item.ToolDone && !item.ToolUnknown && live.Get():
					a.spinner("proc-tool:"+item.ID, s.Palette.TextMuted)
				case !item.ToolDone:
					ui.Icon(jui.IconDot).Style(s.FontSize(5), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
				default:
					ui.Icon(jui.IconDot).Style(s.FontSize(5), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
				}
			})
			lineColor := s.Palette.TextMuted
			if failed {
				lineColor = s.Palette.Danger
			}
			ui.Text(line).Style(
				s.FontSize(textSize(textCode, -1)),
				s.Font("monospace"),
				s.TextColor(lineColor),
				s.SingleLine(true),
				s.Grow(1),
				s.MinWidth(0),
			)
		})
		btn.OnClick(func() {
			a.toolFoldChanged(item.ID, toolFoldLone, !open.Peek())
			a.publishUI()
		})

		if failed && !open.Get() {
			if summary := strings.TrimSpace(item.ToolSummary); summary != "" {
				ui.Text(summary).Style(
					s.Width(s.Fill),
					s.Padding(0, 0, 0, 14),
					s.FontSize(textSize(textCode, -1)),
					s.Font("monospace"),
					s.TextColor(s.Palette.TextMuted),
					s.MaxLines(2),
				).Selectable()
			}
		}

		ui.Show(open, func() {
			ui.Column().Style(
				s.Width(s.Fill),
				s.Padding(4, 6, 4, 14),
				s.Gap(4),
			).Children(func() {
				a.toolDetail(item)
			})
		})

		a.toolImage(item)
	})
}
