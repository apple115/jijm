package app

import (
	"context"
	"math"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// diagramViewMaxWidth bounds the layout width of the enlarged page. Past it
// a page reported a size no diagram has; the page is broken, not wide.
const diagramViewMaxWidth = 20000

// diagramViewState is the enlarged rendering of one Mermaid block. It owns
// its own page, so closing the enlarged view frees that page without
// disturbing the inline diagram in the message.
type diagramViewState struct {
	open          bool
	request       uint64
	key           diagramKey
	chatID        string
	code          string
	lang          string
	pane          diagramPane
	width         float32
	height        float32
	ready         bool
	err           string
	started       bool
	renderStarted bool
	off           []func()
}

// openDiagramView starts the enlarged view. The block keeps its room in the
// message, but its inline page is left out while this view shows it: a live
// page there would paint over the dialog and read as a second rendering.
func (a *App) openDiagramView(code, lang string, key diagramKey) {
	if strings.TrimSpace(code) == "" {
		return
	}
	a.closeDiagramView()
	v := &a.diagramModal
	v.request++
	v.open = true
	v.key = key
	v.chatID = key.chatID
	v.code = code
	v.lang = lang
}

// closeDiagramView destroys the page and moves the request on, so late load
// and render callbacks cannot reach a view that is gone.
func (a *App) closeDiagramView() {
	v := &a.diagramModal
	v.request++
	for _, off := range v.off {
		if off != nil {
			off()
		}
	}
	if v.pane != nil {
		v.pane.Destroy()
	}
	*v = diagramViewState{request: v.request}
}

// diagramView shows the enlarged view. The dialog owns Escape and clicks
// outside; closing it destroys the page on the next frame, after the last
// frame that placed it.
func (a *App) diagramView(c *ui.Context) {
	v := &a.diagramModal
	if !v.open {
		if v.pane != nil || len(v.off) > 0 {
			a.closeDiagramView()
		}
		return
	}
	t := c.Theme()
	w, h := c.Size()
	margin := min(t.Space(6), min(w, h)/4)
	maxW := max(float32(1), w-2*margin)
	maxH := max(float32(1), h-2*margin)
	panelW := min(float32(1200), maxW)
	pad := float32(12)
	header := float32(26)
	panelH := min(maxH, float32(640))
	if v.ready && v.height > 0 {
		panelH = min(maxH, v.height+header+pad*2+8)
	}
	ui.DialogBase(c, &v.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.6))
		panel.Width(panelW).Height(panelH).Padding(pad).Gap(8).Radius(12).
			Background(t.Background).BorderWidth(0.5).BorderColor(t.Border).
			Label("Mermaid diagram")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, iconExpand).FontSize(15).TextColor(t.TextMuted)
			ui.Text(c, "Mermaid").FontSize(textSize(textInterface, 1)).FontWeight(600).TextColor(t.Text)
			if v.lang != "" && !strings.EqualFold(v.lang, "mermaid") {
				ui.Text(c, v.lang).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
			}
			ui.Spacer(c)
			iconButton(c, iconClipboard, "copy diagram source", "复制源码", false, func() {
				c.WriteClipboard(v.code)
				c.Toast("已复制 Mermaid 源码")
			})
			iconButton(c, iconEsc, "close diagram", "关闭", false, func() { v.open = false })
		})
		dialogRule(c)
		if !v.started && v.pane == nil && v.err == "" {
			v.started = true
			request, dark := v.request, t.Dark
			font := a.fontFamily(fontBody)
			a.submit(func() { a.startDiagramView(request, dark, font) })
		}
		switch {
		case v.err != "":
			ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
				ui.Text(c, v.err).FontSize(textSize(textInterface, 0)).TextColor(t.Danger)
			})
		case !v.ready || v.pane == nil:
			ui.Box(c).Fill().Center().Children(func() { a.spinner(c, "mermaid diagram loading", t.TextMuted) })
		default:
			// A complex diagram is wider than the dialog at its natural
			// size. Scrolling both ways keeps every word at the size the
			// diagram gave it, which fitting the width did not.
			ui.ScrollBoth(c).Grow(1).MinHeight(0).FillWidth().Label("Mermaid diagram scroll").Children(func() {
				v.pane.Element(c).Width(v.width).Height(v.height).Label("Mermaid diagram page")
			})
		}
	})
}

// startDiagramView makes the enlarged view its page. It runs after the frame
// that asked for it, as the inline pages do.
func (a *App) startDiagramView(request uint64, dark bool, font string) {
	v := &a.diagramModal
	if !v.open || v.request != request || v.pane != nil || v.err != "" {
		return
	}
	if a.stopping || a.diagrams.factory == nil || a.diagrams.pagePath == "" {
		v.err = "无法创建 Mermaid 页面"
		return
	}
	pane, err := a.diagrams.factory()
	if err != nil {
		v.err = "创建 Mermaid 页面失败：" + err.Error()
		return
	}
	v.pane = pane
	if err := pane.LoadFile(a.diagrams.pagePath); err != nil {
		v.err = "加载 Mermaid 页面失败：" + err.Error()
		pane.Destroy()
		v.pane = nil
		return
	}
	v.off = append(v.off, pane.OnDidFinishLoad(func() {
		a.submit(func() { a.beginDiagramViewRender(request, dark, font) })
	}))
	v.off = append(v.off, pane.OnDidFailLoad(func(loadErr *mygo.LoadError) {
		msg := "加载 Mermaid 页面失败"
		if loadErr != nil && loadErr.Description != "" {
			msg += "：" + loadErr.Description
		}
		a.submit(func() { a.failDiagramView(request, msg) })
	}))
}

// beginDiagramViewRender renders the source at the natural size of the
// diagram.
func (a *App) beginDiagramViewRender(request uint64, dark bool, font string) {
	v := &a.diagramModal
	if !v.open || v.request != request || v.pane == nil || v.renderStarted || v.err != "" {
		return
	}
	v.renderStarted = true
	ctx, cancel := context.WithTimeout(context.Background(), diagramTimeout)
	js := diagramViewRenderJS(v.code, dark, font)
	pane := v.pane
	go func() {
		defer cancel()
		res, err := pane.EvalContext(ctx, js)
		a.submit(func() { a.finishDiagramView(request, res, err) })
	}()
}

func (a *App) finishDiagramView(request uint64, res any, err error) {
	v := &a.diagramModal
	if !v.open || v.request != request || v.pane == nil {
		return
	}
	if err != nil {
		v.err = diagramErrorText(err.Error())
		a.destroyDiagramViewPane()
		return
	}
	m, ok := res.(map[string]any)
	if !ok {
		v.err = "Mermaid 渲染失败：页面没有返回尺寸"
		a.destroyDiagramViewPane()
		return
	}
	if msg, ok := m["error"].(string); ok && strings.TrimSpace(msg) != "" {
		v.err = diagramErrorText(msg)
		a.destroyDiagramViewPane()
		return
	}
	w, ok := m["w"].(float64)
	if !ok || math.IsNaN(w) || math.IsInf(w, 0) || w < 1 {
		v.err = "Mermaid 渲染失败：图表尺寸无效"
		a.destroyDiagramViewPane()
		return
	}
	h, ok := m["h"].(float64)
	if !ok || math.IsNaN(h) || math.IsInf(h, 0) || h < 1 {
		v.err = "Mermaid 渲染失败：图表尺寸无效"
		a.destroyDiagramViewPane()
		return
	}
	// The page lays out at the natural width of the diagram; the dialog
	// scrolls what does not fit instead of scaling the text down.
	v.width = float32(math.Min(math.Ceil(w), diagramViewMaxWidth))
	v.height = float32(math.Min(math.Ceil(h), 10000))
	v.ready = true
}

func (a *App) failDiagramView(request uint64, msg string) {
	v := &a.diagramModal
	if !v.open || v.request != request {
		return
	}
	v.err = msg
	a.destroyDiagramViewPane()
}

// destroyDiagramViewPane unregisters the page callbacks and frees the page,
// leaving the view open so it can show the error.
func (a *App) destroyDiagramViewPane() {
	v := &a.diagramModal
	for _, off := range v.off {
		if off != nil {
			off()
		}
	}
	v.off = nil
	if v.pane != nil {
		v.pane.Destroy()
		v.pane = nil
	}
}
