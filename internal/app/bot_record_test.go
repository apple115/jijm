package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestLoadChatsDefaultsLegacyRole is the no-migration rule: a chat written
// before roles existed reads as a user chat, an unknown role stays a user
// chat, and a role this build does know survives the read.
func TestLoadChatsDefaultsLegacyRole(t *testing.T) {
	store := &chatDocStore{
		version: 2,
		value: json.RawMessage(`{"chats":[
			{"id":"abcdef01","title":"legacy"},
			{"id":"abcdef02","title":"pm","role":"bot","bot_id":"12345678"},
			{"id":"abcdef03","title":"work","role":"work","parent_chat":"ABCDEF02"},
			{"id":"abcdef04","title":"odd","role":"hacker"}
		]}`),
	}
	chats, version, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if version != 2 || len(chats) != 4 {
		t.Fatalf("version %d chats %+v", version, chats)
	}
	if chats[0].Role != "" {
		t.Fatalf("legacy row was rewritten to role %q", chats[0].Role)
	}
	if ChatRoleOf(chats[0]) != ChatRoleUser {
		t.Fatalf("legacy chat reads as %q", ChatRoleOf(chats[0]))
	}
	if chats[1].Role != ChatRoleBot || chats[1].BotID != "12345678" {
		t.Fatalf("bot chat %+v", chats[1])
	}
	if chats[2].Role != ChatRoleWork || chats[2].ParentChat != "abcdef02" {
		t.Fatalf("work chat %+v", chats[2])
	}
	if ChatRoleOf(chats[3]) != ChatRoleUser {
		t.Fatalf("unknown role reads as %q, want %q", ChatRoleOf(chats[3]), ChatRoleUser)
	}
	// Defaulting is a read rule, not a rewrite: the stored document still has
	// the legacy row as it was written.
	if !strings.Contains(string(store.value), `"title":"legacy"`) {
		t.Fatalf("read rewrote the document: %s", store.value)
	}
}

// TestSaveChatsRoundTripsBotFields checks the new fields are persisted the way
// chats already are: same document, same save/load round trip.
func TestSaveChatsRoundTripsBotFields(t *testing.T) {
	store := &chatDocStore{version: 1}
	want := []Chat{
		{ID: "abcdef01", Title: "pm", Role: ChatRoleBot, BotID: "12345678", Created: 5},
		{ID: "abcdef02", Title: "task", Role: ChatRoleWork, BotID: "12345678",
			ParentChat: "abcdef01", Created: 6},
		{ID: "abcdef03", Title: "legacy", Created: 7},
	}
	if _, err := SaveChats(context.Background(), store, want, 1, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(store.value), `"bot_id":"12345678"`) ||
		!strings.Contains(string(store.value), `"parent_chat":"abcdef01"`) {
		t.Fatalf("document lost the bot fields: %s", store.value)
	}

	got, _, err := LoadChats(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("chats %+v", got)
	}
	if got[0].Role != ChatRoleBot || got[0].BotID != "12345678" {
		t.Fatalf("bot chat %+v", got[0])
	}
	if got[1].Role != ChatRoleWork || got[1].ParentChat != "abcdef01" {
		t.Fatalf("work chat %+v", got[1])
	}
	if got[2].Role != "" || ChatRoleOf(got[2]) != ChatRoleUser ||
		got[2].BotID != "" || got[2].ParentChat != "" {
		t.Fatalf("legacy chat %+v", got[2])
	}
}

// TestNewChatsAreUserChats pins the creation default: a chat this build makes
// is a person's chat until something marks it otherwise.
func TestNewChatsAreUserChats(t *testing.T) {
	c := newChatState("chat 1", "")
	if c.meta.Role != ChatRoleUser {
		t.Fatalf("role %q, want %q", c.meta.Role, ChatRoleUser)
	}
	if ChatRoleOf(Chat{}) != ChatRoleUser {
		t.Fatal("a chat with no role must read as a user chat")
	}
}

// botTestStore is a projects document with one project, as the app's doc
// store would hold it. It reuses the in-memory DocStore the doc tests use.
func botTestStore(t *testing.T, projectID string) *memDocStore {
	t.Helper()
	store := newMemDocStore()
	projects := []Project{{ID: projectID, Name: "jijm", Path: "/tmp/jijm", Created: 1}}
	if _, err := SaveProjects(context.Background(), store, projects, 0, nil); err != nil {
		t.Fatal(err)
	}
	return store
}

// TestEnsureProjectBotCreatesOnce is the create-if-missing path: the first
// call writes the v1 defaults next to the project row, the second finds the
// stored record and leaves it alone.
func TestEnsureProjectBotCreatesOnce(t *testing.T) {
	store := botTestStore(t, "12345678")
	now := time.Unix(1700000000, 0)

	bot, created, err := EnsureProjectBot(context.Background(), store, "12345678", now)
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("the first EnsureProjectBot must create the record")
	}
	if bot.ProjectID != "12345678" || bot.Name != BotDefaultName ||
		bot.MemoryScope != BotMemoryScopeProject || bot.ProactiveLevel != BotProactiveQuiet ||
		bot.Created != now.Unix() {
		t.Fatalf("default bot %+v", bot)
	}
	if err := bot.Validate(); err != nil {
		t.Fatalf("the default record must validate: %v", err)
	}
	if store.docs[ProjectsDoc].value == nil ||
		!strings.Contains(string(store.docs[ProjectsDoc].value), `"bots"`) {
		t.Fatalf("bot was not stored with the project: %s", store.docs[ProjectsDoc].value)
	}

	again, created, err := EnsureProjectBot(context.Background(), store, "12345678", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("EnsureProjectBot created a second record")
	}
	if again.Created != bot.Created || again.Name != bot.Name {
		t.Fatalf("second read %+v, want %+v", again, bot)
	}
}

// TestBotPersistenceRoundTrip covers load, list-for-project and the update
// path: a change is written to the same project row and reads back equal, and
// the creation time never moves.
func TestBotPersistenceRoundTrip(t *testing.T) {
	store := botTestStore(t, "12345678")
	ctx := context.Background()
	if _, _, err := EnsureProjectBot(ctx, store, "12345678", time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}

	bots, err := ListBots(ctx, store, "12345678")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 {
		t.Fatalf("bots %+v", bots)
	}
	if other, err := ListBots(ctx, store, "99999999"); err != nil || other != nil {
		t.Fatalf("list for an unknown project %+v %v", other, err)
	}

	changed := bots[0]
	changed.Name = "阿吉"
	changed.Instructions = "  只在等你和异常时说话  "
	changed.Model = "sonnet"
	changed.Effort = "high"
	changed.Skills = []string{"project_board", " project_board ", "", "chat_new"}
	changed.Created = 999 // an update never rewrites creation
	updated, err := UpdateBot(ctx, store, changed)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Created != 100 {
		t.Fatalf("created moved to %d", updated.Created)
	}
	if updated.Instructions != "只在等你和异常时说话" {
		t.Fatalf("instructions %q", updated.Instructions)
	}
	if len(updated.Skills) != 2 || updated.Skills[0] != "project_board" ||
		updated.Skills[1] != "chat_new" {
		t.Fatalf("skills %+v", updated.Skills)
	}

	got, ok, err := LoadBot(ctx, store, "12345678")
	if err != nil || !ok {
		t.Fatalf("load %v %v", ok, err)
	}
	if got.ProjectID != updated.ProjectID || got.Name != updated.Name ||
		got.Instructions != updated.Instructions || got.Model != updated.Model ||
		got.Effort != updated.Effort || got.MemoryScope != updated.MemoryScope ||
		got.ProactiveLevel != updated.ProactiveLevel || got.Created != updated.Created {
		t.Fatalf("round trip %+v, want %+v", got, updated)
	}
	if strings.Join(got.Skills, ",") != strings.Join(updated.Skills, ",") {
		t.Fatalf("skills round trip %+v, want %+v", got.Skills, updated.Skills)
	}

	// A later project save that carries the loaded list must not drop the bot.
	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects after update %+v", projects)
	}
	if got, ok := projects[0].ProjectBot(); !ok || got.Name != "阿吉" {
		t.Fatalf("projects after update %+v", projects)
	}
	if _, err := SaveProjects(ctx, store, projects, version, projects); err != nil {
		t.Fatal(err)
	}
	if after, ok, err := LoadBot(ctx, store, "12345678"); err != nil || !ok || after.Name != "阿吉" {
		t.Fatalf("bot lost through a project save: %+v %v %v", after, ok, err)
	}
}

// TestUpdateBotValidates is the write gate: a record that cannot be stored is
// rejected with a reason, and an update never silently creates a bot.
func TestUpdateBotValidates(t *testing.T) {
	store := botTestStore(t, "12345678")
	ctx := context.Background()

	if _, err := UpdateBot(ctx, store, DefaultBot("12345678", time.Unix(1, 0))); !errors.Is(err, ErrProjectBotMissing) {
		t.Fatalf("update without a record: %v", err)
	}
	if _, err := UpdateBot(ctx, store, DefaultBot("99999999", time.Unix(1, 0))); !errors.Is(err, ErrBotProjectMissing) {
		t.Fatalf("update of an unknown project: %v", err)
	}

	base := DefaultBot("12345678", time.Unix(1, 0))
	cases := []struct {
		name string
		edit func(*Bot)
	}{
		{"empty project", func(b *Bot) { b.ProjectID = "  " }},
		{"path project", func(b *Bot) { b.ProjectID = "../etc" }},
		{"empty name", func(b *Bot) { b.Name = "   " }},
		{"long name", func(b *Bot) { b.Name = strings.Repeat("名", botNameMaxRunes+1) }},
		{"bad effort", func(b *Bot) { b.Effort = "turbo" }},
		{"bad memory scope", func(b *Bot) { b.MemoryScope = "cluster" }},
		{"bad proactive", func(b *Bot) { b.ProactiveLevel = "loud" }},
		{"too many skills", func(b *Bot) {
			for i := 0; i <= botSkillsMax; i++ {
				b.Skills = append(b.Skills, "skill-"+strings.Repeat("x", i%5)+string(rune('a'+i%26))+string(rune('a'+i/26)))
			}
		}},
		{"huge instructions", func(b *Bot) {
			b.Instructions = strings.Repeat("x", botInstructionsMaxSize+1)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bot := base.Clone()
			tc.edit(&bot)
			if err := bot.Validate(); err == nil {
				t.Fatal("Validate accepted an unstorable record")
			}
			if _, err := UpdateBot(ctx, store, bot); err == nil {
				t.Fatal("UpdateBot accepted an unstorable record")
			}
		})
	}

	if _, _, err := EnsureProjectBot(ctx, store, "12345678", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	stored, ok, err := LoadBot(ctx, store, "12345678")
	if err != nil || !ok {
		t.Fatalf("load %v %v", ok, err)
	}
	// A known effort value from the app's own choices is accepted.
	bot := stored
	bot.Effort = "max"
	if _, err := UpdateBot(ctx, store, bot); err != nil {
		t.Fatalf("a known effort was rejected: %v", err)
	}
}

// TestLoadBotAppliesDefaultsOnRead keeps a hand-edited record readable: a row
// that lost memory_scope or proactive_level reads as the v1 defaults, and one
// that lost project_id takes the project row's id.
func TestLoadBotAppliesDefaultsOnRead(t *testing.T) {
	store := newMemDocStore()
	raw := `{"projects":[{"id":"12345678","name":"jijm","path":"/tmp/jijm","created":1,
		"bot":{"name":"pm","created":7}}]}`
	store.setRaw(ProjectsDoc, raw, 3)

	bot, ok, err := LoadBot(context.Background(), store, "12345678")
	if err != nil || !ok {
		t.Fatalf("load %v %v", ok, err)
	}
	if bot.ProjectID != "12345678" || bot.MemoryScope != BotMemoryScopeProject ||
		bot.ProactiveLevel != BotProactiveQuiet || bot.Created != 7 {
		t.Fatalf("defaults %+v", bot)
	}
	if projectBot, ok := (Project{ID: "12345678", Bot: &Bot{Name: "pm"}}).ProjectBot(); !ok ||
		projectBot.ProjectID != "12345678" {
		t.Fatalf("ProjectBot %+v %v", projectBot, ok)
	}
	if _, ok := (Project{ID: "12345678"}).ProjectBot(); ok {
		t.Fatal("a project without a record reported one")
	}
}

// botPatchString is the pointer form BotPatch uses for "set this field".
func botPatchString(value string) *string { return &value }

// TestAppUpdateBotPatchKeepsCreatedAndAdopts checks the internal update entry:
// a patch validates, preserves the stored identity and creation time, and
// installs the changed record on the loaded project row.
func TestAppUpdateBotPatchKeepsCreatedAndAdopts(t *testing.T) {
	primary := DefaultBot("p1", time.Unix(1_760_000_000, 0))
	primary.Name = "PM"
	f := newBotLifecycleFixture(t, []Bot{primary}, nil)

	updated, err := f.app.UpdateBot("p1", "p1", BotPatch{
		Name:         botPatchString("  项目   PM "),
		Instructions: botPatchString("只派活"),
		Model:        botPatchString("sonnet"),
		Effort:       botPatchString("HIGH"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "项目 PM" || updated.Instructions != "只派活" ||
		updated.Model != "sonnet" || updated.Effort != "high" {
		t.Fatalf("updated record = %+v", updated)
	}
	if updated.Created != primary.Created {
		t.Fatalf("created moved to %d, want %d", updated.Created, primary.Created)
	}
	project, _ := f.app.projectByID("p1")
	if got, ok := botByKeyFold(project, "p1"); !ok || got.Instructions != "只派活" {
		t.Fatalf("loaded record = %+v", got)
	}
	stored, err := ListBots(f.ctx(), f.store, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Instructions != "只派活" ||
		stored[0].Created != primary.Created {
		t.Fatalf("stored record = %+v", stored)
	}

	if _, err := f.app.UpdateBot("p1", "p1", BotPatch{Effort: botPatchString("turbo")}); err == nil {
		t.Fatal("UpdateBot accepted an unknown effort")
	}
	if _, err := f.app.UpdateBot("p1", "deadbeef", BotPatch{}); !errors.Is(err, ErrProjectBotMissing) {
		t.Fatalf("UpdateBot(unknown bot) error = %v", err)
	}
}
