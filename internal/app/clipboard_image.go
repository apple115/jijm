package app

import (
	"github.com/egoist/mygo/ui"
)

// clipboardImageResult is one pasteboard picture decoded off the UI
// thread, ready to install. supported is false when the bytes were not a
// supported picture at all.
type clipboardImageResult struct {
	data []byte
	mime string
	src  ui.ImageSource
	err  error
}

// decodeClipboardImage validates and decodes one clipboard picture. It
// performs the expensive decode, so it belongs off the UI thread.
func decodeClipboardImage(data []byte) (res clipboardImageResult, supported bool) {
	if len(data) == 0 {
		return res, false
	}
	mime, ok := clipboardImageMime(data)
	if !ok {
		return res, false
	}
	res = clipboardImageResult{data: data, mime: mime}
	if len(data) > maxImageBytes {
		res.err = errImageLarge
		return res, true
	}
	src, err := decodePicture(data)
	if err != nil {
		res.err = err
		return res, true
	}
	res.src = src
	return res, true
}

// installClipboardImage applies the composer limits to a decoded
// pasteboard picture and turns it into a chip. It runs on the UI thread.
func (a *App) installClipboardImage(res clipboardImageResult) {
	if res.err != nil {
		a.notify(clipboardImageName+"："+imageErrorText(res.err), true)
		return
	}
	if totalImageBytes(a.draftImages)+len(res.data) > maxImagesBytes {
		a.notify(errImagesFull.Error(), true)
		return
	}
	a.addDraftImages([]ChatImage{{
		Name:      clipboardImageName,
		MediaType: res.mime,
		Data:      res.data,
		Source:    res.src,
	}})
}

// pasteFromClipboardImage attaches the picture mygo can read right now. It
// reports whether the clipboard's bytes were a supported picture.
func (a *App) pasteFromClipboardImage() bool {
	data, err := readClipboardImage()
	if err != nil || len(data) == 0 {
		return false
	}
	return a.attachClipboardImageData(data)
}

// pasteDraftImage handles a paste into the composer. A picture mygo finds is
// taken even when the clipboard also carries text. Otherwise a paste with
// text goes on to the normal path untouched, and only a paste with no text
// at all is consumed while the slower readers try.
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

// pasteClipboardImage is the composer's paste button: an explicit request
// that says so when the clipboard holds no picture, so a click is not a
// dead end.
func (a *App) pasteClipboardImage() {
	if a.pasteFromClipboardImage() {
		return
	}
	a.readClipboardImageLater(func() { a.notify(errNoClipboardImage.Error(), false) })
}

// pasteClipboardImageKey is Cmd+V that arrives without a focused text input,
// through the window shortcut. A text-only clipboard has nowhere to paste,
// so this stays silent.
func (a *App) pasteClipboardImageKey() {
	if a.pasteFromClipboardImage() {
		return
	}
	a.readClipboardImageLater(nil)
}
