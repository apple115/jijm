package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
)

// botMemoryFixture seeds one project's curated memory: behavior, a fact, a
// decision, an active goal, a pending candidate, a deleted entry and one
// global behavior entry. The bot chat is the active chat, so the memory page
// opens onto the real bot page.
type botMemoryFixture struct {
	app         *App
	tester      *ui.Tester
	instruction memory.Entry
	fact        memory.Entry
	decision    memory.Entry
	note        memory.Entry
	global      memory.Entry
	goal        memory.Goal
	deleted     memory.Tombstone
}

func newBotMemoryFixture(t *testing.T) botMemoryFixture {
	t.Helper()
	a, tt, _, _, _, _ := botSurfaceFixture(t)
	root, err := BotMemoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	store, err := memory.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)
	write := func(e memory.Entry) memory.Entry {
		t.Helper()
		got, err := store.WriteEntry(e)
		if err != nil {
			t.Fatalf("write %q: %v", e.ID, err)
		}
		return got
	}
	instruction := write(memory.Entry{
		ID: "m-2026-11-16-01", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindInstruction, Body: "回复用中文，先给结论",
		Source: "chat/a turn 1", Confidence: memory.ConfidenceExplicit,
		Created: base, Updated: base,
	})
	fact := write(memory.Entry{
		ID: "m-2026-11-16-02", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindNote, Body: "项目使用 Go 1.25", Tags: []string{memory.TagFact},
		Source: "chat/a turn 2", Confidence: memory.ConfidenceExplicit,
		Created: base.Add(time.Minute), Updated: base.Add(time.Minute),
	})
	decision := write(memory.Entry{
		ID: "m-2026-11-16-03", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindDecision, Body: "看板放在 bot 页左侧",
		Source: "chat/a turn 3", Confidence: memory.ConfidenceExplicit,
		Created: base.Add(2 * time.Minute), Updated: base.Add(2 * time.Minute),
	})
	note := write(memory.Entry{
		ID: "m-2026-11-16-04", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindNote, Body: "命名沿用现有风格",
		Source: "chat/a turn 4", Confidence: memory.ConfidenceExtracted,
		Created: base.Add(3 * time.Minute), Updated: base.Add(3 * time.Minute),
	})
	global := write(memory.Entry{
		ID: "m-2026-11-16-05", Scope: memory.ScopeGlobal,
		Kind: memory.KindInstruction, Body: "叫我 apple",
		Source: "chat/g turn 1", Confidence: memory.ConfidenceExplicit,
		Created: base.Add(4 * time.Minute), Updated: base.Add(4 * time.Minute),
	})
	removed := write(memory.Entry{
		ID: "m-2026-11-16-06", Scope: memory.ScopeProject, ProjectID: "p1",
		Kind: memory.KindNote, Body: "临时结论",
		Source: "chat/a turn 5", Confidence: memory.ConfidenceExtracted,
		Created: base.Add(5 * time.Minute), Updated: base.Add(5 * time.Minute),
	})
	if err := store.DeleteWithReason(removed.ID, "已被新结论取代"); err != nil {
		t.Fatal(err)
	}
	tombs, err := store.Tombstones()
	if err != nil || len(tombs) != 1 {
		t.Fatalf("tombstones = %d, %v", len(tombs), err)
	}
	goal, err := store.SaveGoal(memory.Goal{
		ID: "g-2026-11-16-01", ProjectID: "p1", Title: "Bot UI v1",
		Status: memory.GoalActive, Source: "chat/a turn 6",
		Plan: []memory.PlanStep{
			{Text: "Bot 独立页", Done: true},
			{Text: "记忆页"},
		},
		Progress: []memory.Progress{{At: base.Add(6 * time.Minute), Conclusion: "左侧看板已上线"}},
		Created:  base.Add(6 * time.Minute), Updated: base.Add(6 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendPending("p1", "", memory.Candidate{
		Kind: memory.KindNote, Body: "候选：用 FTS5 建历史索引",
		Source: "chat/a turn 7", Confidence: memory.ConfidenceExtracted,
		Created: base.Add(7 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	return botMemoryFixture{
		app: a, tester: tt, instruction: instruction, fact: fact,
		decision: decision, note: note, global: global, goal: goal,
		deleted: tombs[0],
	}
}

// TestBotMemoryLoadReadsEverySurface covers the one read the page does: the
// project's entries, the global entries 核心 needs, the goals, the pending
// candidates and the tombstones, with the default selection on 全部's first
// row.
func TestBotMemoryLoadReadsEverySurface(t *testing.T) {
	f := newBotMemoryFixture(t)
	a := f.app
	a.openBotMemory("p1", "p1")
	s := a.botSurface

	if s.memoryErr != "" || !s.memoryLoaded {
		t.Fatalf("memory load failed: %q loaded=%v", s.memoryErr, s.memoryLoaded)
	}
	if !s.memoryOpen || s.memoryProjectID != "p1" {
		t.Fatalf("memory page state = %+v", s)
	}
	if s.memoryFilter != botMemoryFilterAll {
		t.Fatalf("default filter = %q, want %q", s.memoryFilter, botMemoryFilterAll)
	}
	if len(s.memoryEntries) != 5 {
		t.Fatalf("entries = %d, want 4 project + 1 global", len(s.memoryEntries))
	}
	if len(s.memoryGoals) != 1 || s.memoryGoals[0].Title != "Bot UI v1" {
		t.Fatalf("goals = %+v", s.memoryGoals)
	}
	if len(s.memoryPending) != 1 || !strings.Contains(s.memoryPending[0].Body, "FTS5") {
		t.Fatalf("pending = %+v", s.memoryPending)
	}
	if len(s.memoryTombstones) != 1 || s.memoryTombstones[0].ID != f.deleted.ID {
		t.Fatalf("tombstones = %+v", s.memoryTombstones)
	}
	if want := "entry:" + f.instruction.ID; s.memorySelected != want {
		t.Fatalf("default selection = %q, want %q", s.memorySelected, want)
	}
}

// TestBotMemoryFiltersGroupTheRightRows pins each filter's mapping to memory
// semantics: 全部 is the active current view plus goals, 核心 is behavior,
// 事实 and 决策 split the data kinds, and the last three are their own lists.
func TestBotMemoryFiltersGroupTheRightRows(t *testing.T) {
	f := newBotMemoryFixture(t)
	a := f.app
	a.openBotMemory("p1", "p1")
	s := a.botSurface

	groups := func(filter string) map[string]int {
		t.Helper()
		out := map[string]int{}
		for _, group := range botMemoryGroupsFor(filter, s.memoryProjectID, s.memoryBotID,
			s.memoryEntries, s.memoryGoals, s.memoryPending, s.memoryTombstones) {
			out[group.title] = len(group.rows)
		}
		return out
	}
	want := map[string]map[string]int{
		botMemoryFilterAll:      {"Project memory": 4, "Global memory": 1, "Goal": 1},
		botMemoryFilterCore:     {"Project memory": 2, "Global memory": 1},
		botMemoryFilterFact:     {"Project memory": 2},
		botMemoryFilterDecision: {"Project memory": 1},
		botMemoryFilterGoal:     {"Goal": 1},
		botMemoryFilterPending:  {"Pending": 1},
		botMemoryFilterDeleted:  {"Deleted": 1},
	}
	for filter, wantGroups := range want {
		got := groups(filter)
		if len(got) != len(wantGroups) {
			t.Fatalf("%s groups = %v, want %v", filter, got, wantGroups)
		}
		for title, count := range wantGroups {
			if got[title] != count {
				t.Fatalf("%s group %q count = %d, want %d", filter, title, got[title], count)
			}
		}
	}
}

// TestBotMemoryPageShowsListAndSelectedDetail pins the page itself: the
// filter chips, the grouped list with counts, the selected row's detail, and
// the read-only footer. Switching filters reselects the first row of that
// filter instead of leaving the detail on a row the list no longer shows.
func TestBotMemoryPageShowsListAndSelectedDetail(t *testing.T) {
	f := newBotMemoryFixture(t)
	a := f.app
	a.openBotMemory("p1", "p1")
	tt := f.tester
	tt.Frame()

	for _, label := range []string{
		"memory filter all", "memory filter core", "memory filter fact",
		"memory filter decision", "memory filter goal",
		"memory filter pending", "memory filter deleted",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("filter chip %q missing: %q", label, tt.Texts())
		}
	}
	if _, ok := tt.Find("memory group Project memory 4"); !ok {
		t.Fatalf("the All list has no Project memory group with 4 rows: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory group Global memory 1"); !ok {
		t.Fatalf("the All list has no Global memory group: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory group Goal 1"); !ok {
		t.Fatalf("the All list has no Goal group: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory detail entry:" + f.instruction.ID); !ok {
		t.Fatalf("the default detail is not the first All row: %q", tt.Texts())
	}
	for _, want := range []string{f.instruction.Body, f.instruction.Source, "Explicit", "Created"} {
		if !tt.HasText(want) {
			t.Fatalf("the entry detail is missing %q: %q", want, tt.Texts())
		}
	}
	if _, ok := tt.Find("memory new"); !ok {
		t.Fatalf("the page has no new-memory action: %q", tt.Texts())
	}
	if _, ok := tt.Find("memory edit"); !ok {
		t.Fatalf("the page has no edit action: %q", tt.Texts())
	}

	if err := tt.Click("memory filter decision"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.botSurface.memoryFilter != botMemoryFilterDecision {
		t.Fatalf("filter chip selected %q", a.botSurface.memoryFilter)
	}
	if want := "entry:" + f.decision.ID; a.botSurface.memorySelected != want {
		t.Fatalf("decision filter selected %q, want %q", a.botSurface.memorySelected, want)
	}
	if _, ok := tt.Find("memory detail entry:" + f.decision.ID); !ok {
		t.Fatalf("the decision detail did not open: %q", tt.Texts())
	}
	if !tt.HasText(f.decision.Body) || !tt.HasText(f.decision.Source) {
		t.Fatalf("the decision detail is incomplete: %q", tt.Texts())
	}

	a.botMemorySetFilter(botMemoryFilterGoal)
	tt.Frame()
	if want := "goal:" + f.goal.ID; a.botSurface.memorySelected != want {
		t.Fatalf("goal filter selected %q, want %q", a.botSurface.memorySelected, want)
	}
	if _, ok := tt.Find("memory detail goal:" + f.goal.ID); !ok {
		t.Fatalf("the goal detail did not open: %q", tt.Texts())
	}
	for _, want := range []string{f.goal.Title, "In progress", "Bot 独立页", "左侧看板已上线", "1 open"} {
		if !tt.HasText(want) {
			t.Fatalf("the goal detail is missing %q: %q", want, tt.Texts())
		}
	}

	a.botMemorySetFilter(botMemoryFilterDeleted)
	tt.Frame()
	if want := "tombstone:" + f.deleted.ID; a.botSurface.memorySelected != want {
		t.Fatalf("deleted filter selected %q, want %q", a.botSurface.memorySelected, want)
	}
	if _, ok := tt.Find("memory detail tombstone:" + f.deleted.ID); !ok {
		t.Fatalf("the tombstone detail did not open: %q", tt.Texts())
	}
	for _, want := range []string{f.deleted.ID, "已被新结论取代", "Deleted at"} {
		if !tt.HasText(want) {
			t.Fatalf("the tombstone detail is missing %q: %q", want, tt.Texts())
		}
	}

	a.botMemorySetFilter(botMemoryFilterPending)
	tt.Frame()
	if _, ok := tt.Find("memory detail pending:0"); !ok {
		t.Fatalf("the pending detail did not open: %q", tt.Texts())
	}
	for _, want := range []string{"候选：用 FTS5 建历史索引", "Pending", "chat/a turn 7"} {
		if !tt.HasText(want) {
			t.Fatalf("the pending detail is missing %q: %q", want, tt.Texts())
		}
	}
}
