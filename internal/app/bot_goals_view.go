package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/memory"
	jui "jijm/internal/ui"

	"jijm/internal/i18n"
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
	memoryRequest       uint64
	memoryRevisions     map[string]string
	memoryTruncated     bool
	memorySaving        bool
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

// ensureBotGoalsLoaded loads the project's goals when absent or switched to a
// different project/bot without opening the modal dialog or publishing during
// render.
func (a *App) ensureBotGoalsLoaded(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	normBot := normalizeChatRef(botID)
	if a.botSurface.goalsProjectID == projectID && a.botSurface.goalsBotID == normBot &&
		(a.botSurface.goalsLoaded || a.botSurface.goalsErr != "") {
		return
	}
	a.loadBotGoalsWith(projectID, botID, false)
}

// loadBotGoals reads every goal of the project, not only the active ones:
// the view's job is to show the project's goals with their status, plan and
// progress, including the ones that are done or paused.
func (a *App) loadBotGoals(projectID, botID string) {
	a.loadBotGoalsWith(projectID, botID, true)
}

func (a *App) loadBotGoalsWith(projectID, botID string, publish bool) {
	projectID = strings.TrimSpace(projectID)
	a.botSurface.goalsProjectID = projectID
	a.botSurface.goalsBotID = normalizeChatRef(botID)
	a.botSurface.goalsLoaded = false
	a.botSurface.goalsErr = ""
	if projectID == "" {
		a.botSurface.goalsErr = "没有项目"
		if publish {
			a.publishUI()
		}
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
	core.SortBotGoals(goals)
	a.botSurface.goals = goals
	a.botSurface.goalsLoaded = true
	if publish {
		a.publishUI()
	}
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
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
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
			a.botGoalsBody(projectID, a.botSurface.goalsBotID, max(float32(80), height-52), true)
		})
}

func (a *App) botGoalsBody(projectID, botID string, maxHeight float32, inDialog bool) {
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
		ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
			ui.Text(func() string { return errText.Get() }).Label("goals error").
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger), s.Width(s.Fill)).Tooltip(func() string { return errText.Get() })
			actionButton(actionNeutral, "重试", "retry goals", "重新读取目标", false, func() {
				a.loadBotGoals(projectID, botID)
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
				ui.Column().Style(s.Width(s.Fill), s.Height(120), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
					ui.Icon(jui.IconMemory).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).
						Label("no goals")
					ui.Text("还没有目标").Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.
						TextMuted))
					ui.Text("bot 拆出目标后会出现在这里").Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.
						TextMuted))
				})
			}, func() {
				scrollStyle := s.Of(s.Width(s.Fill), s.MinHeight(0))
				if inDialog {
					scrollStyle = s.Of(scrollStyle, s.MaxHeight(maxHeight))
				} else {
					scrollStyle = s.Of(scrollStyle, s.Grow(1))
				}
				ui.ScrollView().Label("goals scroll").Style(scrollStyle).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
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
}

// botGoalCard is one goal: its title and status, its plan with the finished
// steps marked, its progress, and the chats or runs working on it. Every link
// is a jump target; nothing on the card edits memory.
func (a *App) botGoalCard(goal memory.Goal) {
	c := ui.Current()
	t := c.Theme()
	now := time.Now()
	done, total := goalPlanCounts(goal.Plan)
	statusLabel := goalStatusLabel(goal.Status)
	statusColor := goalStatusColor(t, goal.Status)
	ui.Column().Style(
		s.Width(s.Fill), s.Gap(jui.Space8), s.Padding(jui.Space12, jui.Space12), s.Radius(jui.RadiusMD),
		s.Background(func() s.Color { return jui.GroupSurface(c.Theme()) }),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(jui.Space8), s.Align(s.Baseline)).Children(func() {
				ui.Text(goal.Title).Label("goal title "+goal.ID+" "+goal.Title).
					Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(goal.Title)
			})
			ui.Show(total > 0, func() {
				progress := fmt.Sprintf("%d/%d", done, total)
				ratio := float32(done) / float32(total)
				ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Tooltip(fmt.Sprintf("计划 %d 步，完成 %d 步", total, done)).Children(func() {
					ui.Box().Style(s.Width(40), s.Height(4), s.Radius(jui.RadiusXS), s.Background(s.Palette.Border), s.Overflow(s.Clip)).Children(func() {
						ui.Box().Style(s.Width(40*ratio), s.Height(4), s.Radius(jui.RadiusXS), s.Background(statusColor))
					})
					ui.Text(progress).Label("goal plan progress "+goal.ID+" "+progress).
						Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
				})
			})
			ui.Text(statusLabel).Label("goal status "+goal.ID+" "+statusLabel).
				Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(statusColor), s.SingleLine(true), s.NoShrink(true))
		})

		if len(goal.Plan) > 0 {
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
				for _, step := range goal.Plan {
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						if step.Done {
							ui.Icon(jui.IconCheck).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted)).
								Label("goal step done " + goal.ID)
						} else {
							ui.Box().Style(s.Width(10), s.Height(10), s.NoShrink(true), s.Radius(jui.RadiusXS), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).
								Label("goal step open " + goal.ID)
						}
						color := s.Palette.Text
						if step.Done {
							color = s.Palette.TextMuted
						}
						ui.Text(step.Text).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(color), s.SingleLine(true), s.MinWidth(0), s.Grow(1)).Tooltip(step.Text)
					})
				}
			})
		}

		if conclusion := goal.LastConclusion(); conclusion != "" {
			ui.Text(conclusion).Label("goal progress "+goal.ID+" "+conclusion).
				Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.Width(s.Fill), s.MinWidth(0))
		}

		type goalLink struct {
			isChat bool
			id     string
		}
		links := make([]goalLink, 0, len(goal.Chats)+len(goal.Runs))
		for _, chatID := range goal.Chats {
			links = append(links, goalLink{isChat: true, id: chatID})
		}
		for _, runID := range goal.Runs {
			links = append(links, goalLink{isChat: false, id: runID})
		}
		if len(links) > 0 {
			const maxInlineLinks = 3
			shown := links
			var overflow []goalLink
			if len(links) > maxInlineLinks {
				shown = links[:maxInlineLinks]
				overflow = links[maxInlineLinks:]
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space4), s.Align(s.Center)).Label("goal links " + goal.ID).
				Children(func() {
					for _, lk := range shown {
						if lk.isChat {
							a.botGoalChatChip(goal.ID, lk.id)
						} else {
							a.botGoalRunChip(goal.ID, lk.id)
						}
					}
					if len(overflow) > 0 {
						more := ui.ButtonBase().Label("goal links more "+goal.ID).Tooltip(fmt.Sprintf("还有 %d 个关联项", len(overflow))).Style(
							s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS),
							s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
							s.Hover(s.Background(s.Palette.SurfacePressed)),
						).PopoverMenuButton(func(m *ui.Menu) {
							m.Style(jui.MenuStyle())
							for _, lk := range overflow {
								item := lk
								if item.isChat {
									chat := a.chatByID(item.id)
									label := strings.TrimSpace(item.id)
									if chat != nil {
										label = sidebarChatTitle(chat.meta.Title)
									}
									m.Item(label).Icon(jui.MenuIcon(jui.IconChat)).OnClick(func() {
										if chat == nil {
											return
										}
										a.botSurface.goalsOpen = false
										if a.mobileMode {
											a.mobileOpenChat(chat.meta.ID)
											return
										}
										a.selectChat(chat.meta.ID)
										a.publishUI()
									})
								} else {
									run, found := a.runByID(item.id)
									label := strings.TrimSpace(item.id)
									if found && strings.TrimSpace(run.Name) != "" {
										label = strings.TrimSpace(run.Name)
									}
									m.Item(label).Icon(jui.MenuIcon(jui.IconTerminal)).OnClick(func() {
										if !found {
											return
										}
										a.botSurface.goalsOpen = false
										a.selectRun(run.ID)
										a.publishUI()
									})
								}
							}
						}, ui.PopoverMenuButtonOptions{Placement: ui.Placement{Align: s.Start}})
						more.Children(func() {
							ui.Textf("+%d", len(overflow)).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						})
					}
				})
		}

		age := botGoalAge(goal.Updated, now)
		if !goal.Updated.IsZero() || len(goal.Progress) > 1 {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Baseline)).Children(func() {
				if !goal.Updated.IsZero() {
					ui.Text(age).Label("goal updated "+goal.ID+" "+age).
						Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).
						Tooltip(goal.Updated.Local().Format("2006-01-02 15:04"))
				}
				ui.Spacer()
				if len(goal.Progress) > 1 {
					ui.Textf("%d 条进度", len(goal.Progress)).
						Label("goal progress count "+goal.ID+" "+strconv.Itoa(len(goal.Progress))).
						Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(textSize(textCode, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
				}
			})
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
	b := ui.ButtonBase().Style(
		s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center),
		s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	).Label("goal chat " + goalID + " " + chatID).
		Tooltip(tip).Children(func() {
		ui.Icon(jui.IconChat).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(160))
	})
	b.OnClick(func() {
		if chat == nil {
			return
		}
		a.botSurface.goalsOpen = false
		if a.mobileMode {
			a.mobileOpenChat(chat.meta.ID)
			return
		}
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
	b := ui.ButtonBase().Style(
		s.Padding(jui.SpaceTight, jui.Space8), s.Radius(jui.RadiusXS), s.Gap(jui.Space4), s.Align(s.Center),
		s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
		s.Hover(s.Background(s.Palette.SurfacePressed)),
	).Label("goal run " + goalID + " " + runID).
		Tooltip(tip).Children(func() {
		ui.Icon(jui.IconTerminal).Style(s.FontSize(10), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
		ui.Text(title).Style(s.FontSize(textSize(textInterface, -2)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.MaxWidth(160))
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
		return i18n.T("In progress", "进行中")
	case memory.GoalPaused:
		return i18n.T("Paused", "暂停")
	case memory.GoalDone:
		return i18n.T("Done", "完成")
	case memory.GoalDropped:
		return i18n.T("Dropped", "放弃")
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
