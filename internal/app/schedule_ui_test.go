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
	openProjectRail(t, tester)
	if _, ok := tester.Find("project schedules p1"); ok {
		t.Fatal("schedule entry visible on an older host")
	}
	link.hostAPI.Store(host.HostSchedulesAPIVersion)
	a.async = func(fn func()) { fn() }
	a.post = func(fn func()) { fn() }
	tester.Frame()
	if err := tester.Click("project schedules p1"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if a.workbenchPage != pageSchedules {
		t.Fatalf("schedule rail opened page %v, want the schedules page", a.workbenchPage)
	}
	if _, ok := tester.Find("project schedule dialog"); ok {
		t.Fatal("schedules still open a dialog")
	}
	if err := tester.Click("new schedule"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, label := range []string{"schedule natural language", "parse schedule", "schedule message", "Cron expression", "Timezone", "save schedule"} {
		if _, ok := tester.Find(label); !ok {
			t.Errorf("schedule editor is missing %q", label)
		}
	}
}
