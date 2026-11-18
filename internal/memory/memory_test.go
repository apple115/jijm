package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func mustWrite(t *testing.T, s *Store, e Entry) Entry {
	t.Helper()
	written, err := s.WriteEntry(e)
	if err != nil {
		t.Fatalf("WriteEntry(%s): %v", e.Body, err)
	}
	return written
}

func readRaw(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	return string(data)
}

func TestLayoutIsCreated(t *testing.T) {
	s := openStore(t)
	for _, dir := range []string{
		filepath.Join("global", "entries"),
		"pending",
		"tombstones",
	} {
		if info, err := os.Stat(filepath.Join(s.Root(), dir)); err != nil || !info.IsDir() {
			t.Fatalf("expected directory %s, stat err=%v", dir, err)
		}
	}
	for _, file := range []string{
		filepath.Join("global", "instructions.md"),
		filepath.Join("global", "notes.md"),
	} {
		if _, err := os.Stat(filepath.Join(s.Root(), file)); err != nil {
			t.Fatalf("expected file %s: %v", file, err)
		}
	}

	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, Source: "chat/jc_1 turn 1", Body: "Project fact."})
	for _, file := range []string{
		filepath.Join("projects", "jijm", "facts.md"),
		filepath.Join("projects", "jijm", "decisions.md"),
		filepath.Join("projects", "jijm", "goals.md"),
		filepath.Join("projects", "jijm", "index.md"),
	} {
		if _, err := os.Stat(filepath.Join(s.Root(), file)); err != nil {
			t.Fatalf("expected project file %s: %v", file, err)
		}
	}
	if info, err := os.Stat(filepath.Join(s.Root(), "projects", "jijm", "entries")); err != nil || !info.IsDir() {
		t.Fatalf("expected project entries directory, stat err=%v", err)
	}
}

func TestEntryFrontmatterRoundtrip(t *testing.T) {
	s := openStore(t)
	created := time.Date(2026, 11, 16, 10, 20, 0, 0, time.UTC)
	updated := created.Add(90 * time.Minute)
	validTo := updated.Add(time.Hour)
	entry := Entry{
		Scope:        ScopeProject,
		ProjectID:    "jijm",
		Kind:         KindInstruction,
		Created:      created,
		Updated:      updated,
		ValidTo:      &validTo,
		SupersededBy: "m-2026-11-16-02",
		Source:       "chat/jc_8f21 turn 12",
		Confidence:   ConfidenceExplicit,
		Tags:         []string{"reporting", "quiet-hours"},
		Body:         "Keep reporting quiet during quiet hours.\n\nSecond paragraph.",
		Extra:        map[string]string{"reviewed_by": "user"},
	}
	written := mustWrite(t, s, entry)
	if !strings.HasPrefix(written.ID, "m-2026-") {
		t.Fatalf("generated id %q does not follow m-YYYY-MM-DD-NN", written.ID)
	}

	path := filepath.Join(s.Root(), "projects", "jijm", "entries", written.ID+".md")
	raw := readRaw(t, path)
	for _, want := range []string{
		"---\n",
		"id: " + written.ID,
		"scope: project",
		"project_id: jijm",
		"kind: instruction",
		"created: 2026-11-16T10:20:00Z",
		"updated: 2026-11-16T11:50:00Z",
		"valid_to: 2026-11-16T12:50:00Z",
		"superseded_by: m-2026-11-16-02",
		"source: chat/jc_8f21 turn 12",
		"confidence: explicit",
		"tags: [reporting, quiet-hours]",
		"reviewed_by: user",
		"Keep reporting quiet during quiet hours.",
		"Second paragraph.",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("entry file missing %q\n---\n%s", want, raw)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("entry mode = %o, want 600", perm)
	}

	got, err := s.GetEntry(written.ID)
	if err != nil {
		t.Fatalf("GetEntry: %v", err)
	}
	if got.Scope != ScopeProject || got.ProjectID != "jijm" || got.Kind != KindInstruction {
		t.Fatalf("scope/kind roundtrip failed: %+v", got)
	}
	if !got.Created.Equal(created) || !got.Updated.Equal(updated) {
		t.Fatalf("timestamps roundtrip failed: created=%s updated=%s", got.Created, got.Updated)
	}
	if got.ValidTo == nil || !got.ValidTo.Equal(validTo) {
		t.Fatalf("valid_to roundtrip failed: %v", got.ValidTo)
	}
	if got.SupersededBy != "m-2026-11-16-02" {
		t.Fatalf("superseded_by roundtrip failed: %q", got.SupersededBy)
	}
	if got.Source != "chat/jc_8f21 turn 12" || got.Confidence != ConfidenceExplicit {
		t.Fatalf("source/confidence roundtrip failed: %+v", got)
	}
	if strings.Join(got.Tags, ",") != "reporting,quiet-hours" {
		t.Fatalf("tags roundtrip failed: %v", got.Tags)
	}
	if got.Body != entry.Body {
		t.Fatalf("body roundtrip failed: %q", got.Body)
	}
	if got.Extra["reviewed_by"] != "user" {
		t.Fatalf("unknown field not preserved: %v", got.Extra)
	}
}

func TestMissingSourceRejected(t *testing.T) {
	s := openStore(t)
	entry := Entry{Scope: ScopeGlobal, Kind: KindInstruction, Body: "Answer briefly."}

	_, err := s.WriteEntry(entry)
	if !errors.Is(err, ErrMissingSource) {
		t.Fatalf("WriteEntry err = %v, want ErrMissingSource", err)
	}
	var invalid *ValidationError
	if !errors.As(err, &invalid) || invalid.Field != "source" {
		t.Fatalf("expected a source ValidationError, got %#v", err)
	}

	if _, err := s.Remember(entry); !errors.Is(err, ErrMissingSource) {
		t.Fatalf("Remember err = %v, want ErrMissingSource", err)
	}
	if _, err := s.SaveGoal(Goal{ProjectID: "jijm", Title: "Ship bot v1"}); !errors.Is(err, ErrMissingSource) {
		t.Fatalf("SaveGoal err = %v, want ErrMissingSource", err)
	}

	dir, err := os.ReadDir(filepath.Join(s.Root(), "global", "entries"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dir) != 0 {
		t.Fatalf("rejected entries must not be written, found %d files", len(dir))
	}
}

func TestRememberDedupesByScopeAndKind(t *testing.T) {
	s := openStore(t)

	first, err := s.Remember(Entry{
		Scope:  ScopeGlobal,
		Kind:   KindInstruction,
		Source: "chat/jc_1 turn 3",
		Body:   "Always use tabs for indentation in Go files, not spaces.",
		Tags:   []string{"style"},
	})
	if err != nil {
		t.Fatalf("Remember first: %v", err)
	}
	if !first.Created {
		t.Fatal("first Remember should create an entry")
	}

	updated, err := s.Remember(Entry{
		Scope:  ScopeGlobal,
		Kind:   KindInstruction,
		Source: "chat/jc_9 turn 7",
		Body:   "Always use tabs for indentation in Go files instead of spaces.",
		Tags:   []string{"go"},
	})
	if err != nil {
		t.Fatalf("Remember second: %v", err)
	}
	if updated.Created {
		t.Fatalf("similar memory should update, not add: %+v", updated.Entry)
	}
	if updated.Entry.ID != first.Entry.ID {
		t.Fatalf("dedupe changed the id: %q vs %q", updated.Entry.ID, first.Entry.ID)
	}
	if !updated.Entry.Created.Equal(first.Entry.Created) {
		t.Fatalf("dedupe must keep created: %s vs %s", updated.Entry.Created, first.Entry.Created)
	}
	if updated.Entry.Source != "chat/jc_9 turn 7" {
		t.Fatalf("dedupe must move source to the new evidence: %q", updated.Entry.Source)
	}
	if !updated.Entry.HasTag("style") || !updated.Entry.HasTag("go") {
		t.Fatalf("dedupe must merge tags: %v", updated.Entry.Tags)
	}

	// Same words, different kind: scope+kind is the dedupe key.
	other, err := s.Remember(Entry{
		Scope:  ScopeGlobal,
		Kind:   KindNote,
		Source: "chat/jc_9 turn 7",
		Body:   "Always use tabs for indentation in Go files, not spaces.",
	})
	if err != nil {
		t.Fatalf("Remember other kind: %v", err)
	}
	if !other.Created {
		t.Fatal("a different kind must create a new entry")
	}
	if other.Entry.ID == first.Entry.ID {
		t.Fatal("different kinds must not share an entry")
	}

	// Same words, different project: scope differs, so it must not dedupe.
	projectA, err := s.Remember(Entry{Scope: ScopeProject, ProjectID: "a", Kind: KindNote, Source: "chat/a turn 1", Body: "Always use tabs for indentation in Go files, not spaces."})
	if err != nil {
		t.Fatal(err)
	}
	projectB, err := s.Remember(Entry{Scope: ScopeProject, ProjectID: "b", Kind: KindNote, Source: "chat/b turn 1", Body: "Always use tabs for indentation in Go files, not spaces."})
	if err != nil {
		t.Fatal(err)
	}
	if !projectB.Created || projectB.Entry.ID == projectA.Entry.ID {
		t.Fatal("project memory must dedupe within a project only")
	}

	// A dissimilar memory of the same kind is a new entry.
	distinct, err := s.Remember(Entry{
		Scope:  ScopeGlobal,
		Kind:   KindInstruction,
		Source: "chat/jc_11 turn 1",
		Body:   "Never send a proactive message between midnight and seven.",
	})
	if err != nil {
		t.Fatalf("Remember distinct: %v", err)
	}
	if !distinct.Created {
		t.Fatalf("a dissimilar memory should be added: %+v", distinct.Entry)
	}

	entries, err := s.ListEntries(ScopeGlobal, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("global entries = %d, want 3 (one updated instruction, one note, one new instruction)", len(entries))
	}
}

func TestSupersedeChainAndTombstone(t *testing.T) {
	s := openStore(t)
	old := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote,
		Source: "chat/jc_8f21 turn 4", Body: "Quiet hours are 22:00-08:00.",
	})
	current := mustWrite(t, s, Entry{
		Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote,
		Source: "chat/jc_9a01 turn 2", Body: "Quiet hours are 21:00-08:00, and all weekend.",
	})
	if err := s.Supersede(old.ID, current.ID); err != nil {
		t.Fatalf("Supersede: %v", err)
	}

	view, err := s.Current(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(view) != 1 || view[0].ID != current.ID {
		t.Fatalf("current view = %+v, want only %s", view, current.ID)
	}

	// The old version stays readable and says when it stopped being true.
	stale, err := s.GetEntry(old.ID)
	if err != nil {
		t.Fatalf("old version must stay readable: %v", err)
	}
	if stale.ValidTo == nil || stale.ValidTo.IsZero() {
		t.Fatal("superseded entry must carry valid_to")
	}
	if stale.SupersededBy != current.ID {
		t.Fatalf("superseded_by = %q, want %q", stale.SupersededBy, current.ID)
	}
	if stale.Body != "Quiet hours are 22:00-08:00." {
		t.Fatalf("supersede must not rewrite the body: %q", stale.Body)
	}

	chain, err := s.History(current.ID)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(chain) != 2 || chain[0].ID != old.ID || chain[1].ID != current.ID {
		t.Fatalf("history = %+v, want [%s %s]", chain, old.ID, current.ID)
	}
	if err := s.Supersede(old.ID, current.ID); !errors.Is(err, ErrInactive) {
		t.Fatalf("second supersede err = %v, want ErrInactive", err)
	}

	if err := s.Delete(current.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	tombstoned, err := s.IsTombstoned(current.ID)
	if err != nil || !tombstoned {
		t.Fatalf("IsTombstoned = %v, %v", tombstoned, err)
	}
	if _, err := s.GetEntry(current.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted entry err = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "projects", "jijm", "entries", current.ID+".md")); !os.IsNotExist(err) {
		t.Fatalf("deleted entry file still exists: %v", err)
	}

	tombPath := filepath.Join(s.Root(), "tombstones", current.ID+".json")
	var tomb Tombstone
	if err := json.Unmarshal([]byte(readRaw(t, tombPath)), &tomb); err != nil {
		t.Fatalf("tombstone is not JSON: %v", err)
	}
	if tomb.ID != current.ID || tomb.Scope != ScopeProject || tomb.ProjectID != "jijm" || tomb.Kind != KindNote {
		t.Fatalf("tombstone = %+v", tomb)
	}

	// A tombstoned id cannot be written again.
	if _, err := s.WriteEntry(current); !errors.Is(err, ErrTombstoned) {
		t.Fatalf("rewrite of tombstoned entry err = %v, want ErrTombstoned", err)
	}
	tombs, err := s.Tombstones()
	if err != nil {
		t.Fatal(err)
	}
	if len(tombs) != 1 || tombs[0].ID != current.ID {
		t.Fatalf("tombstones = %+v", tombs)
	}
}

func TestCoreSizeCap(t *testing.T) {
	s := openStore(t)
	filler := strings.Repeat("keep the bot quiet, precise and brief ", 12)
	for i := 0; i < 120; i++ {
		mustWrite(t, s, Entry{
			Scope:  ScopeGlobal,
			Kind:   KindInstruction,
			Source: fmt.Sprintf("chat/jc_1 turn %d", i),
			Body:   fmt.Sprintf("Instruction %02d: %s", i, filler),
		})
	}
	core, err := s.Core(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("Core: %v", err)
	}
	if len(core) > CoreLimit {
		t.Fatalf("core is %d bytes, limit is %d", len(core), CoreLimit)
	}
	if len(core) < CoreLimit/2 {
		t.Fatalf("core is only %d bytes; it should use most of the budget", len(core))
	}
	if !strings.Contains(core, "# Memory core") {
		t.Fatalf("core header missing:\n%s", core[:min(len(core), 200)])
	}
}

func TestCoreExcludesFactsAndDecisions(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindInstruction, Source: "chat/jc_1 turn 1", Body: "Global rule: answer briefly."})
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindNote, Source: "chat/jc_1 turn 2", Body: "The user prefers warm replies."})
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindNote, Source: "chat/jc_2 turn 1", Body: "The staging host is staging.example.com.", Tags: []string{TagFact}})
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindDecision, Source: "chat/jc_3 turn 9", Body: "We chose SQLite FTS5 over a vector store."})
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindInstruction, Source: "chat/jc_3 turn 2", Body: "In project jijm, report in Chinese."})
	if _, err := s.SaveGoal(Goal{
		ProjectID: "jijm",
		Title:     "Ship bot v1",
		Source:    "chat/jc_8f21 turn 12",
		Plan:      []PlanStep{{Text: "write the memory package"}, {Text: "write history search", Done: true}},
	}); err != nil {
		t.Fatalf("SaveGoal: %v", err)
	}

	core, err := s.Core(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatalf("Core: %v", err)
	}
	for _, want := range []string{
		"Global rule: answer briefly.",
		"The user prefers warm replies.",
		"In project jijm, report in Chinese.",
		"Ship bot v1",
		"write the memory package",
	} {
		if !strings.Contains(core, want) {
			t.Fatalf("core missing %q:\n%s", want, core)
		}
	}
	for _, forbidden := range []string{"staging.example.com", "SQLite FTS5"} {
		if strings.Contains(core, forbidden) {
			t.Fatalf("core must never inject %q:\n%s", forbidden, core)
		}
	}
	if strings.Contains(core, "write history search") {
		t.Fatalf("core should only list open plan steps:\n%s", core)
	}

	globalCore, err := s.Core(ScopeGlobal, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(globalCore, "staging.example.com") {
		t.Fatalf("global core must exclude facts:\n%s", globalCore)
	}
}

func TestCoreIsScopedToOneProject(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "other", Kind: KindGoal, Source: "chat/o turn 1", Body: "Other project commitment."})
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindGoal, Source: "chat/j turn 1", Body: "Jijm commitment."})
	core, err := s.Core(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(core, "Jijm commitment.") {
		t.Fatalf("core missing own project memory:\n%s", core)
	}
	if strings.Contains(core, "Other project commitment.") {
		t.Fatalf("core leaked another project's memory:\n%s", core)
	}
}

func TestGoalRoundtrip(t *testing.T) {
	s := openStore(t)
	saved, err := s.SaveGoal(Goal{
		ProjectID: "jijm",
		Title:     "Ship bot v1",
		Status:    GoalActive,
		Plan: []PlanStep{
			{Text: "write the memory package", Done: true},
			{Text: "write history search"},
		},
		Chats:  []string{"jc_8f21"},
		Runs:   []string{"r-12"},
		Source: "chat/jc_8f21 turn 12",
		Extra:  map[string]string{"owner": "user"},
	})
	if err != nil {
		t.Fatalf("SaveGoal: %v", err)
	}
	if saved.ID == "" || !strings.HasPrefix(saved.ID, "g-") {
		t.Fatalf("goal id = %q, want g-...", saved.ID)
	}

	raw := readRaw(t, filepath.Join(s.Root(), "projects", "jijm", "goals.md"))
	for _, want := range []string{
		"# Goals",
		goalBlockStart,
		"id: " + saved.ID,
		"title: Ship bot v1",
		"status: active",
		"source: chat/jc_8f21 turn 12",
		"chats: [jc_8f21]",
		"runs: [r-12]",
		"owner: user",
		"## plan",
		"- [x] write the memory package",
		"- [ ] write history search",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("goals.md missing %q:\n%s", want, raw)
		}
	}

	got, err := s.GetGoal("jijm", "", saved.ID)
	if err != nil {
		t.Fatalf("GetGoal: %v", err)
	}
	if got.Title != "Ship bot v1" || got.Status != GoalActive || got.Source != "chat/jc_8f21 turn 12" {
		t.Fatalf("goal roundtrip failed: %+v", got)
	}
	if len(got.Plan) != 2 || !got.Plan[0].Done || got.Plan[1].Done || got.Plan[1].Text != "write history search" {
		t.Fatalf("plan roundtrip failed: %+v", got.Plan)
	}
	if len(got.OpenSteps()) != 1 || got.OpenSteps()[0].Text != "write history search" {
		t.Fatalf("open steps = %+v", got.OpenSteps())
	}
	if strings.Join(got.Chats, ",") != "jc_8f21" || strings.Join(got.Runs, ",") != "r-12" {
		t.Fatalf("links roundtrip failed: chats=%v runs=%v", got.Chats, got.Runs)
	}
	if got.Extra["owner"] != "user" {
		t.Fatalf("unknown goal field lost: %v", got.Extra)
	}

	if _, err := s.AddProgress("jijm", "", saved.ID, "Chose local files over a database."); err != nil {
		t.Fatalf("AddProgress: %v", err)
	}
	got, err = s.GetGoal("jijm", "", saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastConclusion() != "Chose local files over a database." {
		t.Fatalf("progress = %+v", got.Progress)
	}
	if len(got.Progress) != 1 || got.Progress[0].At.IsZero() {
		t.Fatalf("progress needs a timestamp: %+v", got.Progress)
	}
	if _, err := s.AddProgress("jijm", "", saved.ID, "   "); err == nil {
		t.Fatal("empty progress must be rejected")
	}

	active, err := s.ActiveGoals("jijm", "")
	if err != nil || len(active) != 1 {
		t.Fatalf("ActiveGoals = %v, %v", active, err)
	}
	if _, err := s.SetGoalStatus("jijm", "", saved.ID, GoalDone); err != nil {
		t.Fatalf("SetGoalStatus: %v", err)
	}
	active, err = s.ActiveGoals("jijm", "")
	if err != nil || len(active) != 0 {
		t.Fatalf("done goal still active: %v, %v", active, err)
	}
	core, err := s.Core(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(core, "Ship bot v1") {
		t.Fatalf("done goal must leave the core:\n%s", core)
	}

	if err := s.DeleteGoal("jijm", "", saved.ID); err != nil {
		t.Fatalf("DeleteGoal: %v", err)
	}
	if _, err := s.GetGoal("jijm", "", saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted goal err = %v, want ErrNotFound", err)
	}
	if tombstoned, err := s.IsTombstoned(saved.ID); err != nil || !tombstoned {
		t.Fatalf("deleted goal must leave a tombstone: %v, %v", tombstoned, err)
	}
}

func TestGoalIDsAreUniquePerDay(t *testing.T) {
	s := openStore(t)
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		goal, err := s.SaveGoal(Goal{ProjectID: "jijm", Title: fmt.Sprintf("Goal %d", i), Source: "chat/jc_1 turn 1"})
		if err != nil {
			t.Fatalf("SaveGoal %d: %v", i, err)
		}
		if seen[goal.ID] {
			t.Fatalf("duplicate goal id %q", goal.ID)
		}
		seen[goal.ID] = true
	}
	goals, err := s.Goals("jijm", "")
	if err != nil || len(goals) != 3 {
		t.Fatalf("Goals = %d, %v", len(goals), err)
	}
}

func TestIndexGeneration(t *testing.T) {
	s := openStore(t)
	global := mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindInstruction, Source: "chat/jc_1 turn 1", Body: "Global rule: answer briefly."})
	project := mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, Source: "chat/jc_2 turn 3", Body: "The deploy target is a single Mac mini.\nSecond line is not in the index."})

	// WriteEntry already refreshes the index; RebuildIndex must agree and be
	// safe to call on its own.
	content, err := s.RebuildIndex(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatalf("RebuildIndex: %v", err)
	}
	if onDisk := readRaw(t, filepath.Join(s.Root(), "projects", "jijm", "index.md")); onDisk != content {
		t.Fatalf("index.md does not match RebuildIndex output")
	}

	var lines []string
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "- ") {
			lines = append(lines, line)
		}
	}
	if len(lines) != 1 {
		t.Fatalf("project index has %d entry lines, want 1:\n%s", len(lines), content)
	}
	for _, want := range []string{project.ID, "note", "The deploy target is a single Mac mini.", "updated "} {
		if !strings.Contains(lines[0], want) {
			t.Fatalf("index line missing %q: %s", want, lines[0])
		}
	}
	if strings.Contains(content, "Second line") {
		t.Fatalf("index should show one summary line per entry:\n%s", content)
	}

	globalIndex := readRaw(t, filepath.Join(s.Root(), "global", "index.md"))
	if !strings.Contains(globalIndex, global.ID) || strings.Contains(globalIndex, project.ID) {
		t.Fatalf("global index is wrong:\n%s", globalIndex)
	}

	// After a supersede the index marks the old version without dropping it.
	replacement := mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, Source: "chat/jc_2 turn 4", Body: "The deploy target is a Linux box now."})
	if err := s.Supersede(project.ID, replacement.ID); err != nil {
		t.Fatal(err)
	}
	content, err = s.RebuildIndex(ScopeProject, "jijm", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "superseded by "+replacement.ID) {
		t.Fatalf("index does not show the supersede chain:\n%s", content)
	}
	if !strings.Contains(content, project.ID) || !strings.Contains(content, replacement.ID) {
		t.Fatalf("index must list old and new versions:\n%s", content)
	}
}

func TestToleratesUserEditsAndUnknownFields(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, Source: "chat/jc_1 turn 1", Body: "Placeholder."})

	dir := filepath.Join(s.Root(), "projects", "jijm", "entries")
	path := filepath.Join(dir, "m-hand-edited.md")
	handEdited := strings.Join([]string{
		"---",
		"id: m-hand-edited",
		"kind: note",
		"source: \"chat/jc_7 turn 2: user said so\"",
		"tags: [hand, edited]",
		"future_field: keep me",
		"owner: someone",
		"---",
		"",
		"A hand written memory.",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(handEdited), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetEntry("m-hand-edited")
	if err != nil {
		t.Fatalf("hand-edited entry must be readable: %v", err)
	}
	if got.Body != "A hand written memory." {
		t.Fatalf("body = %q", got.Body)
	}
	if got.Source != "chat/jc_7 turn 2: user said so" {
		t.Fatalf("quoted source = %q", got.Source)
	}
	if got.Extra["future_field"] != "keep me" || got.Extra["owner"] != "someone" {
		t.Fatalf("unknown fields = %v", got.Extra)
	}
	if got.Confidence != ConfidenceExplicit {
		t.Fatalf("missing confidence should default to explicit, got %q", got.Confidence)
	}

	// A rewrite must keep the fields this package does not understand.
	if _, err := s.WriteEntry(got); err != nil {
		t.Fatalf("WriteEntry of hand-edited entry: %v", err)
	}
	raw := readRaw(t, path)
	if !strings.Contains(raw, "future_field: keep me") || !strings.Contains(raw, "owner: someone") {
		t.Fatalf("unknown fields were dropped on rewrite:\n%s", raw)
	}
	if !strings.Contains(raw, `source: "chat/jc_7 turn 2: user said so"`) {
		t.Fatalf("source with a colon was not quoted:\n%s", raw)
	}

	// No frontmatter at all: read as a note body instead of failing.
	barePath := filepath.Join(dir, "m-bare.md")
	if err := os.WriteFile(barePath, []byte("Just a body, no frontmatter.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bare, err := s.GetEntry("m-bare")
	if err != nil {
		t.Fatalf("bare entry: %v", err)
	}
	if bare.Body != "Just a body, no frontmatter." || bare.Kind != KindNote {
		t.Fatalf("bare entry = %+v", bare)
	}

	// A torn frontmatter fence is also read as a body, not as an error.
	tornPath := filepath.Join(dir, "m-torn.md")
	if err := os.WriteFile(tornPath, []byte("---\nid: m-torn\nnot: closed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	torn, err := s.GetEntry("m-torn")
	if err != nil {
		t.Fatalf("torn frontmatter must not break reads: %v", err)
	}
	if !strings.Contains(torn.Body, "not: closed") {
		t.Fatalf("torn frontmatter body = %q", torn.Body)
	}

	// Writing a user file without source is refused: the rule lives at the
	// write path.
	if _, err := s.WriteEntry(Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, ID: "m-no-source", Body: "x"}); !errors.Is(err, ErrMissingSource) {
		t.Fatalf("err = %v, want ErrMissingSource", err)
	}
}

func TestSearchAndPending(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindInstruction, Source: "chat/jc_1 turn 1", Body: "Answer in Chinese, briefly."})
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindDecision, Source: "chat/jc_2 turn 5", Body: "Use SQLite FTS5 for history search.", Tags: []string{"history"}})

	hits, err := s.Search(SearchOptions{ProjectID: "jijm", Scope: ScopeProject, Query: "sqlite fts5"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 || hits[0].Kind != KindDecision {
		t.Fatalf("project search hits = %+v", hits)
	}
	globalHits, err := s.Search(SearchOptions{Scope: ScopeGlobal, Query: "chinese"})
	if err != nil || len(globalHits) != 1 {
		t.Fatalf("global search hits = %+v, %v", globalHits, err)
	}
	none, err := s.Search(SearchOptions{Query: "nonexistent-keyword"})
	if err != nil || len(none) != 0 {
		t.Fatalf("expected no hits, got %+v, %v", none, err)
	}
	// Facts stay searchable even though they are not injected.
	if _, err := s.Remember(Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindNote, Source: "chat/jc_3 turn 1", Body: "Staging is staging.example.com.", Tags: []string{TagFact}}); err != nil {
		t.Fatal(err)
	}
	hits, err = s.Search(SearchOptions{Scope: ScopeProject, ProjectID: "jijm", Query: "staging.example.com"})
	if err != nil || len(hits) != 1 || !hits[0].IsFact() {
		t.Fatalf("fact search hits = %+v, %v", hits, err)
	}

	if err := s.AppendPending("jijm", "", Candidate{Kind: KindNote, Body: "Candidate memory.", Source: "chat/jc_4 turn 1"}); err != nil {
		t.Fatalf("AppendPending: %v", err)
	}
	if err := s.AppendPending("jijm", "", Candidate{Kind: KindNote, Body: "No source"}); !errors.Is(err, ErrMissingSource) {
		t.Fatalf("pending without source err = %v, want ErrMissingSource", err)
	}
	pending, err := s.Pending("jijm", "")
	if err != nil || len(pending) != 1 || pending[0].Body != "Candidate memory." {
		t.Fatalf("Pending = %+v, %v", pending, err)
	}
}

func TestAtomicWritesLeaveNoTempFiles(t *testing.T) {
	s := openStore(t)
	mustWrite(t, s, Entry{Scope: ScopeProject, ProjectID: "jijm", Kind: KindDecision, Source: "chat/jc_1 turn 1", Body: "Decision one."})
	if _, err := s.SaveGoal(Goal{ProjectID: "jijm", Title: "Goal", Source: "chat/jc_1 turn 1"}); err != nil {
		t.Fatal(err)
	}
	root := s.Root()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(info.Name(), ".tmp-") {
			t.Fatalf("leftover temp file: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCurrentIsTimeOrdered(t *testing.T) {
	s := openStore(t)
	early := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	late := early.Add(48 * time.Hour)
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindNote, Source: "chat/jc_1 turn 1", Body: "Later memory.", Created: late, Updated: late})
	mustWrite(t, s, Entry{Scope: ScopeGlobal, Kind: KindNote, Source: "chat/jc_1 turn 2", Body: "Earlier memory.", Created: early, Updated: early})
	entries, err := s.Current(ScopeGlobal, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Body != "Earlier memory." || entries[1].Body != "Later memory." {
		t.Fatalf("current view not time ordered: %+v", entries)
	}
}

func TestIDsAndPathsAreValidated(t *testing.T) {
	s := openStore(t)
	if _, err := s.WriteEntry(Entry{Scope: ScopeProject, ProjectID: "../escape", Kind: KindNote, Source: "chat/x turn 1", Body: "x"}); err == nil {
		t.Fatal("path-traversing project id must be rejected")
	}
	if _, err := s.GetEntry("../global/entries/x"); err == nil {
		t.Fatal("path-traversing entry id must be rejected")
	}
	if _, err := s.Goals("../escape", ""); err == nil {
		t.Fatal("path-traversing project id must be rejected for goals")
	}
}
