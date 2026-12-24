package app

import (
	"context"
	"jijm/internal/host"
	"jijm/internal/i18n"
	"jijm/internal/schedule"
	"os"
	"strings"
	"time"
)

// scheduleTask, scheduleRequest and scheduleResponse alias the schedule and
// host wire types so schedule_ui.go (a mygo/ui file) names only the aliases;
// the concrete imports live here in a non-UI controller file.
type scheduleTask = schedule.Task
type scheduleRequest = host.ScheduleRequest
type scheduleResponse = host.ScheduleResponse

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
