package app

import (
	"time"

	"jijm/internal/fsutil"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

var resolveChatImagePath = fsutil.ResolveImagePath

const remoteImageCaptureTimeout = 5 * time.Second

func (a *App) ChatImage(chatID, itemID string, index int) (remote.ChatImageResult, error) {
	type capture struct {
		request mobilehost.ImageRequest
		err     error
		blob    func(string) ([]byte, error)
	}
	ch := make(chan capture, 1)
	a.submit(func() {
		c := a.chatByID(chatID)
		if c == nil {
			ch <- capture{err: remote.ErrUnknownChat}
			return
		}
		originFn := func(item ChatItem) chatFileOrigin {
			if item.FileOrigin.ChatID != "" || item.FileOrigin.Err != "" {
				return item.FileOrigin
			}
			return a.chatFileOriginFor(c)
		}
		request, err := mobilehost.CaptureImage(c.items, itemID, index, originFn)
		result := capture{request: request, err: err}
		if a.localDocs != nil {
			result.blob = a.localDocs.Blob
		}
		ch <- result
	})
	select {
	case result := <-ch:
		if result.err != nil {
			return remote.ChatImageResult{}, result.err
		}
		return result.request.Load(result.blob)
	case <-time.After(remoteImageCaptureTimeout):
		return remote.ChatImageResult{}, remote.ErrNotReady
	}
}

func (a *App) ChatFile(chatID, refPath string) (remote.ChatFileResult, error) {
	type capture struct {
		origin chatFileOrigin
		err    error
	}
	ch := make(chan capture, 1)
	a.submit(func() {
		c := a.chatByID(chatID)
		if c == nil {
			ch <- capture{err: remote.ErrUnknownChat}
			return
		}
		ch <- capture{origin: a.chatFileOriginFor(c)}
	})
	select {
	case res := <-ch:
		if res.err != nil {
			return remote.ChatFileResult{}, res.err
		}
		return mobilehost.LoadChatFile(res.origin, refPath)
	case <-time.After(remoteImageCaptureTimeout):
		return remote.ChatFileResult{}, remote.ErrNotReady
	}
}
