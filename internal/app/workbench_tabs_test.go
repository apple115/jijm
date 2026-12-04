package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
	tt := ui.NewTester(a.View, w, h)
	return a, tt
}

func TestWorkbenchSettingsTabCloseReturnsToThePreviousTab(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tab, ok := tt.Find("workbench tab Settings")
	if !ok {
		t.Fatalf("Settings tab missing: %q", tt.Texts())
	}
	tt.Move(tab.X+tab.W/2, tab.Y+tab.H/2)
	tt.Frame()
	if err := tt.Click("close tab Settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen || len(a.workbenchTabs) != 1 || a.workbenchTabs[0].kind != workbenchTabChat {
		t.Fatalf("closing Settings open=%v tabs=%+v", a.settingsOpen, a.workbenchTabs)
	}
}

func TestWorkbenchSettingsReturnsToAToolTab(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("rail git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageGit {
		t.Fatalf("page = %v, want git", a.workbenchPage)
	}
	if err := tt.Click("sidebar settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen || a.workbenchPage != pageGit {
		t.Fatalf("Settings returned to page %v open=%v", a.workbenchPage, a.settingsOpen)
	}
	if tab, ok := a.activeWorkbenchTab(); !ok || tab.kind != workbenchTabTool || tab.page != pageGit {
		t.Fatalf("active tab = %+v, want Git review", tab)
	}
}

func TestWorkbenchSettingsPeekDrawerCarriesTheSettingsNav(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("workbench sidebar toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	toggle, _ := tt.Find("workbench sidebar toggle")
	tt.Move(800, 500)
	tt.Frame()
	tt.Move(toggle.X+toggle.W/2, toggle.Y+toggle.H/2)
	tt.Frame()
	tt.Advance(130 * time.Millisecond)
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("settings peek drawer missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("settings nav appearance"); !ok {
		t.Fatalf("the peek drawer does not carry the settings nav: %q", tt.Texts())
	}
	if err := tt.Click("settings nav notifications"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsForm.section != settingsSectionNotifications {
		t.Fatalf("the drawer row did not switch sections: %v", a.settingsForm.section)
	}
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatal("the settings drawer stayed after a row click")
	}
}

func TestWorkbenchTabStripKeepsThePlusReachable(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("extra-%02d", i)
		a.chats = append(a.chats, &chatState{meta: Chat{ID: id, Title: "Extra tab " + id, ProjectID: "p1"}})
		a.workbenchTabs = append(a.workbenchTabs, chatWorkbenchTab(id))
	}
	tt.Frame()
	plus, ok := tt.Find("new tab")
	if !ok || plus.W <= 0 {
		t.Fatalf("the + is missing: %q", tt.Texts())
	}
	if plus.X < 0 || plus.X+plus.W > 1440 {
		t.Fatalf("the + left the window: %+v", plus)
	}
	tab, ok := tt.Find("workbench tab Extra tab extra-00")
	if !ok || tab.W != workbenchTabWidth || tab.H != workbenchTabHeight {
		t.Fatalf("tab = %+v, want 170x26", tab)
	}
}

func TestWorkbenchBandTabsGeometryAndColors(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	band, ok := tt.Find("workbench band")
	if !ok || band.H != workbenchBandHeight || band.Y != 0 {
		t.Fatalf("band = %+v, want a 38 DIP strip at the top", band)
	}
	tab, ok := tt.Find("workbench tab " + sidebarChatTitle(a.active().meta.Title))
	if !ok {
		t.Fatalf("the active chat has no tab: %q", tt.Texts())
	}
	if tab.W != workbenchTabWidth || tab.H != workbenchTabHeight {
		t.Fatalf("tab = %vx%v, want %vx%v", tab.W, tab.H, workbenchTabWidth, workbenchTabHeight)
	}
	if tab.X != workbenchTabStart {
		t.Fatalf("tab X = %v, want the page surface edge %v", tab.X, workbenchTabStart)
	}
	surface, ok := tt.Find("workbench surface")
	if !ok {
		t.Fatalf("surface missing: %q", tt.Texts())
	}
	if surface.Y-(tab.Y+tab.H) != 6 {
		t.Fatalf("tab bottom %.1f to surface top %.1f = %.1f, want 6",
			tab.Y+tab.H, surface.Y, surface.Y-(tab.Y+tab.H))
	}
	active := tt.Image().RGBAAt(int(tab.X+3), int(tab.Y+tab.H/2))
	if !sidebarSameColor(active, lightAppearance.Background) {
		t.Fatalf("active tab fill = %v, want paper", active)
	}
	second := a.chats[1]
	a.selectChat(second.meta.ID)
	tt.Frame()
	rest, ok := tt.Find("workbench tab " + sidebarChatTitle(second.meta.Title))
	if !ok {
		t.Fatalf("the second chat has no tab: %q", tt.Texts())
	}
	// The now-inactive first tab sits left of the active one.
	inactive, ok := tt.Find("workbench tab " + sidebarChatTitle(a.chats[0].meta.Title))
	if !ok {
		t.Fatalf("the first tab vanished: %q", tt.Texts())
	}
	bg := tt.Image().RGBAAt(int(inactive.X+3), int(inactive.Y+inactive.H/2))
	if !sidebarSameColor(bg, ui.Hex("#F3F2F0")) {
		t.Fatalf("resting tab fill = %v, want #F3F2F0", bg)
	}
	_ = rest
}

func TestWorkbenchTabsSwitchAndClose(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	first, second := a.chats[0], a.chats[1]

	if err := tt.Click("chat row " + second.meta.ID); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != second.meta.ID {
		t.Fatalf("active chat = %q, want the second", a.activeChatID)
	}
	if len(a.workbenchTabs) != 2 || a.workbenchActiveTab != 1 {
		t.Fatalf("tabs = %+v active=%d, want the second tab", a.workbenchTabs, a.workbenchActiveTab)
	}

	if err := tt.Click("workbench tab " + sidebarChatTitle(first.meta.Title)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.activeChatID != first.meta.ID || a.workbenchActiveTab != 0 {
		t.Fatalf("tab switch left chat %q active tab %d", a.activeChatID, a.workbenchActiveTab)
	}

	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if len(a.workbenchTabs) != 1 || a.workbenchActiveTab != 0 {
		t.Fatalf("after Cmd+W tabs=%+v active=%d", a.workbenchTabs, a.workbenchActiveTab)
	}
	if a.activeChatID != second.meta.ID {
		t.Fatalf("closing the active tab did not activate its neighbour: %q", a.activeChatID)
	}

	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if len(a.workbenchTabs) != 0 || !a.workbenchTabsEmpty {
		t.Fatalf("closing the last tab tabs=%+v empty=%v", a.workbenchTabs, a.workbenchTabsEmpty)
	}
	if _, ok := tt.Find("workbench empty page"); !ok {
		t.Fatalf("the empty page is missing: %q", tt.Texts())
	}

	if err := tt.Click("new tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 1 {
		t.Fatalf("the plus did not open a chat tab: %+v", a.workbenchTabs)
	}
}

func TestWorkbenchTabCloseAppearsOnHover(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	tab, ok := tt.Find("workbench tab " + sidebarChatTitle(a.active().meta.Title))
	if !ok {
		t.Fatalf("tab missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("close tab " + sidebarChatTitle(a.active().meta.Title)); ok {
		t.Fatal("the close control shows without a hover")
	}
	tt.Move(tab.X+tab.W/2, tab.Y+tab.H/2)
	tt.Frame()
	closeLabel := "close tab " + sidebarChatTitle(a.active().meta.Title)
	if _, ok := tt.Find(closeLabel); !ok {
		t.Fatalf("hover did not reveal the close control: %q", tt.Texts())
	}
	if err := tt.Click(closeLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.workbenchTabs) != 0 {
		t.Fatalf("clicking the close control left tabs %+v", a.workbenchTabs)
	}
}

func TestWorkbenchTabAttentionIsRedOnly(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	chat := a.active()
	chat.items = []ChatItem{{ID: "q1", Kind: ChatPermission, PermissionState: permissionPending}}
	chat.touchItems()
	tt.Frame()
	tab, ok := tt.Find("workbench tab " + sidebarChatTitle(chat.meta.Title))
	if !ok {
		t.Fatalf("tab missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("tab attention " + sidebarChatTitle(chat.meta.Title)); !ok {
		t.Fatalf("the waiting chat has no attention mark: %q", tt.Texts())
	}
	if workbenchRectHasColor(tt, tab, ui.Hex(jadeApple)) {
		t.Fatal("the tab carries a green running dot")
	}
	chat.items = nil
	chat.touchItems()
	chat.orchWorking = true
	tt.Frame()
	if _, ok := tt.Find("tab attention " + sidebarChatTitle(chat.meta.Title)); ok {
		t.Fatal("a running chat still marks its tab")
	}
	if workbenchRectHasColor(tt, tab, ui.Hex(jadeApple)) {
		t.Fatal("a running chat paints a green dot on its tab")
	}
}

func workbenchRectHasColor(tt *ui.Tester, r ui.Rect, want ui.Color) bool {
	img := tt.Image()
	for y := int(r.Y); y < int(r.Y+r.H); y++ {
		for x := int(r.X); x < int(r.X+r.W); x++ {
			if sidebarSameColor(img.RGBAAt(x, y), want) {
				return true
			}
		}
	}
	return false
}

func TestWorkbenchSettingsIsASingletonTabWithRailNav(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	chatTitle := sidebarChatTitle(a.active().meta.Title)
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.settingsOpen {
		t.Fatal("Settings did not open")
	}
	for _, label := range []string{
		"settings rail", "close settings", "settings nav appearance",
		"settings nav notifications", "settings nav projects", "settings nav paths",
		"settings nav connections", "settings nav about", "settings frame",
	} {
		if _, ok := tt.Find(label); !ok {
			t.Fatalf("%s missing from Settings: %q", label, tt.Texts())
		}
	}
	for _, group := range []string{"Personal", "Workspace", "Devices"} {
		if !tt.HasText(group) {
			t.Fatalf("settings group %q missing: %q", group, tt.Texts())
		}
	}
	if !tt.HasText("About") || !tt.HasText("jijm "+a.runningVersion()) {
		t.Fatalf("settings footer missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("settings header"); ok {
		t.Fatal("the old settings header still draws")
	}
	if !tt.HasText("Appearance") || tt.HasText("模型与主题") {
		t.Fatalf("the settings content is not the new appearance page: %q", tt.Texts())
	}
	if len(a.workbenchTabs) != 2 || a.workbenchTabs[1].kind != workbenchTabSettings {
		t.Fatalf("settings did not become one tab: %+v", a.workbenchTabs)
	}

	if err := tt.Click("close settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.settingsOpen {
		t.Fatal("Back to app left Settings open")
	}
	if len(a.workbenchTabs) != 1 || a.workbenchTabs[0].kind != workbenchTabChat {
		t.Fatalf("Back did not return to the previous tab: %+v", a.workbenchTabs)
	}
	if a.activeChatID == "" || sidebarChatTitle(a.active().meta.Title) != chatTitle {
		t.Fatalf("Back selected another chat: %q", a.activeChatID)
	}
}

func TestWorkbenchSettingsEscapeReturnsToPreviousTab(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.settingsOpen || len(a.workbenchTabs) != 1 {
		t.Fatalf("Escape left settings open=%v tabs=%+v", a.settingsOpen, a.workbenchTabs)
	}
}

func TestWorkbenchCollapsedPeekDrawer(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	toggle, ok := tt.Find("workbench sidebar toggle")
	if !ok {
		t.Fatalf("the sidebar toggle is missing: %q", tt.Texts())
	}
	if err := tt.Click("workbench sidebar toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.sidebarCollapsed {
		t.Fatal("the toggle did not collapse the sidebar")
	}
	if _, ok := tt.Find("workbench rail"); ok {
		t.Fatalf("the rail still draws while collapsed: %q", tt.Texts())
	}
	surface, _ := tt.Find("workbench surface")
	if surface.X != workbenchPageInset {
		t.Fatalf("collapsed surface X = %v, want %v", surface.X, workbenchPageInset)
	}
	tab, ok := tt.Find("workbench tab " + sidebarChatTitle(a.active().meta.Title))
	if !ok || tab.X != workbenchTabStartCollapsed {
		t.Fatalf("collapsed tab = %+v, want X %v", tab, workbenchTabStartCollapsed)
	}

	toggle, _ = tt.Find("workbench sidebar toggle")
	// Leave and re-enter so the post-collapse suppression clears.
	tt.Move(800, 500)
	tt.Frame()
	tt.Move(toggle.X+toggle.W/2, toggle.Y+toggle.H/2)
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatal("the drawer opened before the 120ms hover delay")
	}
	tt.Advance(30 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("the drawer did not open after 120ms: %q", tt.Texts())
	}
	tt.Advance(200 * time.Millisecond)
	drawer, ok := tt.Find("sidebar peek")
	if !ok || drawer.X != 0 || drawer.W != workbenchRailWidth {
		t.Fatalf("drawer = %+v, want 0..224 after the 180ms slide", drawer)
	}
	surface, _ = tt.Find("workbench surface")
	if surface.X != workbenchPageInset {
		t.Fatalf("the page reflowed while peeking: surface X %v", surface.X)
	}

	tt.Move(drawer.X+drawer.W/2, drawer.Y+200)
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("moving into the drawer closed it: %+v drawer=%+v texts=%q", a.peek, drawer, tt.Texts())
	}
	tt.Move(800, 400)
	tt.Advance(230 * time.Millisecond)
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatalf("the drawer stayed after leaving for 220ms: %q", tt.Texts())
	}
}

func TestWorkbenchPeekClickSwitchesAndRetracts(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("workbench sidebar toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	toggle, _ := tt.Find("workbench sidebar toggle")
	tt.Move(800, 500)
	tt.Frame()
	tt.Move(toggle.X+toggle.W/2, toggle.Y+toggle.H/2)
	tt.Frame()
	tt.Advance(130 * time.Millisecond)
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("drawer missing: %q", tt.Texts())
	}
	if err := tt.Click("rail git"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.workbenchPage != pageGit {
		t.Fatalf("the drawer row did not switch pages: %v", a.workbenchPage)
	}
	if !a.peek.closing {
		t.Fatalf("the drawer did not retract after a row click: %+v", a.peek)
	}
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatal("the drawer stayed after retracting")
	}
}

func TestWorkbenchPeekSuppressedAfterCollapseAndClosesOnEscape(t *testing.T) {
	a, tt := workbenchTabsFixture(t)
	tt.Frame()
	if err := tt.Click("workbench sidebar toggle"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The pointer is still on the toggle; the suppression keeps the drawer
	// from popping back under it.
	tt.Advance(400 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatal("the drawer opened despite the post-collapse suppression")
	}
	toggle, _ := tt.Find("workbench sidebar toggle")
	tt.Move(700, 400)
	tt.Frame()
	tt.Move(toggle.X+toggle.W/2, toggle.Y+toggle.H/2)
	tt.Frame()
	tt.Advance(130 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); !ok {
		t.Fatalf("the drawer did not reopen after re-entering: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("sidebar peek"); ok {
		t.Fatal("Escape did not retract the drawer")
	}
	if !a.sidebarCollapsed {
		t.Fatal("Escape expanded the rail instead of retracting the drawer")
	}
}
