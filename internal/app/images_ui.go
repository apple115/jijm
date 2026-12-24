package app

import (
	"bytes"
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

var decodePicture = decodeChatPicture

const chatImageMaxSide = 960

func decodeChatPicture(data []byte) (ui.ImageSource, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 ||
		int64(cfg.Width)*int64(cfg.Height) > maxImagePixels {
		return nil, errImagePixels
	}
	if cfg.Width > chatImageMaxSide || cfg.Height > chatImageMaxSide {
		if bmp, err := ui.DecodeBitmapScaled(data, chatImageMaxSide); err == nil {
			return bmp, nil
		}
	}
	return ui.DecodeImage(data)
}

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

type imageLoad struct {
	name string
	mime string
	data []byte
	src  ui.ImageSource
	err  error
}

func readImagePath(path string) imageLoad {
	return readImagePathWithin(path, maxImageBytes)
}

func readImagePathWithin(path string, maxBytes int) imageLoad {
	load := imageLoad{name: filepath.Base(path)}
	data, mime, err := readImageFileBytes(path)
	if err != nil {
		load.err = err
		return load
	}
	load.data, load.mime, load.src, load.err = prepareAttachmentImage(data, maxBytes)
	if load.err != nil || load.mime == mime {
		return load
	}
	ext := ".jpg"
	if load.mime == "image/png" {
		ext = ".png"
	} else if load.mime == "image/webp" {
		ext = ".webp"
	}
	load.name = strings.TrimSuffix(load.name, filepath.Ext(load.name)) + ext
	return load
}

func prepareAttachmentImage(raw []byte, maxBytes int) (data []byte, mime string, src ui.ImageSource, err error) {
	data, mime, err = normalizeAttachmentImage(raw, maxBytes)
	if err != nil {
		return nil, "", nil, err
	}
	src, err = decodeImageBounded(data)
	return data, mime, src, err
}

func prepareImagePaths(paths []string, maxAdd, budget int) []imageLoad {
	maxAdd = max(0, maxAdd)
	slotsLeft := min(maxAdd, len(paths))
	remaining := budget
	loads := make([]imageLoad, 0, len(paths))
	for i, path := range paths {
		if i >= maxAdd {
			loads = append(loads, imageLoad{name: filepath.Base(path), err: errImageCount})
			continue
		}
		load := readImagePathWithin(path, remaining/slotsLeft)
		slotsLeft--
		if load.err == nil {
			remaining -= len(load.data)
		}
		loads = append(loads, load)
	}
	return loads
}

func (a *App) chatSupportsBlobImages(c *chatState) bool {
	if a == nil || c == nil {
		return false
	}
	hostID := a.chatHostID(c)
	if hostID == "" {
		return false
	}
	return a.remoteChatLinkForHost(hostID).SupportsChatBlobImages()
}

func (a *App) draftImageBudget(c *chatState) int {
	if a.chatSupportsBlobImages(c) {
		return maxImagesBytes
	}
	return legacyChatUploadBytes()
}

func (a *App) pickImages() {
	win := a.win
	if win == nil {
		return
	}

	a.pickImagesFor(a.activeChatID, win)
}

func (a *App) installPickedImages(chatID string, loads []imageLoad) {
	if a.activeChatID != chatID {
		a.notify("已切换会话，所选图片未添加", false)
		return
	}
	a.installImageLoads(loads)
}

func (a *App) addImagePaths(paths []string) {
	maxAdd := max(0, maxDraftChatImages()-len(a.draftImages))
	budget := max(0, a.draftImageBudget(a.active())-totalImageBytes(a.draftImages))
	a.installImageLoads(prepareImagePaths(paths, maxAdd, budget))
}

func (a *App) nextDraftKey() uint64 {
	a.nextDraftImageKey++
	return a.nextDraftImageKey
}

func (a *App) syncDraftImageKeys() {
	n := len(a.draftImages)
	if n == 0 {
		a.draftImageKeys = nil
		return
	}
	if len(a.draftImageKeys) > n {
		a.draftImageKeys = a.draftImageKeys[:n]
		return
	}
	for len(a.draftImageKeys) < n {
		a.draftImageKeys = append(a.draftImageKeys, a.nextDraftKey())
	}
}

func (a *App) installImageLoads(loads []imageLoad) {
	c := a.active()
	a.syncDraftImageKeys()
	total := totalImageBytes(a.draftImages)
	limit := a.draftImageBudget(a.active())
	countNotified := false

	for _, load := range loads {
		if load.err == errImageCount {
			if !countNotified {
				a.notify(errImageCount.Error(), true)
				countNotified = true
			}
			continue
		}
		if load.err != nil {
			a.notify(load.name+"："+imageErrorText(load.err), true)
			continue
		}
		if len(a.draftImages) >= maxDraftChatImages() {
			if !countNotified {
				a.notify(errImageCount.Error(), true)
				countNotified = true
			}
			continue
		}
		if total+len(load.data) > limit {
			a.notify(draftImagesFull(limit).Error(), true)
			continue
		}
		a.draftImages = append(a.draftImages, ChatImage{
			Name:      load.name,
			MediaType: load.mime,
			Data:      load.data,
			Source:    load.src,
		})
		a.draftImageKeys = append(a.draftImageKeys, a.nextDraftKey())
		total += len(load.data)
	}
	if c != nil {
		c.images = a.draftImages
	}
	a.publishUI()
}

func (a *App) addDraftImages(images []ChatImage) {
	c := a.active()
	a.syncDraftImageKeys()
	total := totalImageBytes(a.draftImages)
	limit := a.draftImageBudget(a.active())
	countNotified := false
	for _, img := range images {
		if len(img.Data) > maxImageBytes {
			a.notify(img.Name+"："+errImageLarge.Error(), true)
			continue
		}
		if len(a.draftImages) >= maxDraftChatImages() {
			if !countNotified {
				a.notify(errImageCount.Error(), true)
				countNotified = true
			}
			continue
		}
		if total+len(img.Data) > limit {
			a.notify(draftImagesFull(limit).Error(), true)
			continue
		}
		a.draftImages = append(a.draftImages, img)
		a.draftImageKeys = append(a.draftImageKeys, a.nextDraftKey())
		total += len(img.Data)
	}
	if c != nil {
		c.images = a.draftImages
	}
	a.publishUI()
}

func (a *App) removeDraftImage(i int) {
	if i < 0 || i >= len(a.draftImages) {
		return
	}
	a.syncDraftImageKeys()
	a.draftImages = append(a.draftImages[:i], a.draftImages[i+1:]...)
	a.draftImageKeys = append(a.draftImageKeys[:i], a.draftImageKeys[i+1:]...)
	if c := a.active(); c != nil {
		c.images = a.draftImages
	}
	a.publishUI()
}

func (a *App) clearDraft(c *chatState) {
	a.draft = ""
	a.draftImages = nil
	a.draftImageKeys = nil
	a.draftAttachments = nil
	a.draftAttachmentKeys = nil
	if c != nil {
		c.draft = ""
		c.images = nil
		c.attachments = nil
	}
	a.publishUI()
}

func (a *App) draftImageView() {
	a.syncDraftImageKeys()
	keys := selFunc(a, func() []uint64 {
		return append([]uint64(nil), a.draftImageKeys...)
	}, slices.Equal)
	ui.Show(sel(a, func() bool { return len(a.draftImageKeys) > 0 }), func() {
		ui.ScrollView().Style(jui.BannerMotion(), s.Direction(s.Horizontal), s.Overflow(s.ScrollX), s.Padding(jui.Space4, jui.Space4, jui.Space8, jui.Space4), s.Gap(jui.Space8)).Key("draft-images:" + a.activeChatID).
			Children(func() {
				ui.For(keys, func(k uint64) uint64 { return k }, func(k uint64) {
					a.draftImageChip(k)
				})
			})
	})
}

func (a *App) draftImageChip(key uint64) {
	idx := slices.Index(a.draftImageKeys, key)
	if idx < 0 || idx >= len(a.draftImages) {
		return
	}
	img := a.draftImages[idx]
	index := sel(a, func() int { return slices.Index(a.draftImageKeys, key) })
	label := func() string {
		i := index.Get()
		if i < 0 {
			i = 0
		}
		return fmt.Sprintf("attachment %d %s", i+1, img.Name)
	}
	ui.Row().Key(fmt.Sprintf("draft-img:%d", key)).Style(jui.ChipMotion()).
		Style(s.Gap(jui.SpaceTight), s.Padding(jui.Space4), s.Radius(jui.RadiusSM), s.Background(s.Palette.Background), s.Align(s.Center)).Children(func() {
		a.previewableImage(chatImageSourceOf(&img), "image preview "+img.Name, func() {
			a.imageThumb(&img, imageChipPixels).Label(label).Tooltip(img.Name)
		})
		jui.IconButton(jui.IconEsc, "remove image "+label(), img.Name, false, func() {
			a.removeDraftImage(slices.Index(a.draftImageKeys, key))
			a.publishUI()
		})
	})
}

func chatImageSourceOf(img *ChatImage) ui.ImageSource {
	src, _ := img.Source.(ui.ImageSource)
	return src
}

func (a *App) chatImageSource(img *ChatImage) ui.ImageSource {
	if src := chatImageSourceOf(img); src != nil {
		return src
	}
	if img.BlobID != "" {
		return a.chatBlobImage(img.BlobID)
	}
	return nil
}

func (a *App) messageImageThumb(img *ChatImage, radius float32) ui.Element {
	src := selFunc(a, func() ui.ImageSource { return a.chatImageSource(img) }, func(x, y ui.ImageSource) bool { return x == y })
	box := ui.Box()
	box.Children(func() {
		ui.Dynamic(func() {
			now := src.Get()
			if now == nil {
				ui.Icon(jui.IconImage).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label("image")
				return
			}
			w, h := ui.ImageSize(now)
			w, h = messageImageSize(w, h)
			if w == 0 || h == 0 {
				ui.Icon(jui.IconImage).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label("image")
				return
			}
			a.previewableImage(now, "image preview "+img.Name, func() {
				ui.Image(func() ui.ImageSource { return now }).Fit(ui.Contain).Style(s.Width(w), s.Height(h), s.Radius(radius)).
					Label("image " + img.Name)
			})
		})
	})
	return box
}

func (a *App) userMessageImage(item ChatItem, index int) ui.Element {
	img := &item.Images[index]
	remote := sel(a, func() bool {
		return a.chatIsRemote(a.active()) && len(img.Data) == 0 && img.BlobID == "" && img.Placeholder
	})
	remoteSrc := selFunc(a, func() ui.ImageSource {
		if !(a.chatIsRemote(a.active()) && len(img.Data) == 0 && img.BlobID == "" && img.Placeholder) {
			return nil
		}
		src, _ := a.loadHostChatImage(item, img.Name, index)
		return src
	}, func(x, y ui.ImageSource) bool { return x == y })
	box := ui.Box()
	box.Children(func() {
		ui.Dynamic(func() {
			if remote.Get() {
				src := remoteSrc.Get()
				label := "image " + img.Name
				if src == nil {
					ui.Icon(jui.IconImage).Style(s.FontSize(24), s.TextColor(s.Palette.TextMuted)).Label(label)
					return
				}
				w, h := ui.ImageSize(src)
				w, h = messageImageSize(w, h)
				a.previewableImage(src, "image preview "+label, func() {
					ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(w), s.Height(h), s.Radius(jui.RadiusXS)).Label(label)
				})
				return
			}
			a.messageImageThumb(img, 4)
		})
	})
	return box
}

type chatBlobImageEntry struct {
	src   ui.ImageSource
	bytes int
}

type chatBlobImageLoad struct {
	src     ui.ImageSource
	bytes   int
	missing bool
	err     error
}

func (a *App) noteRenderedChat() {
	if a.chatBlobImageChat == a.activeChatID {
		return
	}
	a.chatBlobImageChat = a.activeChatID
	a.chatBlobImageGen++
	clear(a.chatBlobImageWaiting)
}

func (a *App) chatBlobImage(blobID string) ui.ImageSource {
	if blobID == "" || a.localDocs == nil {
		return nil
	}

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

func readChatBlobImage(svc localDocsAPI, blobID string) chatBlobImageLoad {
	data, missing, err := readChatBlobBytes(svc, blobID)
	if missing {
		return chatBlobImageLoad{missing: true}
	}
	if err != nil {
		return chatBlobImageLoad{err: err}
	}
	src, err := decodePicture(data)
	if err != nil {
		return chatBlobImageLoad{err: err}
	}
	return chatBlobImageLoad{src: src, bytes: chatImageEntryBytes(data, src)}
}

func (a *App) installChatBlobImage(blobID string, gen uint64, load chatBlobImageLoad) {
	switch {
	case load.err != nil:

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
	a.publishUI()
}

func (a *App) installChatBlobImageHook() {
	if a.localDocs == nil {
		return
	}
	a.localDocs.SetBlobStoredHook(func(blobID string) {
		a.submit(func() { a.forgetChatBlobImage(blobID) })
	})
}

func (a *App) forgetChatBlobImage(blobID string) {
	a.chatBlobImageGen++
	delete(a.chatBlobImageWaiting, blobID)
	delete(a.chatBlobImageFailed, blobID)
	if entry, ok := a.chatBlobImages[blobID]; ok {
		a.chatBlobImageBytes -= entry.bytes
		delete(a.chatBlobImages, blobID)
		a.removeChatBlobImageOrder(blobID)
	}
	a.publishUI()
}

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

func (a *App) touchChatBlobImage(blobID string) {
	a.removeChatBlobImageOrder(blobID)
	a.chatBlobImageOrder = append(a.chatBlobImageOrder, blobID)
}

func (a *App) removeChatBlobImageOrder(blobID string) {
	for i, id := range a.chatBlobImageOrder {
		if id == blobID {
			a.chatBlobImageOrder = append(a.chatBlobImageOrder[:i], a.chatBlobImageOrder[i+1:]...)
			return
		}
	}
}

func (a *App) imageThumb(img *ChatImage, size float32) ui.Element {
	src := selFunc(a, func() ui.ImageSource { return chatImageSourceOf(img) }, func(x, y ui.ImageSource) bool { return x == y })
	box := ui.Box()
	box.Children(func() {
		ui.Dynamic(func() {
			if now := src.Get(); now != nil {
				ui.Image(func() ui.ImageSource { return now }).Fit(ui.Cover).Style(s.Width(size), s.Height(size), s.Radius(jui.RadiusXS))
				return
			}
			ui.Icon(jui.IconImage).Style(s.FontSize(size*0.55), s.TextColor(s.Palette.TextMuted)).Label("image")
		})
	})
	return box
}
