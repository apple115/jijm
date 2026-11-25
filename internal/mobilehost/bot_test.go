package mobilehost

import (
	"errors"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

func testBotProject() core.Project {
	return core.Project{
		ID: "p1",
		Bots: []core.Bot{
			{ProjectID: "p1", Name: "Primary"},
			{ID: "abcdef12", ProjectID: "p1", Name: "Second"},
		},
	}
}

func TestBotReadBackendScopesBoardsByBot(t *testing.T) {
	project := testBotProject()
	chats := []core.BoardChat{
		{ID: "bot-primary", Title: "Primary", Role: core.ChatRoleBot, ProjectID: "p1", BotID: "p1"},
		{ID: "work-primary", Title: "Primary work", Role: core.ChatRoleWork, ProjectID: "p1", BotID: "p1", Turns: 1, UpdatedMS: 2000},
		{ID: "work-second", Title: "Second work", Role: core.ChatRoleWork, ProjectID: "p1", BotID: "abcdef12", Turns: 1, UpdatedMS: 3000},
		{ID: "person", Title: "Person", Role: core.ChatRoleWork, ProjectID: "p1", Turns: 1, UpdatedMS: 4000},
	}
	backend := &BotReadBackend{
		Project: func(projectID string) (core.Project, bool) {
			return project, projectID == "p1"
		},
		Chats: func() []core.BoardChat { return chats },
	}

	primary, err := backend.BotBoard("p1")
	if err != nil {
		t.Fatalf("BotBoard primary: %v", err)
	}
	if primary.ProjectID != "p1" || len(primary.Groups) != 4 {
		t.Fatalf("primary result = %+v", primary)
	}
	if got := boardRowIDsForTest(primary); len(got) != 1 || got[0] != "work-primary" {
		t.Fatalf("primary rows = %v", got)
	}
	second, err := backend.BotBoard("p1", "abcdef12")
	if err != nil {
		t.Fatalf("BotBoard second: %v", err)
	}
	if got := boardRowIDsForTest(second); len(got) != 1 || got[0] != "work-second" {
		t.Fatalf("second rows = %v", got)
	}
	upper, err := backend.BotBoard("p1", "ABCDEF12")
	if err != nil {
		t.Fatalf("BotBoard upper: %v", err)
	}
	if got := boardRowIDsForTest(upper); len(got) != 1 || got[0] != "work-second" {
		t.Fatalf("upper rows = %v", got)
	}
	if _, err := backend.BotBoard("p1", "missing"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("missing bot error = %v", err)
	}
	if _, err := backend.BotBoard("missing"); !errors.Is(err, remote.ErrUnknownProject) {
		t.Fatalf("missing project error = %v", err)
	}
}

func boardRowIDsForTest(result remote.BotBoardResult) []string {
	var out []string
	for _, group := range result.Groups {
		for _, row := range group.Rows {
			out = append(out, row.ChatID)
		}
	}
	return out
}

func TestBotReadBackendSupportsLegacyBotRecord(t *testing.T) {
	project := core.Project{ID: "legacy", Bot: &core.Bot{ProjectID: "legacy", Name: "Legacy"}}
	store, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "legacy", Title: "legacy goal", Status: memory.GoalActive,
		Source: "chat/legacy turn 1",
	}); err != nil {
		t.Fatalf("SaveGoal: %v", err)
	}
	backend := &BotReadBackend{
		Project: func(projectID string) (core.Project, bool) {
			return project, projectID == "legacy"
		},
		Memory: func() (*memory.Store, error) { return store, nil },
	}
	goals, err := backend.BotGoals("legacy", "LEGACY")
	if err != nil {
		t.Fatalf("BotGoals legacy: %v", err)
	}
	if len(goals.Goals) != 1 || goals.Goals[0].Title != "legacy goal" {
		t.Fatalf("legacy goals = %+v", goals.Goals)
	}
}

func TestBotReadBackendMemoryAndGoalsStayPerBot(t *testing.T) {
	project := testBotProject()
	store, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatalf("memory.Open: %v", err)
	}
	now := time.Now().UTC()
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", Title: "primary goal", Status: memory.GoalActive,
		Source:   "chat/primary turn 1",
		Plan:     []memory.PlanStep{{Text: "one", Done: true}},
		Progress: []memory.Progress{{At: now, Conclusion: "done one"}},
		Chats:    []string{"work-primary"}, Runs: []string{"t1"},
	}); err != nil {
		t.Fatalf("SaveGoal primary: %v", err)
	}
	if _, err := store.SaveGoal(memory.Goal{
		ProjectID: "p1", BotID: "abcdef12", Title: "second goal",
		Status: memory.GoalDone, Source: "chat/second turn 1",
	}); err != nil {
		t.Fatalf("SaveGoal second: %v", err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", Kind: memory.KindInstruction,
		Body: "primary memory", Source: "chat/primary turn 1",
	}); err != nil {
		t.Fatalf("WriteEntry primary: %v", err)
	}
	secondEntry, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeProject, ProjectID: "p1", BotID: "abcdef12",
		Kind: memory.KindInstruction, Body: "second memory",
		Source: "chat/second turn 1",
	})
	if err != nil {
		t.Fatalf("WriteEntry second: %v", err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindInstruction,
		Body: "shared behavior", Source: "chat/global turn 1",
	}); err != nil {
		t.Fatalf("WriteEntry global behavior: %v", err)
	}
	if _, err := store.WriteEntry(memory.Entry{
		Scope: memory.ScopeGlobal, Kind: memory.KindNote, Tags: []string{memory.TagFact},
		Body: "global fact", Source: "chat/global turn 2",
	}); err != nil {
		t.Fatalf("WriteEntry global fact: %v", err)
	}
	if err := store.AppendPending("p1", "", memory.Candidate{
		Kind: memory.KindNote, Body: "primary candidate", Source: "chat/primary turn 2",
	}); err != nil {
		t.Fatalf("AppendPending primary: %v", err)
	}
	if err := store.AppendPending("p1", "abcdef12", memory.Candidate{
		Kind: memory.KindNote, Body: "second candidate", Source: "chat/second turn 2",
	}); err != nil {
		t.Fatalf("AppendPending second: %v", err)
	}
	if err := store.Delete(secondEntry.ID); err != nil {
		t.Fatalf("Delete second: %v", err)
	}

	backend := &BotReadBackend{
		Project: func(projectID string) (core.Project, bool) {
			return project, projectID == "p1"
		},
		Memory: func() (*memory.Store, error) { return store, nil },
	}

	primaryGoals, err := backend.BotGoals("p1")
	if err != nil {
		t.Fatalf("BotGoals primary: %v", err)
	}
	if len(primaryGoals.Goals) != 1 || primaryGoals.Goals[0].Title != "primary goal" {
		t.Fatalf("primary goals = %+v", primaryGoals.Goals)
	}
	goal := primaryGoals.Goals[0]
	if goal.Plan == nil || goal.Progress == nil || goal.Chats == nil || goal.Runs == nil {
		t.Fatalf("goal arrays = %+v", goal)
	}
	if len(goal.Plan) != 1 || !goal.Plan[0].Done || len(goal.Progress) != 1 || goal.Progress[0].AtMS == 0 {
		t.Fatalf("goal plan/progress = %+v", goal)
	}
	secondGoals, err := backend.BotGoals("p1", "abcdef12")
	if err != nil {
		t.Fatalf("BotGoals second: %v", err)
	}
	if len(secondGoals.Goals) != 1 || secondGoals.Goals[0].Title != "second goal" {
		t.Fatalf("second goals = %+v", secondGoals.Goals)
	}

	primaryMemory, err := backend.BotMemory("p1")
	if err != nil {
		t.Fatalf("BotMemory primary: %v", err)
	}
	secondMemory, err := backend.BotMemory("p1", "abcdef12")
	if err != nil {
		t.Fatalf("BotMemory second: %v", err)
	}
	if primaryMemory.Entries == nil || secondMemory.Entries == nil {
		t.Fatalf("entries arrays = %+v / %+v", primaryMemory, secondMemory)
	}
	if !hasMemoryBody(primaryMemory, "primary memory") ||
		!hasMemoryBody(primaryMemory, "shared behavior") ||
		hasMemoryBody(primaryMemory, "second memory") ||
		hasMemoryBody(primaryMemory, "global fact") {
		t.Fatalf("primary entries = %+v", primaryMemory.Entries)
	}
	if hasMemoryBody(secondMemory, "second memory") ||
		!hasMemoryBody(secondMemory, "shared behavior") ||
		hasMemoryBody(secondMemory, "primary memory") {
		t.Fatalf("second entries = %+v", secondMemory.Entries)
	}
	if len(primaryMemory.Pending) != 1 || primaryMemory.Pending[0].ID != "pending-1" ||
		primaryMemory.Pending[0].Body != "primary candidate" {
		t.Fatalf("primary pending = %+v", primaryMemory.Pending)
	}
	if len(secondMemory.Pending) != 1 || secondMemory.Pending[0].Body != "second candidate" {
		t.Fatalf("second pending = %+v", secondMemory.Pending)
	}
	if len(primaryMemory.Tombstones) != 0 {
		t.Fatalf("primary tombstones = %+v", primaryMemory.Tombstones)
	}
	if len(secondMemory.Tombstones) != 1 || secondMemory.Tombstones[0].ID != secondEntry.ID {
		t.Fatalf("second tombstones = %+v", secondMemory.Tombstones)
	}
}

func hasMemoryBody(result remote.BotMemoryResult, body string) bool {
	for _, entry := range result.Entries {
		if entry.Body == body {
			return true
		}
	}
	return false
}
