package app

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
	jui "jijm/internal/ui"
)

// botSurfaceState is the bot page's transient state. The board reads live
// chat and run state every frame; the Goals dialog and the Memory page read
// their memory files when they open, because those files are not part of the
// frame's chat data. UI thread only.
type botSurfaceState struct {
	goalsOpen      bool
	goalsProjectID string
	goalsBotID     string
	goals          []memory.Goal
	goalsLoaded    bool
	goalsErr       string

	// The memory page (bot_memory_view.go). memoryEntries holds the project's
	// entries followed by the global ones 核心 needs; memoryProjectID is the
	// project the page belongs to, so another project's bot chat never shows
	// it.
	memoryOpen       bool
	memoryProjectID  string
	memoryBotID      string
	memoryEntries    []memory.Entry
	memoryGoals      []memory.Goal
	memoryPending    []memory.Candidate
	memoryTombstones []memory.Tombstone
	memoryLoaded     bool
	memoryErr        string
	memoryFilter     string
	memorySelected   string
	memoryTab        string

	memoryEditing       bool
	memoryEditID        string
	memoryEditScope     memory.Scope
	memoryEditKindLabel string
	memoryEditTitle     string
	memoryEditBody      string
	memoryEditErr       string
	memoryDeleteOpen    bool
	memoryDeleteID      string
	memoryDeleteErr     string
}

// openBotGoals opens the project's Goals dialog and reads goals.md once. The
// read is explicit: the person asked for this surface, so bootstrapping the
// memory directory here is the same cost as the bot's own memory step.
func (a *App) openBotGoals(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	a.botSurface.goalsOpen = true
	a.botSurface.goalsProjectID = projectID
	a.botSurface.goalsBotID = normalizeChatRef(botID)
	a.loadBotGoals(projectID, botID)
	a.publishUI()
}

// loadBotGoals reads every goal of the project, not only the active ones:
// the view's job is to show the project's goals with their status, plan and
// progress, including the ones that are done or paused.
func (a *App) loadBotGoals(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	a.botSurface.goalsProjectID = projectID
	a.botSurface.goalsBotID = normalizeChatRef(botID)
	a.botSurface.goalsLoaded = false
	a.botSurface.goalsErr = ""
	if projectID == "" {
		a.botSurface.goalsErr = "没有项目"
		a.publishUI()
		return
	}
	root, err := BotMemoryRoot()
	if err != nil {
		a.botSurface.goalsErr = err.Error()
		return
	}
	store, err := memory.Open(root)
	if err != nil {
		a.botSurface.goalsErr = err.Error()
		return
	}
	goals, err := store.Goals(projectID, botID)
	if err != nil {
		a.botSurface.goalsErr = err.Error()
		return
	}
	sortBotGoals(goals)
	a.botSurface.goals = goals
	a.botSurface.goalsLoaded = true
	a.publishUI()
}

// botGoalsView is the Goals dialog. It is reachable from the board's one
// control and has no other entry, so the bot's surface stays one place.
func (a *App) botGoalsView() {
	jui.ManagementDialog(a.bindBool(&a.botSurface.goalsOpen), "goals dialog",
		func(width, height float32, panel ui.Element) {
			if !a.botSurface.goalsOpen {
				return
			}

			projectID := a.botSurface.goalsProjectID
			project, _ := a.projectByID(projectID)
			name := strings.TrimSpace(project.Name)
			if name == "" {
				name = projectID
			}
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(jui.IconMemory).Style(s.FontSize(17), s.TextColor(s.Palette.TextMuted)).Label("goals")
				ui.Text("目标").Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.
					Text), s.SingleLine(true), s.NoShrink(true))
				ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(name)
				jui.IconButton(jui.IconRefresh, "refresh goals", "重新读取目标", false, func() {
					a.loadBotGoals(projectID, a.botSurface.goalsBotID)
					a.publishUI()
				})
				jui.IconButton(jui.IconEsc, "close goals", "关闭", false, func() {
					a.botSurface.goalsOpen = false
					a.publishUI()
				})
			})
			jui.DialogRule()

			errText := sel(a, func() string { return a.botSurface.goalsErr })
			loaded := sel(a, func() bool { return a.botSurface.goalsLoaded })
			count := sel(a, func() int { return len(a.botSurface.goals) })
			goalsSig := sel(a, func() string {
				var b strings.Builder
				for _, goal := range a.botSurface.goals {
					done, total := goalPlanCounts(goal.Plan)
					b.WriteString(fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d\x00%s\x00", goal.ID, goal.Status, done, total, len(goal.Progress), goal.Updated.String()))
				}
				return b.String()
			})
			ui.Show(func() bool { return errText.Get() != "" }, func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Text(func() string { return errText.Get() }).Label("goals error").
						Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Tooltip(func() string { return errText.Get() })
					actionButton(actionNeutral, "重试", "retry goals", "重新读取目标", false, func() {
						a.loadBotGoals(projectID, a.botSurface.goalsBotID)
						a.publishUI()
					})
				})
			}, func() {
				ui.Show(func() bool { return !loaded.Get() }, func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(96), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						a.spinner("goals", s.Palette.TextMuted)
					})
				}, func() {
					ui.Show(func() bool { return count.Get() == 0 }, func() {
						ui.Column().Style(s.Width(s.Fill), s.Height(120), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
							ui.Icon(jui.IconMemory).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).
								Label("no goals")
							ui.Text("还没有目标").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
								TextMuted))
							ui.Text("bot 拆出目标后会出现在这里").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
								TextMuted))
						})
					}, func() {
						ui.ScrollView().Label("goals scroll").Style(s.Width(s.Fill), s.MaxHeight(max(float32(80), height-52)), s.MinHeight(0)).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
								ui.Dynamic(func() {
									goalsSig.Get()
									for _, goal := range a.botSurface.goals {
										a.botGoalCard(goal)
									}
								})
							})
						})
					})
				})
			})
		})
}

// botGoalCard is one goal: its title and status, its plan with the finished
// steps marked, its progress, and the chats or runs working on it. Every link
// is a jump target; nothing on the card edits memory.
func (a *App) botGoalCard(goal memory.Goal) {
	c := ui.Current()
	t := c.Theme()
	now := time.Now()
	done, total := goalPlanCounts(goal.Plan)
	ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.Padding(8, 10), s.Radius(8), s.Background(jui.RaisedSurface(t)), s.BorderWidth(0.5), s.BorderColor(s.Palette.
		Border)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(goal.Title).Label("goal title "+goal.ID+" "+goal.Title).
				Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(goal.Title)
			ui.Show(total > 0, func() {
				progress := fmt.Sprintf("%d/%d", done, total)
				ui.Text(progress).Label("goal plan progress "+goal.ID+" "+progress).
					Style(s.Font("monospace"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.
						TextMuted), s.SingleLine(true), s.NoShrink(true)).
					Tooltip(fmt.Sprintf("计划 %d 步，完成 %d 步", total, done))
			})
			statusLabel := goalStatusLabel(goal.Status)
			statusColor := goalStatusColor(t, goal.Status)
			ui.Text(statusLabel).Label("goal status "+goal.ID+" "+statusLabel).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(statusColor), s.SingleLine(true), s.NoShrink(true))
		})

		for _, step := range goal.Plan {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
				if step.Done {
					ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted)).
						Label("goal step done " + goal.ID)
				} else {
					ui.Box().Style(s.Width(10), s.Height(10), s.NoShrink(true), s.Radius(2), s.BorderWidth(0.5), s.BorderColor(s.Palette.
						Border)).
						Label("goal step open " + goal.ID)
				}
				color := s.Palette.Text
				if step.Done {
					color = s.Palette.TextMuted
				}
				ui.Text(step.Text).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(step.Text)
			})
		}

		if conclusion := goal.LastConclusion(); conclusion != "" {
			ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
				ui.Text("进度").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
					TextMuted), s.SingleLine(true), s.NoShrink(true))
				ui.Text(conclusion).Label("goal progress "+goal.ID+" "+conclusion).
					Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill), s.MinWidth(0))
			})
		}
		if len(goal.Progress) > 1 {
			ui.Textf("共 %d 条进度", len(goal.Progress)).
				Label("goal progress count "+goal.ID+" "+strconv.Itoa(len(goal.Progress))).Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.
				TextMuted), s.SingleLine(true))
		}

		if len(goal.Chats) > 0 || len(goal.Runs) > 0 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Label("goal links " + goal.ID).
				Children(func() {
					for _, chatID := range goal.Chats {
						a.botGoalChatChip(goal.ID, chatID)
					}
					for _, runID := range goal.Runs {
						a.botGoalRunChip(goal.ID, runID)
					}
				})
		}

		if !goal.Updated.IsZero() {
			ui.Text("更新 "+botGoalAge(goal.Updated, now)).Label("goal updated "+goal.ID+" "+botGoalAge(goal.Updated, now)).
				Style(s.Font("monospace"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(goal.Updated.Local().Format("2006-01-02 15:04"))
		}
	})
}

// botGoalChatChip links a goal to one of its chats. A chat that is not loaded
// stays a visible id instead of becoming a dead jump.
func (a *App) botGoalChatChip(goalID, chatID string) {
	chat := a.chatByID(chatID)
	title := strings.TrimSpace(chatID)
	tip := "打开会话 " + chatID
	if chat != nil {
		title = sidebarChatTitle(chat.meta.Title)
	}
	b := ui.ButtonBase().Style(s.Padding(2, 6), s.Radius(5), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("goal chat " + goalID + " " + chatID).
		Tooltip(tip).Children(func() {
		ui.Icon(jui.IconChat).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(180))
	})
	b.OnClick(func() {
		if chat == nil {
			return
		}
		a.botSurface.goalsOpen = false
		a.selectChat(chat.meta.ID)
		a.publishUI()
	})
}

// botGoalRunChip links a goal to one of its runs.
func (a *App) botGoalRunChip(goalID, runID string) {
	run, found := a.runByID(runID)
	title := strings.TrimSpace(runID)
	tip := "选中 worker " + runID
	if found {
		if name := strings.TrimSpace(run.Name); name != "" {
			title = name
		}
		tip = runStatusLabel(run.State)
	}
	b := ui.ButtonBase().Style(s.Padding(2, 6), s.Radius(5), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border), s.Hover(s.Background(s.Palette.SurfaceHover))).Label("goal run " + goalID + " " + runID).
		Tooltip(tip).Children(func() {
		ui.Icon(jui.IconTerminal).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(180))
	})
	b.OnClick(func() {
		if !found {
			return
		}
		a.botSurface.goalsOpen = false
		a.selectRun(run.ID)
		a.publishUI()
	})
}

// goalPlanCounts is a goal's plan completion: finished steps and total steps.
// A goal without a plan counts nothing, so the view can omit the column.
func goalPlanCounts(plan []memory.PlanStep) (done, total int) {
	for _, step := range plan {
		total++
		if step.Done {
			done++
		}
	}
	return done, total
}

// goalStatusLabel is the one word the view shows for a goal status.
func goalStatusLabel(status memory.GoalStatus) string {
	switch status {
	case memory.GoalActive:
		return "进行中"
	case memory.GoalPaused:
		return "暂停"
	case memory.GoalDone:
		return "完成"
	case memory.GoalDropped:
		return "放弃"
	}
	return strings.TrimSpace(string(status))
}

// goalStatusColor keeps status quiet except for an active goal, which is the
// project's current intent.
func goalStatusColor(t *ui.Theme, status memory.GoalStatus) s.Color {
	switch status {
	case memory.GoalActive:
		return t.Accent
	case memory.GoalDropped:
		return t.Danger
	}
	return t.TextMuted
}

// goalStatusOrder puts the goals still being pursued first, then the paused
// ones, then history. Within a status the most recently updated goal leads.
var goalStatusOrder = map[memory.GoalStatus]int{
	memory.GoalActive:  0,
	memory.GoalPaused:  1,
	memory.GoalDone:    2,
	memory.GoalDropped: 3,
}

// goalStatusRank places a known status; an unknown one sorts after every
// status the view names instead of masquerading as active.
func goalStatusRank(status memory.GoalStatus) int {
	if rank, ok := goalStatusOrder[status]; ok {
		return rank
	}
	return len(goalStatusOrder)
}

// sortBotGoals orders goals for display: active first, newest update first
// inside a status, id as the final deterministic tie-break.
func sortBotGoals(goals []memory.Goal) {
	sort.SliceStable(goals, func(i, j int) bool {
		left, right := goals[i], goals[j]
		l, r := goalStatusRank(left.Status), goalStatusRank(right.Status)
		if l != r {
			return l < r
		}
		if !left.Updated.Equal(right.Updated) {
			return left.Updated.After(right.Updated)
		}
		return left.ID < right.ID
	})
}

// botGoalAge is a goal's relative update time in the same vocabulary as the
// rest of the app.
func botGoalAge(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	if at.After(now) {
		at = now
	}
	return relativeTime(at.Unix(), now)
}
