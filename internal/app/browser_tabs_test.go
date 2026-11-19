package app

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

// fakePaneFactory creates a pane per tab's first navigation, so the tests
// exercise the same lazy creation as the window.
type fakePaneFactory struct {
	mu    sync.Mutex
	panes []*fakeBrowserPane
	err   error
}

func (f *fakePaneFactory) make() (browserPane, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	p := &fakeBrowserPane{}
	f.panes = append(f.panes, p)
	return p, nil
}

func (f *fakePaneFactory) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.panes)
}

func (f *fakePaneFactory) at(i int) *fakeBrowserPane {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.panes[i]
}

type browserTabsHarness struct {
	t       *testing.T
	app     *App
	factory *fakePaneFactory
	posted  chan func()
}

func newBrowserTabsHarness(t *testing.T) *browserTabsHarness {
	t.Helper()
	h := &browserTabsHarness{
		t: t, app: New(""), factory: &fakePaneFactory{},
		posted: make(chan func(), 32),
	}
	h.app.browser.post = func(fn func()) { h.posted <- fn }
	h.app.browser.newPane = h.factory.make
	// Opening the Browser tab for the first time claims the panel's initial
	// blank tab, exactly as the window does.
	h.app.browserBindChat(h.app.activeChatID)
	t.Cleanup(h.app.stopBrowser)
	return h
}

// tabsOf is the current chat's strip.
func (h *browserTabsHarness) tabsOf() []*browserTab {
	return h.app.browserTabsFor(h.app.activeChatID)
}

func (h *browserTabsHarness) settle() {
	h.t.Helper()
	select {
	case fn := <-h.posted:
		fn()
	case <-time.After(5 * time.Second):
		h.t.Fatal("no page event was posted")
	}
}

// load navigates the active tab and settles both commits, as a real page
// does. It returns the tab's pane.
func (h *browserTabsHarness) load(url string) *fakeBrowserPane {
	h.t.Helper()
	h.app.browser.address = url
	h.app.browserGo()
	tab := h.app.browserActiveTab()
	pane, ok := tab.pane.(*fakeBrowserPane)
	if !ok {
		h.t.Fatalf("active tab has no factory pane: %+v", tab)
	}
	pane.didNavigate(url)
	h.settle()
	pane.didFinish()
	h.settle()
	return pane
}

func exactText(tt *ui.Tester, want string) bool {
	for _, text := range tt.Texts() {
		if text == want {
			return true
		}
	}
	return false
}

func TestBrowserTabsKeepIndependentPagesAndHistory(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)

	if tabs := h.tabsOf(); len(tabs) != 1 || tabs[0].pane != nil {
		t.Fatalf("a new panel starts with %+v, want one blank owned tab", tabs)
	}
	p0 := h.load("https://one.test/a")
	p0.page = "page one"
	tab0 := h.app.browserActiveTab()
	if h.factory.count() != 1 || tab0.url != "https://one.test/a" || tab0.pane != p0 {
		t.Fatalf("first tab = %+v (panes=%d)", tab0, h.factory.count())
	}

	tab1 := h.app.addBrowserTab()
	if tab1 == nil || len(h.tabsOf()) != 2 || h.app.browserActiveTab() != tab1 ||
		tab1.pane != nil || h.app.browser.address != "" {
		t.Fatalf("add = %+v active=%p address=%q", tab1, h.app.browserActiveTab(), h.app.browser.address)
	}
	if h.factory.count() != 1 {
		t.Fatal("adding a blank tab created a page")
	}

	p1 := h.load("https://two.test/b")
	p1.page = "page two"
	if p1 == p0 || h.factory.count() != 2 {
		t.Fatalf("second tab reused a pane: p0=%p p1=%p panes=%d", p0, p1, h.factory.count())
	}
	if got := h.app.browserPageURL(); got != "https://two.test/b" {
		t.Fatalf("active page URL = %q", got)
	}

	// Switching tabs restores that tab's address and page without making a
	// new WebView.
	h.app.selectBrowserTab(0)
	if h.factory.count() != 2 || h.app.browser.address != "https://one.test/a" ||
		h.app.browserActiveTab().pane != p0 {
		t.Fatalf("switch = active:%+v address:%q panes:%d", h.app.browserActiveTab(), h.app.browser.address, h.factory.count())
	}

	// Back and reload only touch the active tab's history.
	p0.canBack, p1.canBack = true, true
	if !h.app.browserCanGoBack() {
		t.Fatal("active tab cannot go back")
	}
	h.app.browserBack()
	h.app.browserReload()
	if reloads, backs := p0.counts(); reloads != 1 || backs != 1 {
		t.Fatalf("active tab reloads=%d backs=%d", reloads, backs)
	}
	if reloads, backs := p1.counts(); reloads != 0 || backs != 0 {
		t.Fatalf("background tab reloads=%d backs=%d", reloads, backs)
	}
	if got := h.app.browserPageURL(); got != "https://one.test/a" {
		t.Fatalf("background reload changed the active URL to %q", got)
	}
}

func TestBrowserTabsCloseSelectsNeighborAndLeavesBlank(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	p0 := h.load("https://one.test/")
	h.app.addBrowserTab()
	p1 := h.load("https://two.test/")
	h.app.addBrowserTab()
	p2 := h.load("https://three.test/")

	// Closing a background tab keeps the active tab and destroys only the
	// closed page.
	h.app.closeBrowserTab(0)
	if !p0.destroy || p0.offCount() < 3 || len(h.tabsOf()) != 2 ||
		h.app.browserActiveTab().pane != p2 || h.app.browser.address != "https://three.test/" {
		t.Fatalf("close background: destroyed=%v unsubscribed=%d tabs=%d pane=%p address=%q",
			p0.destroy, p0.offCount(), len(h.tabsOf()), h.app.browserActiveTab().pane, h.app.browser.address)
	}
	// The closed page's native callbacks are unsubscribed; even a fake that
	// still holds them cannot change the strip.
	p0.didNavigate("https://late.test/")
	h.settle()
	if h.app.browser.address != "https://three.test/" || h.app.browserActiveTab().pane != p2 {
		t.Fatalf("closed tab's late event changed the panel: address=%q pane=%p", h.app.browser.address, h.app.browserActiveTab().pane)
	}

	// Closing the active last tab selects the left neighbor.
	h.app.closeBrowserTab(1)
	if !p2.destroy || len(h.tabsOf()) != 1 ||
		h.app.browserActiveTab().pane != p1 || h.app.browser.address != "https://two.test/" {
		t.Fatalf("close active last: destroyed=%v pane=%p address=%q",
			p2.destroy, h.app.browserActiveTab().pane, h.app.browser.address)
	}

	// Closing the active first tab prefers the right neighbor.
	h.app.addBrowserTab()
	p3 := h.load("https://four.test/")
	h.app.selectBrowserTab(0)
	h.app.closeBrowserTab(0)
	if !p1.destroy || len(h.tabsOf()) != 1 ||
		h.app.browserActiveTab().pane != p3 || h.app.browser.address != "https://four.test/" {
		t.Fatalf("close active first: destroyed=%v pane=%p address=%q",
			p1.destroy, h.app.browserActiveTab().pane, h.app.browser.address)
	}

	// Closing the last tab leaves the chat's Browser panel empty.
	h.app.closeBrowserTab(0)
	if !p3.destroy || len(h.tabsOf()) != 0 || h.app.browserActiveTab() != nil || h.app.browser.address != "" {
		t.Fatalf("close last: destroyed=%v tabs=%d active=%+v address=%q",
			p3.destroy, len(h.tabsOf()), h.app.browserActiveTab(), h.app.browser.address)
	}
	h.app.closeBrowserTab(0)
	if len(h.tabsOf()) != 0 {
		t.Fatalf("closing an empty strip changed it: %+v", h.tabsOf())
	}
}

func TestBrowserTabsToolbarTargetsActiveTab(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	p0 := h.load("https://one.test/")
	h.app.addBrowserTab()
	p1 := h.load("https://two.test/")
	h.app.selectBrowserTab(0)

	p0.canBack, p1.canBack = true, true
	h.app.browserReload()
	h.app.browserBack()
	if reloads, backs := p0.counts(); reloads != 1 || backs != 1 {
		t.Fatalf("active reloads=%d backs=%d", reloads, backs)
	}
	if reloads, backs := p1.counts(); reloads != 0 || backs != 0 {
		t.Fatalf("background reloads=%d backs=%d", reloads, backs)
	}
	// The inactive tab's navigation state never leaks into the address bar.
	if h.app.browser.address != "https://one.test/" {
		t.Fatalf("address = %q", h.app.browser.address)
	}
}

func TestBrowserTabsDevToolsTargetsActivePane(t *testing.T) {
	settingsFile(t)
	a := New("")
	// The floating card always offers devtools; the docked column only does
	// when it is wide. This test uses the card.
	a.inspector.docked = false
	d0 := &fakeBrowserDevTools{}
	a.setBrowserPane(d0)
	a.browserActiveTab().url = "https://one.test/"
	a.addBrowserTab()
	d1 := &fakeBrowserDevTools{}
	a.setBrowserPane(d1)
	a.browserActiveTab().url = "https://two.test/"
	a.selectBrowserTab(0)
	t.Cleanup(a.stopBrowser)

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() { a.browserPanelView(c) })
	}, 1400, 800)
	tt.Frame()
	if err := tt.Click("browser devtools"); err != nil {
		t.Fatal(err)
	}
	if !d0.opened || d0.opens != 1 {
		t.Fatalf("active pane devtools opens=%d", d0.opens)
	}
	if d1.opens != 0 {
		t.Fatalf("background pane opened devtools %d times", d1.opens)
	}
}

func TestBrowserTabsStripSwitchesClosesAndLabels(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	p0 := h.load("https://www.example.com/page")
	p0.page = "page one"
	h.app.addBrowserTab()
	p1 := h.load("https://docs.test/guide")
	p1.page = "page two"

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Children(func() { h.app.browserPanelView(c) })
	}, 900, 600)
	tt.Frame()
	if !tt.HasText("page two") || tt.HasText("page one") {
		t.Fatalf("active pane not placed alone: %q", tt.Texts())
	}
	if !exactText(tt, "example.com") {
		t.Fatalf("tab label did not drop www.: %q", tt.Texts())
	}
	if exactText(tt, "www.example.com") {
		t.Fatalf("tab label kept www.: %q", tt.Texts())
	}

	if err := tt.Click("browser tab 0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if h.app.browserActiveTab().pane != p0 || h.app.browser.address != "https://www.example.com/page" {
		t.Fatalf("switch pane=%p address=%q", h.app.browserActiveTab().pane, h.app.browser.address)
	}
	if !tt.HasText("page one") || tt.HasText("page two") {
		t.Fatalf("switched pane not placed alone: %q", tt.Texts())
	}

	// The X of an inactive tab closes it without selecting it.
	if err := tt.Click("close browser tab 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !p1.destroy || h.app.browserActiveTab().pane != p0 || len(h.tabsOf()) != 1 {
		t.Fatalf("close inactive: destroyed=%v pane=%p tabs=%d", p1.destroy, h.app.browserActiveTab().pane, len(h.tabsOf()))
	}
	if tt.HasText("docs.test") {
		t.Fatalf("closed tab label remained: %q", tt.Texts())
	}

	// The plus adds and selects a blank tab.
	if err := tt.Click("new browser tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tab := h.app.browserActiveTab(); tab == nil || tab.pane != nil || len(h.tabsOf()) != 2 {
		t.Fatalf("plus: tabs=%d tab=%+v", len(h.tabsOf()), tab)
	}
	if !exactText(tt, "新标签页") || tt.HasText("page one") {
		t.Fatalf("blank tab state: %q", tt.Texts())
	}

	// The plus stays inside the panel when the strip is narrow.
	tt.SetSize(260, 400)
	tt.Frame()
	bounds, ok := tt.Find("new browser tab")
	if !ok || bounds.W <= 0 || bounds.X < 0 || bounds.X+bounds.W > 261 {
		t.Fatalf("plus out of panel at 260: %+v", bounds)
	}

	// Closing the active blank tab selects the left page again.
	if err := tt.Click("close browser tab 1"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if h.app.browserActiveTab().pane != p0 || len(h.tabsOf()) != 1 || !tt.HasText("page one") {
		t.Fatalf("close active blank: pane=%p tabs=%d texts=%q", h.app.browserActiveTab().pane, len(h.tabsOf()), tt.Texts())
	}

	// Closing the last tab through the strip leaves the panel empty.
	if err := tt.Click("close browser tab 0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(h.tabsOf()) != 0 || h.app.browserActiveTab() != nil || h.app.browser.address != "" {
		t.Fatalf("close last via strip: tabs=%d active=%+v address=%q",
			len(h.tabsOf()), h.app.browserActiveTab(), h.app.browser.address)
	}
	if !tt.HasText("输入地址后按回车") {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}
}

func TestBrowserTabsMCPOpenReusesAddsAndCaps(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)

	// A blank active tab is reused.
	h.app.onClaudeFor(nil, claude.Message{Type: "browser_open", URL: "example.com/docs"})
	if !h.app.git.open || h.app.inspector.tab != inspectorBrowser {
		t.Fatalf("inspector = open:%v tab:%d", h.app.git.open, h.app.inspector.tab)
	}
	if len(h.tabsOf()) != 1 || h.app.browserActiveTab() != h.tabsOf()[0] || h.factory.count() != 1 {
		t.Fatalf("reuse blank: tabs=%d panes=%d", len(h.tabsOf()), h.factory.count())
	}
	first := h.app.browserActiveTab().pane.(*fakeBrowserPane)
	if got := first.loadedURLs(); len(got) != 1 || got[0] != "https://example.com/docs" {
		t.Fatalf("reused tab loaded %q", got)
	}
	first.didNavigate("https://example.com/docs")
	h.settle()
	first.didFinish()
	h.settle()

	// A tab with a page gets a new tab instead.
	h.app.onClaudeFor(nil, claude.Message{Type: "browser_open", URL: "https://second.test/"})
	if len(h.tabsOf()) != 2 || h.app.browserActiveTab() != h.tabsOf()[1] || h.factory.count() != 2 {
		t.Fatalf("add tab: tabs=%d panes=%d", len(h.tabsOf()), h.factory.count())
	}
	second := h.app.browserActiveTab().pane.(*fakeBrowserPane)
	if got := second.loadedURLs(); len(got) != 1 || got[0] != "https://second.test/" {
		t.Fatalf("new tab loaded %q", got)
	}

	// At the cap the active tab reloads and the person is told.
	for len(h.tabsOf()) < browserMaxTabs {
		h.app.addBrowserTab()
	}
	last := h.load("https://last.test/")
	panes := h.factory.count()
	h.app.onClaudeFor(nil, claude.Message{Type: "browser_open", URL: "https://capped.test/"})
	if len(h.tabsOf()) != browserMaxTabs || h.factory.count() != panes {
		t.Fatalf("cap tabs=%d panes=%d", len(h.tabsOf()), h.factory.count())
	}
	if got := last.loadedURLs(); len(got) != 2 || got[1] != "https://capped.test/" {
		t.Fatalf("capped tab loaded %q", got)
	}
	found := false
	for _, n := range h.app.notices {
		if n.text == "标签页已达上限，已在当前标签页打开" {
			found = true
		}
	}
	if !found {
		t.Fatalf("cap notice missing: %+v", h.app.notices)
	}
}

func TestBrowserTabsPersistAndRestore(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	owner := h.app.activeChatID
	h.load("https://one.test/")
	h.app.addBrowserTab()
	h.load("https://two.test/page")
	waitSettings()

	firstTab, secondTab := h.tabsOf()[0], h.tabsOf()[1]
	if firstTab.id == "" || firstTab.id == secondTab.id || firstTab.ownerChatID != owner || secondTab.ownerChatID != owner {
		t.Fatalf("tab ids/owners = %+v %+v", firstTab, secondTab)
	}
	s := loadSettings()
	want := []string{"https://one.test/", "https://two.test/page"}
	if !reflect.DeepEqual(s.BrowserTabs, want) || s.BrowserTab != 1 || s.BrowserURL != "https://two.test/page" {
		t.Fatalf("saved tabs=%q active=%d url=%q", s.BrowserTabs, s.BrowserTab, s.BrowserURL)
	}
	if len(s.BrowserTabEntries) != 2 ||
		s.BrowserTabEntries[0].ID != firstTab.id || s.BrowserTabEntries[0].Owner != owner ||
		s.BrowserTabEntries[1].ID != secondTab.id || s.BrowserTabEntries[1].Owner != owner {
		t.Fatalf("saved entries = %+v", s.BrowserTabEntries)
	}
	if s.BrowserActive[owner] != secondTab.id {
		t.Fatalf("saved active = %+v, want %q", s.BrowserActive, secondTab.id)
	}
	raw, err := os.ReadFile(settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"browser_tabs", "browser_tab", "browser_url", "browser_tab_entries", "browser_active"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing %q in %s", key, raw)
		}
	}

	// Switching persists the active tab id and the backward-compatible index.
	h.app.selectBrowserTab(0)
	waitSettings()
	if got := loadSettings(); got.BrowserTab != 0 || got.BrowserURL != "https://one.test/" ||
		got.BrowserActive[owner] != firstTab.id {
		t.Fatalf("switch saved active=%d url=%q map=%+v", got.BrowserTab, got.BrowserURL, got.BrowserActive)
	}

	// Restoring makes no pages; the chat's selected tab is ready to load.
	r := New("")
	t.Cleanup(r.stopBrowser)
	r.chats[0].meta.ID = owner
	r.activeChatID = owner
	r.restoreSettings(loadSettings())
	r.browserBindChat(owner)
	if len(r.browser.tabs) != 2 || r.browserActiveTab() == nil ||
		r.browserActiveTab().id != firstTab.id || r.browser.address != "https://one.test/" {
		t.Fatalf("restored tabs=%d active=%+v address=%q", len(r.browser.tabs), r.browserActiveTab(), r.browser.address)
	}
	for _, tab := range r.browser.tabs {
		if tab.pane != nil {
			t.Fatalf("restore made a page: %+v", tab)
		}
	}
	factory := &fakePaneFactory{}
	r.browser.newPane = factory.make
	r.selectBrowserTab(1)
	if factory.count() != 1 || r.browser.address != "https://two.test/page" {
		t.Fatalf("restored switch panes=%d address=%q", factory.count(), r.browser.address)
	}
	if got := factory.at(0).loadedURLs(); len(got) != 1 || got[0] != "https://two.test/page" {
		t.Fatalf("restored tab loaded %q", got)
	}
}

func TestBrowserTabsRestoreBudgetAndLegacyFallback(t *testing.T) {
	settingsFile(t)
	many := make([]string, 10)
	for i := range many {
		many[i] = "https://tab" + string(rune('a'+i)) + ".test/"
	}
	a := New("")
	t.Cleanup(a.stopBrowser)
	a.restoreSettings(settingsState{BrowserTabs: many, BrowserTab: 7})
	a.browserBindChat(a.activeChatID)
	if len(a.browser.tabs) != browserMaxTabs || a.browserActiveTab() == nil ||
		a.browserActiveTab().url != many[7] || a.browser.address != many[7] || a.browserActiveTab().pane != nil {
		t.Fatalf("capped restore tabs=%d active=%+v address=%q", len(a.browser.tabs), a.browserActiveTab(), a.browser.address)
	}
	for _, tab := range a.browser.tabs {
		if tab.ownerChatID != a.activeChatID || tab.id == "" {
			t.Fatalf("legacy tab was not claimed with an id: %+v", tab)
		}
	}

	b := New("")
	t.Cleanup(b.stopBrowser)
	b.restoreSettings(settingsState{BrowserTabs: many, BrowserTab: 9})
	b.browserBindChat(b.activeChatID)
	if len(b.browser.tabs) != browserMaxTabs || b.browserActiveTab().url != many[0] {
		t.Fatalf("out-of-range active: tabs=%d active=%+v", len(b.browser.tabs), b.browserActiveTab())
	}

	// A file written before tabs existed restores its single URL.
	c := New("")
	t.Cleanup(c.stopBrowser)
	c.restoreSettings(settingsState{BrowserURL: "https://legacy.test/"})
	c.browserBindChat(c.activeChatID)
	if len(c.browser.tabs) != 1 || c.browser.address != "https://legacy.test/" ||
		c.browserActiveTab().url != "https://legacy.test/" || c.browserActiveTab().pane != nil {
		t.Fatalf("legacy restore tab=%+v address=%q", c.browserActiveTab(), c.browser.address)
	}
}

func TestBrowserTabsRestoreLoadsOnlyWhenSelected(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	h.app.restoreSettings(settingsState{
		BrowserTabs: []string{"https://one.test/", "https://two.test/"},
		BrowserTab:  1,
	})
	// Opening the Browser tab is what claims the legacy snapshot's tabs.
	h.app.browserBindChat(h.app.activeChatID)
	if h.factory.count() != 0 {
		t.Fatalf("restore made %d pages", h.factory.count())
	}
	if tab := h.app.browserActiveTab(); tab.url != "https://two.test/" || tab.pane != nil {
		t.Fatalf("active restored tab = %+v", tab)
	}
	h.app.selectBrowserTab(0)
	if h.factory.count() != 1 || h.app.browser.address != "https://one.test/" {
		t.Fatalf("select restored: panes=%d address=%q", h.factory.count(), h.app.browser.address)
	}
	tab := h.app.browserActiveTab()
	if tab.pane == nil || !tab.loading {
		t.Fatalf("selected restored tab = %+v", tab)
	}
	if got := tab.pane.(*fakeBrowserPane).loadedURLs(); len(got) != 1 || got[0] != "https://one.test/" {
		t.Fatalf("selected restored tab loaded %q", got)
	}
}

// TestBrowserTabsRestoreSelectsTheRememberedTabOnDemand selects the tab a
// restored snapshot already remembers. It has no page yet, so the selection
// must still make and load one instead of returning early.
func TestBrowserTabsRestoreSelectsTheRememberedTabOnDemand(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	h.app.restoreSettings(settingsState{
		BrowserTabs: []string{"https://one.test/", "https://two.test/"},
		BrowserTab:  1,
	})
	h.app.browserBindChat(h.app.activeChatID)
	active := h.app.browserActiveTab()
	if active == nil || active.url != "https://two.test/" || active.pane != nil {
		t.Fatalf("restored active tab = %+v", active)
	}
	if h.factory.count() != 0 {
		t.Fatalf("restore made %d pages", h.factory.count())
	}

	// The remembered tab is already selected; selecting it again still has
	// to create its page and restore the address.
	h.app.selectBrowserTab(1)
	if active.pane == nil || h.factory.count() != 1 {
		t.Fatalf("selected remembered tab = %+v (panes=%d)", active, h.factory.count())
	}
	if got := active.pane.(*fakeBrowserPane).loadedURLs(); len(got) != 1 || got[0] != "https://two.test/" {
		t.Fatalf("selected remembered tab loaded %q", got)
	}
	if h.app.browser.address != "https://two.test/" {
		t.Fatalf("address = %q", h.app.browser.address)
	}
}

func TestBrowserTabsErrorsStayOnTheirTab(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	h.load("https://one.test/")
	h.app.addBrowserTab()
	p1 := h.load("https://two.test/")

	p1.loadErr = errors.New("bad url")
	h.app.browser.address = "bad host"
	h.app.browserGo()
	tab1 := h.app.browserActiveTab()
	if tab1.err == "" || tab1.loading {
		t.Fatalf("failed tab = %+v", tab1)
	}
	if tab0 := h.app.browser.tabs[0]; tab0.err != "" {
		t.Fatalf("background tab got the error: %+v", tab0)
	}

	h.app.selectBrowserTab(0)
	if h.app.browserActiveTab().err != "" || h.app.browser.address != "https://one.test/" {
		t.Fatalf("switch kept the error: %+v", h.app.browserActiveTab())
	}

	// Loading the tab again clears its error.
	h.app.selectBrowserTab(1)
	p1.didFinish()
	h.settle()
	if got := h.app.browserActiveTab(); got.err != "" {
		t.Fatalf("finish did not clear the error: %+v", got)
	}
}

func TestBrowserTabsStopDestroysEveryPaneAndUnsubscribes(t *testing.T) {
	settingsFile(t)
	h := newBrowserTabsHarness(t)
	p0 := h.load("https://one.test/")
	h.app.addBrowserTab()
	p1 := h.load("https://two.test/")

	h.app.stopBrowser()
	if !p0.destroy || !p1.destroy {
		t.Fatalf("destroyed p0=%v p1=%v", p0.destroy, p1.destroy)
	}
	if p0.offCount() < 3 || p1.offCount() < 3 {
		t.Fatalf("unsubscribed p0=%d p1=%d", p0.offCount(), p1.offCount())
	}
	if tabs := h.app.browser.tabs; len(tabs) != 0 || h.app.browserActiveTab() != nil {
		t.Fatalf("stop left tabs %+v", tabs)
	}

	// Callbacks the fake still holds cannot touch the reset panel.
	p0.didNavigate("https://late.test/")
	p0.didFinish()
	p0.didFail(&mygo.LoadError{URL: "https://late.test/", Code: -1, Description: "late"})
	for range 3 {
		h.settle()
	}
	if len(h.app.browser.tabs) != 0 || h.app.browserActiveTab() != nil {
		t.Fatalf("late events changed the strip: %+v", h.app.browser.tabs)
	}
}

func TestBrowserTabLabelHost(t *testing.T) {
	cases := []struct {
		url  string
		want string
	}{
		{"", "新标签页"},
		{"not a url", "新标签页"},
		{"https://www.example.com/path", "example.com"},
		{"https://WWW.Example.COM:8443/x", "example.com:8443"},
		{"file:///tmp/page.html", "新标签页"},
	}
	for _, tc := range cases {
		if got := browserTabLabel(&browserTab{url: tc.url}); got != tc.want {
			t.Errorf("browserTabLabel(%q) = %q, want %q", tc.url, got, tc.want)
		}
	}
	if got := browserTabLabel(nil); got != "新标签页" {
		t.Errorf("nil tab label = %q", got)
	}
	if !strings.Contains(browserTabTip(&browserTab{url: "https://x.test/"}), "x.test") {
		t.Error("tab tooltip lost its URL")
	}
}
