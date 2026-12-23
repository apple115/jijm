package app

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"jijm/internal/host"

	"jijm/internal/i18n"
	"jijm/internal/schedule"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

type scheduleDialog struct {
	open    bool
	project Project
	link    *remoteChatLink
	tasks   []schedule.Task
	task    *schedule.Task
	input   string
	busy    bool
	err     string
	preview schedule.Task
	times   []time.Time
	remove  bool
}

// projectSchedulesButton is the history header's one quiet action: the
// project's schedules open in the desk's middle card. A project whose host
// has no schedule service gets no button, so the header stays honest.
// projectHasSchedules reports whether that project's host offers the
// schedule service: the history header shows its clock only then.
func (a *App) projectHasSchedules(project Project) bool {
	link := a.remoteChatLinkForHost(project.HostID)
	return link != nil && link.Caps().HasSchedules()
}

func (a *App) projectSchedulesButton(projectID string) {
	project, ok := a.projectByID(projectID)
	if !ok {
		return
	}
	active := a.workbenchPage == pageSchedules && a.schedules != nil && a.schedules.project.ID == project.ID
	b := ui.ButtonBase().Label("project schedules "+projectID).
		Style(s.Width(18), s.Height(18), s.Radius(jui.RadiusXS), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.When(active, s.Background(s.Palette.SurfacePressed)),
			s.Hover(s.Background(s.Palette.SurfaceHover))).
		Tooltip(i18n.T("Scheduled runs", i18n.T("Scheduled tasks", "定时任务")))
	b.Children(func() {
		ui.Icon(jui.IconClock).Style(s.FontSize(11), s.TextColor(jui.InkTertiaryColor(ui.Current().Theme())))
	})
	b.OnClick(func() {
		a.selectedProjectID = project.ID
		a.workbenchPage = pageSchedules
		a.ensureSchedulesPage()
		a.publishUI()
	})
}

// scheduleDeskPage is the schedules card of the desk: one head line with the
// way back, then the project's tasks.
func (a *App) scheduleDeskPage() {
	d := a.schedules
	name := i18n.T("Scheduled tasks", "定时任务")
	if d != nil {
		if p := strings.TrimSpace(d.project.Name); p != "" {
			name = i18n.T("Scheduled tasks · ", "定时任务 · ") + p
		}
	}
	ui.Column().Label("schedules page").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(46), s.NoShrink(true), s.Padding(0, jui.Space16), s.Gap(jui.Space8), s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0.5, 0)).DragWindow().Children(func() {
			ui.Text(name).Style(s.FontSize(textSize(textInterface, 0)), s.FontWeight(600), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1))
			iconButton(iconClose, "close schedules", i18n.T("Back to the conversation", "返回对话"), false, func() {
				a.workbenchPage = pageChat
				a.publishUI()
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			a.workbenchSchedulesPage()
		})
	})
}

func (a *App) ensureSchedulesPage() {
	project, ok := a.selectedProject()
	if !ok {
		a.schedules = nil
		return
	}
	link := a.remoteChatLinkForHost(project.HostID)
	if link == nil || !link.Caps().HasSchedules() {
		a.schedules = nil
		return
	}
	if a.schedules != nil && a.schedules.project.ID == project.ID && a.schedules.link == link {
		a.schedules.open = true
		return
	}
	d := &scheduleDialog{open: true, project: project, link: link}
	a.schedules = d
	a.scheduleAction(d, "schedule.list", schedule.Task{})
}

func (a *App) scheduleCall(d *scheduleDialog, method string, req host.ScheduleRequest, done func(host.ScheduleResponse)) {
	if d.busy || !d.open || a.stopping {
		return
	}
	d.busy, d.err = true, ""
	a.publishUI()
	req.ProjectID = d.project.ID
	a.runAsync(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 48*time.Second)
		defer cancel()
		var result host.ScheduleResponse
		err := d.link.Call(ctx, method, req, &result)
		a.submit(func() {
			if a.schedules != d || !d.open {
				return
			}
			d.busy = false
			if err != nil {
				d.err = err.Error()
				a.publishUI()
				return
			}
			done(result)
			a.publishUI()
		})
	})
}

func (a *App) scheduleAction(d *scheduleDialog, method string, task schedule.Task) {
	a.scheduleCall(d, method, host.ScheduleRequest{Task: task}, func(result host.ScheduleResponse) {
		d.tasks = result.Tasks
		switch method {
		case "schedule.save", "schedule.delete":
			d.task = nil
			d.remove = false
		case "schedule.run":
			a.notify(i18n.T("Scheduled session started", "已发起定时会话"), false)
		}
	})
}

func scheduleLocalZone() string {
	if zone := strings.TrimPrefix(os.Getenv("TZ"), ":"); zone != "" && zone != "Local" {
		if _, err := time.LoadLocation(zone); err == nil {
			return zone
		}
	}
	if path, err := os.Readlink("/etc/localtime"); err == nil {
		if _, zone, ok := strings.Cut(path, "zoneinfo/"); ok {
			if _, err := time.LoadLocation(zone); err == nil {
				return zone
			}
		}
	}
	return "UTC"
}

func (d *scheduleDialog) edit(task schedule.Task) {
	d.task = &task
	d.input, d.err, d.times, d.remove = "", "", nil, false
}

func (a *App) schedulePreview(d *scheduleDialog) {
	task := *d.task
	d.times = nil
	a.scheduleCall(d, "schedule.preview", host.ScheduleRequest{Task: task}, func(result host.ScheduleResponse) {
		d.preview, d.times = task, result.Times
	})
}

func (a *App) scheduleParse(d *scheduleDialog) {
	a.scheduleCall(d, "schedule.parse", host.ScheduleRequest{Text: d.input, Task: *d.task}, func(result host.ScheduleResponse) {
		draft := result.Draft
		if draft.Title != "" {
			d.task.Title = draft.Title
		}
		d.task.Expression, d.task.Message = draft.Expression, draft.Message
		d.times = nil
		if draft.Expression == "" {
			d.err = i18n.T("Add a trigger day/time, or pick a schedule preset", "请补充触发日和时间，或选择周期预设")
			return
		}
		if strings.TrimSpace(draft.Message) == "" {
			d.err = i18n.T("Add the Chat first message", "请补充 Chat 首条消息")
			return
		}
		a.schedulePreview(d)
	})
}

func (a *App) schedulePageWide() bool {
	width := ui.Current().Size().Get().Width
	if !a.sidebarCollapsed {
		width -= workbenchRailWidth
	}
	return width >= 880
}

func (a *App) workbenchSchedulesPage() {
	key := sel(a, func() string {
		d := a.schedules
		if d == nil {
			return "nil"
		}
		if d.task == nil {
			return fmt.Sprintf("%p|none|%t", d, d.busy)
		}
		return fmt.Sprintf("%p|%p|%s|%t|%t", d, d.task, d.task.ID, d.busy, d.remove)
	})
	ui.DynamicOn(key.Get, func(string) {
		a.schedulePageBody()
	})
}

func (a *App) schedulePageBody() {
	c := ui.Current()
	t := c.Theme()
	d := a.schedules
	if d == nil {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Icon(jui.IconClock).Style(s.FontSize(28), s.TextColor(s.Palette.TextMuted))
			ui.Text(i18n.T("Scheduled tasks", "定时任务")).Style(s.FontSize(15), s.FontWeight(600), s.TextColor(s.Palette.Text))
			ui.Text(i18n.T("No scheduled-task service available for this project", "当前项目没有可用的定时任务服务")).Style(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
		})
		return
	}
	if !a.schedulePageWide() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(jui.Space16)).Children(func() {
			if d.task != nil {
				a.schedulePageDetail(d)
				return
			}
			a.schedulePageList(d)
		})
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Column().Style(s.Width(300), s.NoShrink(true), s.Height(s.Fill), s.Padding(jui.Space16), s.Gap(jui.Space8),
			s.Background(jui.InspectorSurface(t)), s.BorderWidth(0, 0.5, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			a.schedulePageList(d)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(jui.Space20), s.Gap(jui.Space12)).Children(func() {
			if d.task != nil {
				a.schedulePageDetail(d)
				return
			}
			a.schedulePageEmptyDetail()
		})
	})
}

func (a *App) schedulePageList(d *scheduleDialog) {
	t := ui.Current().Theme()
	if a.mobileMode && !a.schedulePageWide() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Baseline), s.NoShrink(true)).Children(func() {
			ui.Text(d.project.Name).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).Tooltip(d.project.Path)
			ui.Text(strconv.Itoa(len(d.tasks))).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		})
	} else {
		ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Baseline), s.NoShrink(true)).Children(func() {
			ui.Icon(jui.IconClock).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
			ui.Text(i18n.T("Scheduled tasks", "定时任务")).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text), s.Grow(1))
			ui.Text(strconv.Itoa(len(d.tasks))).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(11), s.TextColor(jui.InkTertiaryColor(t)), s.NoShrink(true))
		})
		ui.Text(d.project.Name).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true)).Tooltip(d.project.Path)
	}
	a.scheduleList(d)
}

func (a *App) schedulePageDetail(d *scheduleDialog) {
	title := i18n.T("New scheduled task", "新建定时任务")
	if d.task != nil && d.task.ID != "" {
		title = i18n.T("Edit scheduled task", "编辑定时任务")
	}
	ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
		ui.Icon(jui.IconClock).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
		ui.Text(title).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(s.Palette.Text))
		ui.Text(d.project.Name).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.Grow(1))
	})
	ui.Column().Style(s.Width(s.Fill), s.MaxWidth(720), s.Grow(1), s.MinHeight(0)).Children(func() {
		a.scheduleEditor(d)
	})
}

func (a *App) schedulePageEmptyDetail() {
	t := ui.Current().Theme()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(jui.Space8)).Children(func() {
		ui.Icon(jui.IconClock).Style(s.FontSize(28), s.TextColor(jui.InkTertiaryColor(t)))
		ui.Text(i18n.T("Select a scheduled task on the left", "选择左侧的定时任务")).Style(s.FontSize(13), s.TextColor(s.Palette.Text))
		ui.Text(i18n.T("or create a new one", "或者新建一个")).Style(s.FontSize(11.5), s.TextColor(s.Palette.TextMuted))
	})
}

func scheduleTasksDigest(tasks []schedule.Task) string {
	out := fmt.Sprintf("%d", len(tasks))
	for _, task := range tasks {
		out += fmt.Sprintf("|%s:%s:%s:%s:%t:%d", task.ID, task.Title, task.Expression, task.Zone, task.Enabled, task.Next.UnixMilli())
	}
	return out
}

func (a *App) scheduleList(d *scheduleDialog) {
	busy := sel(a, func() bool { return d.busy })
	empty := sel(a, func() bool { return len(d.tasks) == 0 && !d.busy && d.err == "" })
	tasksKey := sel(a, func() string { return fmt.Sprintf("%t|%s", d.busy, scheduleTasksDigest(d.tasks)) })
	ui.Dynamic(func() {
		isBusy := busy.Get()
		ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			actionButton(actionPrimary, i18n.T("New", "新建"), "new schedule", "", isBusy, func() {
				d.edit(schedule.Task{Zone: scheduleLocalZone(), Enabled: true})
				a.publishUI()
			})
			actionButton(actionNeutral, i18n.T("Refresh", "刷新"), "refresh schedules", "", isBusy, func() {
				a.scheduleAction(d, "schedule.list", schedule.Task{})
			})
			if isBusy {
				ui.Text(i18n.T("Working…", "处理中…")).Style(s.TextColor(s.Palette.TextMuted))
			}
		})
	})
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Gap(jui.Space8), s.Width(s.Fill)).Children(func() {
			ui.Show(empty, func() {
				ui.Text(i18n.T("This project has no scheduled tasks yet", "这个项目还没有定时任务")).Style(s.TextColor(s.Palette.TextMuted))
			})
			ui.DynamicOn(tasksKey.Get, func(string) {
				for _, task := range d.tasks {
					a.scheduleRow(d, task)
				}
			})
		})
	})
}

func (a *App) scheduleRow(d *scheduleDialog, task schedule.Task) {
	t := ui.Current().Theme()
	selected := d.task != nil && d.task.ID != "" && d.task.ID == task.ID
	rowStyle := s.Of(
		s.Width(s.Fill), s.Padding(jui.Space8, jui.Space8), s.Gap(jui.Space8), s.Align(s.Center),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	if selected {
		rowStyle = s.Of(rowStyle, s.Radius(jui.RadiusSM), s.Background(jui.SidebarSelectedFill(t)))
	} else {
		rowStyle = s.Of(rowStyle, s.BorderWidth(0, 0, 0.5, 0), s.BorderColor(s.Palette.Border))
	}
	row := ui.Row().Key(task.ID).Style(rowStyle).Label("schedule row " + task.Title)
	row.OnClick(func() {
		d.edit(task)
		a.publishUI()
	})
	row.Children(func() {
		dot := s.Palette.TextMuted
		if task.Enabled {
			dot = s.Palette.Success
		}
		ui.Box().Style(s.Width(5), s.Height(5), s.Radius(jui.RadiusXS), s.Background(dot), s.NoShrink(true))
		ui.Column().Style(s.Gap(jui.SpaceTight), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space8), s.Align(s.Baseline)).Children(func() {
				ui.Text(task.Title).Style(s.FontSize(12.5), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				next := i18n.T("Disabled", "已停用")
				if task.Enabled {
					next = scheduleTime(task.Next, task.Zone)
				}
				ui.Text(next).Style(s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true), s.NoShrink(true))
			})
			ui.Text(task.Expression).Style(s.Font("monospace"), s.FontSize(10.5), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		toggleTip := i18n.T("Enable", "启用")
		if task.Enabled {
			toggleTip = i18n.T("Disable", "停用")
		}
		jui.IconButton(jui.IconPower, "toggle schedule", toggleTip, d.busy, func() {
			task.Enabled = !task.Enabled
			a.scheduleAction(d, "schedule.save", task)
		})
		playBtn := jui.IconButton(jui.IconPlay, "run schedule", i18n.T("Run now", "立即发起"), d.busy, func() {
			a.scheduleAction(d, "schedule.run", task)
		})
		// Optically shift the play triangle slightly right (~1/6 icon width).
		playBtn.Style(s.Padding(jui.Space4, jui.Space4, jui.Space4, jui.Space8))
	})
}

func scheduleTime(at time.Time, zone string) string {
	if location, err := time.LoadLocation(zone); err == nil {
		at = at.In(location)
	}
	return at.Format("01-02 15:04 MST")
}

func (a *App) scheduleEditor(d *scheduleDialog) {
	task := d.task
	inputSig := a.bindString(&d.input)
	messageSig := a.bindString(&task.Message)
	previewOK := sel(a, func() bool {
		t := d.task
		if t == nil {
			return false
		}
		return len(d.times) > 0 && d.preview.Expression == t.Expression && d.preview.Zone == t.Zone
	})
	canParse := sel(a, func() bool {
		return !d.busy && strings.TrimSpace(inputSig.Peek()) != ""
	})
	previewDisabled := sel(a, func() bool {
		t := d.task
		if t == nil {
			return true
		}
		return d.busy || strings.TrimSpace(t.Expression) == ""
	})
	saveDisabled := sel(a, func() bool {
		t := d.task
		if t == nil || d.busy {
			return true
		}
		ok := len(d.times) > 0 && d.preview.Expression == t.Expression && d.preview.Zone == t.Zone
		return !ok || strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Message) == ""
	})
	timesKey := sel(a, func() string {
		out := fmt.Sprintf("%t:%s:%s", previewOK.Peek(), d.preview.Expression, d.preview.Zone)
		for _, at := range d.times {
			out += fmt.Sprintf("|%d", at.UnixMilli())
		}
		return out
	})
	wideFields := sel(a, func() bool { return ui.Current().Size().Get().Width >= 460 })
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 0, jui.Space12, 0), s.Gap(jui.Space16)).Children(func() {
			// Group 1: AI natural-language draft.
			ui.Column().Style(
				s.Width(s.Fill), s.Padding(jui.Space12, jui.Space12), s.Radius(jui.RadiusMD), s.Gap(jui.Space8),
				s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
			).Children(func() {
				ui.TextArea(inputSig).OnChange(func() {
					a.syncBindings()
					a.publishUI()
				}).Placeholder(i18n.T("Run the tests Mondays at 9 AM", "每周一上午 9 点跑一下测试")).
					Lines(2, 3).Label("schedule natural language").
					ReadOnly(d.busy)
				ui.Dynamic(func() {
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
						actionButton(actionNeutral, i18n.T("AI parse", "AI 解析"), "parse schedule", "", !canParse.Get(), func() {
							a.scheduleParse(d)
						})
					})
				})
			})

			// Group 2: Task definition.
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
				a.scheduleInput(i18n.T("Task name", "任务名称"), &task.Title, d.busy)
				ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
					ui.Text(i18n.T("Chat first message", "Chat 首条消息"))
					ui.TextArea(messageSig).Lines(2, 4).OnChange(func() {
						a.syncBindings()
						a.publishUI()
					}).Label("schedule message").ReadOnly(d.busy)
				})
			})

			// Group 3: Timing & permissions.
			ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(jui.Space8)).Children(func() {
					for _, preset := range []struct{ label, expression string }{
						{i18n.T("Every 15 minutes", "每 15 分钟"), "*/15 * * * *"},
						{i18n.T("Daily 09:00", "每天 09:00"), "0 9 * * *"},
						{i18n.T("Mondays 09:00", "每周一 09:00"), "0 9 * * 1"},
					} {
						preset := preset
						b := ui.ButtonBase().Label("schedule preset "+preset.label).Disabled(d.busy).Style(
							s.Height(28), s.Padding(0, jui.Space12), s.Radius(jui.RadiusLG), s.NoShrink(true),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(func() s.Color { return jui.ControlSurface(ui.Current().Theme()) }),
							s.Hover(s.Background(s.Palette.SurfacePressed)),
							s.Disabled(s.Opacity(0.45)),
						)
						b.Children(func() {
							ui.Text(preset.label).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(s.Palette.Text), s.SingleLine(true))
						})
						b.OnClick(func() {
							task.Expression = preset.expression
							a.schedulePreview(d)
						})
					}
				})
				ui.Show(wideFields, func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(jui.Space12), s.Align(s.Start)).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							a.scheduleInput(i18n.T("Cron expression", "Cron 表达式"), &task.Expression, d.busy)
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							a.scheduleInput(i18n.T("Timezone", "时区"), &task.Zone, d.busy)
						})
					})
				}, func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space8)).Children(func() {
						a.scheduleInput(i18n.T("Cron expression", "Cron 表达式"), &task.Expression, d.busy)
						a.scheduleInput(i18n.T("Timezone", "时区"), &task.Zone, d.busy)
					})
				})
				ui.Dynamic(func() {
					ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
						actionButton(actionNeutral, i18n.T("Preview times", "预览时间"), "preview schedule", "", previewDisabled.Peek(), func() {
							a.schedulePreview(d)
						})
						if d.busy {
							ui.Text(i18n.T("Working…", "处理中…")).Style(s.TextColor(s.Palette.TextMuted))
						}
					})
				})
				ui.DynamicOn(timesKey.Get, func(string) {
					if !previewOK.Peek() {
						return
					}
					ui.Column().Style(
						s.Width(s.Fill), s.Padding(jui.Space8, jui.Space12), s.Radius(jui.RadiusSM), s.Gap(jui.Space4),
						s.Background(func() s.Color { return jui.GroupSurface(ui.Current().Theme()) }),
					).Children(func() {
						for _, at := range d.times {
							ui.Text(scheduleTime(at, task.Zone)).Style(
								s.Font("monospace"), s.FontFeatures("tnum"), s.FontSize(12), s.TextColor(s.Palette.TextMuted),
							)
						}
					})
				})
				ui.Checkbox(a.bindBool(&task.Bypass), i18n.T("Skip permission confirmation for sessions of this task", "为这个任务的会话跳过权限确认")).Disabled(d.busy)
			})
		})
	})
	jui.Hairline(s.Palette.Border, false)
	ui.Dynamic(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(jui.Space12, 0, 0, 0), s.Gap(jui.Space8), s.Align(s.Center)).Children(func() {
			if task.ID != "" {
				label := i18n.T("Delete", "删除")
				if d.remove {
					label = i18n.T("Delete permanently", "确认删除")
				}
				actionButton(actionDanger, label, "delete schedule", "", d.busy, func() {
					if d.remove {
						a.scheduleAction(d, "schedule.delete", *task)
					} else {
						d.remove = true
						a.publishUI()
					}
				})
			}
			ui.Spacer()
			actionButton(actionNeutral, i18n.T("Back", "返回"), "back to schedules", "", d.busy, func() {
				d.task, d.err = nil, ""
				a.publishUI()
			})
			actionButton(actionPrimary, i18n.T("Save", "保存"), "save schedule", "", saveDisabled.Peek(), func() {
				a.scheduleAction(d, "schedule.save", *task)
			})
		})
	})
}

func (a *App) scheduleInput(label string, value *string, disabled bool) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(jui.Space4)).Children(func() {
		ui.Text(label)
		ui.TextInput(a.bindString(value)).OnChange(func() {
			a.syncBindings()
			a.publishUI()
		}).Label(label).Style(s.Width(s.Fill)).Disabled(disabled)
	})
}
