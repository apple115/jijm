package app

import (
	"errors"
	"io"
	"os"
	"time"
)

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
