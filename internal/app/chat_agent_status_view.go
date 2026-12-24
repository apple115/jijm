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

// One chip for one list: what this chat will do on its own, what it plans, and
// what it is running. Kind decides the words, never the layout, so a new kind
// of activity does not need a new surface.
func (a *App) chatAgentStatusBar() {
	snap := selFunc(a, func() chatAgentStatusSnapshot {
		var out chatAgentStatusSnapshot
		chat := a.active()
		if chat == nil {
			return out
		}
		st := a.activeChatAgentStatus(chat, time.Now())
		if chatActivityEmpty(st) {
			return out
		}
		out = chatAgentStatusSnapshot{
			chatID:   chat.meta.ID,
			engine:   formatAgentEngineLabel(string(chatEngineID(chat.meta))),
			expanded: chat.agentStatus.expanded,
			busy:     chat.sending || a.remoteChatWorking(chat),
			status:   st,
		}
		return out
	}, func(x, y chatAgentStatusSnapshot) bool { return reflect.DeepEqual(x, y) })

	ui.Dynamic(func() {
		v := snap.Get()
		if v.chatID == "" || chatActivityEmpty(v.status) {
			return
		}
		a.chatAgentStatusSharedSurface(v)
	})
}

func (a *App) chatAgentStatusSharedSurface(snap chatAgentStatusSnapshot) {
	c := ui.Current()
	t := c.Theme()
	chat := a.chatByID(snap.chatID)
	if chat == nil {
		return
	}

	surfaceBg := jui.InspectorSurface(t)
	borderColor := t.Border.Mix(t.TextMuted, 0.25)

	// The bar spans the chat column and centers in whatever pane holds it:
	// on a phone the pane is the full window, so centering is what puts its
	// edges on the same 12pt guide as the transcript and the composer
	// capsule. (The old left-flush margin only lined up inside the desktop
	// column, which centers its children for the bar.)
	ui.Row().Label("agent status bar container").Style(
		s.Width(func() float32 { return a.chatColumnWidth() }),
		s.AlignSelf(s.Center),
		s.Justify(s.Start),
		s.NoShrink(true),
		s.Margin(0, 0, 6, 0),
	).Children(func() {
		surface := ui.Column().Key("agent-status-shared-surface").Label("agent status surface").Style(
			s.Width(func() float32 { return a.chatColumnWidth() }),
			s.Radius(jui.RadiusMD),
			s.Overflow(s.Clip),
			s.NoShrink(true),
			s.Background(surfaceBg),
			s.BorderWidth(1),
			s.BorderColor(borderColor),
			ui.Animate(&ui.Transition{
				Animation: ui.Animation{Duration: 220 * time.Millisecond, Ease: ui.EaseOut},
				Width:     true,
				Height:    true,
				Position:  true,
				Colors:    true,
			}),
		)
		surface.Children(func() {
			if snap.expanded {
				a.chatAgentStatusCardInner(chat, snap)
			} else {
				a.chatAgentStatusChipInner(chat, snap)
			}
		})
	})
}

// chatAgentStatusChipInner is the collapsed line: a dot whose colour says
// whether anything is running or blocked, the counts that matter, and the
// newest activity as a one-line preview.
func (a *App) chatAgentStatusChipInner(chat *chatState, snap chatAgentStatusSnapshot) {
	st := snap.status
	counts := countActivities(st)

	dotColor := s.Palette.Accent
	if counts.running > 0 {
		dotColor = s.Palette.Warning
	}
	if counts.loops > 0 && counts.running == 0 {
		dotColor = s.Palette.Success
	}
	for _, act := range st.Activities {
		if act.Status == chatActivityFailed {
			dotColor = s.Palette.Danger
			break
		}
	}

	// A full-width bar, not a chip hugging its words: the preview grows and
	// truncates at the bar's real end, the chevron stays pinned to the
	// right edge, and on a phone the bar is a finger-height 40ish row that
	// pairs with the composer capsule under it instead of floating at the
	// screen edge.
	padY := jui.Space4
	if a.mobileMode {
		padY = jui.Space8
	}
	ui.Row().Label("agent status bar").Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(jui.Space8),
		s.Padding(padY, jui.Space12),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Tooltip(i18n.T("See what this chat is running and what is pending", "查看这个对话正在跑和待办的事")).OnClick(func() {
		chat.agentStatus.expanded = true
		a.publishUI()
	}).Children(func() {
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(dotColor), s.NoShrink(true))

		if counts.running > 0 {
			agentStatusTag(agentStatusRunningLabel(st, counts.running), s.Palette.Warning, s.Palette.SurfaceHover)
		}
		if counts.loops > 0 {
			agentStatusTag(fmt.Sprintf(i18n.T("Loop %d", "循环 %d"), counts.loops), s.Palette.Success, s.Palette.SurfaceHover)
		}
		if counts.todos > 0 {
			agentStatusTag(fmt.Sprintf("Todo %d/%d", counts.todosDone, counts.todos), s.Palette.Accent, s.Palette.SurfaceHover)
		}

		if preview := agentStatusPreview(st); preview != "" {
			ui.Text(preview).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		}

		ui.Text("›").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
	})
}

// agentStatusPreview is the one line under the counts: the running work if
// there is any, otherwise the next scheduled thing, otherwise the plan's
// current step.
func agentStatusPreview(st chatAgentStatus) string {
	for _, act := range st.Activities {
		if act.Kind == chatActivityTask && act.Status == chatActivityRunning {
			return agentActivityPreview(act)
		}
	}
	for _, act := range st.Activities {
		if act.Kind == chatActivityLoop {
			out := act.Schedule
			if act.Title != "" {
				out += " · " + act.Title
			}
			return out
		}
	}
	for _, act := range st.Activities {
		if act.Kind != chatActivityTodo {
			continue
		}
		if act.Status == chatActivityDone {
			continue
		}
		if act.Detail != "" {
			return act.Detail
		}
		return act.Title
	}
	return ""
}

// agentStatusRunningLabel names what is running. A background subagent is not
// a command the person started and forgot; saying i18n.T("Sub-agent", "子 Agent") is what explains
// why the parent turn ended while work is still going on.
func agentStatusRunningLabel(st chatAgentStatus, running int) string {
	subagents := 0
	for _, act := range st.Activities {
		if act.Kind == chatActivityTask && act.Status == chatActivityRunning && act.Tool == "invoke_subagent" {
			subagents++
		}
	}
	if subagents == running {
		return fmt.Sprintf(i18n.T("Sub-agent run %d", "子 Agent 运行 %d"), running)
	}
	return fmt.Sprintf(i18n.T("Run %d", "运行 %d"), running)
}

// agentActivityPreview is the chip's one-line answer to "what is running".
// Subagent roles are often the generic "Subagent"; the prompt detail tells a
// person more than that placeholder does.
func agentActivityPreview(act chatAgentActivity) string {
	title := strings.TrimSpace(act.Title)
	detail := strings.TrimSpace(act.Detail)
	if detail != "" && (title == "" || strings.EqualFold(title, "subagent") || title == i18n.T("Sub-agent", "子 Agent")) {
		return detail
	}
	if title != "" {
		return title
	}
	return detail
}

func (a *App) chatAgentStatusCardInner(chat *chatState, snap chatAgentStatusSnapshot) {
	st := snap.status
	counts := countActivities(st)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Enter(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}),
	).Children(func() {
		ui.Row().Label("agent status header").Style(
			s.Width(s.Fill),
			s.NoShrink(true),
			s.Padding(jui.Space8, jui.Space12),
			s.Gap(jui.Space8),
			s.Align(s.Center),
			s.Background(s.Palette.Surface),
			s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text(i18n.T("Agent activity", "Agent 活动")).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
			if snap.engine != "" {
				agentStatusTag(snap.engine, s.Palette.TextMuted, s.Palette.SurfaceHover)
			}
			if counts.running > 0 {
				agentStatusTag(agentStatusRunningLabel(st, counts.running), s.Palette.Warning, s.Palette.SurfaceHover)
			}
			ui.Box().Style(s.Grow(1))

			ui.Row().Label("agent status collapse").Style(
				s.Padding(jui.Space4, jui.Space8),
				s.Radius(jui.RadiusSM),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).OnClick(func() {
				chat.agentStatus.expanded = false
				a.publishUI()
			}).Children(func() {
				ui.Text(i18n.T("Collapse", "收起")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})

		ui.ScrollView().Label("agent status scroll").Style(s.Width(s.Fill), s.MaxHeight(300), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12), s.Gap(jui.Space8)).Children(func() {
				for _, act := range st.Activities {
					a.chatAgentActivityRow(chat, act, snap.busy)
				}
			})
		})
	})
}

// chatAgentActivityRow draws one activity. Everything that differs by kind is
// a word or a tag; the shape, the status colour and the stop control are the
// same for a loop, a plan item and a worker.
func (a *App) chatAgentActivityRow(chat *chatState, act chatAgentActivity, busy bool) {
	statusLabel, statusFg, statusBg := agentStatusStatusStyle(act.Status)

	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(jui.Space8, jui.Space12),
		s.Gap(jui.Space8),
		s.Radius(jui.RadiusSM),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			agentStatusTag(statusLabel, statusFg, statusBg)
			agentStatusTag(agentActivityKindLabel(act), s.Palette.TextMuted, s.Palette.SurfaceHover)
			if act.Recurring {
				agentStatusTag(i18n.T("Loop", "循环"), s.Palette.Success, s.Palette.SurfaceHover)
			}
			if act.Source == chatActivitySourceHost {
				agentStatusTag("hc", s.Palette.TextMuted, s.Palette.SurfaceHover)
			}
			ui.Box().Style(s.Grow(1))
			if act.ID != "" {
				ui.Text(act.ID).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			}
		})

		title := strings.TrimSpace(act.Title)
		if title == "" {
			title = i18n.T("(no content provided)", "（未提供内容）")
		}
		ui.Text(title).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))

		if detail := strings.TrimSpace(act.Detail); detail != "" && detail != title {
			ui.Text(detail).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.MaxWidth(520))
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Center)).Children(func() {
			meta := agentActivityMeta(act)
			ui.Text(meta).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.SingleLine(true))

			if act.Stop == nil || busy || !agentActivityStoppable(act) {
				return
			}
			act := act
			ui.Row().Label("stop activity "+act.ID).Style(
				s.Padding(jui.Space4, jui.Space8),
				s.Radius(jui.RadiusPill),
				s.Background(s.Palette.SurfaceHover),
				s.Cursor(s.CursorPointer),
			).OnClick(func() {
				a.stopActivity(chat, act)
			}).Children(func() {
				ui.Text(i18n.T("Stop", "停止")).Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger), s.SingleLine(true))
			})
		})
	})
}

// stopActivity ends an activity through whoever can actually end it: a host
// worker goes through the run's own kill confirmation, an engine activity
// goes out as a message that asks the engine for its native stop tool. jijm
// never marks it cancelled itself.
func (a *App) stopActivity(chat *chatState, act chatAgentActivity) {
	if act.Stop == nil {
		return
	}
	if act.Stop.Tool == "hc" {
		chat.agentStatus.expanded = false
		a.publishUI()
		if run, ok := a.runByTerminal(act.Stop.ID); ok {
			a.requestRunKill(run)
			return
		}
		a.notify(i18n.T("Worker no longer listed", "worker 已不在列表"), true)
		return
	}
	chat.agentStatus.expanded = false
	a.sendAgentStatusInstruction(chat, activityStopInstruction(act))
}

func activityStopInstruction(act chatAgentActivity) string {
	switch act.Stop.Tool {
	case "TaskStop":
		return fmt.Sprintf(i18n.T("Call TaskStop to stop the background task %s (%s).", "请调用 TaskStop 停止后台任务 %s（%s）。"), act.Stop.ID, act.Title)
	case "CronDelete":
		return fmt.Sprintf(i18n.T("Call CronDelete to cancel the scheduled loop %s.", "请调用 CronDelete 取消定时循环 %s。"), act.Stop.ID)
	case "ScheduleWakeup":
		return i18n.T("Call ScheduleWakeup with stop: true to stop the current scheduled loop.", "请调用 ScheduleWakeup 并传入 stop: true 停止当前定时循环。")
	case "manage_task":
		return fmt.Sprintf(i18n.T("Call manage_task to cancel task %s.", "请调用 manage_task 取消任务 %s。"), act.Stop.ID)
	case "manage_subagents":
		return fmt.Sprintf(i18n.T("Call manage_subagents to stop the sub-agent %s.", "请调用 manage_subagents 停止子代理 %s。"), act.Stop.ID)
	case "swarm":
		return fmt.Sprintf(i18n.T("Use swarm kill to stop %s.", "请用 swarm 的 kill 停掉 %s。"), act.Stop.ID)
	default:
		return fmt.Sprintf(i18n.T("Use %s to stop %s.", "请用 %s 停掉 %s。"), act.Stop.Tool, act.Stop.ID)
	}
}

func agentActivityStoppable(act chatAgentActivity) bool {
	switch act.Status {
	case chatActivityRunning, chatActivityPending:
		return true
	}
	return false
}

func agentActivityKindLabel(act chatAgentActivity) string {
	switch act.Kind {
	case chatActivityLoop:
		if act.Recurring {
			return i18n.T("Scheduled", "定时")
		}
		return i18n.T("One-shot", "单次")
	case chatActivityTodo:
		return i18n.T("Plan", "计划")
	case chatActivityTask:
		switch act.Tool {
		case "invoke_subagent":
			return i18n.T("Sub-agent", "子 Agent")
		case "manage_subagents":
			return i18n.T("Manage sub-agents", "管理子 Agent")
		}
		if act.Tool == "" {
			return i18n.T("Background", "后台")
		}
		return act.Tool
	}
	return act.Kind
}

func agentActivityMeta(act chatAgentActivity) string {
	parts := make([]string, 0, 3)
	if act.Schedule != "" && act.Kind == chatActivityLoop {
		parts = append(parts, act.Schedule)
	}
	if act.CreatedAtMs > 0 {
		parts = append(parts, i18n.T("Created at ", "创建于 ")+time.UnixMilli(act.CreatedAtMs).Local().Format("15:04"))
	}
	if act.ExpiresAtMs > 0 {
		parts = append(parts, i18n.T("Expires ", "到期 ")+time.UnixMilli(act.ExpiresAtMs).Local().Format("15:04"))
	}
	if act.Kind == chatActivityTodo && act.Detail != "" {
		parts = append(parts, act.Detail)
	}
	return strings.Join(parts, " · ")
}

func agentStatusStatusStyle(status string) (string, s.Color, s.Color) {
	switch status {
	case chatActivityRunning:
		return i18n.T("Running", "运行中"), s.Palette.Warning, s.Palette.SurfaceHover
	case chatActivityDone:
		return i18n.T("Done", "已完成"), s.Palette.Success, s.Palette.SurfaceHover
	case chatActivityFailed:
		return i18n.T("Failed", "失败"), s.Palette.Danger, s.Palette.SurfaceHover
	case chatActivityCancelled:
		return i18n.T("Cancelled", "已取消"), s.Palette.TextMuted, s.Palette.SurfaceHover
	default:
		return i18n.T("Waiting", "等待"), s.Palette.TextMuted, s.Palette.SurfaceHover
	}
}

func agentStatusTag(text string, fg, bg s.Color) {
	ui.Text(text).Style(
		s.FontSize(textSize(textCode, -2)),
		s.Padding(jui.SpaceTight, jui.Space8),
		s.Radius(jui.RadiusXS),
		s.Background(bg),
		s.TextColor(fg),
		s.SingleLine(true),
		s.NoShrink(true),
	)
}
