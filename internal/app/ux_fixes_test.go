package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSidebarProjectChatsSortByRecency puts recent conversations first
// inside each project group, with Created as the fallback for an old
// document and the id as the tiebreak.
func TestSidebarProjectChatsSortByRecency(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "one"}}
	oldest := newChatState("oldest", "p1")
	oldest.meta.Updated = 10_000
	middle := newChatState("middle", "p1")
	middle.meta.Updated = 30_000
	newest := newChatState("newest", "p1")
	newest.meta.Updated = 20_000
	// An untouched document stores no Updated; Created (seconds) stands in.
	legacy := newChatState("legacy", "p1")
	legacy.meta.Updated, legacy.meta.Created = 0, 25
	// Equal timestamps fall back to the id, never to document order.
	tieHigh := newChatState("tie-high", "p1")
	tieHigh.meta.ID, tieHigh.meta.Updated = "bbbbbbbb", 50_000
	tieLow := newChatState("tie-low", "p1")
	tieLow.meta.ID, tieLow.meta.Updated = "aaaaaaaa", 50_000
	a.chats = []*chatState{oldest, middle, newest, legacy, tieHigh, tieLow}

	groups := a.sidebarProjectGroups()
	if len(groups) != 1 {
		t.Fatalf("groups = %+v", groups)
	}
	var got []string
	for _, chat := range groups[0].chats {
		got = append(got, chat.meta.Title)
	}
	want := []string{"tie-low", "tie-high", "middle", "legacy", "newest", "oldest"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if a.chats[0] != oldest || a.chats[3] != legacy {
		t.Fatal("sorting the sidebar changed the saved chat list order")
	}
}

// TestSelectProjectChatChoosesMostRecent picks the project's latest
// conversation, not the first one the document happens to list.
func TestSelectProjectChatChoosesMostRecent(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "one"}, {ID: "p2", Name: "two"}}
	older := newChatState("older", "p1")
	older.meta.Updated = 100
	newer := newChatState("newer", "p1")
	newer.meta.Updated = 300
	a.chats = append(a.chats, older, newer)
	before := len(a.chats)

	a.selectProjectChat("p1")

	if a.active() != newer {
		t.Fatalf("active chat = %+v, want the most recent project chat", a.active().meta)
	}
	if len(a.chats) != before {
		t.Fatalf("selectProjectChat created a chat although the project has one: %d chats", len(a.chats))
	}

	a.selectProjectChat("p2")
	if len(a.chats) != before+1 || a.active().meta.ProjectID != "p2" {
		t.Fatalf("an empty project must create exactly one chat: %d chats, active %+v",
			len(a.chats), a.active().meta)
	}
}

// TestProjectSectionIconIsLeftAligned keeps the project header's folder
// glyph on the same left edge as the Runs header; the add button stays on
// the right.
func TestProjectSectionIconIsLeftAligned(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.runs = []Run{{ID: "r1", Terminal: "t7", Name: "worker", State: "live", Status: "done"}}
	tt := ui.NewTester(a.View, 1100, 720)

	// The section caps share one left edge, and the projects cap sits inside
	// its own button.
	projects, ok := tt.Find("PROJECTS")
	if !ok {
		t.Fatalf("project cap missing: %q", tt.Texts())
	}
	chats, ok := tt.Find("CHATS")
	if !ok {
		t.Fatal("chats cap missing")
	}
	if math.Abs(float64(projects.X-chats.X)) > 0.5 {
		t.Fatalf("project cap at %.1f, chats cap at %.1f: the headers do not share a left edge",
			projects.X, chats.X)
	}
	button, _ := tt.Find("project section row")
	if projects.X > button.X+button.W/2 {
		t.Fatalf("project cap is not left-aligned in its button: cap=%+v button=%+v", projects, button)
	}
	// The manager owns the one create action; the sidebar header must not
	// repeat it as another sheet icon.
	if _, ok := tt.Find("new project sidebar"); ok {
		t.Fatal("the projects header still duplicates the create action")
	}
}

// TestProjectModalClearsSidebarFilter opens the manager on the full list:
// a query typed in the sidebar must not make projects look deleted.
func TestProjectModalClearsSidebarFilter(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.projectsLoaded = true
	a.sidebarFilter = "docs"

	a.openSettingsProjects()

	if a.sidebarFilter != "" {
		t.Fatalf("the project dialog kept the sidebar filter %q", a.sidebarFilter)
	}
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("project row jijm") || !tt.HasText("project row docs") {
		t.Fatalf("the dialog hid projects behind an invisible filter: %q", tt.Texts())
	}
}

// TestProjectModalEmptyStatesHaveText replaces the dialog's icon-only
// empty states with words, and keeps the filtered state recoverable.
func TestProjectModalEmptyStatesHaveText(t *testing.T) {
	a := New("")
	a.projects = testProjects()
	a.projectsLoaded = true
	openProjectSettingsForTest(a)
	a.sidebarFilter = "nothing-matches"
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()
	if !tt.HasText("没有匹配的项目") {
		t.Fatalf("filtered empty state has no text: %q", tt.Texts())
	}
	if err := tt.Click("clear project filter"); err != nil {
		t.Fatal(err)
	}
	if a.sidebarFilter != "" {
		t.Fatalf("clear-filter action left %q", a.sidebarFilter)
	}
	tt.Frame()
	if !tt.HasText("project row jijm") || !tt.HasText("project row docs") {
		t.Fatalf("clearing the filter did not restore the list: %q", tt.Texts())
	}

	b := New("")
	b.projectsLoaded = true
	openProjectSettingsForTest(b)
	tb := ui.NewTester(b.View, 1100, 720)
	tb.Frame()
	if !tb.HasText("还没有项目") {
		t.Fatalf("empty project list has no text: %q", tb.Texts())
	}
	if _, ok := tb.Find("new project"); !ok {
		t.Fatal("the empty list lost its create entry point")
	}
}

// TestEmptyChatShowsGuidanceAndComposerPlaceholder gives an empty
// conversation a starting hint, and the composer the same guidance when it
// is empty.
func TestEmptyChatShowsGuidanceAndComposerPlaceholder(t *testing.T) {
	a := New("")
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Frame()

	if !tt.HasText("输入消息开始，或用 / 查看命令") {
		t.Fatalf("empty conversation has no guidance: %q", tt.Texts())
	}
	if _, ok := tt.Find("empty chat"); !ok {
		t.Fatalf("the empty conversation icon is gone: %q", tt.Texts())
	}
	field, ok := tt.Access("message")
	if !ok {
		t.Fatal("composer field missing")
	}
	if field.Placeholder != "输入消息，Enter 发送，Shift+Enter 换行" {
		t.Fatalf("composer placeholder = %q", field.Placeholder)
	}
}

// TestWorkerCountLineOrdersActionNeededFirst orders the workers for a
// supervisor: blocked before working before the rest, newest first within a
// rank.
func TestWorkerCountLineOrdersActionNeededFirst(t *testing.T) {
	runs := []Run{
		{ID: "done", Terminal: "t1", Name: "keep-done", State: "live", Status: "done", CreatedMS: 500},
		{ID: "working", Terminal: "t3", Name: "keep-working", State: "live", Status: "working", CreatedMS: 100},
		{ID: "blocked-old", Terminal: "t4", Name: "keep-blocked-old", State: "live", Status: "blocked", CreatedMS: 100},
		{ID: "blocked-new", Terminal: "t5", Name: "keep-blocked-new", State: "live", Status: "blocked", CreatedMS: 300},
	}
	want := []string{"keep-blocked-new", "keep-blocked-old", "keep-working", "keep-done"}
	for i, r := range sidebarRuns(runs) {
		if r.Name != want[i] {
			t.Fatalf("order %d = %q, want %q", i, r.Name, want[i])
		}
	}
}
