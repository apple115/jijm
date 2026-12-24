package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"

	"jijm/internal/platform"
)

const (
	clipboardImageName = "剪贴板图片"
	clipboardImageTemp = "jijm-clip-"
)

var clipboardImageTimeout = 3 * time.Second

var errNoClipboardImage = errors.New("剪贴板没有图片")

var readClipboardImage = func() (data []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			data, err = nil, fmt.Errorf("clipboard: %v", r)
		}
	}()
	return mygo.Clipboard.ReadImage(), nil
}

var runClipboardCommand = platform.RunCommandOutput

var clipboardImageFallbacks = []func(context.Context) ([]byte, error){
	readClipboardImageOSAScript,
	readClipboardImagePngpaste,
}

const clipboardPNGScript = `on run argv
	set outPath to item 1 of argv
	try
		set d to the clipboard as «class PNGf»
	on error
		return "none"
	end try
	set fh to open for access (POSIX file outPath) with write permission
	set eof fh to 0
	write d to fh
	close access fh
	return "ok"
end run`

const clipboardTIFFScript = `on run argv
	set outPath to item 1 of argv
	try
		set d to the clipboard as «class TIFF»
	on error
		return "none"
	end try
	set fh to open for access (POSIX file outPath) with write permission
	set eof fh to 0
	write d to fh
	close access fh
	return "ok"
end run`

func readClipboardImageOSAScript(ctx context.Context) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errNoClipboardImage
	}
	dir, err := os.MkdirTemp("", clipboardImageTemp)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	pngPath := filepath.Join(dir, "clip.png")
	if _, err := runClipboardCommand(ctx, "osascript", "-e", clipboardPNGScript, pngPath); err == nil {
		if data, err := readClipboardFile(pngPath); err == nil {
			return data, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	tiffPath := filepath.Join(dir, "clip.tiff")
	if _, err := runClipboardCommand(ctx, "osascript", "-e", clipboardTIFFScript, tiffPath); err != nil {
		return nil, err
	}
	if info, err := os.Stat(tiffPath); err != nil || info.Size() == 0 {
		return nil, errNoClipboardImage
	}
	converted := filepath.Join(dir, "clip-converted.png")
	if _, err := runClipboardCommand(ctx, "sips", "-s", "format", "png", tiffPath, "--out", converted); err != nil {
		return nil, err
	}
	return readClipboardFile(converted)
}

func readClipboardImagePngpaste(ctx context.Context) ([]byte, error) {
	if runtime.GOOS != "darwin" {
		return nil, errNoClipboardImage
	}
	dir, err := os.MkdirTemp("", clipboardImageTemp)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	out := filepath.Join(dir, "clip.png")
	if _, err := runClipboardCommand(ctx, "pngpaste", out); err != nil {
		return nil, err
	}
	return readClipboardFile(out)
}

func readClipboardFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errNoClipboardImage
	}
	return data, nil
}

func readClipboardImageFallbacks() ([]byte, error) {
	for _, read := range clipboardImageFallbacks {
		ctx, cancel := context.WithTimeout(context.Background(), clipboardImageTimeout)
		data, err := read(ctx)
		cancel()
		if err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, errNoClipboardImage
}

func clipboardImageMime(data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png", true
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg", true
	case bytes.HasPrefix(data, []byte("GIF87a")), bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif", true
	case len(data) >= 14 && bytes.HasPrefix(data, []byte("RIFF")) && bytes.Equal(data[8:14], []byte("WEBPVP")):
		return "image/webp", true
	}
	return "", false
}

func (a *App) attachClipboardImageData(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if _, ok := clipboardImageMime(data); !ok {
		return false
	}
	chatID := a.activeChatID
	budget := max(0, a.draftImageBudget(a.active())-totalImageBytes(a.draftImages))
	go func() {
		res, supported := decodeClipboardImage(data, budget)
		a.submit(func() {
			if !supported || a.stopping || a.activeChatID != chatID {
				return
			}
			a.installClipboardImage(res)
		})
	}()
	return true
}

func (a *App) readClipboardImageLater(onEmpty func()) {
	if a.clipboardBusy || a.stopping {
		return
	}
	a.clipboardBusy = true
	chatID := a.activeChatID
	budget := max(0, a.draftImageBudget(a.active())-totalImageBytes(a.draftImages))
	go func() {
		data, err := readClipboardImageFallbacks()
		var res clipboardImageResult
		supported := false
		if err == nil && len(data) > 0 {
			res, supported = decodeClipboardImage(data, budget)
		}
		a.submit(func() {
			a.clipboardBusy = false
			if a.stopping || a.activeChatID != chatID {
				return
			}
			if err != nil || len(data) == 0 {
				if onEmpty != nil {
					onEmpty()
				}
				return
			}
			if supported {
				a.installClipboardImage(res)
			}
		})
	}()
}
