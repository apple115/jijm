package app

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

func TestBrowserURL(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"", ""},
		{"   ", ""},
		{"localhost:3000", "http://localhost:3000"},
		{"localhost", "http://localhost"},
		{"LOCALHOST:3000/path", "http://LOCALHOST:3000/path"},
		{"localhost/app", "http://localhost/app"},
		{"127.0.0.1", "http://127.0.0.1"},
		{"127.0.0.1:3000", "http://127.0.0.1:3000"},
		{"127.0.0.1:3000/app", "http://127.0.0.1:3000/app"},
		{"0.0.0.0:8080", "http://0.0.0.0:8080"},
		{"::1", "http://::1"},
		{"[::1]", "http://[::1]"},
		{"[::1]:3000", "http://[::1]:3000"},
		{"127.0.0.10", "https://127.0.0.10"},
		{"[::2]:3000", "https://[::2]:3000"},
		{"localhost.example.com", "https://localhost.example.com"},
		{"example.com", "https://example.com"},
		{"example.com/a?b=1", "https://example.com/a?b=1"},
		{"  example.com  ", "https://example.com"},
		{"https://example.com/x", "https://example.com/x"},
		{"http://localhost:3000", "http://localhost:3000"},
		{"HTTP://EXAMPLE.COM", "HTTP://EXAMPLE.COM"},
		{"file:///tmp/page.html", "file:///tmp/page.html"},
	}
	for _, tc := range tests {
		if got := browserURL(tc.in); got != tc.want {
			t.Errorf("browserURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// fakeBrowserPane stands in for the window's WebView, so the tab's state
// can be driven without a window, a page, or a network.
type fakeBrowserPane struct {
	mu      sync.Mutex
	loaded  []string
	reloads int
	backs   int
	canBack bool
	url     string
	loadErr error
	destroy bool
	offs    int
	page    string
	// Callbacks stay registered after Destroy, so a tab must guard its own
	// late events; offs proves the panel still unsubscribed them.
	navigate []func(string)
	finish   []func()
	fail     []func(*mygo.LoadError)

	// The browser tool drives Eval, CapturePage and history; tests script
	// their answers here and inspect the recorded calls.
	evalFn     func(string) (any, error)
	evalResult any
	evalErr    error
	evalCalls  []string
	capture    []byte
	captureErr error
	captures   int
	loading    bool
	forwarded  int
	canForward bool
}

func (f *fakeBrowserPane) LoadURL(url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loaded = append(f.loaded, url)
	return f.loadErr
}

func (f *fakeBrowserPane) Reload() {
	f.mu.Lock()
	f.reloads++
	f.mu.Unlock()
}

func (f *fakeBrowserPane) GoBack() {
	f.mu.Lock()
	f.backs++
	f.mu.Unlock()
}

func (f *fakeBrowserPane) CanGoBack() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canBack
}

func (f *fakeBrowserPane) GoForward() {
	f.mu.Lock()
	f.forwarded++
	f.mu.Unlock()
}

func (f *fakeBrowserPane) CanGoForward() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canForward
}

func (f *fakeBrowserPane) Loading() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loading
}

func (f *fakeBrowserPane) Eval(code string) (any, error) {
	f.mu.Lock()
	f.evalCalls = append(f.evalCalls, code)
	fn, result, err := f.evalFn, f.evalResult, f.evalErr
	f.mu.Unlock()
	if fn != nil {
		return fn(code)
	}
	return result, err
}

func (f *fakeBrowserPane) CapturePage() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.captures++
	return append([]byte(nil), f.capture...), f.captureErr
}

func (f *fakeBrowserPane) URL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url
}

func (f *fakeBrowserPane) off() func() {
	return func() {
		f.mu.Lock()
		f.offs++
		f.mu.Unlock()
	}
}

func (f *fakeBrowserPane) OnDidNavigate(fn func(string)) func() {
	f.mu.Lock()
	f.navigate = append(f.navigate, fn)
	f.mu.Unlock()
	return f.off()
}

func (f *fakeBrowserPane) OnDidFinishLoad(fn func()) func() {
	f.mu.Lock()
	f.finish = append(f.finish, fn)
	f.mu.Unlock()
	return f.off()
}

func (f *fakeBrowserPane) OnDidFailLoad(fn func(*mygo.LoadError)) func() {
	f.mu.Lock()
	f.fail = append(f.fail, fn)
	f.mu.Unlock()
	return f.off()
}

func (f *fakeBrowserPane) Destroy() {
	f.mu.Lock()
	f.destroy = true
	f.mu.Unlock()
}

func (f *fakeBrowserPane) Element(c *ui.Context) ui.Element {
	page := f.page
	if page == "" {
		page = "fake page"
	}
	return ui.Text(c, page)
}

func (f *fakeBrowserPane) offCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.offs
}

func (f *fakeBrowserPane) loadedURLs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.loaded...)
}

func (f *fakeBrowserPane) counts() (reloads, backs int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reloads, f.backs
}

func (f *fakeBrowserPane) forwardedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.forwarded
}

func (f *fakeBrowserPane) evalScripts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.evalCalls...)
}

func (f *fakeBrowserPane) captureCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captures
}

func (f *fakeBrowserPane) setLoading(loading bool) {
	f.mu.Lock()
	f.loading = loading
	f.mu.Unlock()
}

func (f *fakeBrowserPane) didNavigate(url string) {
	f.mu.Lock()
	f.url = url
	fns := append([]func(string){}, f.navigate...)
	f.mu.Unlock()
	for _, fn := range fns {
		fn(url)
	}
}

func (f *fakeBrowserPane) didFinish() {
	f.mu.Lock()
	fns := append([]func(){}, f.finish...)
	f.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (f *fakeBrowserPane) didFail(err *mygo.LoadError) {
	f.mu.Lock()
	fns := append([]func(*mygo.LoadError){}, f.fail...)
	f.mu.Unlock()
	for _, fn := range fns {
		fn(err)
	}
}

type browserHarness struct {
	t      *testing.T
	app    *App
	pane   *fakeBrowserPane
	posted chan func()
}

func newBrowserHarness(t *testing.T) *browserHarness {
	t.Helper()
	h := &browserHarness{
		t:      t,
		app:    New(""),
		pane:   &fakeBrowserPane{},
		posted: make(chan func(), 16),
	}
	h.app.browser.post = func(fn func()) { h.posted <- fn }
	h.app.setBrowserPane(h.pane)
	t.Cleanup(h.app.stopBrowser)
	return h
}

func (h *browserHarness) settle() {
	h.t.Helper()
	select {
	case fn := <-h.posted:
		fn()
	case <-time.After(5 * time.Second):
		h.t.Fatal("no page event was posted")
	}
}

func TestBrowserGoLoadsOnlyOnDemand(t *testing.T) {
	settingsFile(t)
	h := newBrowserHarness(t)

	// Typing alone loads nothing.
	h.app.browser.address = "localhost:3000"
	if got := h.pane.loadedURLs(); len(got) != 0 {
		t.Fatalf("typing loaded %q", got)
	}

	h.app.browserGo()
	if got := h.pane.loadedURLs(); len(got) != 1 || got[0] != "http://localhost:3000" {
		t.Fatalf("loaded %q", got)
	}
	if h.app.browser.address != "http://localhost:3000" {
		t.Fatalf("address = %q", h.app.browser.address)
	}
	tab := h.app.browserActiveTab()
	if !tab.loading {
		t.Fatal("loading = false while the page loads")
	}

	h.pane.didNavigate("http://localhost:3000/")
	h.settle()
	if tab.url != "http://localhost:3000/" || h.app.browser.address != "http://localhost:3000/" {
		t.Fatalf("tab = %+v", tab)
	}

	h.pane.didFinish()
	h.settle()
	if tab.loading || tab.err != "" {
		t.Fatalf("tab after load = %+v", tab)
	}

	waitSettings()
	if got := loadSettings().BrowserURL; got != "http://localhost:3000/" {
		t.Fatalf("saved URL = %q", got)
	}
}

func TestBrowserOpenURLFromSupervisor(t *testing.T) {
	settingsFile(t)
	h := newBrowserHarness(t)

	h.app.onClaudeFor(nil, claude.Message{Type: "browser_open", URL: "example.com/docs"})
	if !h.app.git.open || h.app.inspector.tab != inspectorBrowser {
		t.Fatalf("inspector = open:%v tab:%d", h.app.git.open, h.app.inspector.tab)
	}
	if h.app.browser.address != "https://example.com/docs" {
		t.Fatalf("address = %q", h.app.browser.address)
	}
	if got := h.pane.loadedURLs(); len(got) != 1 || got[0] != "https://example.com/docs" {
		t.Fatalf("loaded %q", got)
	}
}

func TestBrowserOpenURLRejectsNonWebAddresses(t *testing.T) {
	for _, raw := range []string{"file:///tmp/x", "javascript:alert(1)", "https://"} {
		h := newBrowserHarness(t)
		h.app.onClaudeFor(nil, claude.Message{Type: "browser_open", URL: raw})
		if !h.app.git.open || h.app.inspector.tab != inspectorBrowser {
			t.Fatalf("%q: inspector = open:%v tab:%d", raw, h.app.git.open, h.app.inspector.tab)
		}
		if h.app.browserActiveTab().err == "" {
			t.Fatalf("%q: no error", raw)
		}
		if got := h.pane.loadedURLs(); len(got) != 0 {
			t.Fatalf("%q loaded %q", raw, got)
		}
	}
}

func TestBrowserEmptyAddressStaysEmpty(t *testing.T) {
	h := newBrowserHarness(t)
	h.app.browser.address = "   "
	h.app.browserGo()

	if got := h.pane.loadedURLs(); len(got) != 0 {
		t.Fatalf("loaded %q", got)
	}
	if h.app.browser.address != "   " {
		t.Fatalf("address = %q", h.app.browser.address)
	}
}

func TestBrowserShowsLoadErrors(t *testing.T) {
	h := newBrowserHarness(t)
	h.app.browser.address = "bad host"
	h.pane.loadErr = errors.New("bad url")

	h.app.browserGo()
	tab := h.app.browserActiveTab()
	if tab.err == "" || tab.loading {
		t.Fatalf("tab = %+v", tab)
	}

	// A later page-load failure from the engine replaces the text.
	tab.err = ""
	h.pane.didFail(&mygo.LoadError{URL: "https://bad", Code: -105, Description: "host not found"})
	h.settle()
	if !strings.Contains(tab.err, "host not found") {
		t.Fatalf("err = %q", tab.err)
	}
	if tab.loading {
		t.Fatal("loading stayed true after a failure")
	}
}

func TestBrowserReloadAndBack(t *testing.T) {
	h := newBrowserHarness(t)

	// Nothing loaded: reload and back do nothing.
	h.app.browserReload()
	h.app.browserBack()
	if reloads, backs := h.pane.counts(); reloads != 0 || backs != 0 {
		t.Fatalf("reloads=%d backs=%d with no page", reloads, backs)
	}

	tab := h.app.browserActiveTab()
	tab.url = "https://example.com"
	h.app.browserReload()
	if reloads, _ := h.pane.counts(); reloads != 1 || !tab.loading {
		t.Fatalf("reloads=%d loading=%v", reloads, tab.loading)
	}

	tab.loading = false
	h.pane.canBack = true
	h.app.browserBack()
	if _, backs := h.pane.counts(); backs != 1 {
		t.Fatalf("backs = %d", backs)
	}
}

func TestBrowserRestoreFillsTheAddressWithoutLoading(t *testing.T) {
	settingsFile(t)
	h := newBrowserHarness(t)

	h.app.restoreSettings(settingsState{BrowserURL: "https://example.com/docs"})
	// The first chat to open Browser claims the unowned restored tab and
	// shows its address without loading it.
	h.app.browserBindChat(h.app.activeChatID)
	if h.app.browser.address != "https://example.com/docs" {
		t.Fatalf("address = %q", h.app.browser.address)
	}
	if tab := h.app.browserActiveTab(); tab.url != "https://example.com/docs" || tab.pane != nil {
		t.Fatalf("restored tab = %+v, want the saved URL without a pane", tab)
	}
	if got := h.pane.loadedURLs(); len(got) != 0 {
		t.Fatalf("restore loaded %q", got)
	}
}

func TestBrowserStopDestroysThePage(t *testing.T) {
	h := newBrowserHarness(t)
	h.app.stopBrowser()

	if !h.pane.destroy {
		t.Fatal("the page was not destroyed")
	}
	if h.app.browserActiveTab() != nil || len(h.app.browser.tabs) != 0 {
		t.Fatalf("panel kept a tab: %+v", h.app.browser.tabs)
	}
}

func TestBrowserHeadlessRendersAnEmptyStateAndSwitchesTabs(t *testing.T) {
	a := New("")
	a.git.open = true
	a.inspector.tab = inspectorGit

	tt := ui.NewTester(a.View, 1400, 800)
	railTools(t, tt)
	if err := tt.Click("rail tool browser"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorBrowser {
		t.Fatalf("tab = %d, want browser", a.inspector.tab)
	}
	tt.Frame()
	if a.browserActiveTab().pane != nil {
		t.Fatal("headless built a WebView")
	}
	if _, ok := tt.Find("no browser page"); !ok {
		t.Fatalf("empty state missing: %q", tt.Texts())
	}
	if _, ok := tt.Find("browser url"); !ok {
		t.Fatalf("address bar missing: %q", tt.Texts())
	}

	if err := tt.Click("rail files"); err != nil {
		t.Fatal(err)
	}
	if a.inspector.tab != inspectorFiles {
		t.Fatalf("tab = %d, want files", a.inspector.tab)
	}
	tt.Frame()
}
