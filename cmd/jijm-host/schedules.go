package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/claude"
	"jijm/internal/host"
	"jijm/internal/schedule"
)

func (r *hostRuntime) ownsScheduleProject(id string) bool {
	target, ok := r.hostProject(id)
	return ok && target.On == ""
}

func (r *hostRuntime) scheduleRequest(ctx context.Context, method string, req host.ScheduleRequest) (host.ScheduleResponse, error) {
	req.ProjectID = strings.TrimSpace(req.ProjectID)
	if !r.ownsScheduleProject(req.ProjectID) {
		return host.ScheduleResponse{}, host.ErrUnknownProject
	}
	if method == "schedule.parse" {
		if strings.TrimSpace(req.Text) == "" || len(req.Text) > 16*1024 {
			return host.ScheduleResponse{}, fmt.Errorf("请输入 16 KB 以内的任务描述")
		}
		var result host.ScheduleResponse
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stop := context.AfterFunc(r.ctx, cancel)
		defer stop()
		err := claude.ParseSchedule(ctx, r.settings.ClaudePath, req.Task.Zone, req.Text, &result.Draft)
		return result, err
	}
	if method == "schedule.preview" {
		cron, err := schedule.Parse(req.Task.Expression, req.Task.Zone)
		if err != nil {
			return host.ScheduleResponse{}, err
		}
		var times []time.Time
		now := time.Now()
		for range 3 {
			next := cron.Next(now)
			if next.IsZero() {
				break
			}
			times = append(times, next)
			now = next
		}
		if len(times) == 0 {
			return host.ScheduleResponse{}, fmt.Errorf("此周期没有可用的发起时间")
		}
		return host.ScheduleResponse{Times: times}, nil
	}
	var result host.ScheduleResponse
	var actionErr error
	err := r.callLoop(ctx, func() {
		if actionErr = ctx.Err(); actionErr != nil {
			return
		}
		if !r.ownsScheduleProject(req.ProjectID) {
			actionErr = host.ErrUnknownProject
			return
		}
		switch method {
		case "schedule.list":
		case "schedule.save":
			_, actionErr = r.schedules.Save(req.ProjectID, req.Task, time.Now())
		case "schedule.delete":
			actionErr = r.schedules.Delete(req.ProjectID, req.Task.ID)
		case "schedule.run":
			var task schedule.Task
			task, actionErr = r.schedules.Get(req.ProjectID, req.Task.ID)
			if actionErr == nil {
				actionErr = r.OpenScheduledChat(task.ProjectID, task.Title, task.Message, task.Bypass)
			}
		default:
			actionErr = host.ErrOutdated
		}
		result.Tasks = r.schedules.List(req.ProjectID)
	})
	if err != nil {
		return host.ScheduleResponse{}, err
	}
	return result, actionErr
}

func (r *hostRuntime) dispatchDueSchedules(now time.Time) {
	tasks, err := r.schedules.Due(now, r.ownsScheduleProject)
	if err != nil {
		r.notice("检查定时任务失败："+err.Error(), true)
		return
	}
	for _, task := range tasks {
		if err := r.OpenScheduledChat(task.ProjectID, task.Title, task.Message, task.Bypass); err != nil {
			r.notice(fmt.Sprintf("发起定时任务 %s 失败：%v", task.ID, err), true)
		}
	}
}
