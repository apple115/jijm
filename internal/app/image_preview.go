package app

import "github.com/egoist/mygo/ui"

// imagePreviewState is the click-to-enlarge overlay. src is the picture
// already decoded in the chat cache: opening a preview never reads or
// decodes a file, and a nil source (a placeholder) cannot open one.
type imagePreviewState struct {
	open  bool
	src   ui.ImageSource
	label string
}

// openImagePreview shows src over the chat. A nil source does nothing.
func (a *App) openImagePreview(src ui.ImageSource, label string) {
	if src == nil {
		return
	}
	a.imagePreview.src = src
	a.imagePreview.label = label
	a.imagePreview.open = true
}

// imagePreviewView is the preview: a dim backdrop with the picture fitted
// to the window by a small margin, its aspect kept. It has no title or
// description; the label is for assistive technology only. A click
// anywhere, on the picture or beside it, closes it, as does Escape. The
// dialog scopes the keyboard while it shows and gives it back after.
func (a *App) imagePreviewView(c *ui.Context) {
	p := &a.imagePreview
	if !p.open || p.src == nil {
		// Drop the reference once the dialog has closed, so an evicted
		// bitmap is not held alive by a picture nobody sees.
		p.src, p.label = nil, ""
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &p.open, func(back, panel ui.Element) {
		back.Background(ui.RGBA(0, 0, 0, 0.6))
		// The panel fills the window so a click anywhere lands on it; the
		// padding is the small margin around the picture.
		panel.Fill().Padding(t.Space(6)).OnClick(func() { p.open = false })
		ui.Image(c, p.src).Fill().Fit(ui.Contain).Focusable().
			OnClick(func() { p.open = false }).Label(p.label)
	})
}

// previewableImage draws one chat picture so a click opens its preview.
// src is the decoded source the chat already holds; a nil one (a
// placeholder or an undecoded replay) is drawn as before and cannot open
// a preview. The wrapper adds no text: hover only tints its edge so the
// thumbnail reads as clickable.
func (a *App) previewableImage(c *ui.Context, src ui.ImageSource, label string, draw func()) ui.Element {
	if src == nil {
		draw()
		return ui.Element{}
	}
	t := c.Theme()
	box := ui.Box(c).Padding(2).Radius(6).AlignSelf(ui.Start)
	box.Children(draw)
	if box.Hovered() {
		box.Background(t.SurfaceHover)
	}
	box.OnClick(func() { a.openImagePreview(src, label) })
	return box
}
