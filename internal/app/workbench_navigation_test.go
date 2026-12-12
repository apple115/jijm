package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

func TestNewChatReturnsThroughHistory(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	tt.Frame()
	first := a.activeChatID
	if err := tt.Click("new chat"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	tt.Frame()
	second := a.activeChatID
	if second == "" || first == second {
		t.Fatal("no new conversation")
	}
	if err := tt.Click("chat row " + first); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != first {
		t.Fatal("did not return to the original conversation")
	}
	requireSidebarRect(t, tt, "chat row "+second)
}

func TestNewChatDestinations(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	a.projects = append(a.projects, Project{ID: "p2", Name: "jijm-ios", Path: "/code/ios"})
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		openProjectRail(t, tt)
	}
	create := func(label, project string) {
		t.Helper()
		prev, count := a.activeChatID, len(a.chats)
		click(label)
		if len(a.chats) != count+1 || a.activeChatID == prev || a.active().meta.ProjectID != project {
			t.Fatalf("%s: expected one new chat in %q, got %d chats, active %+v", label, project, len(a.chats), a.active().meta)
		}
	}
	click("new chat destinations")
	create(i18n.T("General", "通用对话"), "")
	create("new chat", "")
	create("history new chat p1", "p1")
	click("new chat destinations")
	if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
		saveShot(t, filepath.Join(dir, "destinations.png"), tt)
	}
	create("jijm-ios", "p2")
	create("new chat", "p2")
	create("history new chat p1", "p1")
	create("history new chat general", "")
}

func TestNewChatGeneralFromProjectAsksForHost(t *testing.T) {
	a, tt := workbenchFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	a.remoteHosts = settingsHostManagerForTest(t, testRemoteHostRecord(remoteHostTestID, "VPS"))
	tt.Frame()
	prev, count := a.activeChatID, len(a.chats)
	for _, label := range []string{"new chat destinations", i18n.T("General", "通用对话"), "new chat host option VPS"} {
		if len(a.chats) != count || a.activeChatID != prev {
			t.Fatal("created or switched chats before choosing the host")
		}
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		openProjectRail(t, tt)
	}
	if c := a.active(); len(a.chats) != count+1 || c.meta.ProjectID != "" || c.meta.HostID != remoteHostTestID {
		t.Fatalf("expected a General chat on VPS, got %+v", c.meta)
	}
}

func TestWorkbenchSettingsReturnsToHistory(t *testing.T) {
	a, tt := workbenchFixture(t)
	tt.Frame()
	first := a.activeChatID
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	requireSidebarRect(t, tt, "settings nav notifications")
	a.closeSettings()
	tt.Frame()
	requireSidebarRect(t, tt, "history icon")
	if a.activeChatID != first {
		t.Fatal("settings changed the active chat")
	}
}
