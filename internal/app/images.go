package app

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"jijm/internal/blobstore"
	"jijm/internal/claude"
	"jijm/internal/remote"
)

const (
	// maxImageBytes bounds one attachment; maxImagesBytes bounds the whole
	// composer. The SDK accepts larger images, but this keeps one turn's
	// base64 payload bounded.
	maxImageBytes  = 5 << 20
	maxImagesBytes = 10 << 20
	// maxImagePixels bounds the decoded size of one picture. A 20000×20000
	// PNG compresses to about 100 KB but decodes to roughly 1.6 GB, so the
	// byte limit alone cannot protect the process.
	maxImagePixels = 40 << 20
	// A sent bubble's picture fits this box; a smaller one keeps its size,
	// so a thumbnail never takes over the conversation.
	messageImageMaxW = 240
	messageImageMaxH = 180

	imageChipPixels = 40

	// chatBlobImageCacheMaxEntries and chatBlobImageCacheMaxBytes bound the
	// decoded document pictures: one entry per blob id, oldest evicted
	// first. The byte charge counts compressed bytes plus decoded pixels,
	// like chatImageEntryBytes, so a highly compressible picture cannot
	// pass for its file size.
	chatBlobImageCacheMaxEntries = 64
	chatBlobImageCacheMaxBytes   = 128 << 20
)

var (
	errImageType   = errors.New("只支持 PNG、JPEG、GIF 和 WebP")
	errImageLarge  = errors.New("单张图片不能超过 5 MB")
	errImagePixels = errors.New("图片尺寸过大")
	errImagesFull  = errors.New("图片总量不能超过 10 MB")
)

// decodePicture decodes image bytes after the pixel check. It is a
// variable so a test can assert which goroutine runs it.
var decodePicture = decodeImageBounded

// decodeImageBounded reads the picture's header before decoding it, so a
// compressed file that would expand to an enormous bitmap is refused
// instead of allocated. Call it off the UI thread: the decode is the
// expensive part.
func decodeImageBounded(data []byte) (ui.ImageSource, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, errImagePixels
	}
	return ui.DecodeImage(data)
}

// imageErrorText is the person-facing reason a picture was refused.
func imageErrorText(err error) string {
	switch {
	case errors.Is(err, errImageType):
		return errImageType.Error()
	case errors.Is(err, errImageLarge):
		return errImageLarge.Error()
	case errors.Is(err, errImagePixels):
		return errImagePixels.Error()
	}
	return "无法读取图片"
}

// ChatImage is one picture attached to a person's message. Data is the file
// as read; Source is the decoded picture the view draws. Placeholder marks a
// replayed transcript image, whose bytes are intentionally not loaded.
type ChatImage struct {
	Name        string
	MediaType   string
	Data        []byte
	Source      ui.ImageSource
	Placeholder bool
	// BlobID is the content address of Data when the row came back from a
	// chat document. A live row leaves it empty and carries Data instead.
	BlobID string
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

// imageLoad is one local file read and decoded off the UI thread. err
// carries the rejection so the UI thread can name it in a toast.
type imageLoad struct {
	name string
	mime string
	data []byte
	src  ui.ImageSource
	err  error
}

// readImagePath reads and decodes one local picture. It performs file I/O
// and the expensive decode, so it belongs off the UI thread.
func readImagePath(path string) imageLoad {
	load := imageLoad{name: filepath.Base(path)}
	mime, ok := imageMime(path)
	if !ok {
		load.err = errImageType
		return load
	}
	load.mime = mime
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		load.err = errors.New("无法读取图片")
		return load
	}
	if info.Size() > maxImageBytes {
		load.err = errImageLarge
		return load
	}
	data, err := os.ReadFile(path)
	if err != nil {
		load.err = errors.New("无法读取图片")
		return load
	}
	if len(data) > maxImageBytes {
		load.err = errImageLarge
		return load
	}
	src, err := decodePicture(data)
	if err != nil {
		load.err = err
		return load
	}
	load.data, load.src = data, src
	return load
}

// pickImages opens the native image picker off the UI thread, then reads
// and decodes the chosen files there. Only the decoded results reach the
// UI thread. The dialog blocks until dismissed, so it cannot run in the
// view.
func (a *App) pickImages() {
	win := a.win
	if win == nil {
		return
	}
	// The dialog belongs to the chat that opened it: the answer is
	// installed into that chat, never into whichever one is active when
	// the person has finished choosing.
	a.pickImagesFor(a.activeChatID, win)
}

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

// installPickedImages puts a dialog's answer into the chat that opened it.
// A chat switch while the dialog was open discards the answer instead of
// attaching it to a conversation the person did not choose it for.
func (a *App) installPickedImages(chatID string, loads []imageLoad) {
	if a.activeChatID != chatID {
		a.notify("已切换会话，所选图片未添加", false)
		return
	}
	a.installImageLoads(loads)
}

// addImagePaths reads local image files into the active chat's composer.
// It is the synchronous entry, used when the paths are already in hand;
// the picker uses readImagePath off the UI thread instead.
func (a *App) addImagePaths(paths []string) {
	loads := make([]imageLoad, 0, len(paths))
	for _, path := range paths {
		loads = append(loads, readImagePath(path))
	}
	a.installImageLoads(loads)
}

// installImageLoads puts decoded files into the composer under the
// per-image and total limits. Rejected files each leave one toast; valid
// ones become chips. It runs on the UI thread, where ChatImage.Source is
// written.
func (a *App) installImageLoads(loads []imageLoad) {
	c := a.active()
	total := totalImageBytes(a.draftImages)

	for _, load := range loads {
		if load.err != nil {
			a.notify(load.name+"："+imageErrorText(load.err), true)
			continue
		}
		if total+len(load.data) > maxImagesBytes {
			a.notify(errImagesFull.Error(), true)
			continue
		}
		a.draftImages = append(a.draftImages, ChatImage{
			Name:      load.name,
			MediaType: load.mime,
			Data:      load.data,
			Source:    load.src,
		})
		total += len(load.data)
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
	ui.ScrollHorizontal(c).Padding(4, 4, 8, 4).Gap(8).Children(func() {
		for i := range a.draftImages {
			a.draftImageChip(c, i)
		}
	})
}

// draftImageChip is one picture waiting in the composer. A decoded one
// opens the same preview as a sent picture; the button beside it is the
// separate way to drop the attachment.
func (a *App) draftImageChip(c *ui.Context, i int) {
	t := c.Theme()
	img := &a.draftImages[i]
	label := fmt.Sprintf("attachment %d %s", i+1, img.Name)
	ui.Row(c).Gap(2).Padding(3).Radius(6).Background(t.Background).AlignItems(ui.Center).Children(func() {
		a.previewableImage(c, img.Source, "image preview "+img.Name, func() {
			a.imageThumb(c, img, imageChipPixels).Label(label).Tooltip(img.Name)
		})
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

// chatImageSource resolves the picture one sent row draws. A draft row or a
// desktop-typed message carries a decoded Source. A row restored from a chat
// document carries only a content address, which chatBlobImage reads from the
// local store off the UI thread.
func (a *App) chatImageSource(img *ChatImage) ui.ImageSource {
	if img.Source != nil {
		return img.Source
	}
	if img.BlobID != "" {
		return a.chatBlobImage(img.BlobID)
	}
	return nil
}

// messageImageThumb is one attachment inside a sent bubble. The element
// takes the scaled size, so a small picture does not reserve a large empty
// box. A draft's Source is decoded when the attachment enters the composer;
// a row restored from a chat document carries only BlobID, and its source is
// read from the local store off the UI thread (chatBlobImage). The view only
// reads the result, so a sending goroutine may copy the message
// concurrently. A decoded picture opens its preview when clicked; a
// placeholder whose bytes are not ready stays the muted icon.
func (a *App) messageImageThumb(c *ui.Context, img *ChatImage) ui.Element {
	t := c.Theme()
	src := a.chatImageSource(img)
	w, h := ui.ImageSize(src)
	w, h = messageImageSize(w, h)
	if w == 0 || h == 0 {
		return ui.Icon(c, iconImage).FontSize(24).TextColor(t.TextMuted).Label("image")
	}
	return a.previewableImage(c, src, "image preview "+img.Name, func() {
		ui.Image(c, src).Width(w).Height(h).Fit(ui.Contain).Radius(4).
			Label("image " + img.Name)
	})
}

// chatBlobImageEntry is one decoded picture restored from a chat document.
// bytes is what it costs the cache: the compressed bytes plus the RGBA
// pixels they decoded to.
type chatBlobImageEntry struct {
	src   ui.ImageSource
	bytes int
}

// chatBlobImageLoad is one off-thread read of a stored blob: src when the
// bytes decoded, missing when the store does not hold them yet, and err when
// it holds bytes that are not drawable picture data.
type chatBlobImageLoad struct {
	src     ui.ImageSource
	bytes   int
	missing bool
	err     error
}

// runChatBlobImageLoad runs one store read and decode. Production runs it on
// another goroutine; a test swaps in an inline runner so the path is
// deterministic without sleeping.
var runChatBlobImageLoad = func(fn func()) { go fn() }

// noteRenderedChat records which chat the current frame draws. Switching
// back to a chat retries its missing pictures once, and the generation bump
// discards a load started before the switch, whose stale "missing" answer
// must not outlive the retry.
func (a *App) noteRenderedChat() {
	if a.chatBlobImageChat == a.activeChatID {
		return
	}
	a.chatBlobImageChat = a.activeChatID
	a.chatBlobImageGen++
	clear(a.chatBlobImageWaiting)
}

// chatBlobImage returns the decoded picture for one document blob id, or nil
// while it is missing or decoding. It is called on the UI thread from
// messageImageThumb, so it never reads the store or decodes: a miss starts
// one background load whose result lands in the cache through submit.
//
// A blob the store lacks is remembered as waiting instead of being reread
// every frame. The store hook clears that mark when the bytes arrive, and
// showing the chat again retries once.
func (a *App) chatBlobImage(blobID string) ui.ImageSource {
	if blobID == "" || a.localDocs == nil {
		return nil
	}
	// The view calls noteRenderedChat each frame, but the resolver is also
	// driven directly by tests and RPC entry points.
	a.noteRenderedChat()
	if entry, ok := a.chatBlobImages[blobID]; ok {
		a.touchChatBlobImage(blobID)
		return entry.src
	}
	if a.chatBlobImageFailed[blobID] || a.chatBlobImageWaiting[blobID] {
		return nil
	}
	a.startChatBlobImageLoad(blobID)
	return nil
}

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

// readChatBlobImage reads and decodes one blob. It runs off the UI thread. A
// read error is treated like a missing blob: the next hook or chat switch
// retries it, so a transient store problem does not need a restart.
func readChatBlobImage(svc *localDocsService, blobID string) chatBlobImageLoad {
	data, _, eof, err := svc.blobRange(blobID, 0, remote.MaxBlobBytes)
	switch {
	case errors.Is(err, blobstore.ErrNotFound):
		return chatBlobImageLoad{missing: true}
	case err != nil:
		return chatBlobImageLoad{missing: true}
	case !eof:
		return chatBlobImageLoad{err: errImageLarge}
	}
	src, err := decodePicture(data)
	if err != nil {
		return chatBlobImageLoad{err: err}
	}
	return chatBlobImageLoad{src: src, bytes: chatImageEntryBytes(data, src)}
}

// installChatBlobImage lands one background load on the UI thread. A load
// that started before a newer blob landed is dropped when it reports the
// blob missing; the frame the hook posted asks again.
func (a *App) installChatBlobImage(blobID string, gen uint64, load chatBlobImageLoad) {
	switch {
	case load.err != nil:
		// Corrupt or oversize bytes cannot become drawable in this run.
		if a.chatBlobImageFailed == nil {
			a.chatBlobImageFailed = make(map[string]bool)
		}
		a.chatBlobImageFailed[blobID] = true
	case load.missing:
		if gen != a.chatBlobImageGen {
			return
		}
		if a.chatBlobImageWaiting == nil {
			a.chatBlobImageWaiting = make(map[string]bool)
		}
		a.chatBlobImageWaiting[blobID] = true
	default:
		a.putChatBlobImageCache(blobID, chatBlobImageEntry{src: load.src, bytes: load.bytes})
	}
}

// installChatBlobImageHook points the document service at this App: when a
// blob lands (a phone upload or a sync fetch), its decoded entry and any
// negative mark are dropped and a UI update is posted, so the frame already
// drawing the placeholder repaints with the picture.
func (a *App) installChatBlobImageHook() {
	if a.localDocs == nil {
		return
	}
	a.localDocs.setBlobStoredHook(func(blobID string) {
		a.submit(func() { a.forgetChatBlobImage(blobID) })
	})
}

// forgetChatBlobImage drops one blob's cached picture and negative marks.
// The generation bump discards a load already in flight, whose answer
// predates the bytes.
func (a *App) forgetChatBlobImage(blobID string) {
	a.chatBlobImageGen++
	delete(a.chatBlobImageWaiting, blobID)
	delete(a.chatBlobImageFailed, blobID)
	if entry, ok := a.chatBlobImages[blobID]; ok {
		a.chatBlobImageBytes -= entry.bytes
		delete(a.chatBlobImages, blobID)
		a.removeChatBlobImageOrder(blobID)
	}
}

// putChatBlobImageCache installs one decoded picture and evicts the least
// recently used entries until both the entry count and the byte budget fit.
// Eviction only drops the cache's reference: a frame still drawing a picture
// keeps its bitmap alive.
func (a *App) putChatBlobImageCache(blobID string, entry chatBlobImageEntry) {
	if a.chatBlobImages == nil {
		a.chatBlobImages = make(map[string]chatBlobImageEntry)
	}
	if old, ok := a.chatBlobImages[blobID]; ok {
		a.chatBlobImageBytes -= old.bytes
		a.removeChatBlobImageOrder(blobID)
	}
	a.chatBlobImages[blobID] = entry
	a.chatBlobImageBytes += entry.bytes
	a.chatBlobImageOrder = append(a.chatBlobImageOrder, blobID)
	for len(a.chatBlobImageOrder) > chatBlobImageCacheMaxEntries ||
		(a.chatBlobImageBytes > chatBlobImageCacheMaxBytes && len(a.chatBlobImageOrder) > 1) {
		oldest := a.chatBlobImageOrder[0]
		a.chatBlobImageOrder = a.chatBlobImageOrder[1:]
		if old, ok := a.chatBlobImages[oldest]; ok {
			a.chatBlobImageBytes -= old.bytes
			delete(a.chatBlobImages, oldest)
		}
	}
}

// touchChatBlobImage marks one blob as the most recently used picture.
func (a *App) touchChatBlobImage(blobID string) {
	a.removeChatBlobImageOrder(blobID)
	a.chatBlobImageOrder = append(a.chatBlobImageOrder, blobID)
}

// removeChatBlobImageOrder drops one blob from the LRU list, keeping the
// rest in order.
func (a *App) removeChatBlobImageOrder(blobID string) {
	for i, id := range a.chatBlobImageOrder {
		if id == blobID {
			a.chatBlobImageOrder = append(a.chatBlobImageOrder[:i], a.chatBlobImageOrder[i+1:]...)
			return
		}
	}
}

// imageThumb draws one image, or its placeholder icon. Replayed pictures
// and entries without a decoded Source never decode on the UI thread.
func (a *App) imageThumb(c *ui.Context, img *ChatImage, size float32) ui.Element {
	t := c.Theme()
	if img.Source != nil {
		return ui.Image(c, img.Source).Width(size).Height(size).Fit(ui.Cover).Radius(4)
	}
	return ui.Icon(c, iconImage).FontSize(size * 0.55).TextColor(t.TextMuted).Label("image")
}
