package app

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jijm/internal/memory"
	"jijm/internal/remote"
)

// botIsolationFixture is one project with two bots and one person's chat. Each
// bot has its own bot chat and one started work chat; the person's chat has no
// BotID, so it belongs to no bot and must never appear on a board.
type botIsolationFixture struct {
	app         *App
	primary     *chatState
	second      *chatState
	primaryWork *chatState
	secondWork  *chatState
	person      *chatState
	secondID    string
}

func newBotIsolationFixture(t *testing.T) *botIsolationFixture {
	t.Helper()
	settingsFile(t)
	a := New("")
	primary := DefaultBot("p1", time.Unix(100, 0))
	primary.Name = "Bot"
	second := secondBotRecord()
	f := &botIsolationFixture{app: a, secondID: second.Key()}
	a.projects = []Project{{
		ID: "p1", Name: "jijm", Path: "/code/jijm",
		Bots: []Bot{primary, second},
	}}
	a.projectsLoaded = true

	f.primary = newChatState("Bot", "p1")
	f.primary.meta.Role, f.primary.meta.BotID = ChatRoleBot, primary.Key()
	f.second = newChatState("Bot 2", "p1")
	f.second.meta.Role, f.second.meta.BotID = ChatRoleBot, second.Key()

	f.primaryWork = newChatState("primary work", "p1")
	f.primaryWork.meta.Role, f.primaryWork.meta.BotID = ChatRoleWork, primary.Key()
	f.primaryWork.meta.ParentChat = f.primary.meta.ID
	f.primaryWork.items = []ChatItem{{ID: "u-p", Kind: ChatUser, Text: "primary job"}}
	f.primaryWork.meta.Updated = 2_000

	f.secondWork = newChatState("second work", "p1")
	f.secondWork.meta.Role, f.secondWork.meta.BotID = ChatRoleWork, second.Key()
	f.secondWork.meta.ParentChat = f.second.meta.ID
	f.secondWork.items = []ChatItem{{ID: "u-s", Kind: ChatUser, Text: "second job"}}
	f.secondWork.meta.Updated = 3_000

	f.person = newChatState("my chat", "p1")
	f.person.items = []ChatItem{{ID: "u-me", Kind: ChatUser, Text: "my own job"}}
	f.person.meta.Updated = 4_000

	a.chats = []*chatState{f.primary, f.second, f.primaryWork, f.secondWork, f.person}
	// The first chat enters through the switch so the bot page's board card
	// opens as it does for a person.
	a.loadActiveMirror(f.second)
	a.selectedProjectID = "p1"
	return f
}

// TestBotBoardsAreIsolated pins the per-bot board: each bot sees only its own
// started work chats, the person's chat belongs to no board, and the bot's own
// conversation is not a row.
func TestBotBoardsAreIsolated(t *testing.T) {
	f := newBotIsolationFixture(t)
	a := f.app

	primary := a.botProjectBoard("p1", f.primary.meta.BotID)
	if primary.ProjectID != "p1" || primary.BotID != f.primary.meta.BotID {
		t.Fatalf("primary board identity = %s/%s", primary.ProjectID, primary.BotID)
	}
	if ids := boardRowIDs(primary); strings.Join(ids, ",") != f.primaryWork.meta.ID {
		t.Fatalf("primary board rows = %v, want only its work chat", ids)
	}
	second := a.botProjectBoard("p1", f.secondID)
	if second.BotID != f.secondID {
		t.Fatalf("second board bot id = %q, want %q", second.BotID, f.secondID)
	}
	if ids := boardRowIDs(second); strings.Join(ids, ",") != f.secondWork.meta.ID {
		t.Fatalf("second board rows = %v, want only its work chat", ids)
	}
	for _, board := range []ProjectBoard{primary, second} {
		for _, row := range board.Rows() {
			if row.ChatID == f.person.meta.ID {
				t.Fatalf("the person's chat entered a bot board: %+v", row)
			}
			if row.ChatID == f.primary.meta.ID || row.ChatID == f.second.meta.ID {
				t.Fatalf("a bot chat entered a board: %+v", row)
			}
		}
	}
	if got := botToolBoardChat(f.secondWork).BotID; got != f.secondID {
		t.Fatalf("botToolBoardChat bot id = %q, want %q", got, f.secondID)
	}
}

func boardRowIDs(board ProjectBoard) []string {
	var out []string
	for _, row := range board.Rows() {
		out = append(out, row.ChatID)
	}
	return out
}

// TestBotGoalsAndMemoryAreIsolated pins the mobile read surface and the memory
// view plumbing to (project_id, bot_id): each bot reads its own goals,
// entries and pending candidates, the global behavior stays shared, legacy
// primary data is primary-only, and tombstones follow their bot.
func TestBotGoalsAndMemoryAreIsolated(t *testing.T) {
	f := newBotIsolationFixture(t)
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	primaryGoal, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "primary goal", Status: memory.GoalActive,
		Source: "chat/primary turn 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	secondGoal, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", BotID: f.secondID, Title: "second goal", Status: memory.GoalActive,
		Source: "chat/second turn 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindInstruction,
		Body: "primary memory", Source: "chat/primary turn 2",
		Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	secondEntry, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: f.secondID,
		Kind: memory.KindInstruction, Body: "second memory",
		Source: "chat/second turn 2", Confidence: memory.ConfidenceExplicit,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindInstruction,
		Body: "shared user memory", Source: "chat/global turn 1",
		Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendPending("p1", f.secondID, memory.Candidate{
		Kind: memory.KindNote, Body: "second candidate", Source: "chat/second turn 3",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(secondEntry.ID); err != nil {
		t.Fatal(err)
	}

	primaryGoals, err := f.app.BotGoals("p1")
	if err != nil {
		t.Fatalf("primary BotGoals: %v", err)
	}
	if len(primaryGoals.Goals) != 1 || primaryGoals.Goals[0].ID != primaryGoal.ID {
		t.Fatalf("primary goals = %+v", primaryGoals.Goals)
	}
	secondGoals, err := f.app.BotGoals("p1", f.secondID)
	if err != nil {
		t.Fatalf("second BotGoals: %v", err)
	}
	if len(secondGoals.Goals) != 1 || secondGoals.Goals[0].ID != secondGoal.ID {
		t.Fatalf("second goals = %+v", secondGoals.Goals)
	}

	primaryMemory, err := f.app.BotMemory("p1")
	if err != nil {
		t.Fatalf("primary BotMemory: %v", err)
	}
	secondMemory, err := f.app.BotMemory("p1", f.secondID)
	if err != nil {
		t.Fatalf("second BotMemory: %v", err)
	}
	for _, result := range []struct {
		name   string
		body   string
		memory remote.BotMemoryResult
		want   bool
	}{
		{"primary", "primary memory", primaryMemory, true},
		{"primary", "second memory", primaryMemory, false},
		{"second", "second memory", secondMemory, false}, // deleted
		{"second", "primary memory", secondMemory, false},
		{"primary", "shared user memory", primaryMemory, true},
		{"second", "shared user memory", secondMemory, true},
	} {
		found := false
		for _, entry := range result.memory.Entries {
			if entry.Body == result.body {
				found = true
			}
		}
		if found != result.want {
			t.Fatalf("%s memory entry %q present=%v, want %v", result.name, result.body, found, result.want)
		}
	}
	if len(secondMemory.Pending) != 1 || secondMemory.Pending[0].Body != "second candidate" {
		t.Fatalf("second pending = %+v", secondMemory.Pending)
	}
	if len(primaryMemory.Pending) != 0 {
		t.Fatalf("primary saw the second bot's pending candidates: %+v", primaryMemory.Pending)
	}
	if len(secondMemory.Tombstones) != 1 || secondMemory.Tombstones[0].ID != secondEntry.ID {
		t.Fatalf("second tombstones = %+v", secondMemory.Tombstones)
	}
	if len(primaryMemory.Tombstones) != 0 {
		t.Fatalf("primary saw the second bot's tombstone: %+v", primaryMemory.Tombstones)
	}

	// The desktop Memory page and Goals dialog read the same bot scope.
	f.app.openBotMemory("p1", f.secondID)
	if f.app.botSurface.memoryProjectID != "p1" || f.app.botSurface.memoryBotID != f.secondID {
		t.Fatalf("memory page scope = %q/%q", f.app.botSurface.memoryProjectID, f.app.botSurface.memoryBotID)
	}
	if !f.app.botMemoryVisible(f.second) {
		t.Fatal("the memory page is not visible on its own bot chat")
	}
	if f.app.botMemoryVisible(f.primary) {
		t.Fatal("the second bot's memory page is visible on the primary bot chat")
	}
	f.app.loadBotGoals("p1", f.secondID)
	if len(f.app.botSurface.goals) != 1 || f.app.botSurface.goals[0].ID != secondGoal.ID {
		t.Fatalf("second goals view = %+v", f.app.botSurface.goals)
	}
}

// TestBotMemorySnapshotIsPerBot pins the prompt snapshot: a run only receives
// its own bot's core and active goals.
func TestBotMemorySnapshotIsPerBot(t *testing.T) {
	f := newBotIsolationFixture(t)
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: f.secondID,
		Kind: memory.KindInstruction, Body: "second bot behavior",
		Source: "chat/second turn 1", Confidence: memory.ConfidenceExplicit,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", BotID: f.secondID, Title: "second goal",
		Status: memory.GoalActive, Source: "chat/second turn 2",
	}); err != nil {
		t.Fatal(err)
	}

	core, goals := botMemorySnapshot("p1", f.secondID)
	if !strings.Contains(core, "second bot behavior") {
		t.Fatalf("second snapshot lost its own core:\n%s", core)
	}
	if len(goals) != 1 || goals[0].Title != "second goal" {
		t.Fatalf("second snapshot goals = %+v", goals)
	}
	primaryCore, primaryGoals := botMemorySnapshot("p1", "")
	if strings.Contains(primaryCore, "second bot behavior") {
		t.Fatalf("primary snapshot leaked the second bot's core:\n%s", primaryCore)
	}
	if len(primaryGoals) != 0 {
		t.Fatalf("primary snapshot goals = %+v", primaryGoals)
	}
}

// TestBotToolsWriteToOwnBotScope pins the remember/search/goal tools: a call
// made from the second bot's chat lands in (p1, second), not in the primary's
// memory.
func TestBotToolsWriteToOwnBotScope(t *testing.T) {
	f := newBotIsolationFixture(t)
	a := f.app
	if _, err := a.handleBotTool(f.second.meta.ID, BotOpRemember, botToolJSON(t, map[string]any{
		"kind": "note", "text": "second bot memory",
	})); err != nil {
		t.Fatal(err)
	}
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	secondEntries, err := store.Current(memory.ScopeProject, "p1", f.secondID)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondEntries) != 1 || secondEntries[0].Body != "second bot memory" {
		t.Fatalf("second bot entries = %+v", secondEntries)
	}
	primaryEntries, err := store.Current(memory.ScopeProject, "p1", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(primaryEntries) != 0 {
		t.Fatalf("primary saw the second bot's memory: %+v", primaryEntries)
	}

	raw, err := a.handleBotTool(f.second.meta.ID, BotOpMemorySearch, botToolJSON(t, map[string]any{
		"query": "second bot",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if found := raw.(botToolMemoryResult); found.Count != 1 {
		t.Fatalf("second bot search = %+v", found)
	}
	raw, err = a.handleBotTool(f.primary.meta.ID, BotOpMemorySearch, botToolJSON(t, map[string]any{
		"query": "second bot",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if found := raw.(botToolMemoryResult); found.Count != 0 {
		t.Fatalf("primary search found the second bot's memory: %+v", found)
	}

	if _, err := a.handleBotTool(f.second.meta.ID, BotOpGoalUpdate, botToolJSON(t, map[string]any{
		"title": "second bot goal",
	})); err != nil {
		t.Fatal(err)
	}
	secondGoals, err := store.Goals("p1", f.secondID)
	if err != nil || len(secondGoals) != 1 || secondGoals[0].Title != "second bot goal" {
		t.Fatalf("second bot goals = %+v, %v", secondGoals, err)
	}
	primaryGoals, err := store.Goals("p1", "")
	if err != nil || len(primaryGoals) != 0 {
		t.Fatalf("primary goals = %+v, %v", primaryGoals, err)
	}
}

// TestBotProjectScopeRequiresLiveBotRecord pins the scope gate: a project that
// exists but has no such bot record reads as unknown_project, exactly like a
// missing project.
func TestBotProjectScopeRequiresLiveBotRecord(t *testing.T) {
	f := newBotIsolationFixture(t)
	a := f.app
	if _, err := a.BotBoard("p1", f.secondID); err != nil {
		t.Fatalf("live bot board: %v", err)
	}
	for _, projectID := range []string{"", "  ", "missing"} {
		if _, err := a.BotBoard(projectID, f.secondID); !errors.Is(err, remote.ErrUnknownProject) {
			t.Fatalf("BotBoard(%q) error = %v, want unknown_project", projectID, err)
		}
	}
	if _, err := a.BotBoard("p1", "missingbot"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("unknown bot board error = %v, want unknown_project", err)
	}
	if _, err := a.BotGoals("p1", "missingbot"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("unknown bot goals error = %v, want unknown_project", err)
	}
	if _, err := a.BotMemory("p1", "missingbot"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("unknown bot memory error = %v, want unknown_project", err)
	}
}
