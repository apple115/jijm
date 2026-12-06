package app

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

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
}

// botGoalsView is the Goals dialog. It is reachable from the board's one
// control and has no other entry, so the bot's surface stays one place.
func (a *App) botGoalsView(c *ui.Context) {
	jui.ManagementDialog(c, &a.botSurface.goalsOpen, "goals dialog",
		func(width, height float32, panel ui.Element) {
			if !a.botSurface.goalsOpen {
				return
			}
			t := c.Theme()
			projectID := a.botSurface.goalsProjectID
			project, _ := a.projectByID(projectID)
			name := strings.TrimSpace(project.Name)
			if name == "" {
				name = projectID
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Icon(c, jui.IconMemory).FontSize(17).TextColor(t.TextMuted).Label("goals")
				ui.Text(c, "目标").FontSize(textSize(textInterface, 1)).FontWeight(600).
					TextColor(t.Text).SingleLine().Shrink(0)
				ui.Text(c, name).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
					SingleLine().MinWidth(0).Grow(1).Tooltip(name)
				jui.IconButton(c, jui.IconRefresh, "refresh goals", "重新读取目标", false, func() {
					a.loadBotGoals(projectID, a.botSurface.goalsBotID)
				})
				jui.IconButton(c, jui.IconEsc, "close goals", "关闭", false, func() {
					a.botSurface.goalsOpen = false
				})
			})
			jui.DialogRule(c)

			switch {
			case a.botSurface.goalsErr != "":
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, a.botSurface.goalsErr).Label("goals error").
						FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
						FillWidth().Tooltip(a.botSurface.goalsErr)
					actionButton(c, actionNeutral, "重试", "retry goals", "重新读取目标", false, func() {
						a.loadBotGoals(projectID, a.botSurface.goalsBotID)
					})
				})
			case !a.botSurface.goalsLoaded:
				ui.Column(c).FillWidth().Height(96).Center().Children(func() {
					a.spinner(c, "goals", t.TextMuted)
				})
			case len(a.botSurface.goals) == 0:
				ui.Column(c).FillWidth().Height(120).Center().Gap(6).Children(func() {
					ui.Icon(c, jui.IconMemory).FontSize(20).TextColor(t.TextMuted).
						Label("no goals")
					ui.Text(c, "还没有目标").FontSize(textSize(textInterface, 0)).
						TextColor(t.TextMuted)
					ui.Text(c, "bot 拆出目标后会出现在这里").FontSize(textSize(textInterface, -1)).
						TextColor(t.TextMuted)
				})
			default:
				ui.Scroll(c).Label("goals scroll").FillWidth().
					MaxHeight(max(float32(80), height-52)).MinHeight(0).Children(func() {
					ui.Column(c).FillWidth().Gap(8).Children(func() {
						for _, goal := range a.botSurface.goals {
							a.botGoalCard(c, goal)
						}
					})
				})
			}
		})
}

// botGoalCard is one goal: its title and status, its plan with the finished
// steps marked, its progress, and the chats or runs working on it. Every link
// is a jump target; nothing on the card edits memory.
func (a *App) botGoalCard(c *ui.Context, goal memory.Goal) {
	t := c.Theme()
	now := time.Now()
	done, total := goalPlanCounts(goal.Plan)
	ui.Column(c).FillWidth().Gap(5).Padding(8, 10).Radius(8).
		Background(jui.RaisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, goal.Title).Label("goal title " + goal.ID + " " + goal.Title).
				FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text).
				SingleLine().Grow(1).MinWidth(0).Tooltip(goal.Title)
			if total > 0 {
				progress := fmt.Sprintf("%d/%d", done, total)
				ui.Text(c, progress).Label("goal plan progress " + goal.ID + " " + progress).
					Font("monospace").FontSize(textSize(textCode, -1)).
					TextColor(t.TextMuted).SingleLine().Shrink(0).
					Tooltip(fmt.Sprintf("计划 %d 步，完成 %d 步", total, done))
			}
			statusLabel := goalStatusLabel(goal.Status)
			ui.Text(c, statusLabel).Label("goal status " + goal.ID + " " + statusLabel).
				FontSize(textSize(textInterface, 0)).TextColor(goalStatusColor(t, goal.Status)).
				SingleLine().Shrink(0)
		})

		for _, step := range goal.Plan {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if step.Done {
					ui.Icon(c, jui.IconCheck).FontSize(10).TextColor(t.TextMuted).
						Label("goal step done " + goal.ID)
				} else {
					ui.Box(c).Width(10).Height(10).Shrink(0).Radius(2).
						BorderWidth(0.5).BorderColor(t.Border).
						Label("goal step open " + goal.ID)
				}
				color := t.Text
				if step.Done {
					color = t.TextMuted
				}
				ui.Text(c, step.Text).FontSize(textSize(textInterface, -1)).TextColor(color).
					SingleLine().MinWidth(0).Grow(1).Tooltip(step.Text)
			})
		}

		if conclusion := goal.LastConclusion(); conclusion != "" {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
				ui.Text(c, "进度").FontSize(textSize(textInterface, -1)).
					TextColor(t.TextMuted).SingleLine().Shrink(0)
				ui.Text(c, conclusion).Label("goal progress " + goal.ID + " " + conclusion).
					FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
					FillWidth().MinWidth(0)
			})
		}
		if len(goal.Progress) > 1 {
			ui.Text(c, fmt.Sprintf("共 %d 条进度", len(goal.Progress))).
				Label("goal progress count " + goal.ID + " " + strconv.Itoa(len(goal.Progress))).Font("monospace").
				FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).SingleLine()
		}

		if len(goal.Chats) > 0 || len(goal.Runs) > 0 {
			ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Label("goal links " + goal.ID).
				Children(func() {
					for _, chatID := range goal.Chats {
						a.botGoalChatChip(c, goal.ID, chatID)
					}
					for _, runID := range goal.Runs {
						a.botGoalRunChip(c, goal.ID, runID)
					}
				})
		}

		if !goal.Updated.IsZero() {
			ui.Text(c, "更新 "+botGoalAge(goal.Updated, now)).Label("goal updated " + goal.ID + " " + botGoalAge(goal.Updated, now)).
				Font("monospace").FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).
				SingleLine().Tooltip(goal.Updated.Local().Format("2006-01-02 15:04"))
		}
	})
}

// botGoalChatChip links a goal to one of its chats. A chat that is not loaded
// stays a visible id instead of becoming a dead jump.
func (a *App) botGoalChatChip(c *ui.Context, goalID, chatID string) {
	t := c.Theme()
	chat := a.chatByID(chatID)
	title := strings.TrimSpace(chatID)
	tip := "打开会话 " + chatID
	if chat != nil {
		title = sidebarChatTitle(chat.meta.Title)
	}
	b := ui.ButtonBase(c).Padding(2, 6).Radius(5).Label("goal chat " + goalID + " " + chatID).
		Tooltip(tip).Children(func() {
		ui.Icon(c, jui.IconChat).FontSize(10).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			SingleLine().MaxWidth(180)
	})
	b.BorderWidth(0.5).BorderColor(t.Border)
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && chat != nil {
		a.botSurface.goalsOpen = false
		a.selectChat(chat.meta.ID)
	}
}

// botGoalRunChip links a goal to one of its runs.
func (a *App) botGoalRunChip(c *ui.Context, goalID, runID string) {
	t := c.Theme()
	run, found := a.runByID(runID)
	title := strings.TrimSpace(runID)
	tip := "选中 worker " + runID
	if found {
		if name := strings.TrimSpace(run.Name); name != "" {
			title = name
		}
		tip = runStatusLabel(run.State)
	}
	b := ui.ButtonBase(c).Padding(2, 6).Radius(5).Label("goal run " + goalID + " " + runID).
		Tooltip(tip).Children(func() {
		ui.Icon(c, jui.IconTerminal).FontSize(10).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).
			SingleLine().MaxWidth(180)
	})
	b.BorderWidth(0.5).BorderColor(t.Border)
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() && found {
		a.botSurface.goalsOpen = false
		a.selectRun(run.ID)
	}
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
func goalStatusColor(t *ui.Theme, status memory.GoalStatus) ui.Color {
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
