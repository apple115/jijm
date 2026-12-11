package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	jui "jijm/internal/ui"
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
// test injects a fake so no window, WebKit or renderer is needed.
type diagramPane interface {
	LoadFile(path string) error
	OnDidFinishLoad(func()) func()
	OnDidFailLoad(func(*mygo.LoadError)) func()
	EvalContext(context.Context, string) (any, error)
	Destroy()
	Element() ui.Element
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
func (v diagramWebView) Destroy()            { v.WebView.Destroy() }
func (v diagramWebView) Element() ui.Element { return ui.WebView(v.WebView) }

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

// chatDiagram is markdown.Options.Code["mermaid"]. A block still streaming,
// too large, without a window, or already failed falls back to the ordinary
// code block. A cache miss draws the code too and asks for a page after the
// frame.
func (a *App) chatDiagram(b *markdown.CodeBlockView, origin chatFileOrigin, itemID string) {
	a.chatDiagramAt(b, origin, itemID, 0)
}

func (a *App) chatDiagramAt(b *markdown.CodeBlockView, origin chatFileOrigin, itemID string, blockIndex int) {
	code := strings.TrimRight(b.Code(), "\n")
	if b.Open() || len(code) > diagramMaxCode || a.diagrams.factory == nil || a.diagrams.pagePath == "" {
		markdown.DefaultCodeBlock(b)
		return
	}
	c := ui.Current()
	st := &a.diagrams
	st.init()
	layout := sel(a, func() string {
		col := max(0, a.chatPaneWidthAt(c)-2*jui.ChatMessagePadding)
		width := float32(diagramWidthBucket) * float32(max(1, int(math.Ceil(float64(col)/float64(diagramWidthBucket)))))
		return fmt.Sprint(c.Theme().Dark, "|", int(width/diagramWidthBucket))
	})
	ui.Dynamic(func() {
		if a.diagramRev != nil {
			a.diagramRev.Get()
		}
		col := max(0, a.chatPaneWidthAt(c)-2*jui.ChatMessagePadding)
		if col <= 0 {
			markdown.DefaultCodeBlock(b)
			return
		}
		width := float32(diagramWidthBucket) * float32(max(1, int(math.Ceil(float64(col)/float64(diagramWidthBucket)))))
		dark := c.Theme().Dark
		layout.Get()
		key := diagramKey{
			chatID: origin.ChatID,
			itemID: itemID,
			block:  blockIndex,
			code:   sha256.Sum256([]byte(code)),
			dark:   dark,
			width:  int(width / diagramWidthBucket),
		}
		if e := st.entries[key]; e == nil && !st.pending[key] {
			st.pending[key] = true
			font := a.fontFamily(fontBody)
			a.submit(func() { a.startChatDiagram(key, code, width, dark, font) })
		}
		switch e := st.entries[key]; {
		case e == nil:
			markdown.DefaultCodeBlock(b)
		case e.err != "":
			a.diagramFallback(b, e.err)
		case !e.ready:
			markdown.DefaultCodeBlock(b)
		default:
			st.touch(e)
			a.diagramElement(b, e)
		}
	})
}

// startChatDiagram runs on the UI thread after the frame that asked for it.
func (a *App) startChatDiagram(key diagramKey, code string, width float32, dark bool, font string) {
	defer a.bumpDiagrams()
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

func (a *App) bumpDiagrams() {
	if a.diagramRev != nil {
		a.diagramRev.Update(func(n int) int { return n + 1 })
	}
}

func (a *App) finishChatDiagram(e *diagramEntry, res any, err error) {
	defer a.bumpDiagrams()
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
	defer a.bumpDiagrams()
	if a.stopping || a.diagrams.entries[e.key] != e {
		return
	}
	e.err = diagramErrorText(msg)
}

func diagramRenderJS(code string, width float32, dark bool, font string) string {
	codeJSON, _ := json.Marshal(code)
	fontJSON, _ := json.Marshal(font)
	return fmt.Sprintf("window.jijmRender(%s, %d, %t, %s)",
		codeJSON, int(math.Ceil(float64(width))), dark, fontJSON)
}

// diagramViewRenderJS renders the enlarged view. The page lays out at the
// natural size of the diagram instead of the width of the dialog, so the
// text keeps its authored size however wide the diagram is. The dialog
// scrolls a page wider than itself; fitting a complex graph into the dialog
// is what made its text a few pixels tall.
func diagramViewRenderJS(code string, dark bool, font string) string {
	codeJSON, _ := json.Marshal(code)
	fontJSON, _ := json.Marshal(font)
	return fmt.Sprintf("window.jijmRenderView(%s, %t, %s)", codeJSON, dark, fontJSON)
}

func diagramErrorText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return "Mermaid 渲染失败：" + s
}

func (a *App) diagramElement(b *markdown.CodeBlockView, e *diagramEntry) {
	c := ui.Current()
	t := c.Theme()
	radius := t.Radius
	if radius <= 0 {
		radius = 6
	}
	ui.Column().Style(style.Gap(4), style.Width(style.Fill)).Children(func() {
		head := ui.Row().Style(style.Align(style.Center))
		head.Children(func() {
			ui.Text(b.Language).Style(style.FontSize(textSize(textInterface, 0)*0.85), style.TextColor(style.Palette.TextMuted)).Unselectable()
			ui.Spacer()
			jui.IconButton(jui.IconExpand, "expand diagram", "放大图表", false, func() {
				a.openDiagramView(b.Code(), b.Language, e.key)
			})
			b.CopyButton()
		})
		sig := sel(a, func() string {
			if a.diagramRev != nil {
				a.diagramRev.Get()
			}
			covered := false
			if a.diagramModal.open && a.diagramModal.key.sameDiagram(e.key) {
				covered = true
			}
			return fmt.Sprint(e.ready, "|", e.height, "|", covered)
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(radius), style.Background(style.Palette.
			Text.Alpha(0.06)), style.BorderWidth(1), style.BorderColor(style.Palette.
			Text.Alpha(0.12))).
			Children(func() {
				ui.Dynamic(func() {
					sig.Get()
					if a.diagramModal.open && a.diagramModal.key.sameDiagram(e.key) {
						// The enlarged view shows this block. Keep the same
						// room, but leave its page out: a live page there paints
						// over the dialog and reads as the same diagram rendered
						// twice.
						ui.Box().Style(style.Height(e.height), style.Width(style.Fill))
						return
					}
					e.pane.Element().Style(style.Height(e.height), style.Width(style.Fill)).Label("Mermaid diagram")
				})
			})
	})
}

func (a *App) diagramFallback(b *markdown.CodeBlockView, msg string) {
	ui.Column().Style(style.Gap(4)).Children(func() {
		markdown.DefaultCodeBlock(b)
		if msg != "" {
			ui.Text(msg).Style(style.FontSize(textSize(textInterface, 0)*0.85), style.TextColor(style.Palette.Danger))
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
