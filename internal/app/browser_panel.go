package app

import (
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The Browser tab shows a page in mygo's native WebView. The view belongs
// to the window, so it is made once in AttachWindow — never while the view
// builds — and kept while the tab is hidden. The address bar is the only
// data entry: typed URLs are the person's own, so they are not offered a
// path picker.
type browserPanelState struct {
	pick browserPickState
	pane browserPane
	offs []func() // event subscriptions, removed on Stop

	err     string // the last creation or load failure
	address string // the text field
	url     string // the page's current URL, "" until one committed
	loading bool
	saved   string // the last URL written to settings

	// post is a test seam. Production leaves it nil and uses a.submit.
	post func(func())
}

// browserPane is the part of the page the tab drives. browserView adapts
// *mygo.WebView; a test injects a fake so no window is needed.
type browserPane interface {
	LoadURL(url string) error
	Reload()
	GoBack()
	CanGoBack() bool
	URL() string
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
func (v browserView) URL() string                          { return v.Page().URL() }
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

// attachBrowser makes the window's web view once. A failure is kept for
// the tab, which shows an error instead of a page.
func (a *App) attachBrowser(w *mygo.Window) {
	if a.browser.pane != nil {
		return
	}
	v, err := w.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{
		DevTools: mygo.DevToolsEnabled, PreloadScript: browserPickPreload,
	}})
	if err != nil {
		a.browser.err = err.Error()
		return
	}
	a.setBrowserPane(browserView{v})
}

// setBrowserPane installs the page and follows its navigation.
func (a *App) setBrowserPane(pane browserPane) {
	a.cancelBrowserPick()
	a.browser.pane = pane
	if a.browser.pick.navigation == nil {
		a.browser.pick.navigation = new(atomic.Uint64)
	}
	navigation := a.browser.pick.navigation
	if picker, ok := pane.(browserPicker); ok {
		a.browser.offs = append(a.browser.offs, picker.OnWillNavigate(func(e *mygo.NavigateEvent) {
			navigation.Add(1)
			a.browserPost(a.cancelBrowserPick)
		}))
	}
	a.browser.offs = append(a.browser.offs,
		pane.OnDidNavigate(func(url string) {
			navigation.Add(1)
			a.browserPost(func() {
				a.cancelBrowserPick()
				a.browser.pick.last = nil
				a.browser.url = url
				a.browser.address = url
				a.persistBrowserURL(url)
			})
		}),
		pane.OnDidFinishLoad(func() {
			a.browserPost(func() {
				a.browser.loading = false
				a.browser.err = ""
				if url := a.browserPageURL(); url != "" {
					a.browser.url = url
					a.browser.address = url
					a.persistBrowserURL(url)
				}
			})
		}),
		pane.OnDidFailLoad(func(e *mygo.LoadError) {
			a.browserPost(func() {
				a.cancelBrowserPick()
				a.browser.loading = false
				if e != nil {
					a.browser.err = e.Error()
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

// stopBrowser drops the callbacks and closes the page. App.Stop calls it.
func (a *App) stopBrowser() {
	a.cancelBrowserPick()
	for _, off := range a.browser.offs {
		if off != nil {
			off()
		}
	}
	a.browser.offs = nil
	if pane := a.browser.pane; pane != nil {
		pane.Destroy()
		a.browser.pane = nil
	}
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

// browserPageURL is the page's own URL, which a redirect settles.
func (a *App) browserPageURL() string {
	if a.browser.pane == nil {
		return ""
	}
	return a.browser.pane.URL()
}

func (a *App) browserCanGoBack() bool {
	if a.browser.pane == nil {
		return false
	}
	return a.browser.pane.CanGoBack()
}

// browserGo loads what the address bar says. Only Enter or the button
// calls it; typing alone never navigates.
func (a *App) browserGo() {
	target := browserURL(a.browser.address)
	if target == "" {
		return
	}
	a.cancelBrowserPick()
	a.browser.pick.last = nil
	a.browser.address = target
	if a.browser.pane == nil {
		return
	}
	a.browser.err = ""
	a.browser.loading = true
	a.persistBrowserURL(target)
	if err := a.browser.pane.LoadURL(target); err != nil {
		a.browser.loading = false
		a.browser.err = err.Error()
	}
}

func (a *App) browserReload() {
	if a.browser.pane == nil || a.browser.url == "" {
		return
	}
	a.cancelBrowserPick()
	a.browser.pick.last = nil
	a.browser.err = ""
	a.browser.loading = true
	a.browser.pane.Reload()
}

func (a *App) browserBack() {
	if a.browser.pane == nil || !a.browser.pane.CanGoBack() {
		return
	}
	a.cancelBrowserPick()
	a.browser.pick.last = nil
	a.browser.loading = true
	a.browser.pane.GoBack()
}

// persistBrowserURL saves the last URL for the next launch, which fills
// the address bar without loading anything.
func (a *App) persistBrowserURL(url string) {
	if url == "" || url == a.browser.saved {
		return
	}
	a.browser.saved = url
	queueSettings(func(s *settingsState) { s.BrowserURL = url })
}

// browserPanelView is the Browser tab: the address row, then the page or
// the state that stands in for it.
func (a *App) browserPanelView(c *ui.Context) {
	a.browserHeader(c)
	if a.inspectorWide(c) {
		a.browserWorkspaceTools(c)
	}
	a.browserPickResult(c)
	b := &a.browser
	if b.pane == nil {
		if b.err != "" {
			a.browserErrorState(c)
			return
		}
		a.browserEmptyState(c, "浏览器不可用")
		return
	}
	if b.err != "" {
		a.browserErrorState(c)
	}
	if b.url == "" {
		a.browserEmptyState(c, "输入地址后按回车")
		return
	}
	ui.Column(c).Grow(1).Children(func() {
		b.pane.Element(c).Fill()
	})
}

func (a *App) browserHeader(c *ui.Context) {
	t := c.Theme()
	b := &a.browser
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconGlobe).FontSize(13).TextColor(t.TextMuted)
		in := ui.TextInput(c, &b.address).Label("browser url").Width(0).MinWidth(0).Grow(1).
			Tooltip("地址")
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				b.address = k.Text()
				a.browserGo()
				return true
			}
			return false
		})
		if b.loading {
			a.spinner(c, "browser", t.TextMuted)
		}
		a.browserPickButton(c)
		iconButton(c, iconArrowLeft, "browser back", "后退",
			!a.browserCanGoBack(), a.browserBack)
		iconButton(c, iconRefresh, "browser reload", "刷新",
			b.pane == nil || b.url == "", a.browserReload)
		iconButton(c, iconEnter, "browser go", "前往",
			b.pane == nil || strings.TrimSpace(b.address) == "", a.browserGo)
		iconButton(c, iconEsc, "close browser", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) browserErrorState(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(8, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, a.browser.err).FontSize(12).TextColor(t.Danger).
			SingleLine().Grow(1).Tooltip(a.browser.err)
	})
}

func (a *App) browserEmptyState(c *ui.Context, tip string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Children(func() {
		ui.Icon(c, iconGlobe).FontSize(26).TextColor(t.TextMuted).
			Label("no browser page").Tooltip(tip)
	})
}
