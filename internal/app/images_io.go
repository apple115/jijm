package app

import (
	"github.com/egoist/mygo"

	"jijm/internal/remote"
)

func (a *App) pickImagesFor(chatID string, win *mygo.Window) {

	maxAdd := max(0, remote.MaxChatImages-len(a.draftImages))
	budget := max(0, a.draftImageBudget(a.chatByID(chatID))-totalImageBytes(a.draftImages))
	go func() {
		paths, err := pickImagePaths(win)
		if err != nil {
			a.submit(func() { a.notify("选择图片失败："+err.Error(), true) })
			return
		}
		if len(paths) == 0 {
			return
		}
		loads := prepareImagePaths(paths, maxAdd, budget)
		a.submit(func() { a.installPickedImages(chatID, loads) })
	}()
}

var runChatBlobImageLoad = func(fn func()) { go fn() }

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
