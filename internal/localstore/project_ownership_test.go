package localstore

import (
	"context"
	"testing"
	"time"

	"jijm/internal/core"
)

func TestProjectOwnershipRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		svc, err := OpenService(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		return svc
	}
	const homeID, botID = "cafebabe", "deadbeef"
	bot := core.DefaultBot(homeID, time.Unix(100, 0))
	bot.ID, bot.Name = botID, "Existing bot"
	seed := []core.Project{
		{ID: "01234567", Name: "One", Path: "/work/one", OwnerBotID: botID, OwnerHomeID: homeID},
		{ID: "89abcdef", Name: "Two", Path: "/work/two", OwnerBotID: botID, OwnerHomeID: homeID},
		{ID: homeID, Name: "Bot home", BotHome: true, Bots: []core.Bot{bot}},
	}
	svc := open()
	for _, p := range seed {
		if err := svc.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	loaded, err := core.LoadProjects(ctx, svc)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 3 || len(svc.ProjectList()) != 3 {
		t.Fatalf("project round trip = %+v, projection = %+v", loaded, svc.ProjectList())
	}
	gotBot, found, err := core.BotByKey(ctx, svc, homeID, botID)
	if err != nil || !found || !core.SameBot(gotBot, bot) {
		t.Fatalf("BotByKey = %+v, %t, %v", gotBot, found, err)
	}
	gotBot.Name = "Updated bot"
	if _, err := core.UpdateBot(ctx, svc, gotBot); err != nil {
		t.Fatal(err)
	}

	renamed := loaded[0]
	renamed.Name = "Renamed"
	if err := svc.UpsertProject(renamed); err != nil {
		t.Fatal(err)
	}
	cleared := renamed
	cleared.OwnerBotID, cleared.OwnerHomeID = "", ""
	if err := svc.UpsertProject(cleared); err != nil {
		t.Fatal(err)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	projects := svc.ProjectList()
	if len(projects) != 3 || projects[0].Name != "Renamed" || projects[0].OwnerBotID != "" || projects[0].OwnerHomeID != "" ||
		projects[1].OwnerBotID != botID || projects[1].OwnerHomeID != homeID || projects[2].ID != homeID ||
		!projects[2].BotHome || projects[2].Path != "" || len(projects[2].Bots) != 1 || projects[2].Bots[0].Name != "Updated bot" {
		t.Fatalf("projects after update and reopen = %+v", projects)
	}
}
