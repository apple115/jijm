//go:build ios

package app

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/imagepicker"

	"jijm/internal/remote"
)

func init() {
	pickImagePaths = func(*mygo.Window) ([]string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return imagepicker.Pick(ctx, imagepicker.Options{
			Kind:  imagepicker.Images,
			Limit: remote.MaxChatImages,
		})
	}
	readClipboardImage = func() ([]byte, error) {
		return mygo.Clipboard.ReadImage(), nil
	}
	clipboardImageFallbacks = nil
}

// pickCameraPhoto opens the iOS system camera and attaches the photo to the
// active chat composer.
func (a *App) pickCameraPhoto() {
	chatID := a.activeChatID
	maxAdd := max(0, remote.MaxChatImages-len(a.draftImages))
	budget := max(0, a.draftImageBudget(a.chatByID(chatID))-totalImageBytes(a.draftImages))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		path, err := imagepicker.Capture(ctx)
		if err != nil {
			a.submit(func() { a.notify("拍照失败："+err.Error(), true) })
			return
		}
		if path == "" {
			return
		}
		loads := prepareImagePaths([]string{path}, maxAdd, budget)
		a.submit(func() { a.installPickedImages(chatID, loads) })
	}()
}
