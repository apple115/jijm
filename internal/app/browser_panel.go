package app

import (
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// browserMaxTabs bounds the tab strip, so a supervisor loop cannot leave
// jijm with an unbounded number of live pages.
const browserMaxTabs = 8

// iconArrowRight mirrors iconArrowLeft for the history's forward action.
var iconArrowRight = icon(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m12 5 7 7-7 7"/><path d="M5 12h14"/></svg>`)

// The Browser tab shows native WebViews. Each tab owns one page, made lazily
// on its first navigation — never while the view builds — and kept while the
// tab is hidden. The address bar is the only data entry: typed URLs are the
// person's own, so they are not offered a path picker.
type browserPanelState struct {
	pick browserPickState

	// tabs holds every chat's tabs in strip order. A tab belongs to the chat
	// that created it; activeByChat names the tab each chat last selected.
	tabs         []*browserTab
	activeByChat map[string]string

	// orphanActive is a legacy snapshot's active index. It applies when a
	// chat first claims the unowned tabs restored from that snapshot.
	orphanActive int

	// newPane creates a tab's page on first navigation. Production installs
	// it in AttachWindow; tests inject a fake.
	newPane func() (browserPane, error)

	address string // the address bar's edit buffer for the active tab
	saved   string // the last tab snapshot written to settings

	// boundChatID and boundTabID name the chat and tab the address buffer
	// was last restored from. A bind replaces the buffer only when either
	// moves, so a typed address survives an unrelated panel open.
	boundChatID string
	boundTabID  string

	// post is a test seam. Production leaves it nil and uses a.submit.
	post func(func())
}

// browserTab is one page owned by one chat. url is the committed URL, ""
// while the tab is blank. Pane events update the tab they belong to; a
// closed tab's late events are dropped.
type browserTab struct {
	// id is stable across a settings round trip, so a chat can remember its
	// selected tab after a restart. ownerChatID "" marks a tab restored
	// from a snapshot written before ownership existed.
	id          string
	ownerChatID string

	pane browserPane
	offs []func() // event subscriptions, removed on close

	url     string
	loading bool
	err     string

	// previewKey names the preview tunnel this tab reads through; empty for
	// an ordinary page. Closing the tab releases the tunnel.
	previewKey string

	// navigation invalidates a pick request when this page commits a URL,
	// even before its UI notification drains.
	navigation atomic.Uint64
}

// browserPane is the part of the page the tab drives. browserView adapts
// *mygo.WebView; a test injects a fake so no window is needed.
type browserPane interface {
	LoadURL(url string) error
	Reload()
	GoBack()
	CanGoBack() bool
	GoForward()
	CanGoForward() bool
	URL() string
	Loading() bool
	Eval(code string) (any, error)
	CapturePage() ([]byte, error)
	OnDidNavigate(fn func(url string)) func()
	OnDidFinishLoad(fn func()) func()
	OnDidFailLoad(fn func(err *mygo.LoadError)) func()
	Destroy()
	Element(c *ui.Context) ui.Element
}

// browserView adapts the window's WebView to browserPane, adding the
// element the panel places.
type browserView struct{ *mygo.WebView }

func (v browserView) LoadURL(url string) error             { return v.Page().LoadURL(url) }
func (v browserView) Reload()                              { v.Page().Reload() }
func (v browserView) GoBack()                              { v.Page().GoBack() }
func (v browserView) CanGoBack() bool                      { return v.Page().CanGoBack() }
func (v browserView) GoForward()                           { v.Page().GoForward() }
func (v browserView) CanGoForward() bool                   { return v.Page().CanGoForward() }
func (v browserView) URL() string                          { return v.Page().URL() }
func (v browserView) Loading() bool                        { return v.Page().IsLoading() }
func (v browserView) Eval(code string) (any, error)        { return v.Page().Eval(code) }
func (v browserView) CapturePage() ([]byte, error)         { return v.WebView.CapturePage() }
func (v browserView) OnDidNavigate(fn func(string)) func() { return v.Page().OnDidNavigate(fn) }
func (v browserView) OnDidFinishLoad(fn func()) func()     { return v.Page().OnDidFinishLoad(fn) }
func (v browserView) OnDidFailLoad(fn func(*mygo.LoadError)) func() {
	return v.Page().OnDidFailLoad(fn)
}
func (v browserView) OpenDevTools()                    { v.Page().OpenDevTools() }
func (v browserView) CloseDevTools()                   { v.Page().CloseDevTools() }
func (v browserView) IsDevToolsOpened() bool           { return v.Page().IsDevToolsOpened() }
func (v browserView) Destroy()                         { v.WebView.Destroy() }
func (v browserView) Element(c *ui.Context) ui.Element { return ui.WebView(c, v.WebView) }

// attachBrowser records how tabs make their pages. A tab's WebView is made
// only when it first navigates, because a blank tab has nothing to show.
func (a *App) attachBrowser(w *mygo.Window) {
	if a.browser.newPane != nil {
		return
	}
	a.browser.newPane = func() (browserPane, error) {
		v, err := w.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{
			DevTools: mygo.DevToolsEnabled, PreloadScript: browserPickPreload,
		}})
		if err != nil {
			return nil, err
		}
		return browserView{v}, nil
	}
}

// browserNewTabID makes a tab id that stays stable across a settings round
// trip. Restored ids are kept; a collision only needs to be unlikely, so a
// random value is enough.
func browserNewTabID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return "tab-" + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// browserTabsFor returns the tabs one chat owns, in strip order. Tabs
// restored from an older snapshot have no owner until a chat claims them.
func (a *App) browserTabsFor(chatID string) []*browserTab {
	if chatID == "" {
		return nil
	}
	var tabs []*browserTab
	for _, tab := range a.browser.tabs {
		if tab != nil && tab.ownerChatID == chatID {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

func (a *App) browserTabByID(id string) *browserTab {
	if id == "" {
		return nil
	}
	for _, tab := range a.browser.tabs {
		if tab != nil && tab.id == id {
			return tab
		}
	}
	return nil
}

// browserActiveTabFor is the tab one chat drives. A chat never sees another
// chat's tab; a chat with no tabs has none, which the panel shows as empty.
func (a *App) browserActiveTabFor(chatID string) *browserTab {
	if tab := a.browserTabByID(a.browser.activeByChat[chatID]); tab != nil && tab.ownerChatID == chatID {
		return tab
	}
	if tabs := a.browserTabsFor(chatID); len(tabs) > 0 {
		return tabs[0]
	}
	return nil
}

// browserActiveTab is the current chat's selected tab.
func (a *App) browserActiveTab() *browserTab {
	return a.browserActiveTabFor(a.activeChatID)
}

func (a *App) browserActivePane() browserPane {
	tab := a.browserActiveTab()
	if tab == nil {
		return nil
	}
	return tab.pane
}

// browserTabVisible reports whether tab is the page the panel currently
// shows, so background work on another chat's tab never moves the address
// bar or the pick result strip.
func (a *App) browserTabVisible(tab *browserTab) bool {
	return tab != nil && tab.ownerChatID == a.activeChatID && a.browserActiveTab() == tab
}

// browserBindChat binds the Browser panel to a chat. Unowned tabs restored
// from an older snapshot are claimed here: the first chat to open Browser
// takes all of them, as that snapshot did not record owners. The chat's
// remembered tab becomes visible with its own address.
func (a *App) browserBindChat(chatID string) {
	if chatID == "" {
		return
	}
	b := &a.browser
	if b.activeByChat == nil {
		b.activeByChat = make(map[string]string)
	}
	var claimed []*browserTab
	claimedActive := -1
	for i, tab := range b.tabs {
		if tab == nil || tab.ownerChatID != "" {
			continue
		}
		if tab.id == "" {
			tab.id = browserNewTabID()
		}
		tab.ownerChatID = chatID
		if i == b.orphanActive {
			claimedActive = len(claimed)
		}
		claimed = append(claimed, tab)
	}
	b.orphanActive = -1
	if tab := a.browserTabByID(b.activeByChat[chatID]); tab == nil || tab.ownerChatID != chatID {
		switch {
		case len(claimed) > 0:
			index := 0
			if claimedActive >= 0 && claimedActive < len(claimed) {
				index = claimedActive
			}
			b.activeByChat[chatID] = claimed[index].id
		default:
			if tabs := a.browserTabsFor(chatID); len(tabs) > 0 {
				b.activeByChat[chatID] = tabs[0].id
			} else {
				delete(b.activeByChat, chatID)
			}
		}
	}
	if chatID == a.activeChatID {
		tab := a.browserActiveTabFor(chatID)
		tabID, pageURL := "", ""
		if tab != nil {
			tabID, pageURL = tab.id, tab.url
		}
		if b.boundChatID != chatID || b.boundTabID != tabID {
			b.address = pageURL
		}
		b.boundChatID, b.boundTabID = chatID, tabID
		a.browser.pick.last = nil
	}
	a.persistBrowserTabs()
}

// browserTabOpen reports whether tab is still in the strip, so a pane's
// late events cannot change a closed tab or crash on one.
func (a *App) browserTabOpen(tab *browserTab) bool {
	for _, t := range a.browser.tabs {
		if t == tab {
			return true
		}
	}
	return false
}

// setBrowserPane installs a page in the current chat's active tab, making a
// blank tab first when the chat has none. Tests use it; production reaches
// the same state through newPane on the tab's first navigation.
func (a *App) setBrowserPane(pane browserPane) {
	a.browserBindChat(a.activeChatID)
	a.cancelBrowserPick()
	tab := a.browserEnsureTab(a.activeChatID)
	if tab == nil {
		return
	}
	a.destroyBrowserPane(tab)
	a.attachBrowserPane(tab, pane)
}

// browserEnsureTab returns the chat's active tab, creating a blank one when
// the chat has none.
func (a *App) browserEnsureTab(chatID string) *browserTab {
	if tab := a.browserActiveTabFor(chatID); tab != nil {
		return tab
	}
	return a.addBrowserTabFor(chatID)
}

// ensureBrowserPane makes the tab's page on demand. A creation failure is
// kept on the tab, which shows it instead of a page.
func (a *App) ensureBrowserPane(tab *browserTab) browserPane {
	if tab == nil {
		return nil
	}
	if tab.pane != nil {
		return tab.pane
	}
	if a.browser.newPane == nil {
		return nil
	}
	pane, err := a.browser.newPane()
	if err != nil {
		tab.err = err.Error()
		return nil
	}
	if pane == nil {
		return nil
	}
	a.attachBrowserPane(tab, pane)
	return pane
}

// attachBrowserPane installs the page and follows its navigation into its
// own tab. Every callback checks that the tab is still open and still owns
// the pane before it changes anything.
func (a *App) attachBrowserPane(tab *browserTab, pane browserPane) {
	if tab == nil || pane == nil {
		return
	}
	tab.pane = pane
	if picker, ok := pane.(browserPicker); ok {
		tab.offs = append(tab.offs, picker.OnWillNavigate(func(e *mygo.NavigateEvent) {
			tab.navigation.Add(1)
			a.browserPost(func() {
				if !a.browserTabOpen(tab) || tab.pane != pane {
					return
				}
				if r := a.browser.pick.request; r != nil && r.pane == pane {
					a.cancelBrowserPick()
				}
			})
		}))
	}
	tab.offs = append(tab.offs,
		pane.OnDidNavigate(func(url string) {
			tab.navigation.Add(1)
			a.browserPost(func() {
				if !a.browserTabOpen(tab) || tab.pane != pane {
					return
				}
				if r := a.browser.pick.request; r != nil && r.pane == pane {
					a.cancelBrowserPick()
				}
				tab.url = url
				if a.browserActiveTab() == tab {
					a.browser.pick.last = nil
					a.browser.address = url
				}
				a.persistBrowserTabs()
			})
		}),
		pane.OnDidFinishLoad(func() {
			a.browserPost(func() {
				if !a.browserTabOpen(tab) || tab.pane != pane {
					return
				}
				tab.loading = false
				tab.err = ""
				if url := pane.URL(); url != "" {
					tab.url = url
					if a.browserActiveTab() == tab {
						a.browser.address = url
					}
					a.persistBrowserTabs()
				}
			})
		}),
		pane.OnDidFailLoad(func(e *mygo.LoadError) {
			a.browserPost(func() {
				if !a.browserTabOpen(tab) || tab.pane != pane {
					return
				}
				if r := a.browser.pick.request; r != nil && r.pane == pane {
					a.cancelBrowserPick()
				}
				tab.loading = false
				if e != nil {
					tab.err = e.Error()
				}
			})
		}),
	)
}

// browserPost hands a page event back to the UI thread.
func (a *App) browserPost(fn func()) {
	if post := a.browser.post; post != nil {
		post(fn)
		return
	}
	a.submit(fn)
}

// destroyBrowserPane drops the callbacks and closes the page. The tab may
// stay in the strip; its pane is made again on the next navigation.
func (a *App) destroyBrowserPane(tab *browserTab) {
	if tab == nil {
		return
	}
	tab.navigation.Add(1)
	for _, off := range tab.offs {
		if off != nil {
			off()
		}
	}
	tab.offs = nil
	if pane := tab.pane; pane != nil {
		pane.Destroy()
		tab.pane = nil
	}
}

func (a *App) destroyBrowserTab(tab *browserTab) {
	a.destroyBrowserPane(tab)
}

// stopBrowser drops every tab's callbacks and closes its page. App.Stop
// calls it.
func (a *App) stopBrowser() {
	a.cancelBrowserPick()
	for _, tab := range a.browser.tabs {
		a.destroyBrowserTab(tab)
	}
	a.browser.tabs = nil
	a.browser.activeByChat = make(map[string]string)
	a.browser.orphanActive = -1
	a.browser.address = ""
	a.browser.boundChatID, a.browser.boundTabID = "", ""
	a.browser.newPane = nil
}

// browserURL turns typed text into a URL. Local hosts get http, because
// they are local dev servers; anything else without a scheme gets https.
// Text with a scheme is taken as written.
func browserURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		return s
	}
	if isLocalHost(s) {
		return "http://" + s
	}
	return "https://" + s
}

// isLocalHost reports whether the authority of s names this machine:
// localhost, 127.0.0.1, ::1 or 0.0.0.0, with an optional port. The text
// keeps whatever case and path the person typed; only the host is
// compared, lowercased.
func isLocalHost(s string) bool {
	host := s
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	// Bracketed IPv6: [::1] or [::1]:3000.
	if strings.HasPrefix(host, "[") {
		end := strings.IndexByte(host, ']')
		if end < 0 {
			return false
		}
		return strings.ToLower(host[1:end]) == "::1"
	}
	// Bare ::1, optionally followed by a port (no brackets allowed by a
	// URL, but a person may type it).
	if lower := strings.ToLower(host); lower == "::1" || strings.HasPrefix(lower, "::1:") {
		return true
	}
	// IPv4 or DNS name with an optional :port.
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "0.0.0.0":
		return true
	}
	return false
}

// openBrowserURL shows a page requested by the active chat's supervisor.
func (a *App) openBrowserURL(raw string) {
	a.openBrowserURLFor(a.activeChatID, raw)
}

// openBrowserURLFor loads a page requested by chatID's built-in browser
// tool into that chat's own tab. Only the active chat may open the column on
// it; a background chat records the Browser tab on its own panel, so the
// person sees the page when they visit that chat. An address that is not
// http(s) still lands on the chat's tab, so the person sees the error where
// the page would be rather than nothing.
func (a *App) openBrowserURLFor(chatID, raw string) {
	a.openBrowserURLForTab(chatID, raw)
}

// openBrowserURLForTab is openBrowserURLFor returning the tab it loaded, so
// a caller can remember the tab it opened.
func (a *App) openBrowserURLForTab(chatID, raw string) *browserTab {
	// A late message from a chat deleted while it was in flight has no panel
	// to hold a tab; creating one would leave an unreachable page behind.
	if chatID != a.activeChatID && a.chatByID(chatID) == nil {
		return nil
	}
	a.browserBindChat(chatID)
	target := browserURL(raw)
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		tab := a.browserEnsureTab(chatID)
		if tab != nil {
			tab.err = "只能打开 http 或 https 地址"
		}
		a.showPanelForChat(chatID, inspectorBrowser)
		return tab
	}
	tab := a.browserNextTabFor(chatID)
	if tab == nil {
		return nil
	}
	if chatID == a.activeChatID {
		a.browser.address = target
	}
	a.browserLoadTab(tab, target)
	a.showPanelForChat(chatID, inspectorBrowser)
	return tab
}

// browserNextTabFor picks the tab a new page from chatID lands in: a fresh
// tab when the active one already shows a page, else the chat's own tab.
func (a *App) browserNextTabFor(chatID string) *browserTab {
	tab := a.browserActiveTabFor(chatID)
	if tab != nil && tab.url != "" {
		if len(a.browserTabsFor(chatID)) < browserMaxTabs {
			tab = a.addBrowserTabFor(chatID)
		} else {
			a.notify("标签页已达上限，已在当前标签页打开", true)
		}
	}
	if tab == nil {
		tab = a.browserEnsureTab(chatID)
	}
	return tab
}

// browserLoadTab starts a navigation in one tab. The address bar and pick
// result only move when that tab is the visible one.
func (a *App) browserLoadTab(tab *browserTab, target string) {
	if tab == nil || target == "" {
		return
	}
	if r := a.browser.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	if a.browserTabVisible(tab) {
		a.browser.pick.last = nil
		a.browser.boundChatID, a.browser.boundTabID = a.activeChatID, tab.id
	}
	tab.err = ""
	tab.loading = true
	pane := a.ensureBrowserPane(tab)
	if pane == nil {
		tab.loading = false
		return
	}
	a.persistBrowserTabs()
	if err := pane.LoadURL(target); err != nil {
		tab.loading = false
		tab.err = err.Error()
	}
}

// browserPageURL is the page's own URL, which a redirect settles.
func (a *App) browserPageURL() string {
	if pane := a.browserActivePane(); pane != nil {
		return pane.URL()
	}
	return ""
}

func (a *App) browserCanGoBack() bool {
	if pane := a.browserActivePane(); pane != nil {
		return pane.CanGoBack()
	}
	return false
}

func (a *App) browserCanGoForward() bool {
	if pane := a.browserActivePane(); pane != nil {
		return pane.CanGoForward()
	}
	return false
}

// browserCanGo reports whether the address bar can load its text: a blank
// tab gets its pane on first navigation, so a missing pane is fine while
// the window has a factory. A chat with no tab gets one on demand.
func (a *App) browserCanGo() bool {
	if strings.TrimSpace(a.browser.address) == "" {
		return false
	}
	return a.browserActivePane() != nil || a.browser.newPane != nil
}

// browserGo loads what the address bar says into the current chat's active
// tab, making a blank tab first when the chat has none. Only Enter or the
// button calls it; typing alone never navigates.
func (a *App) browserGo() {
	target := browserURL(a.browser.address)
	if target == "" {
		return
	}
	a.browserBindChat(a.activeChatID)
	tab := a.browserEnsureTab(a.activeChatID)
	if tab == nil {
		return
	}
	a.browser.address = target
	a.browserLoadTab(tab, target)
}

// browserReloadTab, browserBackTab and browserForwardTab drive one tab,
// visible or not, so the browser tool can navigate the chat that asked.
func (a *App) browserReloadTab(tab *browserTab) {
	if tab == nil || tab.pane == nil || tab.url == "" {
		return
	}
	if r := a.browser.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	if a.browserTabVisible(tab) {
		a.browser.pick.last = nil
	}
	tab.err = ""
	tab.loading = true
	tab.pane.Reload()
}

func (a *App) browserBackTab(tab *browserTab) {
	if tab == nil || tab.pane == nil || !tab.pane.CanGoBack() {
		return
	}
	if r := a.browser.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	if a.browserTabVisible(tab) {
		a.browser.pick.last = nil
	}
	tab.loading = true
	tab.pane.GoBack()
}

func (a *App) browserForwardTab(tab *browserTab) {
	if tab == nil || tab.pane == nil || !tab.pane.CanGoForward() {
		return
	}
	if r := a.browser.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	if a.browserTabVisible(tab) {
		a.browser.pick.last = nil
	}
	tab.loading = true
	tab.pane.GoForward()
}

func (a *App) browserReload() {
	a.browserReloadTab(a.browserActiveTab())
}

func (a *App) browserBack() {
	a.browserBackTab(a.browserActiveTab())
}

func (a *App) browserForward() {
	a.browserForwardTab(a.browserActiveTab())
}

// browserTabsKey identifies the persisted tab snapshot, so redundant writes
// are skipped. Ids, owners and the per-chat selected tab are part of the key
// because switching or claiming tabs is itself a persisted change.
func browserTabsKey(tabs []*browserTab, activeByChat map[string]string) string {
	var b strings.Builder
	for _, tab := range tabs {
		if tab != nil {
			b.WriteString(tab.id)
			b.WriteByte('\x01')
			b.WriteString(tab.ownerChatID)
			b.WriteByte('\x01')
			b.WriteString(tab.url)
		}
		b.WriteByte('\x00')
	}
	active := make([]string, 0, len(activeByChat))
	for chatID, id := range activeByChat {
		active = append(active, chatID+"\x01"+id)
	}
	sort.Strings(active)
	for _, entry := range active {
		b.WriteString(entry)
		b.WriteByte('\x00')
	}
	return b.String()
}

// persistBrowserTabs saves each tab's id, URL and owner and each chat's
// selected tab for the next launch. BrowserTabs and BrowserURL remain the
// legacy URL list and the active tab's URL, so older files stay readable.
func (a *App) persistBrowserTabs() {
	b := &a.browser
	if b.activeByChat == nil {
		b.activeByChat = make(map[string]string)
	}
	key := browserTabsKey(b.tabs, b.activeByChat)
	if key == b.saved {
		return
	}
	b.saved = key
	entries := make([]settingsBrowserTab, 0, len(b.tabs))
	urls := make([]string, 0, len(b.tabs))
	for _, tab := range b.tabs {
		if tab == nil {
			continue
		}
		entries = append(entries, settingsBrowserTab{ID: tab.id, URL: tab.url, Owner: tab.ownerChatID})
		urls = append(urls, tab.url)
	}
	activeByChat := make(map[string]string, len(b.activeByChat))
	for chatID, id := range b.activeByChat {
		activeByChat[chatID] = id
	}
	active, activeURL := 0, ""
	if tab := a.browserActiveTab(); tab != nil {
		activeURL = tab.url
		for i, other := range b.tabs {
			if other == tab {
				active = i
				break
			}
		}
	}
	queueSettings(func(s *settingsState) {
		s.BrowserURL = activeURL
		s.BrowserTabs = urls
		s.BrowserTab = active
		s.BrowserTabEntries = entries
		s.BrowserActive = activeByChat
	})
}

// restoreBrowserTabs loads the saved strip without opening any page. Ids and
// owners survive when the file has them; a file written before owners
// existed (or one with only BrowserTabs/BrowserURL) restores unowned tabs,
// which the first chat to open Browser claims. Each owner keeps at most
// browserMaxTabs tabs.
func (a *App) restoreBrowserTabs(s settingsState) {
	a.cancelBrowserPick()
	for _, tab := range a.browser.tabs {
		a.destroyBrowserTab(tab)
	}
	b := &a.browser
	b.tabs = nil
	b.activeByChat = make(map[string]string)
	b.orphanActive = -1
	b.address = ""
	b.boundChatID, b.boundTabID = "", ""

	ids := make(map[string]bool)
	counts := make(map[string]int)
	addTab := func(id, owner, raw string) *browserTab {
		owner = strings.TrimSpace(owner)
		if counts[owner] >= browserMaxTabs {
			return nil
		}
		counts[owner]++
		id = strings.TrimSpace(id)
		if id == "" || ids[id] {
			id = browserNewTabID()
		}
		ids[id] = true
		tab := &browserTab{id: id, ownerChatID: owner, url: strings.TrimSpace(raw)}
		b.tabs = append(b.tabs, tab)
		return tab
	}
	for _, entry := range s.BrowserTabEntries {
		addTab(entry.ID, entry.Owner, entry.URL)
	}
	if len(b.tabs) > 0 {
		for chatID, id := range s.BrowserActive {
			if tab := a.browserTabByID(id); tab != nil && tab.ownerChatID == chatID {
				b.activeByChat[chatID] = id
			}
		}
	} else {
		// A file written before owner-aware tabs existed, or one with no
		// tabs at all. Its tabs are unowned until a chat opens Browser.
		for _, raw := range s.BrowserTabs {
			if addTab("", "", raw) == nil {
				break
			}
		}
		if len(b.tabs) == 0 && strings.TrimSpace(s.BrowserURL) != "" {
			addTab("", "", s.BrowserURL)
		}
		if len(b.tabs) > 0 {
			index := s.BrowserTab
			if index < 0 || index >= len(b.tabs) {
				index = 0
			}
			b.orphanActive = index
		}
	}
	b.saved = browserTabsKey(b.tabs, b.activeByChat)
}

// selectBrowserTab makes tab i of the current chat the one the panel
// drives. A restored tab (URL but no pane) gets its page and loads it here;
// a blank one stays blank until its first navigation.
func (a *App) selectBrowserTab(i int) {
	tabs := a.browserTabsFor(a.activeChatID)
	if i < 0 || i >= len(tabs) {
		return
	}
	a.browserSelectTab(tabs[i])
}

// browserSelectTab selects one tab for its owner. Selecting another chat's
// tab records it there without moving the visible page.
func (a *App) browserSelectTab(tab *browserTab) {
	if tab == nil || !a.browserTabOpen(tab) {
		return
	}
	if tab.ownerChatID == "" {
		tab.ownerChatID = a.activeChatID
	}
	b := &a.browser
	if b.activeByChat == nil {
		b.activeByChat = make(map[string]string)
	}
	if b.activeByChat[tab.ownerChatID] == tab.id {
		// A restored tab is already the remembered selection but has no
		// page yet; selecting it must still make and load its page.
		if tab.ownerChatID == a.activeChatID && tab.pane == nil && tab.url != "" {
			b.pick.last = nil
			a.activateBrowserTab()
		}
		return
	}
	if r := b.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	b.activeByChat[tab.ownerChatID] = tab.id
	if tab.ownerChatID == a.activeChatID {
		b.pick.last = nil
		a.activateBrowserTab()
	}
	a.persistBrowserTabs()
}

func (a *App) activateBrowserTab() {
	tab := a.browserActiveTab()
	if tab == nil {
		a.browser.address = ""
		return
	}
	a.browser.address = tab.url
	a.browser.boundChatID, a.browser.boundTabID = a.activeChatID, tab.id
	if tab.url == "" || tab.pane != nil {
		return
	}
	pane := a.ensureBrowserPane(tab)
	if pane == nil {
		return
	}
	tab.loading = true
	tab.err = ""
	if err := pane.LoadURL(tab.url); err != nil {
		tab.loading = false
		tab.err = err.Error()
	}
}

// addBrowserTab appends and selects a blank tab for the current chat, up to
// that chat's limit.
func (a *App) addBrowserTab() *browserTab {
	return a.addBrowserTabFor(a.activeChatID)
}

// addBrowserTabFor appends a blank tab for chatID and selects it there. A
// background chat's new tab never touches the visible address bar.
func (a *App) addBrowserTabFor(chatID string) *browserTab {
	if chatID == "" || len(a.browserTabsFor(chatID)) >= browserMaxTabs {
		return nil
	}
	b := &a.browser
	if b.activeByChat == nil {
		b.activeByChat = make(map[string]string)
	}
	tab := &browserTab{id: browserNewTabID(), ownerChatID: chatID}
	b.tabs = append(b.tabs, tab)
	b.activeByChat[chatID] = tab.id
	if chatID == a.activeChatID {
		a.cancelBrowserPick()
		b.pick.last = nil
		b.address = ""
		b.boundChatID, b.boundTabID = chatID, tab.id
	}
	a.persistBrowserTabs()
	return tab
}

// closeBrowserTab closes tab i of the current chat. Closing the active tab
// selects the right neighbor, else the left; closing the last tab leaves
// the chat's Browser panel empty.
func (a *App) closeBrowserTab(i int) {
	chatID := a.activeChatID
	tabs := a.browserTabsFor(chatID)
	if i < 0 || i >= len(tabs) {
		return
	}
	closed := tabs[i]
	wasActive := a.browserActiveTab() == closed
	a.closeBrowserTabFor(chatID, closed)
	if !wasActive {
		a.persistBrowserTabs()
		return
	}
	remaining := a.browserTabsFor(chatID)
	if len(remaining) == 0 {
		delete(a.browser.activeByChat, chatID)
		a.browser.address = ""
		a.browser.boundChatID, a.browser.boundTabID = chatID, ""
		a.browser.pick.last = nil
		a.persistBrowserTabs()
		return
	}
	next := i
	if next >= len(remaining) {
		next = len(remaining) - 1
	}
	a.browser.activeByChat[chatID] = remaining[next].id
	a.activateBrowserTab()
	a.persistBrowserTabs()
}

// closeBrowserTabFor destroys one tab and removes it from the strip. The
// caller selects the next tab when the closed one was active.
func (a *App) closeBrowserTabFor(chatID string, tab *browserTab) {
	if tab == nil || tab.ownerChatID != chatID {
		return
	}
	if tab.previewKey != "" {
		a.releasePreviewTunnel(chatID, tab.id)
		tab.previewKey = ""
	}
	if r := a.browser.pick.request; r != nil && r.tab == tab {
		a.cancelBrowserPick()
	}
	a.destroyBrowserTab(tab)
	for i, other := range a.browser.tabs {
		if other == tab {
			a.browser.tabs = append(a.browser.tabs[:i], a.browser.tabs[i+1:]...)
			break
		}
	}
	if a.browser.activeByChat[chatID] == tab.id {
		delete(a.browser.activeByChat, chatID)
	}
}

// closeBrowserTabsFor closes every tab one chat owns, as deleting the chat
// does. Other chats keep their tabs and their selected tab.
func (a *App) closeBrowserTabsFor(chatID string) {
	if chatID == "" {
		return
	}
	b := &a.browser
	if r := b.pick.request; r != nil && r.tab != nil && r.tab.ownerChatID == chatID {
		a.cancelBrowserPick()
	}
	kept := b.tabs[:0]
	for _, tab := range b.tabs {
		if tab != nil && tab.ownerChatID == chatID {
			if tab.previewKey != "" {
				a.releasePreviewTunnel(chatID, tab.id)
				tab.previewKey = ""
			}
			a.destroyBrowserTab(tab)
			continue
		}
		kept = append(kept, tab)
	}
	b.tabs = kept
	delete(b.activeByChat, chatID)
	if chatID == a.activeChatID {
		if tab := a.browserActiveTab(); tab != nil {
			b.address = tab.url
			b.boundChatID, b.boundTabID = chatID, tab.id
		} else {
			b.address = ""
			b.boundChatID, b.boundTabID = chatID, ""
		}
		b.pick.last = nil
	}
	a.persistBrowserTabs()
}

// browserTabLabel names a tab by its host, without a leading www., or the
// blank-tab label before a URL commits.
func browserTabLabel(tab *browserTab) string {
	if tab == nil || tab.url == "" {
		return "新标签页"
	}
	u, err := url.Parse(tab.url)
	if err != nil {
		return "新标签页"
	}
	host := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if host == "" {
		return "新标签页"
	}
	return host
}

func browserTabTip(tab *browserTab) string {
	if tab == nil || tab.url == "" {
		return "新标签页"
	}
	return tab.url
}

// browserTabLabels names every tab in the strip. A host shared by more than
// one tab gains a trimmed path or query, so several localhost pages stay
// distinguishable; the tooltip keeps the full URL either way.
func browserTabLabels(tabs []*browserTab) []string {
	labels := make([]string, len(tabs))
	counts := make(map[string]int, len(tabs))
	for _, tab := range tabs {
		counts[strings.ToLower(browserTabLabel(tab))]++
	}
	for i, tab := range tabs {
		label := browserTabLabel(tab)
		if counts[strings.ToLower(label)] > 1 {
			if suffix := browserTabPathSuffix(tab); suffix != "" {
				label += suffix
			}
		}
		labels[i] = label
	}
	return labels
}

// browserTabPathSuffix is the short path or query that tells one page of a
// repeated host from another. A bare root has no suffix.
func browserTabPathSuffix(tab *browserTab) string {
	if tab == nil || tab.url == "" {
		return ""
	}
	u, err := url.Parse(tab.url)
	if err != nil {
		return ""
	}
	path := strings.Trim(u.Path, "/")
	if path == "" {
		if u.RawQuery == "" {
			return ""
		}
		path = "?" + u.RawQuery
	} else if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	runes := []rune(path)
	if len(runes) > 18 {
		path = string(runes[:17]) + "…"
	}
	if strings.HasPrefix(path, "?") {
		return path
	}
	return "/" + path
}

// browserPanelView is the Browser tab: the tab strip, the address row, then
// the active tab's page or the state that stands in for it.
func (a *App) browserPanelView(c *ui.Context) {
	a.browserTabStrip(c)
	a.browserHeader(c)
	a.browserPickResult(c)
	tab := a.browserActiveTab()
	if tab == nil {
		a.browserEmptyState(c, "浏览器", "输入地址后按回车")
		return
	}
	if tab.pane == nil {
		if tab.err != "" {
			a.browserErrorState(c)
			return
		}
		if tab.url == "" && a.browser.newPane != nil {
			a.browserEmptyState(c, "浏览器", "输入地址后按回车")
			return
		}
		a.browserEmptyState(c, "浏览器不可用", "此构建无法创建页面")
		return
	}
	if tab.err != "" {
		a.browserErrorState(c)
	}
	if tab.url == "" {
		a.browserEmptyState(c, "浏览器", "输入地址后按回车")
		return
	}
	ui.Column(c).Grow(1).Children(func() {
		tab.pane.Element(c).Fill()
	})
}

// browserTabStrip is the compact row above the address bar. The labels
// scroll sideways when they overflow; the plus button stays outside the
// scroller, so it is always reachable.
func (a *App) browserTabStrip(c *ui.Context) {
	t := c.Theme()
	tabs := a.browserTabsFor(a.activeChatID)
	activeTab := a.browserActiveTab()
	switchTo, closeTab := -1, -1
	ui.Row(c).Label("browser tab strip").Gap(2).Padding(3, 8).MinHeight(32).Shrink(0).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		labels := browserTabLabels(tabs)
		ui.ScrollHorizontal(c).Label("browser tabs").Grow(1).MinWidth(0).Height(30).Children(func() {
			for i, tab := range tabs {
				active := tab == activeTab
				ui.Row(c.Key("browser-tab:" + strconv.Itoa(i))).Gap(2).AlignItems(ui.Center).Children(func() {
					color := t.TextMuted
					if active {
						color = t.Accent
					}
					label := ui.ButtonBase(c).Padding(4, 6).Label("browser tab " + strconv.Itoa(i)).
						Tooltip(browserTabTip(tab)).Children(func() {
						ui.Text(c, labels[i]).FontSize(textSize(textInterface, 0)).SingleLine().TextColor(color)
					})
					if active {
						label.BorderWidth(0, 0, 1, 0).BorderColor(t.Accent)
					} else if label.Hovered() {
						label.Background(t.SurfaceHover)
					}
					if label.Clicked() {
						switchTo = i
					}
					close := ui.ButtonBase(c).Padding(2).Radius(4).
						Label("close browser tab " + strconv.Itoa(i)).Tooltip("关闭标签页").Children(func() {
						ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
					})
					if close.Hovered() {
						close.Background(t.SurfaceHover)
					}
					if close.Clicked() {
						closeTab = i
					}
				})
			}
		})
		browserIconButton(c, iconPlus, "new browser tab", "新建标签页",
			"已达标签页上限（"+strconv.Itoa(browserMaxTabs)+"）",
			len(tabs) >= browserMaxTabs, func() { a.addBrowserTab() })
	})
	// Apply after the strip is built, so a click cannot mutate the slice
	// being iterated.
	if closeTab >= 0 {
		a.closeBrowserTab(closeTab)
	} else if switchTo >= 0 {
		a.selectBrowserTab(switchTo)
	}
}

// browserIconButton is the header's quiet glyph control with the reason it
// is unavailable now. A disabled button hides its own tooltip, so the tip
// sits on an enabled wrapper and the reason joins it while the button is
// dimmed.
func browserIconButton(c *ui.Context, ic *ui.SVG, label, tip, reason string, disabled bool, fn func()) ui.Element {
	t := c.Theme()
	shown := tip
	if disabled && reason != "" {
		shown = tip + "：" + reason
	}
	var row ui.Element
	row = ui.Row(c).AlignItems(ui.Center).Shrink(0).Tooltip(shown).Children(func() {
		b := ui.ButtonBase(c).Padding(5).Radius(6).Label(label).Children(func() {
			ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
		})
		if disabled {
			b.Disabled(true).Opacity(0.35)
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !disabled {
			fn()
		}
	})
	return row
}

func (a *App) browserHeader(c *ui.Context) {
	t := c.Theme()
	b := &a.browser
	tab := a.browserActiveTab()
	ui.Row(c).Label("browser panel header").Gap(6).Height(inspectorHeaderHeight).Padding(0, 12).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGlobe).FontSize(13).TextColor(t.TextMuted)
		in := ui.TextInput(c, &b.address).Label("browser url").Width(0).MinWidth(0).Grow(1).
			Placeholder("输入地址后按回车").Tooltip("地址")
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				b.address = k.Text()
				a.browserGo()
				return true
			}
			return false
		})
		if tab != nil && tab.loading {
			a.spinner(c, "browser", t.TextMuted)
		}
		a.browserPickButton(c)
		canBack, canForward := a.browserCanGoBack(), a.browserCanGoForward()
		backReason := "页面尚未打开"
		if tab != nil && tab.pane != nil && !canBack {
			backReason = "已在首页"
		}
		forwardReason := "页面尚未打开"
		if tab != nil && tab.pane != nil && !canForward {
			forwardReason = "没有可前进的页面"
		}
		reloadReason := "页面尚未打开"
		if tab != nil && tab.pane != nil && tab.url != "" && tab.loading {
			// Reload stays available as the way out of a slow page.
			reloadReason = "正在加载"
		}
		reloadDisabled := tab == nil || tab.pane == nil || tab.url == ""
		goReason := "浏览器不可用"
		if strings.TrimSpace(b.address) == "" {
			goReason = "请输入地址"
		}
		browserIconButton(c, iconArrowLeft, "browser back", "后退",
			backReason, !canBack, a.browserBack)
		browserIconButton(c, iconArrowRight, "browser forward", "前进",
			forwardReason, !canForward, a.browserForward)
		browserIconButton(c, iconRefresh, "browser reload", "刷新",
			reloadReason, reloadDisabled, a.browserReload)
		browserIconButton(c, iconEnter, "browser go", "前往",
			goReason, !a.browserCanGo(), a.browserGo)
		if tab != nil && (!a.inspector.docked || a.inspectorWide(c)) {
			if dev, ok := tab.pane.(browserDevTools); ok {
				color := t.TextMuted
				if dev.IsDevToolsOpened() {
					color = t.Accent
				}
				iconButtonTinted(c, iconTerminal, "browser devtools", "开发者工具", color, false, func() {
					if dev.IsDevToolsOpened() {
						dev.CloseDevTools()
					} else {
						dev.OpenDevTools()
					}
				})
			}
		}
		iconButton(c, iconEsc, "close browser", "收起检查器", false, a.toggleGitPanel)
	})
}

// browserRetry loads the active tab again: a page that failed to load
// reloads, while a tab that never made its page retries the address.
func (a *App) browserRetry() {
	tab := a.browserActiveTab()
	if tab == nil {
		return
	}
	if tab.pane != nil && tab.url != "" {
		a.browserReload()
		return
	}
	a.browserGo()
}

func (a *App) browserErrorState(c *ui.Context) {
	t := c.Theme()
	tab := a.browserActiveTab()
	if tab == nil {
		return
	}
	err := tab.err
	ui.Row(c).Gap(8).Padding(8, 12).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
		ui.Text(c, err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().Grow(1).MinWidth(0).Tooltip(err)
		b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("retry browser").
			Tooltip("重新加载此页").Children(func() {
			ui.Text(c, "重试").FontSize(textSize(textInterface, 0)).TextColor(t.Danger)
		})
		b.BorderWidth(0.5).BorderColor(t.Border).Shrink(0)
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.browserRetry()
		}
	})
}

// browserEmptyState names the tab's state in visible text rather than in
// the lone glyph's tooltip.
func (a *App) browserEmptyState(c *ui.Context, title, hint string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(6).Padding(0, 24).Children(func() {
		ui.Icon(c, iconGlobe).FontSize(26).TextColor(t.TextMuted).
			Label("no browser page").Tooltip(hint)
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text).Tooltip(hint)
		if hint != "" {
			ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Tooltip(hint)
		}
	})
}
