package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/i18n"
	"jijm/internal/remote"
)

func TestBotProjectDialogShowsLocalOwnersAndKeepsCollaboratorAccess(t *testing.T) {
	settingsFile(t)
	a, _ := appWithDocs(newMemDocStore())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "execution-host"}
	a.projects = []Project{
		{ID: "lead-home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "lead", Name: "Lead"}}},
		{ID: "client", Name: "Client", Path: "/code/client", HostID: "execution-host",
			OwnerHomeID: "lead-home", OwnerBotID: "lead",
			Bots: []Bot{{ID: "client", Name: "Client default"}, {ID: "helper", Name: "Helper"}}},
		{ID: "server", Name: "Server", Path: "/code/server"},
		{ID: "remote", Name: "Remote", Path: "/code/remote", HostID: "other-host"},
		{ID: "ssh", Name: "SSH", Path: "/code/ssh", Machine: "ssh"},
	}
	a.projectsLoaded = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	a.openBotProjects("lead-home", "lead")
	tt.Frame()
	for _, label := range []string{"manage bot projects", "bot project client", "bot project server", "change bot owner client", "change bot owner server"} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("project manager is missing %s: %v", label, tt.Texts())
		}
	}
	for _, id := range []string{"lead-home", "remote", "ssh"} {
		if _, ok := tt.Find("bot project " + id); ok {
			t.Fatalf("project manager listed ineligible project %q", id)
		}
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), i18n.T("Current owner: Lead", "当前负责人：Lead")) {
		t.Fatalf("current owner is missing: %v", tt.Texts())
	}
	if err := tt.Click("change bot owner client"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Client default") {
		t.Fatalf("restoration did not name the original default: %v", tt.Texts())
	}
	if a.projects[1].OwnerBotID != "lead" {
		t.Fatal("opening the confirmation changed ownership")
	}

	a.openBotProjects("client", "helper")
	tt.Frame()
	if !tt.HasText(i18n.T("Collaborator", "协作者")) {
		t.Fatalf("original project access is missing: %v", tt.Texts())
	}
	if err := tt.Click("change bot owner client"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	words := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(words, i18n.T("Transfer ownership", "转移所有权")) ||
		!strings.Contains(words, i18n.T("from Lead to Helper", "从 Lead 转给 Helper")) {
		t.Fatalf("transfer did not identify both Bots: %v", tt.Texts())
	}
}

func TestStandaloneBotRemainsVisibleWithoutAProject(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "lead-home", Name: "Lead storage", BotHome: true, Bots: []Bot{{ID: "lead", Name: "Lead"}}}}
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()
	if _, ok := tt.Find("bot row Lead"); !ok {
		t.Fatalf("standalone Bot is missing from history: %v", tt.Texts())
	}
	if _, ok := tt.Find("history project lead-home"); ok {
		t.Fatal("standalone storage appears as a project in history")
	}
	if err := tt.Click("bot row Lead"); err != nil {
		t.Fatal(err)
	}
}

func TestStandaloneBotCreationInCompactSidebarWithNoProjects(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.sidebarCollapsed = true
	tt := ui.NewTester(a.View, float32(1512), float32(960))
	tt.Frame()
	for _, label := range []string{"workbench project switcher", "sidebar new standalone bot"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if _, ok := tt.Find("new bot name"); !ok {
		t.Fatalf("standalone creation form did not open: %v", tt.Texts())
	}
	if a.newBotDialog.projectID != "" {
		t.Fatalf("standalone creation selected project %q", a.newBotDialog.projectID)
	}
}
