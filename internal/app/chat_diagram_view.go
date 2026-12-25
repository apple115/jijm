package app

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const diagramViewMaxWidth = 20000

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
	a.publishUI()
}

func (a *App) closeDiagramView() {
	defer a.bumpDiagrams()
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
	a.publishUI()
}

func (a *App) diagramView() {
	c := ui.Current()
	v := &a.diagramModal
	open := a.bindBool(&v.open)
	ui.Watch(open.Get, func(on, prev bool) {
		if prev && !on {
			a.closeDiagramView()
		}
	})
	ui.DialogBase(open, func(back, panel ui.Element) {
		back.Style(s.Background(s.RGBA(0, 0, 0, 0.6)))
		sig := sel(a, func() string {
			if a.diagramRev != nil {
				a.diagramRev.Get()
			}
			return fmt.Sprint(v.ready, "|", v.err, "|", v.lang, "|", v.width, "|", v.height, "|", v.request)
		})
		size := c.Size()
		ui.Dynamic(func() {
			sig.Get()
			t := c.Theme()
			sz := size.Get()
			margin := min(t.Space(6), min(sz.Width, sz.Height)/4)
			maxW := max(float32(1), sz.Width-2*margin)
			maxH := max(float32(1), sz.Height-2*margin)
			panelW := min(float32(1200), maxW)
			pad := float32(12)
			header := float32(26)
			panelH := min(maxH, float32(640))
			if v.ready && v.height > 0 {
				panelH = min(maxH, v.height+header+pad*2+8)
			}
			panel.Style(jui.DialogMotion(), s.Width(panelW), s.Height(panelH), s.Padding(pad), s.Gap(jui.Space8), s.Radius(jui.RadiusMD),
				s.Background(s.Palette.Background), s.BorderWidth(0.5), s.BorderColor(s.Palette.Border)).
				Label("Mermaid diagram")
			ui.Row().Style(s.Gap(jui.Space8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				ui.Icon(jui.IconExpand).Style(s.FontSize(15), s.TextColor(s.Palette.TextMuted))
				ui.Text("Mermaid").Style(s.FontSize(textSize(textInterface, 1)), s.FontWeight(600), s.TextColor(s.Palette.Text))
				if v.lang != "" && !strings.EqualFold(v.lang, "mermaid") {
					ui.Text(v.lang).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.TextMuted))
				}
				ui.Spacer()
				jui.IconButton(jui.IconClipboard, "copy diagram source", "复制源码", false, func() {
					c.Clipboard().SetText(v.code)
					c.Toast("已复制 Mermaid 源码")
				})
				jui.IconButton(jui.IconEsc, "close diagram", "关闭", false, a.closeDiagramView)
			})
			jui.DialogRule()
			if !v.started && v.pane == nil && v.err == "" {
				v.started = true
				request, dark := v.request, t.Dark
				font := a.fontFamily(fontBody)
				a.submit(func() { a.startDiagramView(request, dark, font) })
			}
			switch {
			case v.err != "":
				ui.ScrollView().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					ui.Text(v.err).Style(s.FontSize(textSize(textInterface, 0)), s.TextColor(s.Palette.Danger))
				})
			case !v.ready || v.pane == nil:
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() { a.spinner("mermaid diagram loading", s.Palette.TextMuted) })
			default:

				ui.ScrollView().Style(s.Overflow(s.ScrollBoth), s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Label("Mermaid diagram scroll").Children(func() {
					v.pane.Element().Style(s.Width(v.width), s.Height(v.height)).Label("Mermaid diagram page")
				})
			}
		})
	})
}

func (a *App) startDiagramView(request uint64, dark bool, font string) {
	defer a.bumpDiagrams()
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

func (a *App) finishDiagramView(request uint64, res any, err error) {
	defer a.bumpDiagrams()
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

	v.width = float32(math.Min(math.Ceil(w), diagramViewMaxWidth))
	v.height = float32(math.Min(math.Ceil(h), 10000))
	v.ready = true
}

func (a *App) failDiagramView(request uint64, msg string) {
	defer a.bumpDiagrams()
	v := &a.diagramModal
	if !v.open || v.request != request {
		return
	}
	v.err = msg
	a.destroyDiagramViewPane()
}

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
