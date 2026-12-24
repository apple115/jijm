package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
	"strings"
	"time"
)

func hostSchedule(c *conn, h core.HostPort, req request) {
	var params model.ScheduleRequest
	if err := decodeParams(req.Params, &params); err != nil || strings.TrimSpace(params.ProjectID) == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	schedules, ok := h.(core.ScheduleHost)
	if !ok || !h.Caps().HasSchedules() {
		c.respondError(req.ID, "unsupported", "schedules unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		result, err := schedules.Schedule(ctx, req.Method, params)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}
