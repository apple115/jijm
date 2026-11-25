package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"jijm/internal/doc"
)

// legacyBotProjectDoc is a projects document written before multi-bot: the
// project row carries one bot in the legacy `bot` field and no `bots` list.
const legacyBotProjectDoc = `{"projects":[{"id":"1a2b3c4d","name":"jijm",` +
	`"path":"/tmp/jijm","created":1762764000,` +
	`"bot":{"project_id":"1a2b3c4d","name":"PM","instructions":"only dispatch",` +
	`"created":1762764000}}]}`

// TestLoadProjectsSynthesizesBotsFromLegacyBot is the read migration: a row
// with only `bot` reads as a one-element `Bots` list whose Key is the project
// id, the record is normalized with the defaults, and the read writes nothing
// back.
func TestLoadProjectsSynthesizesBotsFromLegacyBot(t *testing.T) {
	store := newMemDocStore()
	store.setRaw(ProjectsDoc, legacyBotProjectDoc, 3)
	ctx := context.Background()

	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if version != 3 || len(projects) != 1 {
		t.Fatalf("version %d projects %+v", version, projects)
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

	// Reading is not a migration: the stored document is byte for byte what
	// it was.
	stored, _, err := store.DocGet(ctx, ProjectsDoc)
	if err != nil {
		t.Fatalf("DocGet: %v", err)
	}
	if string(stored) != legacyBotProjectDoc {
		t.Fatalf("read rewrote the document:\n%s\nwant\n%s", stored, legacyBotProjectDoc)
	}
}

// TestLoadProjectsPrefersBotsOverLegacyBot pins the conflict rule: when a row
// carries both shapes, `bots` wins, the legacy `bot` stays readable, and the
// divergence is reported as a diagnostic.
func TestLoadProjectsPrefersBotsOverLegacyBot(t *testing.T) {
	store := newMemDocStore()
	store.setRaw(ProjectsDoc, `{"projects":[{"id":"p1","name":"jijm","path":"/tmp/jijm",`+
		`"created":1,"bots":[{"id":"p1","project_id":"p1","name":"new","created":2}],`+
		`"bot":{"project_id":"p1","name":"old","created":1}}]}`, 1)

	projects, _, err := LoadProjects(context.Background(), store)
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

// TestLoadProjectsNormalizesBotList covers dedupe, ordering, project id fill,
// defaults and the 16 record cap.
func TestLoadProjectsNormalizesBotList(t *testing.T) {
	var records []string
	// A duplicate of the primary, written twice, plus out-of-order new bots.
	records = append(records, `{"project_id":"p1","name":"Bot","created":5}`)
	records = append(records, `{"id":"bbbbbbbb","project_id":"p1","name":"Bot 3","created":9}`)
	records = append(records, `{"id":"cccccccc","name":"Bot 2","created":7}`)
	records = append(records, `{"project_id":"p1","name":"Bot","created":5}`)
	for i := 0; i < 20; i++ {
		records = append(records, fmt.Sprintf(`{"id":"d%07d","name":"Bot %d","created":%d}`, i, i+4, 20+i))
	}
	raw := `{"projects":[{"id":"p1","name":"jijm","path":"/tmp/jijm","created":1,"bots":[` +
		strings.Join(records, ",") + `]}]}`
	store := newMemDocStore()
	store.setRaw(ProjectsDoc, raw, 1)

	projects, _, err := LoadProjects(context.Background(), store)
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
		if i == 0 {
			continue
		}
		if bots[i-1].Created > bot.Created {
			t.Fatalf("bots are not ordered by Created: %+v", bots)
		}
	}

	if _, diags := normalizeProjectBots("p1", nil, nil); len(diags) != 0 {
		t.Fatalf("an empty row reported diagnostics: %+v", diags)
	}
	var rawBots []Bot
	if err := json.Unmarshal([]byte("["+strings.Join(records, ",")+"]"), &rawBots); err != nil {
		t.Fatal(err)
	}
	normalized, diags := normalizeProjectBots("p1", rawBots, nil)
	if len(normalized) != projectBotsMax {
		t.Fatalf("normalized = %d, want %d", len(normalized), projectBotsMax)
	}
	if len(diags) == 0 {
		t.Fatal("a capped and deduplicated list must be diagnosed")
	}
}

// TestSaveProjectsWritesOnlyBots is the write rule: the legacy `bot` alias is
// cleared before marshal, so a document that had `bot` gains `bots` and loses
// `bot` on the first write.
func TestSaveProjectsWritesOnlyBots(t *testing.T) {
	store := newMemDocStore()
	store.setRaw(ProjectsDoc, legacyBotProjectDoc, 3)
	ctx := context.Background()
	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	projects[0].Name = "renamed"
	if _, err := SaveProjects(ctx, store, projects, version, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	raw, _, err := store.DocGet(ctx, ProjectsDoc)
	if err != nil {
		t.Fatalf("DocGet: %v", err)
	}
	if strings.Contains(string(raw), `"bot":`) {
		t.Fatalf("the legacy bot field was written back: %s", raw)
	}
	if !strings.Contains(string(raw), `"bots":[`) {
		t.Fatalf("the bots list was not written: %s", raw)
	}
	var decoded struct {
		Projects []struct {
			Bots []Bot `json:"bots"`
			Bot  *Bot  `json:"bot"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Projects) != 1 || len(decoded.Projects[0].Bots) != 1 ||
		decoded.Projects[0].Bot != nil {
		t.Fatalf("written row = %+v", decoded.Projects)
	}
	if got := decoded.Projects[0].Bots[0]; got.ID != "1a2b3c4d" {
		t.Fatalf("the primary was written without an explicit id: %+v", got)
	}
}

// TestLocalDocsLegacyBotRowWritesBotsOnly is the same migration through the
// production document service: a legacy row reads as one bot, reading appends
// no op, and the first write emits one project.upsert carrying `bots` and no
// `bot`, clearing the stored alias in the same op.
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
	projects, version, err := LoadProjects(ctx, svc)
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
	if _, err := SaveProjects(ctx, svc, projects, version, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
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

// TestLocalDocsProjectUpsertReplacesWholeBotsList pins the pointer rule: nil
// leaves the list alone, a non-nil list replaces it, and an empty list means
// the project has no bots.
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
	projects, _, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 2 {
		t.Fatalf("Bots = %+v", projects[0].Bots)
	}

	// nil means "leave the stored list alone": a name-only edit keeps both.
	if err := svc.UpsertProject(Project{ID: "p1", Name: "renamed", Path: "/tmp/one"}); err != nil {
		t.Fatalf("UpsertProject rename: %v", err)
	}
	projects, _, err = LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 2 {
		t.Fatalf("a nil bots list erased the stored one: %+v", projects[0].Bots)
	}

	// A non-nil empty list removes every bot.
	if err := svc.UpsertProject(Project{ID: "p1", Name: "renamed", Path: "/tmp/one", Bots: []Bot{}}); err != nil {
		t.Fatalf("UpsertProject empty: %v", err)
	}
	projects, _, err = LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects[0].Bots) != 0 {
		t.Fatalf("an empty bots list did not clear the row: %+v", projects[0].Bots)
	}
}

// TestMergeProjectsBotLists pins the three-way merge on bot lists: a reorder
// alone is not a conflict, each side's addition survives, and a same-bot
// change on both sides resolves to the remote copy with a conflict.
func TestMergeProjectsBotLists(t *testing.T) {
	primary := Bot{ID: "p1", ProjectID: "p1", Name: "Bot", Created: 1}
	bot2 := Bot{ID: "b2b2b2b2", ProjectID: "p1", Name: "Bot 2", Created: 2}
	bot3 := Bot{ID: "c3c3c3c3", ProjectID: "p1", Name: "Bot 3", Created: 3}
	project := func(name string, bots ...Bot) Project {
		return Project{ID: "p1", Name: name, Path: "/tmp/p1", Created: 1, Bots: bots}
	}

	// Reorder only: base and remote hold the same list, the local one is
	// reversed. The merge keeps the local order and reports no conflict.
	merged, conflicts := mergeProjects(
		[]Project{project("one", primary, bot2)},
		[]Project{project("one", bot2, primary)},
		[]Project{project("one", primary, bot2)})
	if conflicts != 0 {
		t.Fatalf("a bot reorder counted %d conflict(s)", conflicts)
	}
	if len(merged) != 1 || !sameBotList(merged[0].Bots, []Bot{primary, bot2}) {
		t.Fatalf("merged bots = %+v", merged)
	}

	// Each side adds one bot: both additions survive.
	merged, conflicts = mergeProjects(
		[]Project{project("one", primary)},
		[]Project{project("one", primary, bot2)},
		[]Project{project("one", primary, bot3)})
	if conflicts != 0 {
		t.Fatalf("one addition per side counted %d conflict(s)", conflicts)
	}
	if len(merged) != 1 {
		t.Fatalf("merged = %+v", merged)
	}
	keys := make(map[string]bool, len(merged[0].Bots))
	for _, bot := range merged[0].Bots {
		keys[bot.Key()] = true
	}
	for _, want := range []string{"p1", "b2b2b2b2", "c3c3c3c3"} {
		if !keys[want] {
			t.Fatalf("bot %q was dropped from %+v", want, merged[0].Bots)
		}
	}

	// Both sides change the same bot: the remote copy wins.
	remoteEdit := bot2
	remoteEdit.Name = "remote"
	localEdit := bot2
	localEdit.Name = "local"
	merged, conflicts = mergeProjects(
		[]Project{project("one", primary, bot2)},
		[]Project{project("one", primary, localEdit)},
		[]Project{project("one", primary, remoteEdit)})
	if conflicts != 1 {
		t.Fatalf("both-sided bot edit counted %d conflict(s)", conflicts)
	}
	if len(merged) != 1 || !sameBotList(merged[0].Bots, []Bot{primary, remoteEdit}) {
		t.Fatalf("merged bots = %+v, want the remote copy", merged)
	}

	// A local deletion is not resurrected by a remote edit.
	merged, conflicts = mergeProjects(
		[]Project{project("one", primary, bot2)},
		[]Project{project("one", primary)},
		[]Project{project("one", primary, remoteEdit)})
	if conflicts != 1 {
		t.Fatalf("delete-vs-edit counted %d conflict(s)", conflicts)
	}
	if len(merged) != 1 || !sameBotList(merged[0].Bots, []Bot{primary, remoteEdit}) {
		t.Fatalf("merged bots = %+v, want the remote edit", merged)
	}

	// A project field change still conflicts: the remote name wins.
	merged, conflicts = mergeProjects(
		[]Project{project("one", primary)},
		[]Project{project("local", primary)},
		[]Project{project("remote", primary)})
	if conflicts != 1 || merged[0].Name != "remote" {
		t.Fatalf("merged = %+v conflicts %d", merged, conflicts)
	}
}

// TestSameBotListIgnoresOrder pins the list equality the project comparison
// uses: same keys and fields in any order are equal; a field change is not.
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

// TestDefaultBotCarriesPrimaryID pins the write shape: the project's default
// bot stores an explicit id equal to the project id.
func TestDefaultBotCarriesPrimaryID(t *testing.T) {
	bot := DefaultBot("p1", time.Unix(10, 0))
	if bot.ID != "p1" || bot.Key() != "p1" {
		t.Fatalf("DefaultBot = %+v", bot)
	}
	if err := bot.Validate(); err != nil {
		t.Fatalf("the default record must validate: %v", err)
	}
	// The legacy record has no explicit id and still validates, with Key
	// falling back to the project id.
	legacy := Bot{ProjectID: "p1", Name: "Bot"}
	if err := legacy.Validate(); err != nil {
		t.Fatalf("a legacy record must validate: %v", err)
	}
	if legacy.Key() != "p1" {
		t.Fatalf("legacy Key() = %q", legacy.Key())
	}
}

// TestBotValidateChecksExplicitID is the write gate for the new identity: an
// explicit id must be usable as a directory name, and a project's list may not
// repeat a Key.
func TestBotValidateChecksExplicitID(t *testing.T) {
	base := Bot{ID: "a1b2c3d4", ProjectID: "p1", Name: "Bot 2"}
	if err := base.Validate(); err != nil {
		t.Fatalf("a valid explicit id was rejected: %v", err)
	}
	// The primary's explicit id equals the project id, which is valid.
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
