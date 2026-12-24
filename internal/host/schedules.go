package host

import (
	"context"
	"jijm/internal/model"
)

type ScheduleRequest = model.ScheduleRequest

type ScheduleResponse = model.ScheduleResponse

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
