package app

import (
	"context"
	"os"
	"strings"
	"time"

	"jijm/internal/host"
	"jijm/internal/schedule"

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

func (a *App) scheduleEntry(c *ui.Context, project Project) {
	if project.ID == "" || (project.Machine != "" && project.Machine != "local") {
		return
	}
	link := a.remoteChatLinkForHost(project.HostID)
	if link == nil || !link.Caps().HasSchedules() {
		return
	}
	a.workbenchRailRow(c, "project schedules", jui.IconClock, "定时任务", 0, false, false, false, func() {
		d := &scheduleDialog{open: true, project: project, link: link}
		a.schedules = d
		a.scheduleAction(d, "schedule.list", schedule.Task{})
	})
}

func (a *App) scheduleCall(d *scheduleDialog, method string, req host.ScheduleRequest, done func(host.ScheduleResponse)) {
	if d.busy || !d.open || a.stopping {
		return
	}
	d.busy, d.err = true, ""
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
				return
			}
			done(result)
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

func (a *App) scheduleView(c *ui.Context) {
	d := a.schedules
	if d == nil || !d.open {
		return
	}
	dialogPanelWidth(c, &d.open, "project schedule dialog", dialogWidthContent, 610, func(_, _ float32) {
		title := "定时任务"
		if d.task != nil {
			title = "编辑定时任务"
			if d.task.ID == "" {
				title = "新建定时任务"
			}
		}
		dialogHeader(c, jui.IconClock, title, d.project.Name, "close schedules", func() { d.open = false })
		if d.err != "" {
			ui.Text(c, d.err).TextColor(c.Theme().Danger).FontSize(textSize(textInterface, 0))
		}
		if d.task == nil {
			a.scheduleList(c, d)
		} else {
			a.scheduleEditor(c, d)
		}
	})
}

func (a *App) scheduleList(c *ui.Context, d *scheduleDialog) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		actionButton(c, actionPrimary, "新建", "new schedule", "", d.busy, func() {
			d.edit(schedule.Task{Zone: scheduleLocalZone(), Enabled: true})
		})
		actionButton(c, actionNeutral, "刷新", "refresh schedules", "", d.busy, func() {
			a.scheduleAction(d, "schedule.list", schedule.Task{})
		})
		if d.busy {
			ui.Text(c, "处理中…").TextColor(c.Theme().TextMuted)
		}
	})
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).Gap(8).FillWidth().Children(func() {
			if len(d.tasks) == 0 && !d.busy && d.err == "" {
				ui.Text(c, "这个项目还没有定时任务").TextColor(c.Theme().TextMuted)
			}
			for _, task := range d.tasks {
				a.scheduleRow(c.Key("schedule:"+task.ID), d, task)
			}
		})
	})
}

func (a *App) scheduleRow(c *ui.Context, d *scheduleDialog, task schedule.Task) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
		ui.Column(c).Gap(3).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, task.Title).SingleLine()
			next := "已停用"
			if task.Enabled {
				next = "下次 " + scheduleTime(task.Next, task.Zone)
			}
			ui.Text(c, task.Expression+" · "+next).
				FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).SingleLine()
		})
		label := "启用"
		if task.Enabled {
			label = "停用"
		}
		actionButton(c, actionNeutral, label, "toggle schedule", "", d.busy, func() {
			task.Enabled = !task.Enabled
			a.scheduleAction(d, "schedule.save", task)
		})
		actionButton(c, actionNeutral, "立即发起", "run schedule", "", d.busy, func() {
			a.scheduleAction(d, "schedule.run", task)
		})
		actionButton(c, actionNeutral, "编辑", "edit schedule", "", d.busy, func() { d.edit(task) })
	})
}

func scheduleTime(at time.Time, zone string) string {
	if location, err := time.LoadLocation(zone); err == nil {
		at = at.In(location)
	}
	return at.Format("01-02 15:04 MST")
}

func (a *App) scheduleEditor(c *ui.Context, d *scheduleDialog) {
	task := d.task
	previewOK := len(d.times) > 0 && d.preview.Expression == task.Expression && d.preview.Zone == task.Zone
	ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Children(func() {
			ui.TextArea(c, &d.input).Label("schedule natural language").Placeholder("每周一上午 9 点跑一下测试").
				Lines(2, 3).ReadOnly(d.busy)
			actionButton(c, actionNeutral, "AI 解析", "parse schedule", "", d.busy || strings.TrimSpace(d.input) == "", func() {
				a.scheduleParse(d)
			})
			scheduleInput(c, "任务名称", &task.Title, d.busy)
			ui.Text(c, "Chat 首条消息")
			ui.TextArea(c, &task.Message).Label("schedule message").Lines(2, 4).ReadOnly(d.busy)
			ui.Row(c).Gap(8).Children(func() {
				for _, preset := range []struct{ label, expression string }{
					{"每 15 分钟", "*/15 * * * *"},
					{"每天 09:00", "0 9 * * *"},
					{"每周一 09:00", "0 9 * * 1"},
				} {
					actionButton(c, actionNeutral, preset.label, "schedule preset "+preset.label, "", d.busy, func() {
						task.Expression = preset.expression
						a.schedulePreview(d)
					})
				}
			})
			scheduleInput(c, "Cron 表达式", &task.Expression, d.busy)
			scheduleInput(c, "时区", &task.Zone, d.busy)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				actionButton(c, actionNeutral, "预览时间", "preview schedule", "", d.busy || strings.TrimSpace(task.Expression) == "", func() {
					a.schedulePreview(d)
				})
				if d.busy {
					ui.Text(c, "处理中…").TextColor(c.Theme().TextMuted)
				}
			})
			if previewOK {
				for _, at := range d.times {
					ui.Text(c, scheduleTime(at, task.Zone)).TextColor(c.Theme().TextMuted)
				}
			}
			ui.Checkbox(c, &task.Bypass, "为这个任务的会话跳过权限确认").Disabled(d.busy)
		})
	})
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if task.ID != "" {
			label := "删除"
			if d.remove {
				label = "确认删除"
			}
			actionButton(c, actionDanger, label, "delete schedule", "", d.busy, func() {
				if d.remove {
					a.scheduleAction(d, "schedule.delete", *task)
				} else {
					d.remove = true
				}
			})
		}
		ui.Spacer(c)
		actionButton(c, actionNeutral, "返回", "back to schedules", "", d.busy, func() { d.task, d.err = nil, "" })
		actionButton(c, actionPrimary, "保存", "save schedule", "", d.busy || !previewOK ||
			strings.TrimSpace(task.Title) == "" || strings.TrimSpace(task.Message) == "", func() {
			a.scheduleAction(d, "schedule.save", *task)
		})
	})
}

func scheduleInput(c *ui.Context, label string, value *string, disabled bool) {
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		ui.Text(c, label)
		ui.TextInput(c, value).Label(label).FillWidth().Disabled(disabled)
	})
}
