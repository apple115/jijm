package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSidebarRunClickRevealsItsOwnChatAndCard is the sidebar half of a
// notification reveal: a run owned by a background chat must switch to that
// chat and open its card, not select the run behind another conversation.
func TestSidebarRunClickRevealsItsOwnChatAndCard(t *testing.T) {
	settingsFile(t)
	a := New("")
	first := newChatState("first chat", "")
	second := newChatState("second chat", "")
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID
	a.loadActiveMirror(first)
	a.runs = []Run{{ID: "r1", ChatID: second.meta.ID, Terminal: "t7", Name: "worker",
		State: "live", Status: "done", Turn: 1}}
	a.syncChats()
	a.sidebarView().runsOpen = true

	tt := ui.NewTester(a.View, 1100, 720)
	if a.activeChatID != first.meta.ID {
		t.Fatalf("active chat before click = %q", a.activeChatID)
	}
	if err := tt.Click("run row worker"); err != nil {
		t.Fatal(err)
	}
	if a.activeChatID != second.meta.ID {
		t.Fatalf("sidebar click left chat %q active, want the run's own %q",
			a.activeChatID, second.meta.ID)
	}
	if a.selectedRun != "r1" || !a.cardOpen("r1") {
		t.Fatalf("run selection = %q, card open %v", a.selectedRun, a.cardOpen("r1"))
	}
	tt.Frame()
	if !tt.HasText("refresh worker screen") {
		t.Fatalf("the revealed card did not open: %q", tt.Texts())
	}
}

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

	icon, ok := tt.Find("project section icon")
	if !ok {
		t.Fatalf("project icon missing: %q", tt.Texts())
	}
	runsIcon, ok := tt.Find("runs section")
	if !ok {
		t.Fatal("runs icon missing")
	}
	if math.Abs(float64(icon.X-runsIcon.X)) > 0.5 {
		t.Fatalf("project icon at %.1f, runs icon at %.1f: the headers do not share a left edge",
			icon.X, runsIcon.X)
	}
	button, _ := tt.Find("project section")
	if icon.X > button.X+button.W/2 {
		t.Fatalf("project icon is not left-aligned in its button: icon=%+v button=%+v", icon, button)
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

	a.openProjectModal()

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
	a.projectModalOpen = true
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
	b.projectModalOpen = true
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

// TestRunsSectionOrdersActionNeededFirst orders the sidebar for a
// supervisor: blocked before working before the rest, newest first within a
// rank, with the filter still narrowing the list.
func TestRunsSectionOrdersActionNeededFirst(t *testing.T) {
	a := New("")
	a.sidebarFilter = "keep-"
	a.runs = []Run{
		{ID: "done", Terminal: "t1", Name: "keep-done", State: "live", Status: "done", CreatedMS: 500},
		{ID: "hidden", Terminal: "t2", Name: "hidden", State: "live", Status: "blocked", CreatedMS: 999},
		{ID: "working", Terminal: "t3", Name: "keep-working", State: "live", Status: "working", CreatedMS: 100},
		{ID: "blocked-old", Terminal: "t4", Name: "keep-blocked-old", State: "live", Status: "blocked", CreatedMS: 100},
		{ID: "blocked-new", Terminal: "t5", Name: "keep-blocked-new", State: "live", Status: "blocked", CreatedMS: 300},
	}
	tt := ui.NewTester(a.View, 1100, 720)

	want := []string{"keep-blocked-new", "keep-blocked-old", "keep-working", "keep-done"}
	lastY := float32(-1)
	for _, name := range want {
		row, ok := tt.Find("run row " + name)
		if !ok {
			t.Fatalf("%s missing: %q", name, tt.Texts())
		}
		if row.Y <= lastY {
			t.Fatalf("%s at Y=%.1f is not below the previous run at %.1f", name, row.Y, lastY)
		}
		lastY = row.Y
	}
	if _, ok := tt.Find("run row hidden"); ok {
		t.Fatal("the sidebar filter stopped narrowing the runs")
	}
	if _, ok := tt.Find("blocked runs count"); !ok {
		t.Fatal("the blocked count is missing next to the section count")
	}
}
