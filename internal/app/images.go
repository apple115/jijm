package app

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
)

const (
	// maxImageBytes bounds one attachment; maxImagesBytes bounds the whole
	// composer. The SDK accepts larger images, but this keeps one turn's
	// base64 payload bounded.
	maxImageBytes  = 5 << 20
	maxImagesBytes = 10 << 20
	// A sent bubble's picture fits this box; a smaller one keeps its size,
	// so a thumbnail never takes over the conversation.
	messageImageMaxW = 240
	messageImageMaxH = 180

	imageChipPixels = 40
)

var (
	errImageType  = errors.New("只支持 PNG、JPEG、GIF 和 WebP")
	errImageLarge = errors.New("单张图片不能超过 5 MB")
	errImagesFull = errors.New("图片总量不能超过 10 MB")
)

// ChatImage is one picture attached to a person's message. Data is the file
// as read; Source is the decoded picture the view draws. Placeholder marks a
// replayed transcript image, whose bytes are intentionally not loaded.
type ChatImage struct {
	Name        string
	MediaType   string
	Data        []byte
	Source      ui.ImageSource
	Placeholder bool
}

// claudeImage is the wire form the sidecar turns into a Messages API block.
func (img ChatImage) claudeImage() claude.Image {
	return claude.Image{MediaType: img.MediaType, Data: img.Data}
}

// claudeImages maps a message's attachments, skipping replayed placeholders
// that have no bytes to send.
func claudeImages(images []ChatImage) []claude.Image {
	out := make([]claude.Image, 0, len(images))
	for _, img := range images {
		if img.Placeholder || len(img.Data) == 0 {
			continue
		}
		out = append(out, img.claudeImage())
	}
	return out
}

// imageMime maps a file extension to the Messages API media type. The image
// block's media_type is a closed set, so an unknown extension is refused
// rather than guessed.
func imageMime(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}

func totalImageBytes(images []ChatImage) int {
	total := 0
	for _, img := range images {
		total += len(img.Data)
	}
	return total
}

// pickImagePaths is the native file dialog. It is a variable so a test can
// answer without a window; production passes the app's own window.
var pickImagePaths = func(win *mygo.Window) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent: win,
		Title:  "选择图片",
		Filters: []mygo.FileFilter{
			{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp"}},
		},
		Multiple: true,
	})
}

// pickImages opens the native image picker off the UI thread, then installs
// the chosen files. The dialog blocks until dismissed, so it cannot run in
// the view.
func (a *App) pickImages() {
	win := a.win
	if win == nil {
		return
	}
	go func() {
		paths, err := pickImagePaths(win)
		if err != nil {
			a.submit(func() { a.notify("选择图片失败："+err.Error(), true) })
			return
		}
		if len(paths) == 0 {
			return
		}
		a.submit(func() { a.addImagePaths(paths) })
	}()
}

// addImagePaths reads and validates local image files into the active chat's
// composer. Rejected files each leave one toast; valid ones become chips.
func (a *App) addImagePaths(paths []string) {
	c := a.active()
	total := totalImageBytes(a.draftImages)

	for _, path := range paths {
		name := filepath.Base(path)
		mime, ok := imageMime(path)
		if !ok {
			a.notify(name+"："+errImageType.Error(), true)
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			a.notify(name+"：无法读取图片", true)
			continue
		}
		if info.Size() > maxImageBytes {
			a.notify(name+"："+errImageLarge.Error(), true)
			continue
		}
		if total+int(info.Size()) > maxImagesBytes {
			a.notify(errImagesFull.Error(), true)
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			a.notify(name+"：无法读取图片", true)
			continue
		}
		if len(data) > maxImageBytes {
			a.notify(name+"："+errImageLarge.Error(), true)
			continue
		}
		src, err := ui.DecodeImage(data)
		if err != nil {
			a.notify(name+"：无法读取图片", true)
			continue
		}
		a.draftImages = append(a.draftImages, ChatImage{
			Name:      name,
			MediaType: mime,
			Data:      data,
			Source:    src,
		})
		total += len(data)
	}
	if c != nil {
		c.images = a.draftImages
	}
}

// addDraftImages installs attachments that are already decoded, used by
// tests and by any future clipboard path. It applies the same limits.
func (a *App) addDraftImages(images []ChatImage) {
	c := a.active()
	total := totalImageBytes(a.draftImages)
	for _, img := range images {
		if len(img.Data) > maxImageBytes {
			a.notify(img.Name+"："+errImageLarge.Error(), true)
			continue
		}
		if total+len(img.Data) > maxImagesBytes {
			a.notify(errImagesFull.Error(), true)
			continue
		}
		a.draftImages = append(a.draftImages, img)
		total += len(img.Data)
	}
	if c != nil {
		c.images = a.draftImages
	}
}

// readClipboardImage reads one picture from the system clipboard. It is a
// variable so a test can answer without a window. Production goes through
// mygo, whose macOS reader also converts a TIFF paste to PNG; a missing app
// or a pasteboard failure comes back as an error rather than a panic.
var readClipboardImage = func() (data []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			data, err = nil, fmt.Errorf("clipboard: %v", r)
		}
	}()
	return mygo.Clipboard.ReadImage(), nil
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

// pasteDraftImage attaches a clipboard picture to the composer and reports
// whether it took the paste. No picture, or a clipboard read that failed,
// leaves the paste to the normal text path, so a denied pasteboard never
// blocks typing. A picture is consumed even when it is rejected, so binary
// bytes never fall back into the draft as text.
func (a *App) pasteDraftImage() bool {
	data, err := readClipboardImage()
	if err != nil || len(data) == 0 {
		return false
	}
	mime, ok := clipboardImageMime(data)
	if !ok {
		return false
	}
	const name = "剪贴板图片"
	if len(data) > maxImageBytes {
		a.notify(name+"："+errImageLarge.Error(), true)
		return true
	}
	if totalImageBytes(a.draftImages)+len(data) > maxImagesBytes {
		a.notify(errImagesFull.Error(), true)
		return true
	}
	src, err := ui.DecodeImage(data)
	if err != nil {
		a.notify(name+"：无法读取图片", true)
		return true
	}
	a.addDraftImages([]ChatImage{{
		Name:      name,
		MediaType: mime,
		Data:      data,
		Source:    src,
	}})
	return true
}

// removeDraftImage drops one chip.
func (a *App) removeDraftImage(i int) {
	if i < 0 || i >= len(a.draftImages) {
		return
	}
	a.draftImages = append(a.draftImages[:i], a.draftImages[i+1:]...)
	if c := a.active(); c != nil {
		c.images = a.draftImages
	}
}

// clearDraft empties the composer's text and images after a send.
func (a *App) clearDraft(c *chatState) {
	a.draft = ""
	a.draftImages = nil
	if c != nil {
		c.draft = ""
		c.images = nil
	}
}

// draftImageView is the composer's row of attachment chips above the input.
func (a *App) draftImageView(c *ui.Context) {
	if len(a.draftImages) == 0 {
		return
	}
	ui.ScrollHorizontal(c).Padding(8, 16, 0, 16).Gap(8).Children(func() {
		for i := range a.draftImages {
			a.draftImageChip(c, i)
		}
	})
}

func (a *App) draftImageChip(c *ui.Context, i int) {
	t := c.Theme()
	img := &a.draftImages[i]
	label := fmt.Sprintf("attachment %d %s", i+1, img.Name)
	ui.Row(c).Gap(2).Padding(3).Radius(6).Background(t.Surface).
		BorderWidth(1).BorderColor(t.Border).AlignItems(ui.Center).Children(func() {
		a.imageThumb(c, img, imageChipPixels).Label(label).Tooltip(img.Name)
		iconButton(c, iconEsc, "remove image "+label, img.Name, false, func() {
			a.removeDraftImage(i)
		})
	})
}

// messageImageSize fits a picture into the bubble's box without enlarging
// a smaller one: the longest side hits the cap and the other follows, so
// the aspect ratio never changes.
func messageImageSize(w, h float32) (float32, float32) {
	if w <= 0 || h <= 0 {
		return 0, 0
	}
	scale := float32(1)
	if w > messageImageMaxW {
		scale = messageImageMaxW / w
	}
	if h*scale > messageImageMaxH {
		scale = messageImageMaxH / h
	}
	return w * scale, h * scale
}

// messageImageThumb is one attachment inside a sent bubble. The element
// takes the scaled size, so a small picture does not reserve a large empty
// box. Source is decoded once and cached, as with the chip.
func (a *App) messageImageThumb(c *ui.Context, img *ChatImage) ui.Element {
	t := c.Theme()
	if img.Source == nil && !img.Placeholder && len(img.Data) > 0 {
		img.Source, _ = ui.DecodeImage(img.Data)
	}
	w, h := ui.ImageSize(img.Source)
	w, h = messageImageSize(w, h)
	if w == 0 || h == 0 {
		return ui.Icon(c, iconImage).FontSize(24).TextColor(t.TextMuted).Label("image")
	}
	return ui.Image(c, img.Source).Width(w).Height(h).Fit(ui.Contain).Radius(4)
}

// imageThumb draws one image, or the placeholder icon when only its
// existence was replayed. Source is decoded once and cached on the element.
func (a *App) imageThumb(c *ui.Context, img *ChatImage, size float32) ui.Element {
	t := c.Theme()
	if img.Source == nil && !img.Placeholder && len(img.Data) > 0 {
		img.Source, _ = ui.DecodeImage(img.Data)
	}
	if img.Source != nil {
		return ui.Image(c, img.Source).Width(size).Height(size).Fit(ui.Cover).Radius(4)
	}
	return ui.Icon(c, iconImage).FontSize(size * 0.55).TextColor(t.TextMuted).Label("image")
}
