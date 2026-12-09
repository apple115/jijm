package app

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/mobilehost"
	"jijm/internal/remote"
	jui "jijm/internal/ui"
)

type chatAgentStatusState struct {
	tracker  mobilehost.AgentStatusTracker
	remote   *remote.ChatAgentStatus
	expanded bool
	tab      string // "loops" | "todos" | "subagents"
}

type chatAgentStatusSnapshot struct {
	chatID   string
	engine   string
	expanded bool
	tab      string
	busy     bool
	status   remote.ChatAgentStatus
}

func applyRemoteChatAgentStatus(l *remoteChatLink, st remote.ChatAgentStatus) {
	if l == nil || st.ChatID == "" || st.ChatID != l.chatID {
		return
	}
	c := l.app.chatByID(st.ChatID)
	if c == nil || !l.app.chatIsRemote(c) ||
		strings.TrimSpace(c.meta.HostID) != l.record.HostID {
		return
	}
	if prev := c.agentStatus.remote; prev != nil && st.Version > 0 && prev.Version > 0 && st.Version < prev.Version {
		return
	}
	if len(st.Loops) == 0 && len(st.Todos) == 0 && len(st.Subagents) == 0 {
		c.agentStatus.remote = nil
		c.agentStatus.expanded = false
	} else {
		copied := st
		c.agentStatus.remote = &copied
	}
	l.app.publishUI()
}

func (a *App) activeChatAgentStatus(c *chatState, now time.Time) remote.ChatAgentStatus {
	if c == nil {
		return remote.ChatAgentStatus{}
	}
	if a.chatIsRemote(c) {
		if c.agentStatus.remote == nil {
			return remote.ChatAgentStatus{ChatID: c.meta.ID}
		}
		raw := *c.agentStatus.remote
		nowMs := now.UnixMilli()
		loops := make([]remote.ChatLoop, 0, len(raw.Loops))
		for _, loop := range raw.Loops {
			if loop.ExpiresAtMs > 0 && nowMs > loop.ExpiresAtMs+30_000 {
				continue
			}
			loops = append(loops, loop)
		}
		raw.Loops = loops
		return raw
	}
	return c.agentStatus.tracker.Snapshot(c.meta.ID, now)
}

func agentStatusIsEmpty(st remote.ChatAgentStatus) bool {
	return len(st.Loops) == 0 && len(st.Todos) == 0 && len(st.Subagents) == 0
}

func (a *App) chatAgentStatusBar() {
	snap := selFunc(a, func() chatAgentStatusSnapshot {
		var out chatAgentStatusSnapshot
		chat := a.active()
		if chat == nil {
			return out
		}
		st := a.activeChatAgentStatus(chat, time.Now())
		if agentStatusIsEmpty(st) {
			return out
		}
		out = chatAgentStatusSnapshot{
			chatID:   chat.meta.ID,
			engine:   formatAgentEngineLabel(string(chatEngineID(chat.meta))),
			expanded: chat.agentStatus.expanded,
			tab:      chat.agentStatus.tab,
			busy:     chat.sending || chat.orchWorking,
			status:   st,
		}
		return out
	}, func(x, y chatAgentStatusSnapshot) bool { return reflect.DeepEqual(x, y) })

	ui.Dynamic(func() {
		v := snap.Get()
		if v.chatID == "" || agentStatusIsEmpty(v.status) {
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

	radius := float32(8)
	if snap.expanded {
		radius = 12
	}

	ui.Row().Label("agent status bar container").Style(
		s.Width(func() float32 { return a.chatColumnWidth() }),
		s.Justify(s.Start),
		s.NoShrink(true),
		s.Margin(func() s.Edges { return s.Pad(a.chatColumnMargin(6)...) }),
	).Children(func() {
		surface := ui.Column().Key("agent-status-shared-surface").Label("agent status surface").Style(
			s.Radius(radius),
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
		if snap.expanded {
			surface.Style(s.Width(func() float32 { return a.chatColumnWidth() }))
		}

		surface.Children(func() {
			if snap.expanded {
				a.chatAgentStatusCardInner(chat, snap)
			} else {
				a.chatAgentStatusChipInner(chat, snap)
			}
		})
	})
}

func (a *App) chatAgentStatusChipInner(chat *chatState, snap chatAgentStatusSnapshot) {
	st := snap.status
	hasLoops := len(st.Loops) > 0
	hasTodos := len(st.Todos) > 0
	hasSubagents := len(st.Subagents) > 0
	sectionCount := 0
	if hasLoops {
		sectionCount++
	}
	if hasTodos {
		sectionCount++
	}
	if hasSubagents {
		sectionCount++
	}

	dotColor := s.Palette.Accent
	if hasLoops {
		dotColor = s.Palette.Success
	} else if agentRunningSubagents(st.Subagents) > 0 {
		dotColor = s.Palette.Warning
	}

	ui.Row().Label("agent status bar").Style(
		s.Align(s.Center),
		s.Gap(6),
		s.Padding(4, 10),
		s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	).Tooltip("查看原生 Agent 状态（循环 / Todo / 子代理）").OnClick(func() {
		chat.agentStatus.expanded = true
		a.publishUI()
	}).Children(func() {
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(3), s.Background(dotColor), s.NoShrink(true))

		if sectionCount <= 1 {
			if hasLoops {
				agentStatusTag("/loop", s.Palette.Success, s.Palette.SurfaceHover)
				if len(st.Loops) == 1 {
					l := st.Loops[0]
					summary := l.Schedule
					if strings.TrimSpace(l.Prompt) != "" {
						summary = l.Schedule + " · " + l.Prompt
					}
					ui.Text(summary).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(260))
				} else {
					ui.Text(fmt.Sprintf("%d 个活跃循环", len(st.Loops))).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.Text), s.SingleLine(true))
				}
			} else if hasTodos {
				done := agentCompletedTodos(st.Todos)
				agentStatusTag(fmt.Sprintf("Todo %d/%d", done, len(st.Todos)), s.Palette.Accent, s.Palette.SurfaceHover)
				cur := st.Todos[0]
				for _, item := range st.Todos {
					if item.Status == "in_progress" {
						cur = item
						break
					}
				}
				label := cur.Content
				if cur.ActiveForm != "" {
					label = cur.ActiveForm
				}
				ui.Text(label).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MaxWidth(260))
			} else if hasSubagents {
				running := agentRunningSubagents(st.Subagents)
				agentStatusTag("子代理", s.Palette.Warning, s.Palette.SurfaceHover)
				txt := fmt.Sprintf("%d 个已完成", len(st.Subagents))
				if running > 0 {
					txt = fmt.Sprintf("%d 个运行中", running)
				}
				ui.Text(txt).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.Text), s.SingleLine(true))
			}
		} else {
			if hasLoops {
				agentStatusTag(fmt.Sprintf("/loop %d", len(st.Loops)), s.Palette.Success, s.Palette.SurfaceHover)
			}
			if hasTodos {
				agentStatusTag(fmt.Sprintf("Todo %d/%d", agentCompletedTodos(st.Todos), len(st.Todos)), s.Palette.Accent, s.Palette.SurfaceHover)
			}
			if hasSubagents {
				running := agentRunningSubagents(st.Subagents)
				label := fmt.Sprintf("代理 %d", len(st.Subagents))
				if running > 0 {
					label = fmt.Sprintf("代理 %d 运行", running)
				}
				agentStatusTag(label, s.Palette.Warning, s.Palette.SurfaceHover)
			}
		}

		ui.Text("›").Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
	})
}

func (a *App) chatAgentStatusCardInner(chat *chatState, snap chatAgentStatusSnapshot) {
	st := snap.status
	type tabItem struct {
		id    string
		label string
	}
	var tabs []tabItem
	if len(st.Loops) > 0 {
		tabs = append(tabs, tabItem{id: "loops", label: fmt.Sprintf("循环 %d", len(st.Loops))})
	}
	if len(st.Todos) > 0 {
		tabs = append(tabs, tabItem{id: "todos", label: fmt.Sprintf("Todo %d/%d", agentCompletedTodos(st.Todos), len(st.Todos))})
	}
	if len(st.Subagents) > 0 {
		running := agentRunningSubagents(st.Subagents)
		label := fmt.Sprintf("子代理 %d", len(st.Subagents))
		if running > 0 {
			label = fmt.Sprintf("子代理 %d 运行", running)
		}
		tabs = append(tabs, tabItem{id: "subagents", label: label})
	}
	activeTab := snap.tab
	valid := false
	for _, tb := range tabs {
		if tb.id == activeTab {
			valid = true
			break
		}
	}
	if !valid && len(tabs) > 0 {
		activeTab = tabs[0].id
	}

	headBg := s.Palette.Surface

	ui.Column().Style(
		s.Width(s.Fill),
		s.Enter(s.Opacity(0)),
		ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: 180 * time.Millisecond, Ease: ui.EaseOut},
			Opacity:   true,
		}),
	).Children(func() {
		// Header row
		ui.Row().Label("agent status header").Style(
			s.Width(s.Fill),
			s.NoShrink(true),
			s.Padding(8, 12),
			s.Gap(8),
			s.Align(s.Center),
			s.Background(headBg),
			s.BorderColor(s.Palette.Border),
			s.BorderWidth(0, 0, 1, 0),
		).Children(func() {
			ui.Text("Agent 运行状态").Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Text), s.SingleLine(true))
			if snap.engine != "" {
				agentStatusTag(snap.engine, s.Palette.TextMuted, s.Palette.SurfaceHover)
			}
			ui.Box().Style(s.Grow(1))

			if len(tabs) > 1 {
				ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
					for _, tb := range tabs {
						tb := tb
						selected := tb.id == activeTab
						bg := s.Palette.Surface
						fg := s.Palette.TextMuted
						if selected {
							bg = s.Palette.SurfaceHover
							fg = s.Palette.Text
						}
						ui.Row().Label("agent status tab "+tb.id).Style(
							s.Padding(3, 8),
							s.Radius(6),
							s.Background(bg),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).OnClick(func() {
							chat.agentStatus.tab = tb.id
							a.publishUI()
						}).Children(func() {
							ui.Text(tb.label).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(s.Medium), s.TextColor(fg), s.SingleLine(true))
						})
					}
				})
			}

			ui.Row().Label("agent status collapse").Style(
				s.Padding(3, 8),
				s.Radius(6),
				s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover)),
			).OnClick(func() {
				chat.agentStatus.expanded = false
				a.publishUI()
			}).Children(func() {
				ui.Text("收起").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
			})
		})

		// Body
		ui.ScrollView().Label("agent status scroll").Style(s.Width(s.Fill), s.MaxHeight(280), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(8)).Children(func() {
				switch activeTab {
				case "loops":
					for _, loop := range st.Loops {
						a.chatAgentLoopRow(chat, loop, snap.busy)
					}
				case "todos":
					for _, todo := range st.Todos {
						a.chatAgentTodoRow(todo)
					}
				case "subagents":
					for _, ag := range st.Subagents {
						a.chatAgentSubagentRow(chat, ag, snap.busy)
					}
				}
			})
		})
	})
}

func (a *App) chatAgentLoopRow(chat *chatState, loop remote.ChatLoop, busy bool) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(9, 11),
		s.Gap(6),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			if loop.Recurring {
				agentStatusTag("循环", s.Palette.Success, s.Palette.SurfaceHover)
			} else {
				agentStatusTag("单次", s.Palette.Warning, s.Palette.SurfaceHover)
			}
			if loop.Expression != "" {
				agentStatusTag(loop.Expression, s.Palette.TextMuted, s.Palette.SurfaceHover)
			}
			if loop.Tool != "" {
				agentStatusTag(loop.Tool, s.Palette.TextMuted, s.Palette.SurfaceHover)
			}
			ui.Box().Style(s.Grow(1))
			ui.Text(loop.ID).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})

		prompt := loop.Prompt
		if strings.TrimSpace(prompt) == "" {
			prompt = "（未提供提示词）"
		}
		ui.Text(prompt).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Text))

		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			meta := "周期：" + loop.Schedule
			if loop.CreatedAtMs > 0 {
				meta += " · 创建于 " + time.UnixMilli(loop.CreatedAtMs).Local().Format("15:04")
			}
			ui.Text(meta).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.SingleLine(true))

			if !busy {
				ui.Row().Label("cancel loop "+loop.ID).Style(
					s.Padding(3, 9),
					s.Radius(999),
					s.Background(s.Palette.SurfaceHover),
					s.Cursor(s.CursorPointer),
				).OnClick(func() {
					chat.agentStatus.expanded = false
					a.sendAgentStatusInstruction(chat, fmt.Sprintf("请取消定时循环 %s", loop.ID))
				}).Children(func() {
					ui.Text("通知引擎取消").Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger), s.SingleLine(true))
				})
			}
		})
	})
}

func (a *App) chatAgentTodoRow(todo remote.ChatTodo) {
	ui.Row().Style(
		s.Width(s.Fill),
		s.Padding(7, 10),
		s.Gap(8),
		s.Align(s.Center),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		mark := "○"
		color := s.Palette.TextMuted
		textColor := s.Palette.Text
		switch todo.Status {
		case "completed":
			mark = "✓"
			color = s.Palette.Success
			textColor = s.Palette.TextMuted
		case "in_progress":
			mark = "●"
			color = s.Palette.Accent
		}
		ui.Text(mark).Style(s.FontSize(textSize(textInterface, -1)), s.FontWeight(s.Bold), s.TextColor(color), s.NoShrink(true))
		ui.Text(todo.Content).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(textColor), s.Grow(1))
	})
}

func (a *App) chatAgentSubagentRow(chat *chatState, ag remote.ChatSubagent, busy bool) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(9, 11),
		s.Gap(6),
		s.Radius(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			switch ag.Status {
			case "running":
				agentStatusTag("运行中", s.Palette.Accent, s.Palette.SurfaceHover)
			case "failed":
				agentStatusTag("失败", s.Palette.Danger, s.Palette.SurfaceHover)
			default:
				agentStatusTag("已完成", s.Palette.Success, s.Palette.SurfaceHover)
			}
			agentStatusTag(ag.Role, s.Palette.TextMuted, s.Palette.SurfaceHover)
			if ag.Background {
				agentStatusTag("后台", s.Palette.Warning, s.Palette.SurfaceHover)
			}
			ui.Box().Style(s.Grow(1))
			ui.Text(ag.ID).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})

		if strings.TrimSpace(ag.Prompt) != "" {
			ui.Text(ag.Prompt).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.Text))
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Center)).Children(func() {
			var parts []string
			if ag.Tool != "" {
				parts = append(parts, "来源："+ag.Tool)
			}
			if ag.StartedAtMs > 0 {
				parts = append(parts, "开始于 "+time.UnixMilli(ag.StartedAtMs).Local().Format("15:04"))
			}
			ui.Text(strings.Join(parts, " · ")).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.Grow(1), s.SingleLine(true))

			if ag.Status == "running" && !busy {
				ui.Row().Label("stop subagent "+ag.ID).Style(
					s.Padding(3, 9),
					s.Radius(999),
					s.Background(s.Palette.SurfaceHover),
					s.Cursor(s.CursorPointer),
				).OnClick(func() {
					chat.agentStatus.expanded = false
					a.sendAgentStatusInstruction(chat, fmt.Sprintf("请停止后台子代理 %s", ag.ID))
				}).Children(func() {
					ui.Text("通知引擎停止").Style(s.FontSize(textSize(textInterface, -2)), s.FontWeight(s.Semibold), s.TextColor(s.Palette.Danger), s.SingleLine(true))
				})
			}
		})
	})
}

func (a *App) sendAgentStatusInstruction(chat *chatState, instruction string) {
	if chat == nil || strings.TrimSpace(instruction) == "" {
		return
	}
	if ready, note := a.composerSendReady(chat); !ready {
		a.notify(note, true)
		return
	}
	a.chatSessionFor(chat).Send(instruction, nil)
	a.publishUI()
}

func agentStatusTag(text string, fg, bg s.Color) {
	ui.Row().Style(s.Padding(2, 6), s.Radius(5), s.Background(bg), s.NoShrink(true)).Children(func() {
		ui.Text(text).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.FontWeight(s.Semibold), s.TextColor(fg), s.SingleLine(true))
	})
}

func formatAgentEngineLabel(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "claude":
		return "Claude Code"
	case "agy":
		return "AGY"
	case "codex":
		return "Codex"
	case "pi":
		return "Pi"
	default:
		return id
	}
}

func agentCompletedTodos(todos []remote.ChatTodo) int {
	n := 0
	for _, t := range todos {
		if t.Status == "completed" {
			n++
		}
	}
	return n
}

func agentRunningSubagents(subagents []remote.ChatSubagent) int {
	n := 0
	for _, ag := range subagents {
		if ag.Status == "running" {
			n++
		}
	}
	return n
}
