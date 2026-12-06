package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/diag"
	"jijm/internal/host"
	"jijm/internal/localstore"
	"jijm/internal/mobilehost"
	"jijm/internal/schedule"
)

func TestSchedulesDispatchNewProjectChatAndAdvance(t *testing.T) {
	root := t.TempDir()
	docs, err := localstore.OpenService(root)
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	for _, p := range []core.Project{
		{ID: "project", Name: "Project", Path: root},
		{ID: "remote", Name: "Remote", Path: root, HostID: "peer-host"},
	} {
		if err := docs.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &hostRuntime{ctx: ctx, loop: core.NewLoop(128), logs: diag.NewLogger(io.Discard), counters: diag.NewRegistry(), docs: docs}
	path := filepath.Join(root, "schedules.json")
	r.schedules, err = schedule.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r.ChatRuntime = mobilehost.NewChatRuntime(mobilehost.SessionConfig{
		Context: ctx, Docs: docs, Post: r.post, Cwd: root, ClaudePath: filepath.Join(root, "missing"),
	})
	parser := filepath.Join(root, "parse-schedule")
	if err := os.WriteFile(parser, []byte(`#!/bin/sh
payload=$(cat)
case "$payload" in
  *Asia/Shanghai*每周一上午*) ;;
  *) exit 1 ;;
esac
cat <<'JSON'
{"result":"{\"title\":\"Tests\",\"expression\":\"0 9 * * 1\",\"message\":\"run the tests\"}"}
JSON
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_CLAUDE", parser)
	parsed, err := r.scheduleRequest(ctx, "schedule.parse", host.ScheduleRequest{
		ProjectID: "project", Task: schedule.Task{Zone: "Asia/Shanghai"}, Text: "每周一上午 9 点 run the tests",
	})
	if err != nil || parsed.Draft.Expression != "0 9 * * 1" || parsed.Draft.Message != "run the tests" {
		t.Fatalf("parse result = %+v, error = %v", parsed, err)
	}
	t.Setenv("JIJM_CLAUDE", filepath.Join(root, "missing"))
	go r.loop.Run()
	defer func() {
		_ = r.callLoop(t.Context(), r.ChatRuntime.Stop)
		cancel()
		r.loop.Stop()
	}()
	call := func(action string, task schedule.Task) host.ScheduleResponse {
		t.Helper()
		result, err := r.scheduleRequest(ctx, "schedule."+action, host.ScheduleRequest{ProjectID: "project", Task: task})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	_, err = r.scheduleRequest(ctx, "schedule.list", host.ScheduleRequest{ProjectID: "remote"})
	if !errors.Is(err, host.ErrUnknownProject) {
		t.Fatalf("non-owning host = %v", err)
	}
	task := schedule.Task{Title: "Tests", Message: "run the tests", Expression: "* * * * *", Zone: "UTC", Enabled: true}
	if times := call("preview", task).Times; len(times) != 3 || times[1].Sub(times[0]) != time.Minute {
		t.Fatalf("unexpected preview: %v", times)
	}
	saved := call("save", task).Tasks[0]
	if tasks := call("run", saved).Tasks; len(tasks) != 1 || !tasks[0].Next.Equal(saved.Next) {
		t.Fatalf("manual dispatch changed schedule: %v", tasks)
	}
	if err := r.callLoop(ctx, func() {
		r.dispatchDueSchedules(saved.Next)
		r.dispatchDueSchedules(saved.Next)
		r.dispatchDueSchedules(saved.Next.Add(time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	chats := docs.ChatList()
	if len(chats) != 3 {
		t.Fatalf("got %d chats, want 3", len(chats))
	}
	for _, chat := range chats {
		if chat.ProjectID != "project" || chat.Title != "Tests" || chat.Mode != "auto" {
			t.Fatalf("wrong chat placement or settings: %+v", chat)
		}
		items, err := docs.LoadChatItems(chat.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(items) == 0 || items[0].Kind != core.ChatUser || items[0].Text != "run the tests" {
			t.Fatalf("wrong first message: %+v", items)
		}
	}
	reopened, err := schedule.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	task, err = reopened.Get("project", saved.ID)
	if err != nil || !task.Next.Equal(saved.Next.Add(2*time.Minute)) {
		t.Fatalf("persisted next = %v, error = %v", task.Next, err)
	}
}
