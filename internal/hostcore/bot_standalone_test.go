package hostcore

import (
	"testing"

	"jijm/internal/core"
)

func TestCreateStandaloneBotHasAHomeAndChat(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	result, err := rt.CreateProjectBot("", "Lead", "coordinate", "model")
	if err != nil {
		t.Fatal(err)
	}
	if result.ProjectID == "" || result.ProjectID != result.BotID || result.ChatID == "" {
		t.Fatalf("created = %+v", result)
	}
	home := projectByID(t, docs, result.ProjectID)
	if !home.BotHome || home.Path != "" || home.HostID != docs.DeviceID() {
		t.Fatalf("home = %+v", home)
	}
	bots := core.ProjectBots(home)
	if len(bots) != 1 || bots[0].Key() != result.BotID || bots[0].ProjectID != result.ProjectID ||
		bots[0].Name != "Lead" || bots[0].Instructions != "coordinate" {
		t.Fatalf("home bots = %+v", bots)
	}
	chat := chatByID(t, docs, result.ChatID)
	if chat.ProjectID != result.ProjectID || chat.Role != core.ChatRoleBot ||
		chat.BotID != result.BotID || chat.HostID != docs.DeviceID() {
		t.Fatalf("bot chat = %+v", chat)
	}
	if got := core.BotProjects(docs.ProjectList(), result.ProjectID, result.BotID); len(got) != 0 {
		t.Fatalf("new bot already owns projects: %+v", got)
	}
}

func TestCreateStandaloneBotAssignsOnlyAnUnownedProject(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	project := core.Project{ID: "p1", Name: "Client", Path: t.TempDir(), Created: 1}
	if err := docs.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	result, err := rt.CreateProjectBot("p1", "Lead", "", "")
	if err != nil {
		t.Fatal(err)
	}
	got := projectByID(t, docs, "p1")
	if got.OwnerHomeID != result.ProjectID || got.OwnerBotID != result.BotID {
		t.Fatalf("owner = %s/%s, want %s/%s", got.OwnerHomeID, got.OwnerBotID, result.ProjectID, result.BotID)
	}
	if _, err := rt.CreateProjectBot("p1", "Other", "", ""); err == nil {
		t.Fatal("assigned an already owned project")
	}
}

func TestSetBotOwnerTransfersAndClears(t *testing.T) {
	docs := openBotRuntimeTestDocs(t)
	for _, project := range []core.Project{
		{ID: "p1", Name: "Client", Path: t.TempDir(), Created: 1},
		{ID: "p2", Name: "API", Path: t.TempDir(), Created: 1},
	} {
		if err := docs.UpsertProject(project); err != nil {
			t.Fatal(err)
		}
	}
	rt := NewBotRuntime(BotRuntimeConfig{Docs: docs})
	lead, err := rt.CreateProjectBot("", "Lead", "", "")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := rt.CreateProjectBot("", "Helper", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.SetBotOwner("p1", lead.ProjectID, lead.BotID); err != nil {
		t.Fatal(err)
	}
	if got := projectByID(t, docs, "p1"); got.OwnerHomeID != lead.ProjectID || got.OwnerBotID != lead.BotID {
		t.Fatalf("p1 owner = %s/%s", got.OwnerHomeID, got.OwnerBotID)
	}
	if _, err := rt.SetBotOwner("p1", helper.ProjectID, helper.BotID); err != nil {
		t.Fatal(err)
	}
	if got := projectByID(t, docs, "p1"); got.OwnerHomeID != helper.ProjectID {
		t.Fatalf("transfer did not land: %+v", got)
	}
	if _, err := rt.SetBotOwner("p1", "", ""); err != nil {
		t.Fatal(err)
	}
	if got := projectByID(t, docs, "p1"); got.OwnerHomeID != "" || got.OwnerBotID != "" {
		t.Fatalf("clear did not land: %+v", got)
	}
	if _, err := rt.SetBotOwner("p2", lead.ProjectID, "missing"); err == nil {
		t.Fatal("accepted an unknown bot")
	}
	if _, err := rt.SetBotOwner("missing", lead.ProjectID, lead.BotID); err == nil {
		t.Fatal("accepted an unknown project")
	}
}
