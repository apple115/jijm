package memory

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// botTestProject and botTestBot are the two-level key the per-bot memory
// layout is built on. The bot id deliberately differs from the project id so a
// test cannot pass by treating one as the other.
const (
	botTestProject = "p1"
	botTestBot     = "a1b2c3d4"
)

// TestBotProjectMemoryIsIsolated is the core isolation rule: two bots of one
// project read and write separate entry trees, the global scope stays shared,
// and the primary keeps the legacy project path.
func TestBotProjectMemoryIsIsolated(t *testing.T) {
	s := openStore(t)

	primary := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, Kind: KindInstruction,
		Source: "chat/primary turn 1", Body: "primary only rule",
	})
	second := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, BotID: botTestBot,
		Kind: KindInstruction, Source: "chat/second turn 1", Body: "second bot rule",
	})
	global := mustWrite(t, s, Entry{
		Scope: ScopeGlobal, Kind: KindInstruction,
		Source: "chat/global turn 1", Body: "shared user rule",
	})

	if primary.BotID != "" {
		t.Fatalf("primary entry bot id = %q, want empty", primary.BotID)
	}
	if second.BotID != botTestBot {
		t.Fatalf("second entry bot id = %q, want %q", second.BotID, botTestBot)
	}
	if global.BotID != "" {
		t.Fatalf("global entry bot id = %q, want empty", global.BotID)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "entries", primary.ID+".md")); err != nil {
		t.Fatalf("primary entry did not land on the legacy path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, "entries", second.ID+".md")); err != nil {
		t.Fatalf("second bot entry did not land under bots/<id>: %v", err)
	}

	primaryEntries, err := s.ListEntries(ScopeProject, botTestProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if ids := entryIDs(primaryEntries); strings.Join(ids, ",") != primary.ID {
		t.Fatalf("primary entries = %v, want only %s", ids, primary.ID)
	}
	secondEntries, err := s.ListEntries(ScopeProject, botTestProject, botTestBot)
	if err != nil {
		t.Fatal(err)
	}
	if ids := entryIDs(secondEntries); strings.Join(ids, ",") != second.ID {
		t.Fatalf("second bot entries = %v, want only %s", ids, second.ID)
	}

	// An unscoped read still sees every bot, and each row carries its owner
	// so a caller can tell them apart.
	all, err := s.ListEntries("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, entry := range all {
		owners[entry.ID] = entry.BotID
	}
	if owners[primary.ID] != "" || owners[second.ID] != botTestBot || owners[global.ID] != "" {
		t.Fatalf("unscoped owners = %v", owners)
	}

	// The core of one bot folds in the shared global behavior plus only that
	// bot's project behavior.
	secondCore, err := s.Core(ScopeProject, botTestProject, botTestBot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondCore, "second bot rule") || !strings.Contains(secondCore, "shared user rule") {
		t.Fatalf("second bot core lost its own or the global rule:\n%s", secondCore)
	}
	if strings.Contains(secondCore, "primary only rule") {
		t.Fatalf("second bot core leaked the primary's memory:\n%s", secondCore)
	}
	primaryCore, err := s.Core(ScopeProject, botTestProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(primaryCore, "primary only rule") || strings.Contains(primaryCore, "second bot rule") {
		t.Fatalf("primary core is not isolated:\n%s", primaryCore)
	}
}

func entryIDs(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry.ID)
	}
	return out
}

// TestBotGoalsAreIsolated pins goals to (project_id, bot_id): file, query and
// tombstone all follow the bot that owns them.
func TestBotGoalsAreIsolated(t *testing.T) {
	s := openStore(t)

	primary, err := s.SaveGoal(Goal{
		ProjectID: botTestProject, Title: "primary goal", Source: "chat/primary turn 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.SaveGoal(Goal{
		ProjectID: botTestProject, BotID: botTestBot,
		Title: "second goal", Source: "chat/second turn 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if primary.BotID != "" {
		t.Fatalf("primary goal bot id = %q", primary.BotID)
	}
	if second.BotID != botTestBot {
		t.Fatalf("second goal bot id = %q", second.BotID)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "goals.md")); err != nil {
		t.Fatalf("primary goals did not land on the legacy path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, "goals.md")); err != nil {
		t.Fatalf("second goals did not land under bots/<id>: %v", err)
	}

	primaryGoals, err := s.Goals(botTestProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(primaryGoals) != 1 || primaryGoals[0].ID != primary.ID || primaryGoals[0].Title != "primary goal" {
		t.Fatalf("primary goals = %+v", primaryGoals)
	}
	secondGoals, err := s.Goals(botTestProject, botTestBot)
	if err != nil {
		t.Fatal(err)
	}
	if len(secondGoals) != 1 || secondGoals[0].ID != second.ID || secondGoals[0].Title != "second goal" {
		t.Fatalf("second goals = %+v", secondGoals)
	}
	if _, err := s.GetGoal(botTestProject, botTestBot, "g-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-bot GetGoal error = %v, want ErrNotFound", err)
	}
	active, err := s.ActiveGoals(botTestProject, botTestBot)
	if err != nil || len(active) != 1 || active[0].ID != second.ID {
		t.Fatalf("second active goals = %+v, %v", active, err)
	}

	if err := s.DeleteGoal(botTestProject, botTestBot, second.ID); err != nil {
		t.Fatal(err)
	}
	if goals, err := s.Goals(botTestProject, botTestBot); err != nil || len(goals) != 0 {
		t.Fatalf("second goals after delete = %+v, %v", goals, err)
	}
	if goals, err := s.Goals(botTestProject, ""); err != nil || len(goals) != 1 {
		t.Fatalf("deleting a bot goal touched the primary: %+v, %v", goals, err)
	}
	tombs, err := s.Tombstones()
	if err != nil || len(tombs) != 1 {
		t.Fatalf("tombstones = %+v, %v", tombs, err)
	}
	if tombs[0].ID != second.ID || tombs[0].ProjectID != botTestProject || tombs[0].BotID != botTestBot {
		t.Fatalf("goal tombstone = %+v, want it owned by (%s, %s)",
			tombs[0], botTestProject, botTestBot)
	}
}

// TestLegacyProjectMemoryBelongsToPrimary simulates a store written before
// per-bot layout: files at projects/<id>/ and pending/<id>.jsonl, with no
// bot_id in the records. The primary reads them; a new bot starts empty and
// nothing is moved or copied.
func TestLegacyProjectMemoryBelongsToPrimary(t *testing.T) {
	s := openStore(t)
	projectDir := filepath.Join(s.Root(), "projects", botTestProject)
	entriesDir := filepath.Join(projectDir, entriesDirName)
	if err := os.MkdirAll(entriesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	entryFile := "---\nid: m-2026-11-16-01\nscope: project\nproject_id: " + botTestProject +
		"\nkind: instruction\ncreated: 2026-11-16T10:00:00Z\nupdated: 2026-11-16T10:00:00Z\n" +
		"valid_to: null\nsuperseded_by: \"\"\nsource: chat/legacy turn 1\nconfidence: explicit\ntags: []\n---\n\nlegacy rule\n"
	if err := os.WriteFile(filepath.Join(entriesDir, "m-2026-11-16-01.md"), []byte(entryFile), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyGoals := "# Goals\n\n" + goalBlockStart + "\nid: g-2026-11-16-01\nproject_id: " + botTestProject +
		"\ntitle: legacy goal\nstatus: active\nsource: chat/legacy turn 2\ncreated: 2026-11-16T10:00:00Z\n" +
		"updated: 2026-11-16T10:00:00Z\nchats: []\nruns: []\n" + goalBlockEnd + "\n"
	if err := os.WriteFile(filepath.Join(projectDir, goalsFileName), []byte(legacyGoals), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.Root(), pendingDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Root(), pendingDirName, botTestProject+".jsonl"),
		[]byte(`{"kind":"note","body":"legacy candidate","source":"chat/legacy turn 3"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	entries, err := s.ListEntries(ScopeProject, botTestProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Body != "legacy rule" || entries[0].BotID != "" {
		t.Fatalf("primary entries = %+v", entries)
	}
	goals, err := s.Goals(botTestProject, "")
	if err != nil || len(goals) != 1 || goals[0].Title != "legacy goal" || goals[0].BotID != "" {
		t.Fatalf("primary goals = %+v, %v", goals, err)
	}
	pending, err := s.Pending(botTestProject, "")
	if err != nil || len(pending) != 1 || pending[0].Body != "legacy candidate" {
		t.Fatalf("primary pending = %+v, %v", pending, err)
	}

	// A new bot reads empty: the legacy files stay primary's, and no bot
	// directory is created by a read.
	if entries, err := s.ListEntries(ScopeProject, botTestProject, botTestBot); err != nil || len(entries) != 0 {
		t.Fatalf("new bot entries = %+v, %v", entries, err)
	}
	if goals, err := s.Goals(botTestProject, botTestBot); err != nil || len(goals) != 0 {
		t.Fatalf("new bot goals = %+v, %v", goals, err)
	}
	if pending, err := s.Pending(botTestProject, botTestBot); err != nil || len(pending) != 0 {
		t.Fatalf("new bot pending = %+v, %v", pending, err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "bots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a read created the bots tree: %v", err)
	}
}

// TestPendingIsPerBot pins the pending JSONL path: primary keeps
// pending/<project>.jsonl, a new bot gets pending/<project>/bots/<bot>.jsonl.
func TestPendingIsPerBot(t *testing.T) {
	s := openStore(t)
	if err := s.AppendPending(botTestProject, "", Candidate{
		Kind: KindNote, Body: "primary candidate", Source: "chat/primary turn 1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendPending(botTestProject, botTestBot, Candidate{
		Kind: KindNote, Body: "second candidate", Source: "chat/second turn 1",
	}); err != nil {
		t.Fatal(err)
	}
	primaryPath := filepath.Join(s.Root(), pendingDirName, botTestProject+".jsonl")
	secondPath := filepath.Join(s.Root(), pendingDirName, botTestProject, "bots", botTestBot+".jsonl")
	for _, path := range []string{primaryPath, secondPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("expected pending file %s: %v", path, err)
		}
	}
	primary, err := s.Pending(botTestProject, "")
	if err != nil || len(primary) != 1 || primary[0].Body != "primary candidate" {
		t.Fatalf("primary pending = %+v, %v", primary, err)
	}
	second, err := s.Pending(botTestProject, botTestBot)
	if err != nil || len(second) != 1 || second[0].Body != "second candidate" {
		t.Fatalf("second pending = %+v, %v", second, err)
	}
}

// TestEntriesDirsScansBotEntriesButNeverBotsAsProject pins the directory walk:
// projects/<id>/entries and projects/<id>/bots/<bot>/entries are both read,
// and the "bots" container is never mistaken for a project id.
func TestEntriesDirsScansBotEntriesButNeverBotsAsProject(t *testing.T) {
	s := openStore(t)
	primary := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, Kind: KindNote,
		Source: "chat/primary turn 1", Body: "primary",
	})
	second := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, BotID: botTestBot,
		Kind: KindNote, Source: "chat/second turn 1", Body: "second",
	})
	// A project whose id is literally "bots" is still a project: the nested
	// scan must not confuse the two levels.
	proj := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: "bots", Kind: KindNote,
		Source: "chat/bots turn 1", Body: "project named bots",
	})

	dirs, err := s.entriesDirs()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, dir := range dirs {
		found[dir.projectID+"|"+dir.botID] = true
	}
	if !found[botTestProject+"|"] || !found[botTestProject+"|"+botTestBot] || !found["bots|"] {
		t.Fatalf("entries dirs = %v", found)
	}
	if found["bots|"+botTestBot] {
		t.Fatalf("the bots container was scanned as a project: %v", found)
	}
	all, err := s.ListEntries("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]string{}
	for _, entry := range all {
		owners[entry.ID] = entry.ProjectID + "|" + entry.BotID
	}
	if owners[primary.ID] != botTestProject+"|" ||
		owners[second.ID] != botTestProject+"|"+botTestBot ||
		owners[proj.ID] != "bots|" {
		t.Fatalf("owners = %v", owners)
	}
}

// TestSearchScopeProjectMatchesBot pins SearchOptions.BotID: a project search
// stays inside (ProjectID, BotID), while a global search ignores both fields
// and keeps sharing the user's memory across projects.
func TestSearchScopeProjectMatchesBot(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: botTestProject, Kind: KindNote,
		Source: "chat/primary turn 1", Body: "shared keyword primary"})
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: botTestProject, BotID: botTestBot,
		Kind: KindNote, Source: "chat/second turn 1", Body: "shared keyword second"})
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindNote,
		Source: "chat/global turn 1", Body: "shared keyword global"})

	second, err := s.Search(SearchOptions{Scope: ScopeProject, ProjectID: botTestProject,
		BotID: botTestBot, Query: "shared keyword"})
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 || second[0].Body != "shared keyword second" {
		t.Fatalf("second bot search = %+v", second)
	}
	global, err := s.Search(SearchOptions{Scope: ScopeGlobal, ProjectID: botTestProject,
		BotID: botTestBot, Query: "shared keyword"})
	if err != nil {
		t.Fatal(err)
	}
	if len(global) != 1 || global[0].Body != "shared keyword global" {
		t.Fatalf("global search = %+v, want only the global entry", global)
	}
	all, err := s.Search(SearchOptions{Query: "shared keyword"})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("unscoped search = %+v, want every owner", all)
	}
}

// TestPrimaryWritesEmptyBotID pins the on-disk compatibility rule: the primary
// stores an empty bot_id (so old readers see the old shape), a new bot stores
// its id, and a record with no bot_id reads as the primary's.
func TestPrimaryWritesEmptyBotID(t *testing.T) {
	s := openStore(t)
	// An explicit project id is the primary's key too; it normalizes to the
	// empty value before anything is written.
	primary := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, BotID: botTestProject,
		Kind: KindNote, Source: "chat/primary turn 1", Body: "primary",
	})
	if primary.BotID != "" {
		t.Fatalf("primary bot id = %q, want empty", primary.BotID)
	}
	raw := readRaw(t, filepath.Join(s.Root(), "projects", botTestProject, "entries", primary.ID+".md"))
	if !strings.Contains(raw, "bot_id: null") && !strings.Contains(raw, "bot_id: \"\"") {
		t.Fatalf("primary entry did not write an empty bot_id:\n%s", raw)
	}
	second := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: botTestProject, BotID: botTestBot,
		Kind: KindNote, Source: "chat/second turn 1", Body: "second",
	})
	raw = readRaw(t, filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, "entries", second.ID+".md"))
	if !strings.Contains(raw, "bot_id: "+botTestBot) {
		t.Fatalf("second entry did not write its bot id:\n%s", raw)
	}
}

// TestEnsureBotLayoutLeavesPrimaryUntouched pins the write path: creating a new
// bot's memory creates only that bot's directory, never the primary's files.
func TestEnsureBotLayoutLeavesPrimaryUntouched(t *testing.T) {
	s := openStore(t)
	if _, err := s.SaveGoal(Goal{
		ProjectID: botTestProject, BotID: botTestBot,
		Title: "second", Source: "chat/second turn 1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, goalsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("writing a bot goal created the primary's goals.md: %v", err)
	}
	for _, file := range []string{factsFileName, decisionsFileName, goalsFileName} {
		if _, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, file)); err != nil {
			t.Fatalf("bot layout missing %s: %v", file, err)
		}
	}
	if info, err := os.Stat(filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, entriesDirName)); err != nil || !info.IsDir() {
		t.Fatalf("bot entries directory missing: %v", err)
	}
}

// TestDeleteGoalRecordsBotTombstoneAndAddProgressStaysInBot pins the remaining
// goal mutators: progress and status changes go to the bot's own goals.md and
// a deletion tombstone names the bot.
func TestDeleteGoalRecordsBotTombstoneAndAddProgressStaysInBot(t *testing.T) {
	s := openStore(t)
	second, err := s.SaveGoal(Goal{
		ProjectID: botTestProject, BotID: botTestBot,
		Title: "second", Source: "chat/second turn 1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddProgress(botTestProject, botTestBot, second.ID, "done once"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetGoalStatus(botTestProject, botTestBot, second.ID, GoalPaused); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetGoal(botTestProject, botTestBot, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != GoalPaused || got.LastConclusion() != "done once" {
		t.Fatalf("goal after mutations = %+v", got)
	}
	raw := readRaw(t, filepath.Join(s.Root(), "projects", botTestProject, "bots", botTestBot, goalsFileName))
	if !strings.Contains(raw, "bot_id: "+botTestBot) {
		t.Fatalf("bot goals.md is missing its bot_id:\n%s", raw)
	}
	if err := s.DeleteGoal(botTestProject, botTestBot, second.ID); err != nil {
		t.Fatal(err)
	}
	tombs, err := s.Tombstones()
	if err != nil || len(tombs) != 1 {
		t.Fatalf("tombstones = %+v, %v", tombs, err)
	}
	if tombs[0].BotID != botTestBot || !tombs[0].DeletedAt.Equal(tombs[0].DeletedAt.UTC()) {
		t.Fatalf("tombstone = %+v", tombs[0])
	}
}

func TestProjectSharedMemoryVisibleToAllBotsInProjectOnly(t *testing.T) {
	s := openStore(t)

	// Shared project convention written by one bot.
	mustWrite(t, s, Entry{
		Scope:     ScopeProjectShared,
		ProjectID: botTestProject,
		Kind:      KindInstruction,
		Source:    "chat/primary turn 1",
		Body:      "Shared convention: always run go test before releasing.",
	})
	// Private entry owned only by primary bot.
	mustWrite(t, s, Entry{
		Scope:     ScopeProject,
		ProjectID: botTestProject,
		BotID:     "",
		Kind:      KindInstruction,
		Source:    "chat/primary turn 2",
		Body:      "Primary-only private note.",
	})
	// Private entry owned only by second bot.
	mustWrite(t, s, Entry{
		Scope:     ScopeProject,
		ProjectID: botTestProject,
		BotID:     botTestBot,
		Kind:      KindInstruction,
		Source:    "chat/second turn 1",
		Body:      "Second-bot-only iOS signing note.",
	})

	primaryCore, err := s.Core(ScopeProject, botTestProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(primaryCore, "Shared convention: always run go test before releasing.") {
		t.Fatalf("primary core missing shared project memory:\n%s", primaryCore)
	}
	if !strings.Contains(primaryCore, "Primary-only private note.") || strings.Contains(primaryCore, "Second-bot-only iOS signing note.") {
		t.Fatalf("primary core private isolation broken:\n%s", primaryCore)
	}

	secondCore, err := s.Core(ScopeProject, botTestProject, botTestBot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(secondCore, "Shared convention: always run go test before releasing.") {
		t.Fatalf("second bot core missing shared project memory:\n%s", secondCore)
	}
	if !strings.Contains(secondCore, "Second-bot-only iOS signing note.") || strings.Contains(secondCore, "Primary-only private note.") {
		t.Fatalf("second bot core private isolation broken:\n%s", secondCore)
	}

	otherProjectCore, err := s.Core(ScopeProject, "other-proj", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(otherProjectCore, "Shared convention") {
		t.Fatalf("shared project memory leaked into another project:\n%s", otherProjectCore)
	}
}
