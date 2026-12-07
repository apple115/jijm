package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"jijm/internal/host"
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

func (a *App) scheduleEntry(project Project) {
	if project.ID == "" || (project.Machine != "" && project.Machine != "local") {
		return
	}
	link := a.remoteChatLinkForHost(project.HostID)
	if link == nil || !link.Caps().HasSchedules() {
		return
	}
	a.workbenchRailRow("project schedules", jui.IconClock, "定时任务", 0, false, false, false, func() {
		d := &scheduleDialog{open: true, project: project, link: link}
		a.schedules = d
		a.publishUI()
		a.scheduleAction(d, "schedule.list", schedule.Task{})
	})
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
			a.notify("已发起定时会话", false)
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
			d.err = "请补充触发日和时间，或选择周期预设"
			return
		}
		if strings.TrimSpace(draft.Message) == "" {
			d.err = "请补充 Chat 首条消息"
			return
		}
		a.schedulePreview(d)
	})
}

func (a *App) scheduleView() {
	schedKey := sel(a, func() string {
		if a.schedules == nil {
			return ""
		}
		return fmt.Sprintf("%p", a.schedules)
	})
	ui.DynamicOn(schedKey.Get, func(string) {
		if d := a.schedules; d != nil {
			a.scheduleDialogView(d)
		}
	})
}

func (a *App) closeSchedules(d *scheduleDialog) {
	d.open = false
	a.bindBool(&d.open).Set(false)
	a.publishUI()
}

func (a *App) scheduleDialogView(d *scheduleDialog) {
	open := a.bindBool(&d.open)
	taskKey := sel(a, func() string {
		s := a.schedules
		if s == nil || s.task == nil {
			return ""
		}
		return fmt.Sprintf("%p", s.task)
	})
	errText := sel(a, func() string { return d.err })
	hasErr := sel(a, func() bool { return d.err != "" })
	dialogPanelWidth(open, "project schedule dialog", dialogWidthContent, 610, func(_, _ float32) {
		ui.DynamicOn(taskKey.Get, func(key string) {
			task := d.task
			title := "定时任务"
			if task != nil {
				title = "编辑定时任务"
				if task.ID == "" {
					title = "新建定时任务"
				}
			}
			dialogHeader(jui.IconClock, title, d.project.Name, "close schedules", func() { a.closeSchedules(d) })
			ui.Show(hasErr, func() {
				ui.Text(errText).Style(s.TextColor(s.Palette.Danger), s.FontSize(textSize(textInterface, 0)))
			})
			if task == nil {
				a.scheduleList(d)
			} else {
				a.scheduleEditor(d)
			}
		})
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
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			actionButton(actionPrimary, "新建", "new schedule", "", isBusy, func() {
				d.edit(schedule.Task{Zone: scheduleLocalZone(), Enabled: true})
				a.publishUI()
			})
			actionButton(actionNeutral, "刷新", "refresh schedules", "", isBusy, func() {
				a.scheduleAction(d, "schedule.list", schedule.Task{})
			})
			if isBusy {
				ui.Text("处理中…").Style(s.TextColor(s.Palette.TextMuted))
			}
		})
	})
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
			ui.Show(empty, func() {
				ui.Text("这个项目还没有定时任务").Style(s.TextColor(s.Palette.TextMuted))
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
	ui.Row().Key(task.ID).Style(s.Gap(8), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
		ui.Column().Style(s.Gap(3), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Text(task.Title).Style(s.SingleLine(true))
			next := "已停用"
			if task.Enabled {
				next = "下次 " + scheduleTime(task.Next, task.Zone)
			}
			ui.Text(task.Expression+" · "+next).
				Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		})
		label := "启用"
		if task.Enabled {
			label = "停用"
		}
		actionButton(actionNeutral, label, "toggle schedule", "", d.busy, func() {
			task.Enabled = !task.Enabled
			a.scheduleAction(d, "schedule.save", task)
		})
		actionButton(actionNeutral, "立即发起", "run schedule", "", d.busy, func() {
			a.scheduleAction(d, "schedule.run", task)
		})
		actionButton(actionNeutral, "编辑", "edit schedule", "", d.busy, func() {
			d.edit(task)
			a.publishUI()
		})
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
	ui.ScrollView().Style(s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.TextArea(inputSig).OnChange(func() {
				a.syncBindings()
				a.publishUI()
			}).Placeholder("每周一上午 9 点跑一下测试").
				Lines(2, 3).Label("schedule natural language").
				ReadOnly(d.busy)
			ui.Dynamic(func() {
				actionButton(actionNeutral, "AI 解析", "parse schedule", "", !canParse.Get(), func() {
					a.scheduleParse(d)
				})
			})
			a.scheduleInput("任务名称", &task.Title, d.busy)
			ui.Text("Chat 首条消息")
			ui.TextArea(messageSig).Lines(2, 4).OnChange(func() {
				a.syncBindings()
				a.publishUI()
			}).Label("schedule message").ReadOnly(d.busy)
			ui.Row().Style(s.Gap(8)).Children(func() {
				for _, preset := range []struct{ label, expression string }{
					{"每 15 分钟", "*/15 * * * *"},
					{"每天 09:00", "0 9 * * *"},
					{"每周一 09:00", "0 9 * * 1"},
				} {
					preset := preset
					actionButton(actionNeutral, preset.label, "schedule preset "+preset.label, "", d.busy, func() {
						task.Expression = preset.expression
						a.schedulePreview(d)
					})
				}
			})
			a.scheduleInput("Cron 表达式", &task.Expression, d.busy)
			a.scheduleInput("时区", &task.Zone, d.busy)
			ui.Dynamic(func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					actionButton(actionNeutral, "预览时间", "preview schedule", "", previewDisabled.Peek(), func() {
						a.schedulePreview(d)
					})
					if d.busy {
						ui.Text("处理中…").Style(s.TextColor(s.Palette.TextMuted))
					}
				})
			})
			ui.DynamicOn(timesKey.Get, func(string) {
				if !previewOK.Peek() {
					return
				}
				for _, at := range d.times {
					ui.Text(scheduleTime(at, task.Zone)).Style(s.TextColor(s.Palette.TextMuted))
				}
			})
			ui.Checkbox(a.bindBool(&task.Bypass), "为这个任务的会话跳过权限确认").Disabled(d.busy)
		})
	})
	ui.Dynamic(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			if task.ID != "" {
				label := "删除"
				if d.remove {
					label = "确认删除"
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
			actionButton(actionNeutral, "返回", "back to schedules", "", d.busy, func() {
				d.task, d.err = nil, ""
				a.publishUI()
			})
			actionButton(actionPrimary, "保存", "save schedule", "", saveDisabled.Peek(), func() {
				a.scheduleAction(d, "schedule.save", *task)
			})
		})
	})
}

func (a *App) scheduleInput(label string, value *string, disabled bool) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
		ui.Text(label)
		ui.TextInput(a.bindString(value)).OnChange(func() {
			a.syncBindings()
			a.publishUI()
		}).Label(label).Style(s.Width(s.Fill)).Disabled(disabled)
	})
}
