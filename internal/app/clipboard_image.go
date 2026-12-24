package app

import (
	"github.com/egoist/mygo/ui"
)

type clipboardImageResult struct {
	data []byte
	mime string
	src  ui.ImageSource
	err  error
}

func decodeClipboardImage(data []byte, maxBytes int) (res clipboardImageResult, supported bool) {
	if len(data) == 0 {
		return res, false
	}
	if _, ok := clipboardImageMime(data); !ok {
		return res, false
	}
	res.data, res.mime, res.src, res.err = prepareAttachmentImage(data, maxBytes)
	return res, true
}

func (a *App) installClipboardImage(res clipboardImageResult) {
	if res.err != nil {
		a.notify(clipboardImageName+"："+imageErrorText(res.err), true)
		return
	}
	a.addDraftImages([]ChatImage{{
		Name:      clipboardImageName,
		MediaType: res.mime,
		Data:      res.data,
		Source:    res.src,
	}})
}

func (a *App) pasteFromClipboardImage() bool {
	data, err := readClipboardImage()
	if err != nil || len(data) == 0 {
		return false
	}
	return a.attachClipboardImageData(data)
}

func (a *App) pasteDraftImage(clipboardText string) bool {
	if a.pasteFromClipboardImage() {
		return true
	}
	if clipboardText != "" {
		return false
	}
	a.readClipboardImageLater(nil)
	return true
}

func (a *App) pasteClipboardImage() {
	if a.pasteFromClipboardImage() {
		return
	}
	a.readClipboardImageLater(func() { a.notify(errNoClipboardImage.Error(), false) })
}

func (a *App) pasteClipboardImageKey() {
	if a.pasteFromClipboardImage() {
		return
	}
	a.readClipboardImageLater(nil)
}
