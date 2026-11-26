package app

import "github.com/egoist/mygo"

// pickImagesFor runs the picker off the UI thread for one chat. chatID is
// captured when the click happens; the result is dropped if the person
// moved to another chat while the dialog was open.
func (a *App) pickImagesFor(chatID string, win *mygo.Window) {
	go func() {
		paths, err := pickImagePaths(win)
		if err != nil {
			a.submit(func() { a.notify("选择图片失败："+err.Error(), true) })
			return
		}
		if len(paths) == 0 {
			return
		}
		loads := make([]imageLoad, 0, len(paths))
		for _, path := range paths {
			loads = append(loads, readImagePath(path))
		}
		a.submit(func() { a.installPickedImages(chatID, loads) })
	}()
}

// runChatBlobImageLoad runs one store read and decode. Production runs it on
// another goroutine; a test swaps in an inline runner so the path is
// deterministic without sleeping.
var runChatBlobImageLoad = func(fn func()) { go fn() }

// startChatBlobImageLoad reads and decodes one stored blob off the UI
// thread. One load per id is in flight at a time; the cache write happens on
// the UI thread, where ChatImage.Source may be handed to the view.
func (a *App) startChatBlobImageLoad(blobID string) {
	svc := a.localDocs
	if svc == nil || a.chatBlobImageLoading[blobID] {
		return
	}
	if a.chatBlobImageLoading == nil {
		a.chatBlobImageLoading = make(map[string]bool)
	}
	a.chatBlobImageLoading[blobID] = true
	gen := a.chatBlobImageGen
	runChatBlobImageLoad(func() {
		load := readChatBlobImage(svc, blobID)
		a.submit(func() {
			delete(a.chatBlobImageLoading, blobID)
			a.installChatBlobImage(blobID, gen, load)
		})
	})
}
