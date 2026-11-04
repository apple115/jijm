package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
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
var runClipboardCommand = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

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

// clipboardImageMime sniffs the picture's format from its bytes, as the
// Messages API's closed set of media types, rather than trusting a name or
// the clipboard's advertised types.
func clipboardImageMime(data []byte) (string, bool) {
	switch mime := http.DetectContentType(data); mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mime, true
	}
	return "", false
}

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
	go func() {
		res, supported := decodeClipboardImage(data)
		a.submit(func() {
			if !supported || a.stopping || a.activeChatID != chatID {
				return
			}
			a.installClipboardImage(res)
		})
	}()
	return true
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

// readClipboardImageLater tries the platform readers off the UI thread. One
// read at a time is enough: a held Cmd+V must not spawn a helper per
// repeat. onEmpty runs on the UI thread when nothing was found.
func (a *App) readClipboardImageLater(onEmpty func()) {
	if a.clipboardBusy || a.stopping {
		return
	}
	a.clipboardBusy = true
	chatID := a.activeChatID
	go func() {
		data, err := readClipboardImageFallbacks()
		var res clipboardImageResult
		supported := false
		if err == nil && len(data) > 0 {
			res, supported = decodeClipboardImage(data)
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
