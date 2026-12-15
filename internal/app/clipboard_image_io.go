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

// A pasteboard picture can reach the composer through several readers. mygo
// is tried first, on the UI thread; when it has nothing, the platform
// helpers below run off the UI thread, each bounded so a helper stuck on a
// slow pasteboard cannot hold the paste forever.
const (
	clipboardImageName = "剪贴板图片"
	clipboardImageTemp = "jijm-clip-"
)

// clipboardImageTimeout bounds one platform helper. It is a variable so a
// test can shorten the wait.
var clipboardImageTimeout = 3 * time.Second

// errNoClipboardImage means a reader found no picture, not that the
// clipboard is broken: the chain moves on without reporting anything.
var errNoClipboardImage = errors.New("剪贴板没有图片")

// readClipboardImage reads one picture through mygo. It is a variable so a
// test can answer without a window. mygo runs the native read on the main
// thread and converts a TIFF paste to PNG; a clipboard it cannot read, and
// one that holds no picture, both come back as nil, with no error to tell
// them apart.
var readClipboardImage = func() (data []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			data, err = nil, fmt.Errorf("clipboard: %v", r)
		}
	}()
	return mygo.Clipboard.ReadImage(), nil
}

// runClipboardCommand runs one platform helper. It is a variable so a test
// can answer without touching the person's pasteboard.
var runClipboardCommand = platform.RunCommandOutput

// clipboardImageFallbacks are the readers tried when mygo has no picture, in
// order. A test replaces them with fakes.
var clipboardImageFallbacks = []func(context.Context) ([]byte, error){
	readClipboardImageOSAScript,
	readClipboardImagePngpaste,
}

// AppleScript cannot return binary data to stdout, so the helpers hand the
// bytes over through a temporary file. "path" is reserved in AppleScript,
// hence outPath.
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

// readClipboardImageOSAScript asks the system pasteboard for PNG, then for
// TIFF converted by sips. Every temporary file is removed before it returns.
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

// readClipboardImagePngpaste reads the pasteboard through pngpaste when the
// person has it installed.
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

// readClipboardFile reads at most one byte past the per-image limit, so an
// oversized pasteboard is rejected by the caller without loading it whole.
// The reader removes the file when it returns.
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

// readClipboardImageFallbacks tries the platform readers in order. It runs
// off the UI thread: each helper is an external process with its own
// deadline, and none of them touches the UI.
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

// clipboardImageMime sniffs the picture's format from its magic bytes, as the
// Messages API's closed set of media types, rather than trusting a name or
// the clipboard's advertised types.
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

// attachClipboardImageData installs a clipboard picture under the same
// limits as a picked file. It reports whether the bytes were a supported
// picture, even one rejected: a picture is consumed whole, so binary bytes
// never fall into the draft as text. The decode runs off the UI thread.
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

// readClipboardImageLater tries the platform readers off the UI thread. One
// read at a time is enough: a held Cmd+V must not spawn a helper per
// repeat. onEmpty runs on the UI thread when nothing was found.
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
