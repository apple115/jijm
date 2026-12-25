package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/doc"
)

func TestLoadProjectsSynthesizesBotsFromLegacyBot(t *testing.T) {
	store := newMemDocStore()
	store.seedProjects([]Project{{
		ID: "1a2b3c4d", Name: "jijm", Path: "/tmp/jijm", Created: 1762764000,
		Bot: &Bot{ProjectID: "1a2b3c4d", Name: "PM", Instructions: "only dispatch", Created: 1762764000},
	}})
	ctx := context.Background()

	projects, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects %+v", projects)
	}
	project := projects[0]
	if len(project.Bots) != 1 {
		t.Fatalf("Bots = %+v, want the legacy bot synthesized", project.Bots)
	}
	bot := project.Bots[0]
	if bot.Key() != project.ID {
		t.Fatalf("Key() = %q, want the project id %q", bot.Key(), project.ID)
	}
	if bot.ProjectID != project.ID || bot.Name != "PM" ||
		bot.MemoryScope != BotMemoryScopeProject || bot.ProactiveLevel != BotProactiveQuiet {
		t.Fatalf("synthesized bot = %+v", bot)
	}
	if got, ok := projectBot(project); !ok || got.Key() != project.ID {
		t.Fatalf("ProjectBot() = %+v, %v", got, ok)
	}
	if got, ok := botByKey(project, project.ID); !ok || got.Name != "PM" {
		t.Fatalf("BotByKey() = %+v, %v", got, ok)
	}
	if bots, err := ListBots(ctx, store, project.ID); err != nil || len(bots) != 1 {
		t.Fatalf("ListBots = %+v, %v", bots, err)
	}
}

func TestLoadProjectsPrefersBotsOverLegacyBot(t *testing.T) {
	store := newMemDocStore()
	store.seedProjects([]Project{{
		ID: "p1", Name: "jijm", Path: "/tmp/jijm", Created: 1,
		Bots: []Bot{{ID: "p1", ProjectID: "p1", Name: "new", Created: 2}},
		Bot:  &Bot{ProjectID: "p1", Name: "old", Created: 1},
	}})

	projects, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects) != 1 || len(projects[0].Bots) != 1 {
		t.Fatalf("projects = %+v", projects)
	}
	if got := projects[0].Bots[0].Name; got != "new" {
		t.Fatalf("Bots[0].Name = %q, want the authoritative bots list", got)
	}
	if projects[0].Bot == nil || projects[0].Bot.Name != "old" {
		t.Fatalf("the legacy Bot alias must stay readable: %+v", projects[0].Bot)
	}

	_, diags := normalizeProjectBots("p1",
		[]Bot{{ID: "p1", ProjectID: "p1", Name: "new", Created: 2}},
		&Bot{ProjectID: "p1", Name: "old", Created: 1})
	if len(diags) == 0 {
		t.Fatal("a divergent legacy bot must be diagnosed")
	}
}

func TestLoadProjectsNormalizesBotList(t *testing.T) {
	var records []string
	records = append(records, `{"project_id":"p1","name":"Bot","created":5}`)
	records = append(records, `{"id":"bbbbbbbb","project_id":"p1","name":"Bot 3","created":9}`)
	records = append(records, `{"id":"cccccccc","name":"Bot 2","created":7}`)
	records = append(records, `{"project_id":"p1","name":"Bot","created":5}`)
	for i := 0; i < 20; i++ {
		records = append(records, fmt.Sprintf(`{"id":"d%07d","name":"Bot %d","created":%d}`, i, i+4, 20+i))
	}
	var rawBots []Bot
	if err := json.Unmarshal([]byte("["+strings.Join(records, ",")+"]"), &rawBots); err != nil {
		t.Fatal(err)
	}
	store := newMemDocStore()
	store.seedProjects([]Project{{ID: "p1", Name: "jijm", Path: "/tmp/jijm", Created: 1, Bots: rawBots}})

	projects, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	bots := projects[0].Bots
	if len(bots) != projectBotsMax {
		t.Fatalf("Bots = %d records, want the cap %d: %+v", len(bots), projectBotsMax, bots)
	}
	if bots[0].Key() != "p1" {
		t.Fatalf("primary must be first: %+v", bots)
	}
	seen := make(map[string]bool, len(bots))
	for i, bot := range bots {
		if bot.ProjectID != "p1" {
			t.Fatalf("Bots[%d].ProjectID = %q, want the row id filled in", i, bot.ProjectID)
		}
		if bot.MemoryScope != BotMemoryScopeProject || bot.ProactiveLevel != BotProactiveQuiet {
			t.Fatalf("Bots[%d] lost the defaults: %+v", i, bot)
		}
		if seen[bot.Key()] {
			t.Fatalf("duplicate bot key %q in %+v", bot.Key(), bots)
		}
		seen[bot.Key()] = true
		if i > 0 && bots[i-1].Created > bot.Created {
			t.Fatalf("bots are not ordered by Created: %+v", bots)
		}
	}

	if _, diags := normalizeProjectBots("p1", nil, nil); len(diags) != 0 {
		t.Fatalf("an empty row reported diagnostics: %+v", diags)
	}
	normalized, diags := normalizeProjectBots("p1", rawBots, nil)
	if len(normalized) != projectBotsMax {
		t.Fatalf("normalized = %d, want %d", len(normalized), projectBotsMax)
	}
	if len(diags) == 0 {
		t.Fatal("a capped and deduplicated list must be diagnosed")
	}
	_ = core.ProjectsDoc
}

func TestLocalDocsLegacyBotRowWritesBotsOnly(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	op, err := doc.NewOp("workspace", "00112233aabbccdd", 1,
		doc.HLC{MS: 1762764000000}, "project.upsert", json.RawMessage(
			`{"id":"1a2b3c4d","name":"old","path":"/tmp/old","host_id":"00112233aabbccdd",`+
				`"created_at":1762764000000,`+
				`"bot":{"project_id":"1a2b3c4d","name":"PM","created":1762764000}}`))
	if err != nil {
		t.Fatalf("NewOp: %v", err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	before := len(readWorkspaceOpsFile(t, dir))
	projects, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects) != 1 || len(projects[0].Bots) != 1 ||
		projects[0].Bots[0].Key() != "1a2b3c4d" || projects[0].Bots[0].Name != "PM" {
		t.Fatalf("projects = %+v", projects)
	}
	if bots, err := ListBots(ctx, svc, "1a2b3c4d"); err != nil || len(bots) != 1 ||
		bots[0].Key() != "1a2b3c4d" {
		t.Fatalf("ListBots = %+v, %v", bots, err)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("reading a legacy row appended %d op(s)", after-before)
	}

	projects[0].Name = "renamed"
	if err := svc.UpsertProject(projects[0]); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	ops := readWorkspaceOpsFile(t, dir)
	if len(ops) != before+1 {
		t.Fatalf("first write emitted %d ops, want 1", len(ops)-before)
	}
	payload := string(ops[len(ops)-1].Payload)
	if !strings.Contains(payload, `"bots":[`) {
		t.Fatalf("the write carried no bots list: %s", payload)
	}
	if strings.Contains(payload, `"bot":`) {
		t.Fatalf("the write carried the legacy bot field: %s", payload)
	}
	stored := svc.WorkspaceDoc().Projects["1a2b3c4d"]
	if stored == nil || stored.Bot != nil || len(stored.Bots) != 1 ||
		stored.Bots[0].ID != "1a2b3c4d" {
		t.Fatalf("stored row = %+v", stored)
	}
}

func TestLocalDocsProjectUpsertReplacesWholeBotsList(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	if err := svc.UpsertProject(Project{
		ID: "p1", Name: "one", Path: "/tmp/one", Created: 1,
		Bots: []Bot{
			{ID: "p1", ProjectID: "p1", Name: "Bot", Created: 1},
			{ID: "aaaaaaaa", ProjectID: "p1", Name: "Bot 2", Created: 2},
		},
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	projects, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 2 {
		t.Fatalf("Bots = %+v", projects[0].Bots)
	}

	if err := svc.UpsertProject(Project{ID: "p1", Name: "renamed", Path: "/tmp/one"}); err != nil {
		t.Fatalf("UpsertProject rename: %v", err)
	}
	projects, err = LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 2 {
		t.Fatalf("a nil bots list erased the stored one: %+v", projects[0].Bots)
	}

	if err := svc.UpsertProject(Project{ID: "p1", Name: "renamed", Path: "/tmp/one", Bots: []Bot{}}); err != nil {
		t.Fatalf("UpsertProject empty: %v", err)
	}
	projects, err = LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 0 {
		t.Fatalf("an empty bots list did not clear the row: %+v", projects[0].Bots)
	}
}

func TestSameBotListIgnoresOrder(t *testing.T) {
	a := Bot{ID: "a", ProjectID: "p1", Name: "A", Created: 1}
	b := Bot{ID: "b", ProjectID: "p1", Name: "B", Created: 2}
	if !sameBotList([]Bot{a, b}, []Bot{b, a}) {
		t.Fatal("a reordered bot list compared unequal")
	}
	changed := b
	changed.Name = "B2"
	if sameBotList([]Bot{a, b}, []Bot{changed, a}) {
		t.Fatal("a changed bot compared equal")
	}
	if sameBotList([]Bot{a, b}, []Bot{a}) {
		t.Fatal("lists of different lengths compared equal")
	}
}

func TestDefaultBotCarriesPrimaryID(t *testing.T) {
	bot := DefaultBot("p1", time.Unix(10, 0))
	if bot.ID != "p1" || bot.Key() != "p1" {
		t.Fatalf("DefaultBot = %+v", bot)
	}
	if err := bot.Validate(); err != nil {
		t.Fatalf("the default record must validate: %v", err)
	}

	legacy := Bot{ProjectID: "p1", Name: "Bot"}
	if err := legacy.Validate(); err != nil {
		t.Fatalf("a legacy record must validate: %v", err)
	}
	if legacy.Key() != "p1" {
		t.Fatalf("legacy Key() = %q", legacy.Key())
	}
}

func TestBotValidateChecksExplicitID(t *testing.T) {
	base := Bot{ID: "a1b2c3d4", ProjectID: "p1", Name: "Bot 2"}
	if err := base.Validate(); err != nil {
		t.Fatalf("a valid explicit id was rejected: %v", err)
	}

	if primary := (Bot{ID: "p1", ProjectID: "p1", Name: "Bot"}); primary.Validate() != nil {
		t.Fatalf("the primary id was rejected: %v", primary.Validate())
	}
	for _, bad := range []string{"../etc", `a\b`, strings.Repeat("a", botProjectIDMaxLen+1)} {
		bot := base.Clone()
		bot.ID = bad
		if err := bot.Validate(); err == nil {
			t.Fatalf("Validate accepted id %q", bad)
		}
	}

	if err := ValidateBotList("p1", []Bot{
		{ID: "p1", ProjectID: "p1", Name: "Bot"},
		{ID: "a1b2c3d4", ProjectID: "p1", Name: "Bot 2"},
	}); err != nil {
		t.Fatalf("a valid list was rejected: %v", err)
	}
	if err := ValidateBotList("p1", []Bot{
		{ID: "p1", ProjectID: "p1", Name: "Bot"},
		{ProjectID: "p1", Name: "duplicate of the primary"},
	}); err == nil {
		t.Fatal("ValidateBotList accepted a duplicate Key")
	}
	if _, ok, err := BotByKey(context.Background(), newMemDocStore(), "p1", "p1"); err != nil || ok {
		t.Fatalf("BotByKey on an empty store = %v, %v", ok, err)
	}
}
