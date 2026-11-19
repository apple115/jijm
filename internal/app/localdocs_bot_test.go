package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jijm/internal/doc"
)

// botRoundTripProject is the project row these tests store: one project with
// its bot record, including every field the record carries.
func botRoundTripProject() Project {
	return Project{
		ID: "1a2b3c4d", Name: "jijm", Path: "/Users/pm/jijm", Created: 1762764000,
		Bot: &Bot{
			ID:             "1a2b3c4d",
			ProjectID:      "1a2b3c4d",
			Name:           "Bot",
			Instructions:   "只派活，不搬砖。",
			Model:          "opus",
			Effort:         "high",
			MemoryScope:    BotMemoryScopeProject,
			ProactiveLevel: BotProactiveQuiet,
			Skills:         []string{"go", "review"},
			Created:        1762764000,
		},
	}
}

// botRoundTripChats is the chat list these tests store: one person's chat, the
// project's bot chat and a work chat the bot opened from it.
func botRoundTripChats() []Chat {
	return []Chat{
		{ID: "0a1b2c3d", Title: "chat 1", ProjectID: "1a2b3c4d",
			Role: ChatRoleUser, AutoTitle: true, Created: 1762764002, Updated: 1762764002999},
		{ID: "5e6f7a8b", Title: "Bot", ProjectID: "1a2b3c4d",
			Role: ChatRoleBot, BotID: "1a2b3c4d", Created: 1762764003, Updated: 1762764003000},
		{ID: "9f8e7d6c", Title: "修登录", ProjectID: "1a2b3c4d",
			Role: ChatRoleWork, BotID: "1a2b3c4d", ParentChat: "5e6f7a8b",
			Created: 1762764004, Updated: 1762764004000},
	}
}

// checkBotChatsAndRecord is the read side of the round trip: the bot chat and
// its record come back with the fields they were written with, through
// LoadChats / LoadProjects against the production document service.
func checkBotChatsAndRecord(t *testing.T, ctx context.Context, svc *localDocsService, phase string) {
	t.Helper()
	projects, _, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("%s: LoadProjects: %v", phase, err)
	}
	if len(projects) != 1 {
		t.Fatalf("%s: projects = %+v", phase, projects)
	}
	bot, ok := projects[0].ProjectBot()
	if !ok {
		t.Fatalf("%s: project %+v has no bot record", phase, projects[0])
	}
	if !sameBotRecord(&bot, botRoundTripProject().Bot) {
		t.Fatalf("%s: bot record = %+v, want %+v", phase, bot, *botRoundTripProject().Bot)
	}

	chats, _, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatalf("%s: LoadChats: %v", phase, err)
	}
	byID := make(map[string]Chat, len(chats))
	for _, chat := range chats {
		byID[chat.ID] = chat
	}
	for _, want := range botRoundTripChats() {
		got, ok := byID[want.ID]
		if !ok {
			t.Fatalf("%s: chat %q is missing from %+v", phase, want.ID, chats)
		}
		if got.Role != want.Role || got.BotID != want.BotID ||
			got.ParentChat != want.ParentChat || got.Title != want.Title {
			t.Fatalf("%s: chat %q = %+v, want role %q bot %q parent %q title %q",
				phase, want.ID, got, want.Role, want.BotID, want.ParentChat, want.Title)
		}
		if ChatRoleOf(got) != want.Role {
			t.Fatalf("%s: chat %q reads as %q, want %q", phase, want.ID, ChatRoleOf(got), want.Role)
		}
	}
}

// TestUpdateProjectBotAfterCompactedSnapshotRenames is the regression test for
// the rename empty-id bug: the snapshot JSON keeps row ids only as map keys, so
// a workspace reloaded from a compacted snapshot must still write the project
// id into the rename op.
func TestUpdateProjectBotAfterCompactedSnapshotRenames(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	project := botRoundTripProject()
	projects, version, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if _, err := SaveProjects(ctx, svc, []Project{project}, version, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	// The compaction writes a snapshot whose rows carry no id field; reopening
	// must restore each row's id from its map key.
	compactLocalDocForTest(t, svc, "workspace")
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)

	rename := *project.Bot
	rename.Name = "Renamed"
	updated, err := reopened.UpdateProjectBot(rename)
	if err != nil {
		t.Fatalf("UpdateProjectBot after snapshot reload: %v", err)
	}
	if updated.Name != "Renamed" {
		t.Fatalf("updated bot = %+v, want name Renamed", updated)
	}

	var last localProjectUpsert
	found := false
	for _, op := range readWorkspaceOpsFile(t, dir) {
		if op.Type != "project.upsert" {
			continue
		}
		if err := json.Unmarshal(op.Payload, &last); err != nil {
			t.Fatalf("decode project.upsert: %v", err)
		}
		found = true
	}
	if !found {
		t.Fatal("rename wrote no project.upsert op")
	}
	if last.ID != project.ID {
		t.Fatalf("last project.upsert id = %q, want %q", last.ID, project.ID)
	}
}

// TestLocalDocsBotChatAndRecordRoundTrip stores a bot chat and its Bot record
// through the production document path (SaveProjects / SaveChats against the
// local docs service), then reads them back both from the live projection and
// after a close and reopen. Before the projection carried the fields, the bot
// chat came back as an ordinary chat and the record was dropped.
func TestLocalDocsBotChatAndRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	projects, version, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if _, err := SaveProjects(ctx, svc, []Project{botRoundTripProject()}, version, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	chats, chatVersion, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatalf("LoadChats: %v", err)
	}
	if _, err := SaveChats(ctx, svc, botRoundTripChats(), chatVersion, chats); err != nil {
		t.Fatalf("SaveChats: %v", err)
	}
	checkBotChatsAndRecord(t, ctx, svc, "live")

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	checkBotChatsAndRecord(t, ctx, mustOpenLocalDocs(t, dir), "reopened")
}

// TestLocalDocsLegacyDocWithoutBotFields loads workspace rows written before
// chats had a role and projects had a bot: they read as a user chat with no bot
// and an empty parent, and writing the unchanged list back adds no op.
func TestLocalDocsLegacyDocWithoutBotFields(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	const legacyDevice = "00112233aabbccdd"
	mkOp := func(seq uint64, typ, payload string) doc.Op {
		t.Helper()
		op, err := doc.NewOp("workspace", legacyDevice, seq,
			doc.HLC{MS: 1762764000000 + int64(seq)}, typ, json.RawMessage(payload))
		if err != nil {
			t.Fatalf("NewOp(%s): %v", typ, err)
		}
		return op
	}
	ops := []doc.Op{
		mkOp(1, "project.upsert", `{"id":"1a2b3c4d","name":"old","path":"/tmp/old",`+
			`"host_id":"`+legacyDevice+`","created_at":1762764000000}`),
		mkOp(2, "chat.upsert", `{"id":"9f8e7d6c","title":"old chat",`+
			`"project_id":"1a2b3c4d","host_id":"`+legacyDevice+`",`+
			`"created_at":1762764002000,"updated_at":1762764002999}`),
	}
	if err := svc.ImportWorkspaceOps(ops); err != nil {
		t.Fatalf("ImportWorkspaceOps: %v", err)
	}

	chats, chatVersion, err := LoadChats(ctx, svc)
	if err != nil {
		t.Fatalf("LoadChats: %v", err)
	}
	if len(chats) != 1 {
		t.Fatalf("chats = %+v", chats)
	}
	if chat := chats[0]; chat.Role != "" || chat.BotID != "" || chat.ParentChat != "" {
		t.Fatalf("legacy chat = %+v, want empty role, bot and parent", chat)
	}
	if role := ChatRoleOf(chats[0]); role != ChatRoleUser {
		t.Fatalf("legacy chat role = %q, want %q", role, ChatRoleUser)
	}
	projects, projectVersion, err := LoadProjects(ctx, svc)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	if len(projects) != 1 || len(projects[0].Bots) != 0 || projects[0].Bot != nil {
		t.Fatalf("projects = %+v, want one project with no bot record", projects)
	}

	// A list read from a legacy document and written back is unchanged: no
	// bot field is invented and no op is appended.
	before := len(readWorkspaceOpsFile(t, dir))
	if _, err := SaveChats(ctx, svc, chats, chatVersion, chats); err != nil {
		t.Fatalf("SaveChats: %v", err)
	}
	if _, err := SaveProjects(ctx, svc, projects, projectVersion, projects); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}
	if after := len(readWorkspaceOpsFile(t, dir)); after != before {
		t.Fatalf("rewriting a legacy list appended %d op(s)", after-before)
	}

	// The same rows still read as a user chat with no bot after a reopen.
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened := mustOpenLocalDocs(t, dir)
	chats, _, err = LoadChats(ctx, reopened)
	if err != nil {
		t.Fatalf("LoadChats after reopen: %v", err)
	}
	if len(chats) != 1 || ChatRoleOf(chats[0]) != ChatRoleUser || chats[0].BotID != "" {
		t.Fatalf("chats after reopen = %+v", chats)
	}
	projects, _, err = LoadProjects(ctx, reopened)
	if err != nil {
		t.Fatalf("LoadProjects after reopen: %v", err)
	}
	if len(projects) != 1 || len(projects[0].Bots) != 0 || projects[0].Bot != nil {
		t.Fatalf("projects after reopen = %+v", projects)
	}
}

// TestEnsureProjectBotChatCreatesBothRecordsOnce covers the create path: a
// project with no bot record gets one (the v1 default) and its bot chat in the
// same call, both are persisted, and a second call creates and writes nothing.
func TestEnsureProjectBotChatCreatesBothRecordsOnce(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	store := newMemDocStore()
	const projectID = "1a2b3c4d"
	if _, err := SaveProjects(ctx, store, []Project{{
		ID: projectID, Name: "One", Path: dir, Created: 1762764000,
	}}, 0, nil); err != nil {
		t.Fatalf("SaveProjects: %v", err)
	}

	a, posted := appWithDocs(store)
	t.Cleanup(func() { drainPosts(t, posted) })
	projects, version, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	a.projects = projects
	a.projectsBaseline = cloneProjects(projects)
	a.projectsVersion = version
	a.projectsLoaded = true
	a.chatsLoaded = true
	a.chats = nil

	chat, created, err := a.EnsureProjectBotChat(projectID)
	if err != nil {
		t.Fatalf("EnsureProjectBotChat: %v", err)
	}
	if !created {
		t.Fatal("the first call must create the bot chat")
	}
	if ChatRoleOf(chat) != ChatRoleBot || chat.BotID != projectID ||
		chat.ProjectID != projectID || chat.ParentChat != "" ||
		chat.Title != BotDefaultName {
		t.Fatalf("bot chat = %+v", chat)
	}
	drainPosts(t, posted)

	storedProjects, projectVersion, err := LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	bot, ok := storedProjects[0].ProjectBot()
	if !ok {
		t.Fatalf("project row has no bot record: %+v", storedProjects[0])
	}
	if bot.ProjectID != projectID || bot.Name != BotDefaultName ||
		bot.MemoryScope != BotMemoryScopeProject ||
		bot.ProactiveLevel != BotProactiveQuiet || bot.Created == 0 {
		t.Fatalf("stored bot record = %+v", bot)
	}
	chats, _, err := LoadChats(ctx, store)
	if err != nil {
		t.Fatalf("LoadChats: %v", err)
	}
	if len(chats) != 1 || ChatRoleOf(chats[0]) != ChatRoleBot ||
		chats[0].BotID != projectID || chats[0].ID != chat.ID {
		t.Fatalf("stored chats = %+v", chats)
	}

	// A second call returns the same pair and writes neither document.
	again, createdAgain, err := a.EnsureProjectBotChat(projectID)
	if err != nil {
		t.Fatalf("second EnsureProjectBotChat: %v", err)
	}
	if createdAgain || again.ID != chat.ID {
		t.Fatalf("second call created=%v chat=%+v", createdAgain, again)
	}
	drainPosts(t, posted)
	if n := len(a.chats); n != 1 {
		t.Fatalf("chats = %d, want 1", n)
	}
	if _, version, err := LoadProjects(ctx, store); err != nil {
		t.Fatalf("LoadProjects: %v", err)
	} else if version != projectVersion {
		t.Fatalf("second call rewrote the projects document: version %d -> %d", projectVersion, version)
	}
	storedProjects, _, err = LoadProjects(ctx, store)
	if err != nil {
		t.Fatalf("LoadProjects: %v", err)
	}
	second, ok := storedProjects[0].ProjectBot()
	if !ok || !sameBotRecord(&second, &bot) {
		t.Fatalf("second call changed the bot record: %+v", storedProjects[0].Bot)
	}

	// The loaded project row carries the record, so a later project save
	// writes the same value instead of dropping it.
	if got, ok := a.projects[0].ProjectBot(); !ok || !sameBotRecord(&got, &bot) {
		t.Fatalf("loaded project row bot = %+v", a.projects[0].Bot)
	}
}

func TestLocalDocsFineGrainedMutationsAndBotRecordOps(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ctx := context.Background()

	const projectID = "1a2b3c4d"
	if err := svc.UpsertProject(Project{
		ID: projectID, Name: "One", Path: "/tmp/one", Created: 1762764000,
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	opsBefore := len(readWorkspaceOpsFile(t, dir))
	now := time.Unix(1762765000, 0)
	bot, created, err := EnsureProjectBot(ctx, svc, projectID, now)
	if err != nil || !created {
		t.Fatalf("EnsureProjectBot: created=%v err=%v", created, err)
	}
	opsAfterEnsure := readWorkspaceOpsFile(t, dir)
	if len(opsAfterEnsure) != opsBefore+1 || opsAfterEnsure[len(opsAfterEnsure)-1].Type != "project.upsert" {
		t.Fatalf("EnsureProjectBot wrote %d ops, want 1 project.upsert", len(opsAfterEnsure)-opsBefore)
	}

	bot.Name = "PM Bot"
	bot.Instructions = "Coordinate work."
	updated, err := UpdateBot(ctx, svc, bot)
	if err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	if updated.Name != "PM Bot" || updated.Created != now.Unix() {
		t.Fatalf("UpdateBot result = %+v", updated)
	}
	opsAfterUpdate := readWorkspaceOpsFile(t, dir)
	if len(opsAfterUpdate) != len(opsAfterEnsure)+1 {
		t.Fatalf("UpdateBot wrote %d ops, want 1", len(opsAfterUpdate)-len(opsAfterEnsure))
	}

	const chatID = "0a1b2c3d"
	if err := svc.UpdateChatFields(Chat{
		ID: chatID, Title: "Initial", ProjectID: projectID, Created: 1762764002, Updated: 1762764002000,
	}); err != nil {
		t.Fatalf("UpdateChatFields create: %v", err)
	}
	if err := svc.UpdateChatFields(Chat{
		ID: chatID, Title: "Renamed", ProjectID: projectID, Created: 1762764002, Updated: 1762764003000,
	}); err != nil {
		t.Fatalf("UpdateChatFields update: %v", err)
	}
	if got, ok := svc.ChatTitle(chatID); !ok || got != "Renamed" {
		t.Fatalf("ChatTitle = %q, %v; want Renamed, true", got, ok)
	}
	if err := svc.RemoveChat(chatID); err != nil {
		t.Fatalf("RemoveChat: %v", err)
	}
	if _, ok := svc.ChatTitle(chatID); ok {
		t.Fatal("RemoveChat left chat live")
	}
	if err := svc.RemoveProject(projectID); err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	if !svc.ProjectDeleted(projectID) {
		t.Fatal("RemoveProject did not tombstone project")
	}
}
