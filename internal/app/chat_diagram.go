package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

const (
	// diagramMaxCode bounds what the page is asked to parse. Mermaid has its
	// own limits, but a huge fence must not reach a WebView at all.
	diagramMaxCode = 32 << 10
	// diagramCacheMax bounds live WebViews. One assistant message rarely
	// shows more, and a frame touches the visible ones, so the LRU keeps the
	// diagrams on screen and drops those scrolled away.
	diagramCacheMax = 8
	// diagramWidthBucket keeps a window resize from making a page per pixel.
	diagramWidthBucket = 24
	diagramMaxHeight   = 2400
	diagramTimeout     = 10 * time.Second
)

// diagramPane is the part of the page the chat's diagram cache drives. A
// test injects a fake so no window, WebKit or mermaid is needed.
type diagramPane interface {
	LoadFile(path string) error
	OnDidFinishLoad(func()) func()
	OnDidFailLoad(func(*mygo.LoadError)) func()
	EvalContext(context.Context, string) (any, error)
	Destroy()
	Element(c *ui.Context) ui.Element
}

// diagramWebView adapts the window's WebView to diagramPane.
type diagramWebView struct{ *mygo.WebView }

func (v diagramWebView) LoadFile(path string) error { return v.Page().LoadFile(path) }
func (v diagramWebView) OnDidFinishLoad(fn func()) func() {
	return v.Page().OnDidFinishLoad(fn)
}
func (v diagramWebView) OnDidFailLoad(fn func(*mygo.LoadError)) func() {
	return v.Page().OnDidFailLoad(fn)
}
func (v diagramWebView) EvalContext(ctx context.Context, code string) (any, error) {
	return v.Page().EvalContext(ctx, code)
}
func (v diagramWebView) Destroy()                         { v.WebView.Destroy() }
func (v diagramWebView) Element(c *ui.Context) ui.Element { return ui.WebView(c, v.WebView) }

// diagramKey names one rendering: the same source in the same block with the
// same theme and width is the same picture. The code is hashed so a key is
// small and comparable.
type diagramKey struct {
	chatID string
	itemID string
	block  int
	code   [sha256.Size]byte
	dark   bool
	width  int
}

// sameDiagram reports whether k names the same block and source as o, whatever
// theme or width either was rendered at. The enlarged view keeps the key of
// the inline entry it came from, so a theme or width change under it still
// hides that entry while it shows.
func (k diagramKey) sameDiagram(o diagramKey) bool {
	return k.chatID == o.chatID && k.itemID == o.itemID && k.block == o.block && k.code == o.code
}

type diagramEntry struct {
	key    diagramKey
	pane   diagramPane
	width  float32 // the width the page was asked to lay out at
	height float32
	ready  bool
	err    string
	used   uint64

	started bool
	off     []func()
}

type diagramState struct {
	entries  map[diagramKey]*diagramEntry
	pending  map[diagramKey]bool
	dead     map[string]bool // chats whose pages were dropped
	factory  func() (diagramPane, error)
	pagePath string
	max      int
	seen     uint64
}

func (st *diagramState) init() {
	if st.entries == nil {
		st.entries = make(map[diagramKey]*diagramEntry)
	}
	if st.pending == nil {
		st.pending = make(map[diagramKey]bool)
	}
	if st.dead == nil {
		st.dead = make(map[string]bool)
	}
	if st.max <= 0 {
		st.max = diagramCacheMax
	}
}

func (st *diagramState) touch(e *diagramEntry) {
	st.seen++
	e.used = st.seen
}

// attachDiagrams gives the window its diagram pages. Like Browser tabs, a
// page is made only after a frame asks for one, never while the view builds.
func (a *App) attachDiagrams(w *mygo.Window) {
	a.diagrams.pagePath = diagramPagePath()
	a.diagrams.factory = func() (diagramPane, error) {
		v, err := w.NewWebView(mygo.WebViewOptions{
			Transparent:       true,
			ScrollToContainer: true,
			Page:              mygo.PageOptions{Untrusted: true},
		})
		if err != nil {
			return nil, err
		}
		return diagramWebView{v}, nil
	}
}

// diagramPagePath locates the packaged page. Under go run and go test
// PathResources is the project's resources directory; in an app it is
// Contents/Resources.
func diagramPagePath() string {
	dir, err := mygo.App.Path(mygo.PathResources)
	if err != nil || dir == "" {
		return ""
	}
	path := filepath.Join(dir, "mermaid", "index.html")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// chatDiagram is markdown.Options.Code["mermaid"]. A block still streaming,
// too large, without a window, or already failed falls back to the ordinary
// code block. A cache miss draws the code too and asks for a page after the
// frame.
func (a *App) chatDiagram(c *ui.Context, b *markdown.CodeBlockView, origin chatFileOrigin, itemID string) {
	code := strings.TrimRight(b.Code(), "\n")
	if b.Open || len(code) > diagramMaxCode || a.diagrams.factory == nil || a.diagrams.pagePath == "" {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	col := a.chatColumnWidth(c)
	if col <= 0 {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	width := float32(diagramWidthBucket) * float32(max(1, int(math.Ceil(float64(col)/float64(diagramWidthBucket)))))
	key := diagramKey{
		chatID: origin.chatID,
		itemID: itemID,
		block:  b.Index,
		code:   sha256.Sum256([]byte(code)),
		dark:   c.Theme().Dark,
		width:  int(width / diagramWidthBucket),
	}
	st := &a.diagrams
	st.init()
	if e := st.entries[key]; e != nil {
		st.touch(e)
		if e.err != "" {
			a.diagramFallback(c, b, e.err)
			return
		}
		if !e.ready {
			markdown.DefaultCodeBlock(c, b)
			return
		}
		a.diagramElement(c, b, e)
		return
	}
	if st.pending[key] {
		markdown.DefaultCodeBlock(c, b)
		return
	}
	st.pending[key] = true
	font := a.fontFamily(fontBody)
	dark := c.Theme().Dark
	a.submit(func() { a.startChatDiagram(key, code, width, dark, font) })
	markdown.DefaultCodeBlock(c, b)
}

// startChatDiagram runs on the UI thread after the frame that asked for it.
func (a *App) startChatDiagram(key diagramKey, code string, width float32, dark bool, font string) {
	if a.stopping {
		return
	}
	st := &a.diagrams
	st.init()
	delete(st.pending, key)
	if st.factory == nil || st.pagePath == "" || st.dead[key.chatID] || st.entries[key] != nil {
		return
	}
	for len(st.entries) >= st.max {
		st.evictOne()
	}
	e := &diagramEntry{key: key, width: width}
	st.entries[key] = e
	st.touch(e)
	pane, err := st.factory()
	if err != nil {
		e.err = err.Error()
		return
	}
	e.pane = pane
	if err := pane.LoadFile(st.pagePath); err != nil {
		e.err = "加载 Mermaid 页面失败：" + err.Error()
		pane.Destroy()
		e.pane = nil
		return
	}
	e.off = append(e.off, pane.OnDidFinishLoad(func() {
		a.submit(func() { a.beginChatDiagramRender(e, code, width, dark, font) })
	}))
	e.off = append(e.off, pane.OnDidFailLoad(func(err *mygo.LoadError) {
		msg := "加载 Mermaid 页面失败"
		if err != nil && err.Description != "" {
			msg += "：" + err.Description
		}
		a.submit(func() { a.failChatDiagram(e, msg) })
	}))
}

// beginChatDiagramRender starts the page's render. Eval waits for the page's
// promise, so it runs off the UI thread; the result comes back through
// submit.
func (a *App) beginChatDiagramRender(e *diagramEntry, code string, width float32, dark bool, font string) {
	if a.stopping || e.started || e.pane == nil {
		return
	}
	if cur := a.diagrams.entries[e.key]; cur != e {
		return
	}
	e.started = true
	ctx, cancel := context.WithTimeout(context.Background(), diagramTimeout)
	js := diagramRenderJS(code, width, dark, font)
	go func() {
		defer cancel()
		res, err := e.pane.EvalContext(ctx, js)
		a.submit(func() { a.finishChatDiagram(e, res, err) })
	}()
}

func (a *App) finishChatDiagram(e *diagramEntry, res any, err error) {
	if a.stopping || a.diagrams.entries[e.key] != e {
		return
	}
	if err != nil {
		e.err = diagramErrorText(err.Error())
		return
	}
	m, ok := res.(map[string]any)
	if !ok {
		e.err = "Mermaid 渲染失败：页面没有返回尺寸"
		return
	}
	if msg, ok := m["error"].(string); ok && strings.TrimSpace(msg) != "" {
		e.err = diagramErrorText(msg)
		return
	}
	h, ok := m["h"].(float64)
	if !ok || math.IsNaN(h) || math.IsInf(h, 0) || h < 1 {
		e.err = "Mermaid 渲染失败：图表尺寸无效"
		return
	}
	e.height = float32(math.Min(math.Ceil(h), diagramMaxHeight))
	e.ready = true
}

func (a *App) failChatDiagram(e *diagramEntry, msg string) {
	if a.stopping || a.diagrams.entries[e.key] != e {
		return
	}
	e.err = diagramErrorText(msg)
}

func diagramRenderJS(code string, width float32, dark bool, font string) string {
	codeJSON, _ := json.Marshal(code)
	fontJSON, _ := json.Marshal(font)
	theme := "default"
	if dark {
		theme = "dark"
	}
	return fmt.Sprintf(`(async () => {
  try {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: %q,
      fontFamily: %s,
      flowchart: { useMaxWidth: true },
      sequence: { useMaxWidth: true }
    });
    const host = document.getElementById('host');
    host.style.width = '%dpx';
    const { svg } = await mermaid.render('jijm-diagram', %s);
    host.innerHTML = svg;
    const r = host.getBoundingClientRect();
    return { w: Math.ceil(r.width), h: Math.ceil(r.height) };
  } catch (e) {
    return { error: String((e && e.message) || e) };
  }
})()`, theme, fontJSON, int(math.Ceil(float64(width))), codeJSON)
}

// diagramViewRenderJS renders the enlarged view. The page lays out at the
// natural size of the diagram instead of the width of the dialog, and
// Mermaid is told not to fit the width either, so the text keeps its
// authored size however wide the diagram is. The dialog scrolls a page
// wider than itself; fitting a complex graph into the dialog is what made
// its text a few pixels tall.
func diagramViewRenderJS(code string, dark bool, font string) string {
	codeJSON, _ := json.Marshal(code)
	fontJSON, _ := json.Marshal(font)
	theme := "default"
	if dark {
		theme = "dark"
	}
	return fmt.Sprintf(`(async () => {
  try {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: %q,
      fontFamily: %s,
      flowchart: { useMaxWidth: false },
      sequence: { useMaxWidth: false }
    });
    const host = document.getElementById('host');
    host.style.width = 'max-content';
    host.style.maxWidth = 'none';
    const { svg } = await mermaid.render('jijm-diagram-view', %s);
    host.innerHTML = svg;
    const el = host.querySelector('svg');
    if (el) el.style.maxWidth = 'none';
    const r = host.getBoundingClientRect();
    return { w: Math.ceil(r.width), h: Math.ceil(r.height) };
  } catch (e) {
    return { error: String((e && e.message) || e) };
  }
})()`, theme, fontJSON, codeJSON)
}

func diagramErrorText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return "Mermaid 渲染失败：" + s
}

func (a *App) diagramElement(c *ui.Context, b *markdown.CodeBlockView, e *diagramEntry) {
	t := c.Theme()
	radius := t.Radius
	if radius <= 0 {
		radius = 6
	}
	ui.Column(c).Gap(4).FillWidth().Children(func() {
		head := ui.Row(c).AlignItems(ui.Center)
		head.Children(func() {
			ui.Text(c, b.Language).FontSize(textSize(textInterface, 0) * 0.85).TextColor(t.TextMuted).Unselectable()
			ui.Spacer(c)
			iconButton(c, iconExpand, "expand diagram", "放大图表", false, func() {
				a.openDiagramView(b.Code(), b.Language, e.key)
			})
			b.CopyButton(c)
		})
		ui.Column(c).FillWidth().Padding(6).Radius(radius).
			Background(t.Text.Alpha(0.06)).Border(1, t.Text.Alpha(0.12)).
			Children(func() {
				if a.diagramModal.open && a.diagramModal.key.sameDiagram(e.key) {
					// The enlarged view shows this block. Keep the same
					// room, but leave its page out: a live page there paints
					// over the dialog and reads as the same diagram rendered
					// twice.
					ui.Box(c).Height(e.height).FillWidth()
				} else {
					e.pane.Element(c).Height(e.height).FillWidth().Label("Mermaid diagram")
				}
			})
	})
}

func (a *App) diagramFallback(c *ui.Context, b *markdown.CodeBlockView, msg string) {
	ui.Column(c).Gap(4).Children(func() {
		markdown.DefaultCodeBlock(c, b)
		if msg != "" {
			ui.Text(c, msg).FontSize(textSize(textInterface, 0) * 0.85).TextColor(c.Theme().Danger)
		}
	})
}

func (st *diagramState) evictOne() {
	var oldest *diagramEntry
	for _, e := range st.entries {
		if oldest == nil || e.used < oldest.used {
			oldest = e
		}
	}
	if oldest == nil {
		return
	}
	st.destroy(oldest)
	delete(st.entries, oldest.key)
}

func (st *diagramState) destroy(e *diagramEntry) {
	if e == nil {
		return
	}
	for _, off := range e.off {
		if off != nil {
			off()
		}
	}
	e.off = nil
	if e.pane != nil {
		e.pane.Destroy()
		e.pane = nil
	}
}

// dropChatDiagrams closes the pages of a deleted chat and forgets their
// entries. A page still loading ignores the late callbacks through its key.
func (a *App) dropChatDiagrams(chatID string) {
	st := &a.diagrams
	st.init()
	if a.diagramModal.open && a.diagramModal.chatID == chatID {
		a.closeDiagramView()
	}
	if chatID != "" {
		st.dead[chatID] = true
	}
	for key, e := range st.entries {
		if key.chatID == chatID {
			st.destroy(e)
			delete(st.entries, key)
			delete(st.pending, key)
		}
	}
}

func (a *App) stopDiagrams() {
	a.closeDiagramView()
	st := &a.diagrams
	for key, e := range st.entries {
		st.destroy(e)
		delete(st.entries, key)
	}
	st.entries = nil
	st.pending = nil
	st.dead = nil
	st.factory = nil
	st.pagePath = ""
}
