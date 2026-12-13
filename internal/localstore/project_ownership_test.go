package localstore

import (
	"context"
	"encoding/json"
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
	load := func(svc *Service) ([]core.Project, uint64) {
		t.Helper()
		projects, version, err := core.LoadProjects(ctx, svc)
		if err != nil {
			t.Fatal(err)
		}
		return projects, version
	}
	save := func(svc *Service, projects []core.Project, version uint64, base []core.Project) core.SaveResult[core.Project] {
		t.Helper()
		result, err := core.SaveProjects(ctx, svc, projects, version, base)
		if err != nil {
			t.Fatal(err)
		}
		return result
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
	_, version := load(svc)
	save(svc, seed, version, nil)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	base, version := load(svc)
	if len(base) != 3 || !core.SameDocList(seed, base, core.ProjectID, core.SameProject) ||
		!core.SameDocList(seed, svc.ProjectList(), core.ProjectID, core.SameProject) {
		t.Fatalf("project round trip = %+v, projection = %+v", base, svc.ProjectList())
	}
	gotBot, found, err := core.BotByKey(ctx, svc, homeID, botID)
	if err != nil || !found || !core.SameBot(gotBot, bot) {
		t.Fatalf("BotByKey = %+v, %t, %v", gotBot, found, err)
	}
	gotBot.Name = "Updated bot"
	if _, err := core.UpdateBot(ctx, svc, gotBot); err != nil {
		t.Fatal(err)
	}

	// Save a clear against a stale version after an unrelated rename and bot edit.
	remote, remoteVersion := load(svc)
	remote[0].Name = "Renamed"
	save(svc, remote, remoteVersion, nil)
	local := core.CloneProjects(base)
	local[0].OwnerBotID, local[0].OwnerHomeID = "", ""
	result := save(svc, local, version, base)
	if result.Conflicts != 0 {
		t.Fatalf("disjoint saves produced %d conflicts", result.Conflicts)
	}
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	svc = open()
	projects := svc.ProjectList()
	if len(projects) != 3 || projects[0].Name != "Renamed" || projects[0].OwnerBotID != "" || projects[0].OwnerHomeID != "" ||
		projects[1].OwnerBotID != botID || projects[1].OwnerHomeID != homeID || projects[2].ID != homeID ||
		!projects[2].BotHome || projects[2].Path != "" || len(projects[2].Bots) != 1 || projects[2].Bots[0].Name != "Updated bot" {
		t.Fatalf("projects after stale save and reopen = %+v", projects)
	}
	raw, _, err := svc.DocGet(ctx, core.ProjectsDoc)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct{ Projects []map[string]json.RawMessage }
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Projects) != 3 || wire.Projects[0]["owner_bot_id"] != nil || wire.Projects[0]["owner_home_id"] != nil ||
		string(wire.Projects[1]["owner_bot_id"]) != `"deadbeef"` || string(wire.Projects[1]["owner_home_id"]) != `"cafebabe"` ||
		string(wire.Projects[2]["bot_home"]) != "true" || string(wire.Projects[2]["path"]) != `""` {
		t.Fatalf("projects wire document = %s", raw)
	}
}
