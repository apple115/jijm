package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

func workbenchTabsFixture(t *testing.T, size ...[2]int) (*App, *ui.Tester) {
	t.Helper()
	a, _, _ := composerFixture(t)
	a.projects = []Project{{ID: "p1", Name: "jijm", Path: "/code/jijm"}}
	first := a.active()
	first.meta.ProjectID = "p1"
	first.meta.Updated = 3_000
	second := newChatState("Second chat", "p1")
	second.meta.Updated = 2_000
	third := newChatState("Third chat", "p1")
	third.meta.Updated = 1_000
	a.chats = []*chatState{first, second, third}
	a.activeChatID = first.meta.ID
	a.selectedProjectID = "p1"
	a.workbenchPage = pageChat
	w, h := 1440, 900
	if len(size) > 0 {
		w, h = size[0][0], size[0][1]
	}
	tt := ui.NewTester(a.View, float32(w), float32(h))
	return a, tt
}

func TestWorkbenchChatSelectionStaysInTheWindow(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if len(a.workbenchTabs) != 1 {
		t.Fatalf("tabs = %+v, want one window", a.workbenchTabs)
	}
	first, second := a.chats[0], a.chats[1]
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != sidebarChatTitle(first.meta.Title) {
		t.Fatalf("initial tab label = %q, want %q", got, sidebarChatTitle(first.meta.Title))
	}
	if err := tt.Click("chat row " + second.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 1 {
		t.Fatalf("selecting a chat opened another tab: %+v", a.workbenchTabs)
	}
	if a.activeChatID != second.meta.ID || a.workbenchTabs[0].chatID != second.meta.ID {
		t.Fatalf("active chat = %q tab chat = %q, want %q", a.activeChatID, a.workbenchTabs[0].chatID, second.meta.ID)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != sidebarChatTitle(second.meta.Title) {
		t.Fatalf("tab label = %q, want %q", got, sidebarChatTitle(second.meta.Title))
	}
}

func TestWorkbenchPlusOpensAFreshWindow(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	a.localDocs = mustOpenLocalDocs(t, t.TempDir())
	a.localHostEndpoint = &remote.LocalEndpoint{HostID: "local-host"}
	tt.Frame()
	first := a.chats[0]
	firstID := first.meta.ID
	if err := tt.Click("new tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 2 {
		t.Fatalf("tabs = %+v, want two windows", a.workbenchTabs)
	}
	if a.workbenchActiveTab != 1 {
		t.Fatalf("active tab = %d, want 1", a.workbenchActiveTab)
	}
	if a.workbenchTabs[0].chatID != firstID {
		t.Fatalf("first window chat = %q, want %q", a.workbenchTabs[0].chatID, firstID)
	}
	if a.workbenchTabs[1].chatID == "" || a.workbenchTabs[1].chatID == firstID {
		t.Fatalf("new window did not start a fresh chat: %+v", a.workbenchTabs[1])
	}
	newID := a.workbenchTabs[1].chatID
	tt.MoveTo(ui.Point{X: 10, Y: 10})
	tt.Frame()
	label := sidebarChatTitle(first.meta.Title)
	if err := tt.Click("workbench tab " + label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchActiveTab != 0 || a.activeChatID != firstID {
		t.Fatalf("switching back active tab=%d chat=%q", a.workbenchActiveTab, a.activeChatID)
	}
	if a.workbenchTabs[1].chatID != newID {
		t.Fatalf("new window lost its chat: %+v", a.workbenchTabs[1])
	}
}

func TestWorkbenchToolPageStaysInTheWindow(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	first := a.chats[0]
	if err := tt.Click("rail git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 1 || a.workbenchPage != pageGit {
		t.Fatalf("git page opened tabs=%+v page=%v", a.workbenchTabs, a.workbenchPage)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != "Git review" {
		t.Fatalf("tab label = %q, want Git review", got)
	}
	if err := tt.Click("rail chat"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 1 || a.workbenchPage != pageChat || a.activeChatID != first.meta.ID {
		t.Fatalf("chat page tabs=%+v page=%v chat=%q", a.workbenchTabs, a.workbenchPage, a.activeChatID)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != sidebarChatTitle(first.meta.Title) {
		t.Fatalf("tab label = %q, want the chat", got)
	}
}

func TestWorkbenchSettingsStaysInTheWindow(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	a.openSettings()
	tt.Frame()
	if len(a.workbenchTabs) != 1 || !a.settingsOpen {
		t.Fatalf("settings opened tabs=%+v open=%v", a.workbenchTabs, a.settingsOpen)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != "Settings" {
		t.Fatalf("tab label = %q, want Settings", got)
	}
	a.closeSettings()
	tt.Frame()
	if len(a.workbenchTabs) != 1 || a.settingsOpen {
		t.Fatalf("settings close tabs=%+v open=%v", a.workbenchTabs, a.settingsOpen)
	}
	if got := a.workbenchTabLabel(a.workbenchTabs[0]); got != sidebarChatTitle(a.chats[0].meta.Title) {
		t.Fatalf("tab label after settings = %q, want the chat", got)
	}
}

func TestWorkbenchCloseTabKeepsItsNeighbour(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	first := a.chats[0]
	a.newWorkbenchTab()
	tt.Frame()
	if len(a.workbenchTabs) != 2 {
		t.Fatalf("tabs = %+v, want two", a.workbenchTabs)
	}
	a.closeWorkbenchTab(1)
	tt.Frame()
	if len(a.workbenchTabs) != 1 || a.workbenchActiveTab != 0 {
		t.Fatalf("after close tabs=%+v active=%d", a.workbenchTabs, a.workbenchActiveTab)
	}
	if a.activeChatID != first.meta.ID || a.workbenchTabs[0].chatID != first.meta.ID {
		t.Fatalf("neighbour chat = %q, want %q", a.activeChatID, first.meta.ID)
	}
}

func TestWorkbenchPeekDrawerAndSettingsNav(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("workbench sidebar toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	toggle, ok := tt.Find("workbench sidebar toggle")
	if !ok {
		t.Fatalf("toggle missing: %q", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: 800, Y: 500})
	tt.Frame()
	tt.MoveTo(ui.Point{X: toggle.X + toggle.W/2, Y: toggle.Y + toggle.H/2})
	tt.Frame()
	tt.Advance(130 * time.Millisecond)
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("peek drawer missing: %q", tt.Texts())
	}
	a.openSettings()
	tt.Frame()
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("settings peek drawer missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("settings nav notifications"); !ok {
		t.Fatalf("settings peek nav missing: %q", tt.Texts())
	}
	if err := tt.Click("settings nav notifications"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsForm.section != settingsSectionNotifications {
		t.Fatalf("section = %v, want notifications", a.settingsForm.section)
	}
}

func TestWorkbenchTabCloseKeepsItsSlot(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	label := sidebarChatTitle(a.chats[0].meta.Title)
	tab, ok := tt.Find("workbench tab " + label)
	if !ok {
		t.Fatalf("tab %q missing", label)
	}
	rest, ok := tt.Find("close tab " + label)
	if !ok {
		t.Fatalf("close tab %q missing at rest", label)
	}
	textAt := func() ui.Rect {
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleText && n.Name == label &&
				n.Bounds.X >= tab.X && n.Bounds.X+n.Bounds.W <= tab.X+tab.W &&
				n.Bounds.Y >= tab.Y && n.Bounds.Y+n.Bounds.H <= tab.Y+tab.H {
				return n.Bounds
			}
		}
		t.Fatalf("tab title %q not found in %+v", label, tab)
		return ui.Rect{}
	}
	before := textAt()
	if err := tt.Hover("workbench tab " + label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	hovered, ok := tt.Find("close tab " + label)
	if !ok {
		t.Fatalf("close tab %q missing on hover", label)
	}
	after := textAt()
	if before != after {
		t.Fatalf("tab title moved on hover: %+v -> %+v", before, after)
	}
	if rest.X != hovered.X || rest.W != hovered.W {
		t.Fatalf("close slot moved on hover: %+v -> %+v", rest, hovered)
	}
}

func TestWorkbenchTabCapsuleTracksActiveTab(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("new tab"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(400 * time.Millisecond)
	first := sidebarChatTitle(a.chats[0].meta.Title)
	firstTab, ok := tt.Find("workbench tab " + first)
	if !ok {
		t.Fatalf("first tab %q missing", first)
	}
	pill, ok := tt.Find("workbench tab selection")
	if !ok {
		t.Fatal("tab selection capsule missing")
	}
	if pill.X == firstTab.X && pill.X > 0 {
		t.Fatalf("capsule already on the first tab before switching: %+v", pill)
	}
	if err := tt.Click("workbench tab " + first); err != nil {
		t.Fatal(err)
	}
	tt.Advance(400 * time.Millisecond)
	pill, ok = tt.Find("workbench tab selection")
	if !ok {
		t.Fatal("tab selection capsule missing after switch")
	}
	if pill.X != firstTab.X || pill.W != firstTab.W {
		t.Fatalf("capsule = %+v, want the first tab %+v", pill, firstTab)
	}
	if want := (workbenchBandHeight - workbenchTabHeight) / 2; pill.Y != want {
		t.Fatalf("capsule Y = %v, want the band inset %v", pill.Y, want)
	}
	center := pill.Y + pill.H/2
	found := false
	for _, n := range tt.AccessAll() {
		if n.Role != ui.RoleText || n.Name != first ||
			n.Bounds.Y < firstTab.Y || n.Bounds.Y+n.Bounds.H > firstTab.Y+firstTab.H {
			continue
		}
		found = true
		if got := n.Bounds.Y + n.Bounds.H/2; got < center-0.75 || got > center+0.75 {
			t.Fatalf("tab text center Y = %v, want the capsule's %v", got, center)
		}
	}
	if !found {
		t.Fatalf("tab title %q not found inside the tab", first)
	}
}
