package remote

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/host"
	"jijm/internal/schedule"
)

func TestHostSchedulesRPC(t *testing.T) {
	req := request{ID: 1, Method: "schedule.save", Params: json.RawMessage(
		`{"project_id":"project","task":{"expression":"0 9 * * 1","message":"run tests"}}`,
	)}
	c := &conn{codec: plainFrameCodec{}, queue: make(chan []byte, 1), done: make(chan struct{})}
	read := func() response {
		t.Helper()
		select {
		case out := <-c.queue:
			raw, err := c.codec.Open(DirectionS2C, out)
			if err != nil {
				t.Fatal(err)
			}
			var reply response
			if err := json.Unmarshal(raw, &reply); err != nil {
				t.Fatal(err)
			}
			return reply
		case <-time.After(time.Second):
			t.Fatal("missing schedule RPC response")
			return response{}
		}
	}
	h := host.NewLocalHost("test", nil, nil, host.Caps{})
	hostMethods[req.Method](c, h, req)
	if reply := read(); reply.OK || reply.Error == nil || reply.Error.Code != "unsupported" {
		t.Fatalf("unsupported host reply = %+v", reply)
	}
	h.WithSchedules(func(_ context.Context, method string, request host.ScheduleRequest) (host.ScheduleResponse, error) {
		if method != req.Method || request.ProjectID != "project" || request.Task.Message != "run tests" {
			t.Errorf("wrong schedule RPC request: %s %+v", method, request)
		}
		return host.ScheduleResponse{Tasks: []schedule.Task{request.Task}}, nil
	})
	hostMethods[req.Method](c, h, req)
	reply := read()
	if !reply.OK {
		t.Fatalf("schedule RPC failed: %+v", reply)
	}
	raw, err := json.Marshal(reply.Result)
	if err != nil {
		t.Fatal(err)
	}
	var result host.ScheduleResponse
	if err := json.Unmarshal(raw, &result); err != nil || len(result.Tasks) != 1 || result.Tasks[0].Expression != "0 9 * * 1" {
		t.Fatalf("schedule RPC result = %+v, error = %v", result, err)
	}
}
