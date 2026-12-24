package host

import (
	"context"
	"jijm/internal/model"
	"time"
)

type ScheduleRequest struct {
	ProjectID string     `json:"project_id"`
	Task      model.Task `json:"task,omitempty"`
	Text      string     `json:"text,omitempty"`
}

type ScheduleResponse struct {
	Tasks []model.Task `json:"tasks,omitempty"`
	Draft model.Draft  `json:"draft,omitempty"`
	Times []time.Time  `json:"times,omitempty"`
}

type ScheduleHandler func(context.Context, string, ScheduleRequest) (ScheduleResponse, error)

type ScheduleHost interface {
	Schedule(context.Context, string, ScheduleRequest) (ScheduleResponse, error)
}

func (h *LocalHost) WithSchedules(handler ScheduleHandler) *LocalHost {
	h.schedules = handler
	if handler != nil {
		h.caps.Domains |= DomainSchedules
	}
	return h
}

func (h *LocalHost) Schedule(ctx context.Context, method string, request ScheduleRequest) (ScheduleResponse, error) {
	if h.schedules == nil {
		return ScheduleResponse{}, ErrOutdated
	}
	return h.schedules(ctx, method, request)
}
