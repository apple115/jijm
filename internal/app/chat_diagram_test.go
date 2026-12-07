package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// fakeDiagramPane stands in for the window's WebView. The test drives the
// page's load event and scripts the render result, so no window or WebKit is
// needed.
type fakeDiagramPane struct {
	mu        sync.Mutex
	loadPath  string
	loadErr   error
	finish    []func()
	fail      []func(*mygo.LoadError)
	evalCalls []string
	evalFn    func(string) (any, error)
	destroyed bool
	placed    int
	id        int
	evalBlock chan struct{}
}

func (f *fakeDiagramPane) LoadFile(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadPath = path
	return f.loadErr
}

func (f *fakeDiagramPane) OnDidFinishLoad(fn func()) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finish = append(f.finish, fn)
	return func() {}
}

func (f *fakeDiagramPane) OnDidFailLoad(fn func(*mygo.LoadError)) func() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = append(f.fail, fn)
	return func() {}
}

func (f *fakeDiagramPane) EvalContext(ctx context.Context, code string) (any, error) {
	f.mu.Lock()
	f.evalCalls = append(f.evalCalls, code)
	fn := f.evalFn
	block := f.evalBlock
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	if fn != nil {
		return fn(code)
	}
	return map[string]any{"w": 320.0, "h": 120.0}, nil
}

func (f *fakeDiagramPane) Destroy() {
	f.mu.Lock()
	f.destroyed = true
	f.mu.Unlock()
}

func (f *fakeDiagramPane) Element() ui.Element {
	f.mu.Lock()
	f.placed++
	id := f.id
	f.mu.Unlock()
	return ui.Box().Style(s.Width(12), s.Height(12)).Label(fmt.Sprintf("diagram page %d", id))
}

func (f *fakeDiagramPane) finishLoad() {
	f.mu.Lock()
	fns := append([]func(){}, f.finish...)
	f.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (f *fakeDiagramPane) failLoad(err *mygo.LoadError) {
	f.mu.Lock()
	fns := append([]func(*mygo.LoadError){}, f.fail...)
	f.mu.Unlock()
	for _, fn := range fns {
		fn(err)
	}
}

func (f *fakeDiagramPane) state() (loadPath string, evals int, placed int, destroyed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadPath, len(f.evalCalls), f.placed, f.destroyed
}

type diagramFixture struct {
	app    *App
	tester *ui.Tester
	posted chan func()
	panes  []*fakeDiagramPane
	origin chatFileOrigin
}

func newDiagramFixture(t *testing.T, texts, itemIDs []string, width int) *diagramFixture {
	t.Helper()
	f := &diagramFixture{
		app:    New(""),
		posted: make(chan func(), 32),
		origin: chatFileOrigin{ChatID: "chat-1"},
	}
	f.app.diagrams.pagePath = "resources/pele/index.html"
	f.app.diagrams.factory = func() (diagramPane, error) {
		p := &fakeDiagramPane{id: len(f.panes)}
		f.panes = append(f.panes, p)
		return p, nil
	}
	f.app.post = func(fn func()) { f.posted <- fn }
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			for i, text := range texts {
				f.app.chatMarkdownForItem(text, f.origin, itemIDs[i])
			}
		})
	}, float32(width), float32(700))
	return f
}

func (f *diagramFixture) pump(t *testing.T) {
	t.Helper()
	select {
	case fn := <-f.posted:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for a UI post")
	}
}

func (f *diagramFixture) paneCount() int { return len(f.panes) }

func (f *diagramFixture) entries() int {
	n := 0
	for range f.app.diagrams.entries {
		n++
	}
	return n
}

func mermaidFence(code string) string { return "```mermaid\n" + code + "\n```" }

// A closed mermaid fence creates one pane and, once the page reports its
// size, shows that pane instead of the code block.
func TestChatDiagramClosedFenceRenders(t *testing.T) {
	f := newDiagramFixture(t, []string{mermaidFence("flowchart TD\n  A-->B")}, []string{"as:1"}, 900)
	f.tester.Frame()
	if got := f.paneCount(); got != 0 {
		t.Fatalf("pane made during the view build: %d", got)
	}
	f.pump(t)
	if got := f.paneCount(); got != 1 {
		t.Fatalf("panes = %d, want 1", got)
	}
	pane := f.panes[0]
	path, evals, _, _ := pane.state()
	if path != f.app.diagrams.pagePath {
		t.Fatalf("LoadFile(%q), want %q", path, f.app.diagrams.pagePath)
	}
	pane.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if evals = paneCountEvals(pane); evals != 1 {
		t.Fatalf("Eval calls = %d, want 1", evals)
	}
	if _, _, placed, _ := pane.state(); placed == 0 {
		t.Fatal("rendered pane never placed")
	}
}

func paneCountEvals(p *fakeDiagramPane) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.evalCalls)
}

// An unclosed fence is still streaming: it must stay a code block and never
// create a page.
func TestChatDiagramOpenFenceFallsBack(t *testing.T) {
	f := newDiagramFixture(t, []string{"```mermaid\nflowchart TD\n  A-->"}, []string{"as:1"}, 900)
	f.tester.Frame()
	f.tester.Frame()
	if got := f.paneCount(); got != 0 {
		t.Fatalf("pane made for an open fence: %d", got)
	}
	if got := f.entries(); got != 0 {
		t.Fatalf("cache entries = %d, want 0", got)
	}
}

// A closed fence keeps the pane across frames and does not render twice.
func TestChatDiagramCacheHit(t *testing.T) {
	f := newDiagramFixture(t, []string{mermaidFence("sequenceDiagram\n  A->>B: hi")}, []string{"as:1"}, 900)
	f.tester.Frame()
	f.pump(t)
	pane := f.panes[0]
	pane.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	f.tester.Frame()
	if got := f.paneCount(); got != 1 {
		t.Fatalf("panes = %d, want 1", got)
	}
	if got := paneCountEvals(pane); got != 1 {
		t.Fatalf("Eval calls = %d, want 1", got)
	}
}

// The cache keeps at most max entries, destroying the least recently used
// pane.
func TestChatDiagramLRUEvicts(t *testing.T) {
	f := newDiagramFixture(t, nil, nil, 900)
	f.app.diagrams.max = 2
	texts := []string{mermaidFence("flowchart TD\n A-->B"), mermaidFence("flowchart TD\n B-->C"), mermaidFence("flowchart TD\n C-->D")}
	ids := []string{"as:1", "as:2", "as:3"}
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			for i, text := range texts {
				f.app.chatMarkdownForItem(text, f.origin, ids[i])
			}
		})
	}, float32(900), float32(700))
	f.tester.Frame()
	for range texts {
		f.pump(t)
	}
	if got := f.entries(); got != 2 {
		t.Fatalf("cache entries = %d, want 2", got)
	}
	if got := f.paneCount(); got != 3 {
		t.Fatalf("panes = %d, want 3", got)
	}
	if _, _, _, destroyed := f.panes[0].state(); !destroyed {
		t.Fatal("oldest pane was not destroyed")
	}
	if _, _, _, destroyed := f.panes[2].state(); destroyed {
		t.Fatal("newest pane was destroyed")
	}
}

// A dark theme or a new width bucket is a different rendering, so it gets a
// new pane; with max 2 the old one is evicted.
func TestChatDiagramThemeAndWidthKeys(t *testing.T) {
	text := mermaidFence("flowchart TD\n A-->B")
	f := newDiagramFixture(t, []string{text}, []string{"as:1"}, 600)
	f.app.diagrams.max = 2
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)

	f.tester.SetDark(true)
	f.tester.Frame()
	f.pump(t)
	if got := f.paneCount(); got != 2 {
		t.Fatalf("dark theme made %d panes, want 2", got)
	}

	// The chat column is capped at chatContentWidth, so the resize has to
	// happen below that cap for the width bucket to change at all.
	f.tester.Resize(float32(700), float32(700))
	f.tester.Frame()
	f.pump(t)
	if got := f.paneCount(); got != 3 {
		t.Fatalf("width change made %d panes, want 3", got)
	}
	if got := f.entries(); got != 2 {
		t.Fatalf("cache entries = %d, want 2", got)
	}
}

// Code past the bound stays a normal code block; the page is never made.
func TestChatDiagramOversizeFallsBack(t *testing.T) {
	f := newDiagramFixture(t, []string{mermaidFence(strings.Repeat("x", diagramMaxCode+1))}, []string{"as:1"}, 900)
	f.tester.Frame()
	if got := f.paneCount(); got != 0 {
		t.Fatalf("pane made for oversized code: %d", got)
	}
	select {
	case <-f.posted:
		t.Fatal("oversized code scheduled a page")
	default:
	}
}

// Without a window (no factory) the hook leaves the code block in place.
func TestChatDiagramNoWindowFallsBack(t *testing.T) {
	a := New("")
	a.diagrams.factory = nil
	text := mermaidFence("flowchart TD\n A-->B")
	tt := ui.NewTester(func() { a.chatMarkdownForItem(text, chatFileOrigin{ChatID: "c"}, "as:1") }, float32(900), float32(700))
	tt.Frame()
	if len(a.diagrams.entries) != 0 {
		t.Fatalf("cache entries without a window: %d", len(a.diagrams.entries))
	}
	if !strings.Contains(strings.Join(tt.Texts(), " "), "mermaid") {
		t.Fatalf("code block missing: %q", tt.Texts())
	}
}

// A page that reports a parse error falls back to the code block and keeps
// the readable error in the entry.
func TestChatDiagramRenderErrorFallsBack(t *testing.T) {
	f := newDiagramFixture(t, []string{mermaidFence("flowchart TD\n A-->")}, []string{"as:1"}, 900)
	f.panes = nil
	f.app.diagrams.factory = func() (diagramPane, error) {
		p := &fakeDiagramPane{evalFn: func(string) (any, error) {
			return map[string]any{"error": "Parse error on line 2"}, nil
		}}
		f.panes = append(f.panes, p)
		return p, nil
	}
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	var got string
	for _, e := range f.app.diagrams.entries {
		got = e.err
	}
	if !strings.Contains(got, "Parse error") {
		t.Fatalf("error = %q", got)
	}
	if _, _, placed, _ := f.panes[0].state(); placed != 0 {
		t.Fatal("failed diagram was placed as a page")
	}
	if !strings.Contains(strings.Join(f.tester.Texts(), " "), "Mermaid 渲染失败") {
		t.Fatalf("error text missing: %q", f.tester.Texts())
	}
}

// A load failure is an error entry, not a pane that waits forever.
func TestChatDiagramLoadErrorFallsBack(t *testing.T) {
	f := newDiagramFixture(t, []string{mermaidFence("flowchart TD\n A-->B")}, []string{"as:1"}, 900)
	f.panes = nil
	f.app.diagrams.factory = func() (diagramPane, error) {
		p := &fakeDiagramPane{loadErr: errors.New("missing page")}
		f.panes = append(f.panes, p)
		return p, nil
	}
	f.tester.Frame()
	f.pump(t)
	f.tester.Frame()
	if got := f.entries(); got != 1 {
		t.Fatalf("cache entries = %d, want 1", got)
	}
	for _, e := range f.app.diagrams.entries {
		if e.err == "" {
			t.Fatal("load error not recorded")
		}
	}
}

// Closing the app or deleting its chat destroys every page the cache owns.
func TestChatDiagramDestroy(t *testing.T) {
	text := mermaidFence("flowchart TD\n A-->B")
	f := newDiagramFixture(t, []string{text, text}, []string{"as:1", "as:2"}, 900)
	f.tester.Frame()
	f.pump(t)
	f.pump(t)
	if got := f.paneCount(); got != 2 {
		t.Fatalf("panes = %d, want 2", got)
	}
	f.app.dropChatDiagrams("chat-1")
	if got := f.entries(); got != 0 {
		t.Fatalf("entries after drop = %d", got)
	}
	for i, p := range f.panes {
		if _, _, _, destroyed := p.state(); !destroyed {
			t.Fatalf("pane %d not destroyed", i)
		}
	}
}

// A chat deleted before its queued page starts must not create that page
// afterwards.
func TestChatDiagramDropCancelsPending(t *testing.T) {
	text := mermaidFence("flowchart TD\n A-->B")
	f := newDiagramFixture(t, []string{text}, []string{"as:1"}, 600)
	f.tester.Frame()
	f.app.dropChatDiagrams("chat-1")
	f.pump(t)
	if got := f.paneCount(); got != 0 {
		t.Fatalf("pane made after its chat was dropped: %d", got)
	}
	if got := f.entries(); got != 0 {
		t.Fatalf("entries after drop = %d", got)
	}
}

func TestChatDiagramStopDestroys(t *testing.T) {
	text := mermaidFence("flowchart TD\n A-->B")
	f := newDiagramFixture(t, []string{text}, []string{"as:1"}, 600)
	f.tester.Frame()
	f.pump(t)
	f.app.stopDiagrams()
	if _, _, _, destroyed := f.panes[0].state(); !destroyed {
		t.Fatal("stopDiagrams left a page alive")
	}
	if f.app.diagrams.entries != nil {
		t.Fatal("stopDiagrams left the cache map")
	}
}

// The diagram header offers an enlarged view. It renders the same source in
// a page of its own, at the size the page reports.
func TestChatDiagramViewRenders(t *testing.T) {
	text := mermaidFence("flowchart TD\n  A-->B")
	f := newDiagramFixture(t, nil, nil, 900)
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			f.app.chatMarkdownForItem(text, f.origin, "as:1")
		})
		f.app.diagramView()
	}, float32(1200), float32(800))
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()

	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	if !f.app.diagramModal.open {
		t.Fatal("the expand button did not open the larger view")
	}
	f.pump(t)
	if got := f.paneCount(); got != 2 {
		t.Fatalf("panes = %d, want the inline page and the enlarged one", got)
	}
	large := f.panes[1]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if !f.app.diagramModal.ready {
		t.Fatal("the enlarged page never reported its size")
	}
	if got := f.app.diagramModal.width; got != 320 {
		t.Fatalf("enlarged width = %v, want the width the page reported", got)
	}
	if _, _, placed, _ := large.state(); placed == 0 {
		t.Fatal("the enlarged page was never placed")
	}
}

// A wide diagram keeps its natural size in the larger view: the page lays
// out as wide as the diagram needs, so Mermaid keeps the text at its
// authored size, and the dialog scrolls a page wider than itself. Fitting
// the graph to the dialog is what leaves a 5045-px diagram at 3.7-px text.
func TestChatDiagramViewKeepsNaturalSize(t *testing.T) {
	text := mermaidFence("flowchart LR\n  A-->B")
	f := newDiagramFixture(t, nil, nil, 900)
	f.panes = nil
	f.app.diagrams.factory = func() (diagramPane, error) {
		p := &fakeDiagramPane{}
		if len(f.panes) == 1 {
			p.evalFn = func(string) (any, error) {
				return map[string]any{"w": 5045.0, "h": 812.0}, nil
			}
		}
		f.panes = append(f.panes, p)
		return p, nil
	}
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			f.app.chatMarkdownForItem(text, f.origin, "as:1")
		})
		f.app.diagramView()
	}, float32(2560), float32(1410))
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.pump(t)
	large := f.panes[1]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()

	if !f.app.diagramModal.ready {
		t.Fatal("the enlarged page never reported its size")
	}
	if got := f.app.diagramModal.width; got != 5045 {
		t.Fatalf("enlarged page width = %v, want the diagram natural 5045", got)
	}
	large.mu.Lock()
	eval := strings.Join(large.evalCalls, "\n")
	large.mu.Unlock()
	if !strings.Contains(eval, "jijmRenderView") {
		t.Fatalf("the enlarged page did not render at the diagram's natural size:\n%s", eval)
	}
	if _, _, placed, _ := large.state(); placed == 0 {
		t.Fatal("the enlarged page was not placed")
	}
}

// Closing the larger view destroys its page and leaves the inline one alone.
func TestChatDiagramViewCloseDestroys(t *testing.T) {
	text := mermaidFence("sequenceDiagram\n  A->>B: hi")
	f := newDiagramFixture(t, nil, nil, 900)
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			f.app.chatMarkdownForItem(text, f.origin, "as:1")
		})
		f.app.diagramView()
	}, float32(1200), float32(800))
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.pump(t)
	large := f.panes[1]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()

	if err := f.tester.Click("close diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.tester.Frame()
	if f.app.diagramModal.open {
		t.Fatal("the close button left the larger view open")
	}
	if _, _, _, destroyed := large.state(); !destroyed {
		t.Fatal("closing the larger view left its page alive")
	}
	if _, _, _, destroyed := f.panes[0].state(); destroyed {
		t.Fatal("closing the larger view destroyed the inline page")
	}
}

// A parse error in the larger view is shown without a page and remains
// closable.
func TestChatDiagramViewRenderError(t *testing.T) {
	text := mermaidFence("flowchart TD\n  A-->")
	f := newDiagramFixture(t, nil, nil, 900)
	f.panes = nil
	f.app.diagrams.factory = func() (diagramPane, error) {
		p := &fakeDiagramPane{}
		if len(f.panes) == 1 {
			p.evalFn = func(string) (any, error) {
				return map[string]any{"error": "Parse error on line 2"}, nil
			}
		}
		f.panes = append(f.panes, p)
		return p, nil
	}
	f.tester = ui.NewTester(func() {
		ui.Column().Children(func() {
			f.app.chatMarkdownForItem(text, f.origin, "as:1")
		})
		f.app.diagramView()
	}, float32(1200), float32(800))
	f.tester.Frame()
	f.pump(t)
	f.panes[0].finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if err := f.tester.Click("expand diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	f.pump(t)
	large := f.panes[1]
	large.finishLoad()
	f.pump(t)
	f.pump(t)
	f.tester.Frame()
	if f.app.diagramModal.ready {
		t.Fatal("a parse error reported the diagram as ready")
	}
	if !strings.Contains(f.app.diagramModal.err, "Parse error") {
		t.Fatalf("error = %q", f.app.diagramModal.err)
	}
	if _, _, _, destroyed := large.state(); !destroyed {
		t.Fatal("the failed enlarged page was not destroyed")
	}
	if !strings.Contains(strings.Join(f.tester.Texts(), " "), "Mermaid 渲染失败") {
		t.Fatalf("error text missing: %q", f.tester.Texts())
	}
	if err := f.tester.Click("close diagram"); err != nil {
		t.Fatal(err)
	}
	f.tester.Frame()
	if f.app.diagramModal.open {
		t.Fatal("the error view could not be closed")
	}
}

// The page names its own entries; the script must call them and never touch a
// renderer API directly.
func TestDiagramRenderScriptCallsPage(t *testing.T) {
	js := diagramRenderJS("flowchart TD\n  A-->\"B\"", 912.2, true, `My "Font"`)
	for _, want := range []string{"window.jijmRender(", "913", "true", `\"Font\"`} {
		if !strings.Contains(js, want) {
			t.Fatalf("script %q does not contain %q", js, want)
		}
	}
	if strings.Contains(js, "mermaid") || strings.Contains(js, "pele.") {
		t.Fatalf("script reaches the renderer instead of the page: %s", js)
	}
}

func TestDiagramViewScriptCallsPage(t *testing.T) {
	js := diagramViewRenderJS("sequenceDiagram\n  A->>B: hi", false, "PingFang SC")
	if !strings.Contains(js, "window.jijmRenderView(") {
		t.Fatalf("script does not call the enlarged page entry: %s", js)
	}
	if strings.Contains(js, "mermaid") || strings.Contains(js, "pele.") {
		t.Fatalf("script reaches the renderer instead of the page: %s", js)
	}
}

// The packaged page is what a release loads; a missing or stale asset would
// silently fall back to code blocks in every chat.
func TestDiagramPageAssetsPresent(t *testing.T) {
	index := filepath.Join("..", "..", "resources", "pele", "index.html")
	page, err := os.ReadFile(index)
	if err != nil {
		t.Fatalf("read %s: %v", index, err)
	}
	for _, want := range []string{"pele.global.js", "jijmRender", "jijmRenderView"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("%s does not contain %q", index, want)
		}
	}
	bundle := filepath.Join("..", "..", "resources", "pele", "pele.global.js")
	info, err := os.Stat(bundle)
	if err != nil {
		t.Fatalf("stat %s: %v", bundle, err)
	}
	if info.Size() < 100<<10 {
		t.Fatalf("%s is %d bytes, too small to be the renderer", bundle, info.Size())
	}
}
