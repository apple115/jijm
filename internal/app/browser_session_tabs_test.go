package app

import (
	"context"
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

// switchBrowserChat swaps the active chat the same way the chat column does.
func switchBrowserChat(a *App, c *chatState) {
	a.stashActiveMirror()
	a.loadActiveMirror(c)
}

// TestBrowserTabsFollowTheChat keeps each chat's strip and address to
// itself: a chat with no page shows the empty state, a background chat's
// open lands in its own tab, and returning restores the first chat's page.
func TestBrowserTabsFollowTheChat(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	a := h.app
	first := a.active()
	a.git.open, a.inspector.tab = true, inspectorBrowser
	h.load("https://a.test/start")
	firstTab := a.browserActiveTab()
	if firstTab == nil || firstTab.ownerChatID != first.meta.ID {
		t.Fatalf("first tab = %+v", firstTab)
	}

	second := newChatState("Second conversation", "")
	a.chats = append(a.chats, second)
	switchBrowserChat(a, second)
	if a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("a new chat inherited the Browser panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if tab := a.browserActiveTab(); tab != nil {
		t.Fatalf("the second chat sees the first chat's tab: %+v", tab)
	}
	if len(a.browserTabsFor(second.meta.ID)) != 0 {
		t.Fatalf("the second chat owns %d tabs", len(a.browserTabsFor(second.meta.ID)))
	}
	if a.browser.address != "" {
		t.Fatalf("the second chat kept the first address: %q", a.browser.address)
	}

	// The strip and body show the empty state, never the first chat's page.
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() { a.browserPanelView(c) })
	}, 900, 600)
	tt.Frame()
	if exactText(tt, "a.test") || tt.HasText("page A") {
		t.Fatalf("the first chat's page leaked into the second: %q", tt.Texts())
	}
	if !tt.HasText("输入地址后按回车") {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}

	// Returning to the first chat restores its tab and address.
	switchBrowserChat(a, first)
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("returning chat panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if a.browserActiveTab() != firstTab || a.browser.address != "https://a.test/start" {
		t.Fatalf("returning chat tab=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}

	// The second chat's supervisor opens a page while the first chat is
	// visible. The tab lands in the second chat only.
	a.onClaudeFor(second, claude.Message{Type: "browser_open", URL: "https://b.test/page"})
	secondTab := a.browserActiveTabFor(second.meta.ID)
	if secondTab == nil || secondTab.ownerChatID != second.meta.ID {
		t.Fatalf("background open tab = %+v", secondTab)
	}
	if tabs := a.browserTabsFor(first.meta.ID); len(tabs) != 1 || tabs[0] != firstTab {
		t.Fatalf("background open changed the first chat's tabs: %+v", tabs)
	}
	if a.browserActiveTab() != firstTab || a.browser.address != "https://a.test/start" {
		t.Fatalf("background open moved the visible tab: active=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
	secondPane, ok := secondTab.pane.(*fakeBrowserPane)
	if !ok {
		t.Fatalf("background tab has no pane: %+v", secondTab)
	}
	if got := secondPane.loadedURLs(); len(got) != 1 || got[0] != "https://b.test/page" {
		t.Fatalf("background tab loaded %q", got)
	}
	secondPane.didNavigate("https://b.test/page")
	h.settle()
	secondPane.didFinish()
	h.settle()
	if a.browserActiveTab() != firstTab || a.browser.address != "https://a.test/start" {
		t.Fatalf("a background page event moved the visible tab: active=%+v address=%q",
			a.browserActiveTab(), a.browser.address)
	}

	// Visiting the second chat shows the page that was loaded for it.
	switchBrowserChat(a, second)
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("background chat panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if a.browserActiveTab() != secondTab || a.browser.address != "https://b.test/page" {
		t.Fatalf("second chat tab=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
}

// TestBrowserRestoresEachChatsSelectedTab keeps the last selected tab per
// chat, not just the chat's first tab, and leaves background pages alive.
func TestBrowserRestoresEachChatsSelectedTab(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	a := h.app
	first := a.active()
	firstPane := h.load("https://a.test/one")
	a.addBrowserTab()
	h.load("https://a.test/two")
	selected := a.browserActiveTab()
	if selected == nil || selected.url != "https://a.test/two" {
		t.Fatalf("selected tab = %+v", selected)
	}

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.git.open, a.inspector.tab = true, inspectorBrowser
	switchBrowserChat(a, other)
	if a.git.open {
		t.Fatal("the Browser panel followed the new chat")
	}
	if firstPane.destroy {
		t.Fatal("switching chats destroyed the hidden page")
	}

	switchBrowserChat(a, first)
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("returning chat panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if a.browserActiveTab() != selected || a.browser.address != "https://a.test/two" {
		t.Fatalf("returning chat selected=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
	if len(a.browserTabsFor(first.meta.ID)) != 2 {
		t.Fatalf("returning chat strip = %+v", a.browserTabsFor(first.meta.ID))
	}

	// The other chat's open happens while the first chat stays visible.
	a.openBrowserURLFor(other.meta.ID, "https://b.test/")
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("background open moved the inspector: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if a.browserActiveTab() != selected || a.browser.address != "https://a.test/two" {
		t.Fatalf("background open moved the visible tab: selected=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
	if tabs := a.browserTabsFor(other.meta.ID); len(tabs) != 1 || tabs[0].ownerChatID != other.meta.ID {
		t.Fatalf("background chat strip = %+v", tabs)
	}
}

// TestBackgroundBrowserOpenKeepsTheVisibleTab checks that a background
// chat's open neither moves the visible tab nor opens the inspector, and
// that its own strip grows instead.
func TestBackgroundBrowserOpenKeepsTheVisibleTab(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	a := h.app
	first := a.active()
	a.git.open, a.inspector.tab = true, inspectorGit
	h.load("https://a.test/")
	tabA := a.browserActiveTab()

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.openBrowserURLFor(other.meta.ID, "https://b.test/one")
	tabB := a.browserActiveTabFor(other.meta.ID)
	if tabB == nil {
		t.Fatal("background open made no tab")
	}
	paneB := tabB.pane.(*fakeBrowserPane)
	paneB.didNavigate("https://b.test/one")
	h.settle()
	paneB.didFinish()
	h.settle()
	if a.browserActiveTab() != tabA || a.browser.address != "https://a.test/" {
		t.Fatalf("background open moved the visible tab: active=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
	if !a.git.open || a.inspector.tab != inspectorGit {
		t.Fatalf("background open moved the inspector: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	if len(a.browserTabsFor(first.meta.ID)) != 1 {
		t.Fatalf("background open changed the visible chat's tabs: %+v", a.browserTabsFor(first.meta.ID))
	}
	want := chatPanelState{open: true, tab: inspectorBrowser, remembered: true}
	if other.panel != want {
		t.Fatalf("background chat panel = %+v, want %+v", other.panel, want)
	}
	if first.panel.remembered || first.panel.open {
		t.Fatalf("the active chat's panel changed: %+v", first.panel)
	}

	// A second background open adds a second tab to the same chat.
	a.openBrowserURLFor(other.meta.ID, "https://b.test/two")
	if tabs := a.browserTabsFor(other.meta.ID); len(tabs) != 2 {
		t.Fatalf("background strip = %+v, want two tabs", tabs)
	}
	if a.browserActiveTab() != tabA || a.browser.address != "https://a.test/" {
		t.Fatal("the second background open moved the visible tab")
	}

	// Visiting the chat finds its pages ready.
	switchBrowserChat(a, other)
	if !a.git.open || a.inspector.tab != inspectorBrowser {
		t.Fatalf("visiting chat did not open its Browser panel: open=%v tab=%d", a.git.open, a.inspector.tab)
	}
	tab := a.browserActiveTab()
	if tab == nil || tab.ownerChatID != other.meta.ID || tab.pane == nil {
		t.Fatalf("visiting chat tab = %+v", tab)
	}
}

// TestBrowserToolFollowsTheRequestingChat runs an MCP read and navigation
// against one chat's tab while another chat owns the visible page, and
// rejects a chat with no tab.
func TestBrowserToolFollowsTheRequestingChat(t *testing.T) {
	settingsFile(t)
	a := New("")
	a.browser.post = func(fn func()) { fn() }
	a.browser.newPane = (&fakePaneFactory{}).make
	t.Cleanup(a.stopBrowser)
	first := a.active()
	a.browserBindChat(first.meta.ID)

	firstPane := &fakeBrowserPane{url: "https://a.test/"}
	firstPane.evalFn = func(string) (any, error) {
		return map[string]any{"title": "A", "text": "a body"}, nil
	}
	a.setBrowserPane(firstPane)
	firstTab := a.browserActiveTab()
	firstTab.url = "https://a.test/"
	a.browser.address = firstTab.url

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.openBrowserURLFor(other.meta.ID, "https://b.test/")
	otherTab := a.browserActiveTabFor(other.meta.ID)
	if otherTab == nil {
		t.Fatal("background open made no tab")
	}
	otherPane := otherTab.pane.(*fakeBrowserPane)
	otherPane.url = "https://b.test/"
	otherPane.evalFn = func(string) (any, error) {
		return map[string]any{"title": "B", "text": "b body"}, nil
	}

	ctx := context.Background()
	payload, err := a.browserToolFor(ctx, other.meta.ID, "read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://b.test/" || payload["title"] != "B" || payload["text"] != "b body" {
		t.Fatalf("background read = %+v", payload)
	}

	// The visible tab did not move.
	if a.browserActiveTab() != firstTab || a.browser.address != "https://a.test/" {
		t.Fatalf("an MCP read moved the visible tab: active=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}

	// Navigation reaches only the asking chat's tab.
	firstPane.canBack, otherPane.canBack = true, true
	if _, err := a.browserToolFor(ctx, other.meta.ID, "navigate", map[string]any{"action": "back"}); err != nil {
		t.Fatal(err)
	}
	if _, backs := otherPane.counts(); backs != 1 {
		t.Fatalf("background backs = %d", backs)
	}
	if _, backs := firstPane.counts(); backs != 0 {
		t.Fatalf("the visible tab navigated %d times", backs)
	}

	// The first chat still reads its own page.
	payload, err = a.browserToolFor(ctx, first.meta.ID, "read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://a.test/" || payload["title"] != "A" {
		t.Fatalf("visible read = %+v", payload)
	}

	// A chat with no tab has no page to operate on.
	empty := newChatState("Empty conversation", "")
	a.chats = append(a.chats, empty)
	if _, err := a.browserToolFor(ctx, empty.meta.ID, "read", nil); !errors.Is(err, errBrowserNoPage) {
		t.Fatalf("empty chat read err = %v, want errBrowserNoPage", err)
	}
}

// TestDeletingChatClosesOnlyItsBrowserTabs removes one chat and expects its
// tabs gone while another chat's tab and selected page stay untouched.
func TestDeletingChatClosesOnlyItsBrowserTabs(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	a := h.app
	paneA := h.load("https://a.test/")
	tabA := a.browserActiveTab()

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.openBrowserURLFor(other.meta.ID, "https://b.test/")
	tabB := a.browserActiveTabFor(other.meta.ID)
	paneB := tabB.pane.(*fakeBrowserPane)

	a.forgetChatPanels(other)
	if a.browserTabByID(tabB.id) != nil || len(a.browserTabsFor(other.meta.ID)) != 0 {
		t.Fatalf("deleted chat kept its tabs: %+v", a.browser.tabs)
	}
	if !paneB.destroy {
		t.Fatal("the deleted chat's page was not destroyed")
	}
	if a.browser.activeByChat[other.meta.ID] != "" {
		t.Fatalf("deleted chat kept its selection: %+v", a.browser.activeByChat)
	}
	if a.browserActiveTab() != tabA || a.browser.address != "https://a.test/" {
		t.Fatalf("the surviving chat changed: active=%+v address=%q", a.browserActiveTab(), a.browser.address)
	}
	if paneA.destroy || !a.browserTabOpen(tabA) {
		t.Fatal("the surviving chat's page was closed")
	}

	// A late open from the deleted chat creates no tab.
	a.chats = a.chats[:len(a.chats)-1]
	a.openBrowserURLFor(other.meta.ID, "https://late.test/")
	if len(a.browserTabsFor(other.meta.ID)) != 0 {
		t.Fatalf("a deleted chat's late open recreated tabs: %+v", a.browser.tabs)
	}
	if a.browserActiveTab() != tabA || a.browser.address != "https://a.test/" {
		t.Fatal("a deleted chat's late open moved the visible tab")
	}
}

// TestLegacyBrowserSnapshotIsClaimedByFirstOpen restores a file written
// before tabs had owners. Until a chat opens Browser the tabs stay unowned;
// the first chat to open claims all of them and its legacy selection.
func TestLegacyBrowserSnapshotIsClaimedByFirstOpen(t *testing.T) {
	settingsFile(t)
	a := New("")
	t.Cleanup(a.stopBrowser)
	a.restoreSettings(settingsState{
		BrowserTabs: []string{"https://one.test/", "https://two.test/"},
		BrowserTab:  1,
	})
	if len(a.browser.tabs) != 2 {
		t.Fatalf("restored tabs = %+v", a.browser.tabs)
	}
	for _, tab := range a.browser.tabs {
		if tab.ownerChatID != "" || tab.id == "" {
			t.Fatalf("legacy tab = %+v, want an unowned tab with an id", tab)
		}
	}
	if tab := a.browserActiveTab(); tab != nil {
		t.Fatalf("a chat saw unowned tabs before opening Browser: %+v", tab)
	}

	first := a.active()
	second := newChatState("Second conversation", "")
	a.chats = append(a.chats, second)
	a.browserBindChat(second.meta.ID)
	tab := a.browserActiveTabFor(second.meta.ID)
	if tab == nil || tab.url != "https://two.test/" {
		t.Fatalf("claiming chat tab = %+v, want the legacy selection", tab)
	}
	for _, owned := range a.browser.tabs {
		if owned.ownerChatID != second.meta.ID {
			t.Fatalf("tab %+v was not claimed", owned)
		}
	}
	if tab := a.browserActiveTabFor(first.meta.ID); tab != nil {
		t.Fatalf("the other chat sees the claimed tabs: %+v", tab)
	}
}

// TestBrowserTabCapIsPerChat gives one chat the full strip and lets another
// chat keep its own tabs.
func TestBrowserTabCapIsPerChat(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	a := h.app
	for len(a.browserTabsFor(a.activeChatID)) < browserMaxTabs {
		if a.addBrowserTab() == nil {
			t.Fatal("add stopped before the per-chat limit")
		}
	}
	if a.addBrowserTab() != nil {
		t.Fatal("add passed the per-chat limit")
	}

	other := newChatState("Other conversation", "")
	a.chats = append(a.chats, other)
	a.openBrowserURLFor(other.meta.ID, "https://b.test/")
	if tabs := a.browserTabsFor(other.meta.ID); len(tabs) != 1 {
		t.Fatalf("the second chat's strip = %+v, want one tab", tabs)
	}
	if tabs := a.browserTabsFor(a.activeChatID); len(tabs) != browserMaxTabs {
		t.Fatalf("the first chat's strip = %d", len(tabs))
	}
}
