package app

import (
	"testing"

	"jijm/internal/host"
)

func TestScheduleEditorOpensFromProjectRail(t *testing.T) {
	a, tester := workbenchFixture(t)
	a.projects[0].HostID = "schedule-host"
	link := &remoteChatLink{}
	a.remoteChats = map[string]*remoteChatLink{"schedule-host": link}
	link.hostAPI.Store(host.HostSchedulesAPIVersion - 1)
	link.hostDomains.Store(host.DomainSchedules)
	tester.Frame()
	if _, ok := tester.Find("project schedules"); ok {
		t.Fatal("schedule entry visible on an older host")
	}
	link.hostAPI.Store(host.HostSchedulesAPIVersion)
	a.async = func(fn func()) { fn() }
	a.post = func(fn func()) { fn() }
	tester.Frame()
	if err := tester.Click("project schedules"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if a.workbenchPage != pageSchedules {
		t.Fatalf("schedule rail opened page %v, want the schedules page", a.workbenchPage)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[a.workbenchActiveTab]); got != "定时任务" {
		t.Fatalf("schedule tab = %q, want 定时任务", got)
	}
	if _, ok := tester.Find("project schedule dialog"); ok {
		t.Fatal("schedules still open a dialog")
	}
	if err := tester.Click("new schedule"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, label := range []string{"schedule natural language", "parse schedule", "schedule message", "Cron 表达式", "时区", "save schedule"} {
		if _, ok := tester.Find(label); !ok {
			t.Errorf("schedule editor is missing %q", label)
		}
	}
}
