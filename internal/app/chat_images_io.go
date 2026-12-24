package app

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"jijm/internal/fileutil"
	"jijm/internal/remote"
)

var resolveChatImagePath = fileutil.ResolveImagePath

func readChatImageRaw(dest string, dirs []string) (path string, size int64, mod time.Time, data []byte, err error) {
	resolved, ok := resolveChatImagePath(dest, dirs)
	if !ok {
		return "", 0, time.Time{}, nil, os.ErrNotExist
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return resolved, 0, time.Time{}, nil, err
	}
	if info.IsDir() {
		return resolved, 0, time.Time{}, nil, os.ErrNotExist
	}
	if info.Size() > maxImageBytes {
		return resolved, info.Size(), info.ModTime(), nil, errImageLarge
	}
	data, err = readBoundedChatImageFile(resolved)
	return resolved, info.Size(), info.ModTime(), data, err
}

func recheckChatImageRaw(dest string, dirs []string, prevPath string, prevSize int64, prevMod time.Time) (unchanged bool, path string, size int64, mod time.Time, data []byte, err error) {
	resolved, ok := resolveChatImagePath(dest, dirs)
	if !ok {
		return false, "", 0, time.Time{}, nil, os.ErrNotExist
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return false, resolved, 0, time.Time{}, nil, err
	}
	if info.IsDir() {
		return false, resolved, 0, time.Time{}, nil, os.ErrNotExist
	}
	if info.Size() > maxImageBytes {
		return false, resolved, info.Size(), info.ModTime(), nil, errImageLarge
	}
	if prevPath == resolved && prevSize == info.Size() && prevMod.Equal(info.ModTime()) {
		return true, resolved, info.Size(), info.ModTime(), nil, nil
	}
	data, err = readBoundedChatImageFile(resolved)
	return false, resolved, info.Size(), info.ModTime(), data, err
}

func readBoundedChatImageFile(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// The file may grow after stat; cap the read itself before decoding.
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxImageBytes {
		return nil, errImageLarge
	}
	return data, nil
}

func chatImageStatInfo(path string) (size int64, mod time.Time, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, time.Time{}, err
	}
	if info.IsDir() {
		return 0, time.Time{}, errors.New("图片路径是目录")
	}
	if info.Size() > maxImageBytes {
		return info.Size(), info.ModTime(), errImageLarge
	}
	return info.Size(), info.ModTime(), nil
}

func chatImageErrReason(err error, remote bool) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "图片不存在"
	case errors.Is(err, os.ErrPermission):
		return "没有读取图片的权限"
	case remote, errors.Is(err, errImageLarge), errors.Is(err, errImagePixels):
		return err.Error()
	default:
		return "无法解码图片"
	}
}

const remoteChatImageFetchTimeout = 15 * time.Second

func (a *App) startRemoteChatImageLoad(key, label string, fetch func(context.Context) ([]byte, string)) {
	if a.chatImageLoading[key] {
		return
	}
	if a.chatImageLoading == nil {
		a.chatImageLoading = make(map[string]bool)
	}
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	a.chatImageLoading[key] = true
	gen := a.chatImageGen
	go func() {
		sem <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), remoteChatImageFetchTimeout)
		data, reason := fetch(ctx)
		cancel()
		<-sem
		entry := chatImageEntry{path: label, at: time.Now(), checkedAt: time.Now()}
		if reason != "" {
			entry.err = errors.New(reason)
		} else {
			entry.src, entry.err = decodePicture(data)
			entry.bytes = chatImageEntryBytes(data, entry.src)
		}
		a.submit(func() { a.installChatImageLoad(key, gen, entry) })
	}()
}

func fetchHostChatImage(ctx context.Context, l *remoteChatLink, chatID, itemID string, index int) ([]byte, string) {
	var result remote.ChatImageResult
	if err := l.Call(ctx, "chat.image", map[string]any{
		"chat_id": chatID, "item_id": itemID, "index": index,
	}, &result); err != nil {
		return nil, "远程图片读取失败：" + err.Error()
	}
	switch {
	case len(result.Data) == 0:
		return nil, "远程图片读取失败：图片为空"
	case len(result.Data) > maxImageBytes:
		return nil, errImageLarge.Error()
	}
	return result.Data, ""
}

func (a *App) startChatImageLoad(key, dest string, dirs []string) {
	if a.chatImageLoading[key] {
		return
	}
	if a.chatImageLoading == nil {
		a.chatImageLoading = make(map[string]bool)
	}
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	dirsCopy := append([]string(nil), dirs...)
	a.chatImageLoading[key] = true
	gen := a.chatImageGen
	go func() {
		sem <- struct{}{}
		entry := loadChatImageOffThread(dest, dirsCopy)
		<-sem
		a.submit(func() { a.installChatImageLoad(key, gen, entry) })
	}()
}

func (a *App) startChatImageRecheck(key, dest string, dirs []string, prev chatImageEntry) {
	if a.chatImageLoading[key] {
		return
	}
	if a.chatImageLoading == nil {
		a.chatImageLoading = make(map[string]bool)
	}
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	dirsCopy := append([]string(nil), dirs...)
	a.chatImageLoading[key] = true
	gen := a.chatImageGen
	go func() {
		sem <- struct{}{}
		entry := recheckChatImageOffThread(dest, dirsCopy, prev)
		<-sem
		a.submit(func() { a.installChatImageLoad(key, gen, entry) })
	}()
}
