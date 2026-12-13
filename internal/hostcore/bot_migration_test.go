package hostcore

import (
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
)

func seedLegacyProjectBots(t *testing.T, docs *localstore.Service) (core.Project, core.Project) {
	t.Helper()
	device := docs.DeviceID()
	now := time.Now()
	primary := core.Bot{ID: "p1", ProjectID: "p1", Name: "PM", Instructions: "ship", Created: now.Unix()}
	extra := core.Bot{ID: "e1", ProjectID: "p1", Name: "Reviewer", Created: now.Unix()}
	p1 := core.Project{ID: "p1", Name: "Client", Path: t.TempDir(), HostID: device, Created: now.Unix(), Bots: []core.Bot{primary, extra}}
	if err := docs.UpsertProject(p1); err != nil {
		t.Fatal(err)
	}
	p2 := core.Project{ID: "p2", Name: "API", Path: t.TempDir(), HostID: device, Created: now.Unix()}
	if err := docs.UpsertProject(p2); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []core.Chat{
		{ID: "aaaa0001", Title: "PM", ProjectID: "p1", Role: core.ChatRoleBot, BotID: "p1", HostID: device, Mode: "auto", Created: now.Unix(), Updated: now.UnixMilli()},
		{ID: "aaaa0002", Title: "Reviewer", ProjectID: "p1", Role: core.ChatRoleBot, BotID: "e1", HostID: device, Mode: "auto", Created: now.Unix(), Updated: now.UnixMilli()},
		{ID: "bbbb0001", Title: "Login", ProjectID: "p1", Role: core.ChatRoleWork, BotID: "p1", HostID: device, Mode: "auto", Created: now.Unix(), Updated: now.UnixMilli()},
		{ID: "bbbb0002", Title: "Review", ProjectID: "p1", Role: core.ChatRoleWork, BotID: "e1", HostID: device, Mode: "auto", Created: now.Unix(), Updated: now.UnixMilli()},
	} {
		if err := docs.CreateChatRow(chat); err != nil {
			t.Fatal(err)
		}
	}
	return p1, p2
}

func projectByID(t *testing.T, docs *localstore.Service, id string) core.Project {
	t.Helper()
	for _, project := range docs.ProjectList() {
		if project.ID == id {
			return project
		}
	}
	t.Fatalf("project %q not found", id)
	return core.Project{}
}

func chatByID(t *testing.T, docs *localstore.Service, id string) core.Chat {
	t.Helper()
	meta, ok := docs.ChatMeta(id)
	if !ok {
		t.Fatalf("chat %q not found", id)
	}
	return meta
}

func TestMigrateProjectBotsToStandaloneHomes(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	seedLegacyProjectBots(t, docs)

	migrated, err := MigrateProjectBots(docs)
	if err != nil {
		t.Fatal(err)
	}
	if migrated != 2 {
		t.Fatalf("migrated %d bots, want 2", migrated)
	}

	client := projectByID(t, docs, "p1")
	if len(client.Bots) != 0 || client.Bot != nil {
		t.Fatalf("project still owns bots: %+v", core.ProjectBots(client))
	}
	primaryHome := botHomeIDFor("p1", "p1")
	extraHome := botHomeIDFor("p1", "e1")
	if client.OwnerHomeID != primaryHome || client.OwnerBotID != "p1" {
		t.Fatalf("owner = %s/%s, want %s/p1", client.OwnerHomeID, client.OwnerBotID, primaryHome)
	}
	if got := projectByID(t, docs, primaryHome); !got.BotHome || got.HostID != docs.DeviceID() ||
		len(core.ProjectBots(got)) != 1 || core.ProjectBots(got)[0].Name != "PM" ||
		core.ProjectBots(got)[0].ProjectID != primaryHome {
		t.Fatalf("primary home = %+v", got)
	}
	if got := projectByID(t, docs, extraHome); !got.BotHome || len(core.ProjectBots(got)) != 1 ||
		core.ProjectBots(got)[0].Name != "Reviewer" {
		t.Fatalf("extra home = %+v", got)
	}
	if got := projectByID(t, docs, "p2"); got.BotHome || len(core.ProjectBots(got)) != 0 ||
		got.OwnerHomeID != "" || got.OwnerBotID != "" {
		t.Fatalf("unassigned project changed: %+v", got)
	}

	primaryChat := chatByID(t, docs, "aaaa0001")
	if primaryChat.ProjectID != primaryHome || primaryChat.BotID != "p1" || primaryChat.HostID != docs.DeviceID() {
		t.Fatalf("primary bot chat = %+v", primaryChat)
	}
	extraChat := chatByID(t, docs, "aaaa0002")
	if extraChat.ProjectID != extraHome || extraChat.BotID != "e1" {
		t.Fatalf("extra bot chat = %+v", extraChat)
	}
	work := chatByID(t, docs, "bbbb0001")
	if work.ProjectID != "p1" || work.BotID != "p1" || work.ParentChat != "aaaa0001" {
		t.Fatalf("primary work chat = %+v", work)
	}
	extraWork := chatByID(t, docs, "bbbb0002")
	if extraWork.ProjectID != "p1" || extraWork.BotID != "e1" || extraWork.ParentChat != "aaaa0002" {
		t.Fatalf("extra work chat = %+v", extraWork)
	}

	again, err := MigrateProjectBots(docs)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("second migration reported %d bots", again)
	}
	homes := 0
	for _, project := range docs.ProjectList() {
		if project.BotHome {
			homes++
		}
	}
	if homes != 2 {
		t.Fatalf("homes after second migration = %d", homes)
	}
}

func TestMigrateProjectBotsKeepsExistingOwnerAndChatLink(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	seedLegacyProjectBots(t, docs)
	if _, err := MigrateProjectBots(docs); err != nil {
		t.Fatal(err)
	}
	other := projectByID(t, docs, "p2")
	other.OwnerHomeID, other.OwnerBotID = "p1", "e1"
	if err := docs.UpsertProject(other); err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateProjectBots(docs); err != nil {
		t.Fatal(err)
	}
	if got := projectByID(t, docs, "p2"); got.OwnerHomeID != botHomeIDFor("p1", "e1") || got.OwnerBotID != "e1" {
		t.Fatalf("existing owner was not remapped: %+v", got)
	}
}
