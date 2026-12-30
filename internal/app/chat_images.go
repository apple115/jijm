package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	assistantImageMaxW = 320
	assistantImageMaxH = 240

	toolImageMaxW = 160
	toolImageMaxH = 120

	// Grouped images (2+) form one capped block instead of stacking full-size
	// rows: 2 side by side, 3 as one large + two small, 4+ as a 2x2 grid whose
	// last cell carries the +N overflow until expanded.
	chatImageGroupMaxWidth = 520
	chatImageGroupGap      = 4
	chatImageGroupCellH    = 150
	chatImageGroupDoubleH  = 190
	chatImageGroupTripleH  = 264

	toolImageScanBytes = 8 << 10

	imageRetryDelay       = time.Second
	chatImageStatTTL      = 2 * time.Second
	remoteImageRetryDelay = 5 * time.Second

	chatImageCacheMaxEntries = 64
	chatImageCacheMaxBytes   = 128 << 20

	chatImageDecodeWorkers = 3
)

var absoluteImagePathRE = regexp.MustCompile(`(?i)/[^\s"'<>|;:,()\[\]{}]+\.(?:png|jpe?g|gif|webp)`)

type chatImageEntry struct {
	path      string
	src       ui.ImageSource
	size      int64
	modTime   time.Time
	err       error
	bytes     int
	at        time.Time
	checkedAt time.Time
}

func (a *App) chatImageDirs() (dirs []string, remote bool) {
	seen := make(map[string]bool, 3)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	project, hasProject := a.chatProject()
	if hasProject && strings.TrimSpace(project.Machine) != "" {
		return nil, true
	}
	c := a.active()
	chatID := ""
	if c != nil {
		chatID = c.meta.ID
	}
	includeUnlabelled := a.includeUnlabelledRuns(c)

	if r, ok := a.selected(); ok && runServesChat(r, chatID, project, hasProject, includeUnlabelled) {
		add(r.Cwd)
	}
	for _, r := range a.runs {
		if !runServesChat(r, chatID, project, hasProject, includeUnlabelled) {
			continue
		}
		add(r.Cwd)
	}
	if hasProject {
		add(project.Path)
	}
	if len(dirs) == 0 {
		add(a.cwd)
	}
	return dirs, false
}

func runServesChat(r Run, chatID string, project Project, hasProject, includeUnlabelled bool) bool {
	if strings.TrimSpace(r.Host) != "" {
		return false
	}
	if r.ChatID != "" {
		return r.ChatID == chatID
	}
	return includeUnlabelled || (hasProject && r.Project == project.ID)
}

func firstToolImagePath(item ChatItem) string {
	for _, text := range []string{item.ToolDetail, item.ToolSummary} {
		if len(text) > toolImageScanBytes {
			text = text[:toolImageScanBytes]
		}
		if path := absoluteImagePathRE.FindString(text); path != "" {
			return path
		}
	}
	return ""
}

func chatImageResolveKey(dest string, dirs []string) string {
	if filepath.IsAbs(dest) {
		return filepath.Clean(dest)
	}
	return dest + "\x00" + strings.Join(dirs, "\x00")
}

func (a *App) loadChatImage(path string) ui.ImageSource {
	src, _ := a.loadChatImageDest(path, nil)
	return src
}

func (a *App) loadChatImageDest(dest string, dirs []string) (ui.ImageSource, string) {
	if _, ok := imageMime(dest); !ok {
		return nil, ""
	}
	key := chatImageResolveKey(dest, dirs)
	if e, ok := a.chatImageCache[key]; ok {
		switch {
		case e.err == nil && e.src != nil:
			a.touchChatImageCache(key)
			if time.Since(e.checkedAt) >= chatImageStatTTL {
				a.startChatImageRecheck(key, dest, dirs, e)
			}
			resolved := e.path
			if resolved == "" {
				resolved = key
			}
			return e.src, resolved
		case errors.Is(e.err, errImagePixels):
			return nil, ""
		case time.Since(e.at) < imageRetryDelay:
			return nil, ""
		}
	}
	a.startChatImageLoad(key, dest, dirs)
	return nil, ""
}

func loadChatImageOffThread(dest string, dirs []string) chatImageEntry {
	now := time.Now()
	path, size, mod, data, err := readChatImageRaw(dest, dirs)
	if err != nil {
		return chatImageEntry{path: path, err: err, at: now, checkedAt: now}
	}
	entry := decodeChatImageData(data, size, mod)
	entry.path = path
	entry.checkedAt = time.Now()
	return entry
}

func recheckChatImageOffThread(dest string, dirs []string, prev chatImageEntry) chatImageEntry {
	now := time.Now()
	unchanged, path, size, mod, data, err := recheckChatImageRaw(dest, dirs, prev.path, prev.size, prev.modTime)
	if err != nil {
		return chatImageEntry{path: path, err: err, at: now, checkedAt: now}
	}
	if unchanged && prev.src != nil {
		prev.checkedAt = now
		return prev
	}
	entry := decodeChatImageData(data, size, mod)
	entry.path = path
	entry.checkedAt = time.Now()
	return entry
}

func (a *App) installChatImageLoad(key string, gen uint64, entry chatImageEntry) {
	if gen != a.chatImageGen {
		return
	}
	delete(a.chatImageLoading, key)
	a.putChatImageCache(key, entry)
	if errors.Is(entry.err, errImagePixels) {
		name := entry.path
		if name == "" {
			name = key
		}
		a.notify(filepath.Base(name)+"："+errImagePixels.Error(), true)
	}
	a.publishUI()
}

func (a *App) releaseChatImageCaches() {
	a.chatImageCache = make(map[string]chatImageEntry)
	a.chatImageOrder = nil
	a.chatImageBytes = 0
	a.chatImageLoading = make(map[string]bool)
	a.chatBlobImages = make(map[string]chatBlobImageEntry)
	a.chatBlobImageOrder = nil
	a.chatBlobImageBytes = 0
	a.chatBlobImageLoading = make(map[string]bool)
	a.chatBlobImageWaiting = make(map[string]bool)
	a.chatImageGen++
	a.chatBlobImageGen++
	a.bumpChatImageRev()
}

func decodeChatImage(path string, size int64, mod time.Time) chatImageEntry {
	data, err := readBoundedChatImageFile(path)
	if err != nil {
		return chatImageEntry{size: size, modTime: mod, at: time.Now(), err: err}
	}
	return decodeChatImageData(data, size, mod)
}

func decodeChatImageData(data []byte, size int64, mod time.Time) chatImageEntry {
	entry := chatImageEntry{size: size, modTime: mod, at: time.Now()}
	src, err := decodePicture(data)
	if err != nil {
		entry.err = err
		return entry
	}
	entry.src = src
	entry.bytes = chatImageEntryBytes(data, src)
	return entry
}

func chatImageEntryBytes(data []byte, src ui.ImageSource) int {
	w, h := ui.ImageSize(src)
	if w <= 0 || h <= 0 {
		return len(data)
	}
	return len(data) + int(w)*int(h)*4
}

func (a *App) putChatImageCache(path string, entry chatImageEntry) {
	if a.chatImageCache == nil {
		a.chatImageCache = make(map[string]chatImageEntry)
	}
	if old, ok := a.chatImageCache[path]; ok {
		a.chatImageBytes -= old.bytes
		a.removeChatImageOrder(path)
	}
	a.chatImageCache[path] = entry
	a.chatImageBytes += entry.bytes
	a.chatImageOrder = append(a.chatImageOrder, path)
	for len(a.chatImageOrder) > chatImageCacheMaxEntries ||
		(a.chatImageBytes > a.chatImageByteBudget() && len(a.chatImageOrder) > 1) {
		oldest := a.chatImageOrder[0]
		a.chatImageOrder = a.chatImageOrder[1:]
		if old, ok := a.chatImageCache[oldest]; ok {
			a.chatImageBytes -= old.bytes
			delete(a.chatImageCache, oldest)
		}
	}
	a.bumpChatImageRev()
}

func (a *App) chatImageByteBudget() int {
	if a.chatImageBudget > 0 {
		return a.chatImageBudget
	}
	return chatImageCacheMaxBytes
}

func (a *App) touchChatImageCache(path string) {
	a.removeChatImageOrder(path)
	a.chatImageOrder = append(a.chatImageOrder, path)
}

func (a *App) removeChatImageOrder(path string) {
	for i, p := range a.chatImageOrder {
		if p == path {
			a.chatImageOrder = append(a.chatImageOrder[:i], a.chatImageOrder[i+1:]...)
			return
		}
	}
}

func fitChatImage(src ui.ImageSource, maxW, maxH float32) (float32, float32) {
	w, h := ui.ImageSize(src)
	if w <= 0 || h <= 0 {
		return maxW, maxH
	}
	scale := float32(1)
	if w > maxW {
		scale = maxW / w
	}
	if h*scale > maxH {
		scale = maxH / h
	}
	return w * scale, h * scale
}

// chatImageRect is one cell of a grouped-image block. More > 0 marks the
// folded overflow cell: it shows the remaining count and expands on click.
type chatImageRect struct {
	Index      int
	X, Y, W, H float32
	More       int
}

// chatImageGroupRects lays out n images in width. Folded (expanded=false)
// the block never exceeds 4 cells, so its height is capped no matter how
// many images the group holds; expanded shows every image in two columns.
func chatImageGroupRects(n int, width float32, expanded bool) ([]chatImageRect, float32) {
	if n <= 0 {
		return nil, 0
	}
	if width <= chatImageGroupGap*2 {
		width = chatImageGroupMaxWidth
	}
	gap := float32(chatImageGroupGap)
	halfW := (width - gap) / 2
	switch n {
	case 1:
		return []chatImageRect{{Index: 0, W: width, H: 262}}, 262
	case 2:
		h := float32(chatImageGroupDoubleH)
		return []chatImageRect{
			{Index: 0, W: halfW, H: h},
			{Index: 1, X: halfW + gap, W: halfW, H: h},
		}, h
	case 3:
		h := float32(chatImageGroupTripleH)
		smallW := (width - gap) / 3
		bigW := width - gap - smallW
		smallH := (h - gap) / 2
		return []chatImageRect{
			{Index: 0, W: bigW, H: h},
			{Index: 1, X: bigW + gap, W: smallW, H: smallH},
			{Index: 2, X: bigW + gap, Y: smallH + gap, W: smallW, H: smallH},
		}, h
	}
	cellH := float32(chatImageGroupCellH)
	count := n
	if !expanded && count > 4 {
		count = 4
	}
	rects := make([]chatImageRect, 0, count)
	for i := 0; i < count; i++ {
		r := chatImageRect{
			Index: i,
			X:     float32(i%2) * (halfW + gap),
			Y:     float32(i/2) * (cellH + gap),
			W:     halfW,
			H:     cellH,
		}
		if !expanded && i == 3 && n > 4 {
			r.More = n - 4
		}
		rects = append(rects, r)
	}
	rows := (count + 1) / 2
	return rects, float32(rows)*cellH + float32(rows-1)*gap
}

func (a *App) setChatImageGroupOpen(key string, open *ui.Signal[bool], value bool) {
	if open != nil {
		open.Set(value)
	}
	a.toolFoldChanged(key, toolFoldImageGroup, value)
	a.publishUI()
}

func (a *App) chatImageGroupToggleRow(key string, open *ui.Signal[bool], label string) {
	b := ui.ButtonBase().Label(label).Tooltip(label).Style(
		s.AlignSelf(s.Start), s.Padding(jui.Space4, jui.Space8), s.Radius(jui.RadiusXS),
		s.Hover(s.Background(s.Palette.SurfaceHover)),
	)
	b.Children(func() {
		ui.Text(label).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
	})
	b.OnClick(func() { a.setChatImageGroupOpen(key, open, !open.Peek()) })
}

func chatImageMoreOverlay(more int) {
	ui.Box().Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
		s.Background(s.RGBA(0, 0, 0, 0.55)), s.Align(s.Center), s.Justify(s.Center),
	).Children(func() {
		ui.Text(fmt.Sprintf("+%d", more)).Style(s.FontSize(20), s.FontWeight(700), s.TextColor(s.Hex("#ffffff")))
	})
}

func (a *App) selectChatImage[T any](fn func() T, equal func(x, y T) bool) *ui.Memo[T] {
	if a.chatImageRev == nil {
		a.chatImageRev = ui.NewStore[uint64](0)
	}
	return a.chatImageRev.SelectFunc(func(*uint64) T { return fn() }, equal)
}

func (a *App) bumpChatImageRev() {
	if a.chatImageRev != nil {
		a.chatImageRev.Update(func(v *uint64) { *v++ })
	}
}

func (a *App) assistantImages(item ChatItem, origin chatFileOrigin, radius float32) {
	dests := a.partsForItem(item).imageDests()
	if len(dests) == 0 {
		return
	}
	a.renderAssistantImages(item, origin, dests, radius)
}

func (a *App) assistantImagesLive(itemFn func() ChatItem, origin chatFileOrigin, radius float32) {
	type liveAssistantImages struct {
		item  ChatItem
		dests []string
	}
	state := ui.NewMemoFunc(func() liveAssistantImages {
		item := itemFn()
		return liveAssistantImages{item: item, dests: a.partsForItem(item).imageDests()}
	}, func(x, y liveAssistantImages) bool {
		return slices.Equal(x.dests, y.dests) && remoteWireItemID(x.item) == remoteWireItemID(y.item)
	})
	ui.Dynamic(func() {
		cur := state.Get()
		if len(cur.dests) == 0 {
			return
		}
		a.renderAssistantImages(cur.item, origin, cur.dests, radius)
	})
}

func (a *App) renderAssistantImages(item ChatItem, origin chatFileOrigin, dests []string, radius float32) {
	if len(dests) > 1 {
		a.renderAssistantImageGroup(item, origin, dests, radius)
		return
	}
	type resolvedImage struct {
		src  ui.ImageSource
		path string
	}
	for index, dest := range dests {
		index, dest := index, dest
		if origin.Err != "" {
			ui.Icon(jui.IconImage).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).
				Label("image " + dest).Tooltip(dest)
			continue
		}
		img := a.selectChatImage(func() resolvedImage {
			var src ui.ImageSource
			var path string
			switch {
			case isRemoteFilesTarget(origin.Target):
				src, path = a.loadHostChatImage(item, dest, index)
			case origin.Target.On != "":
				src, path = a.loadMachineChatImage(dest, origin)
			default:
				src, path = a.loadChatImageDest(dest, []string{origin.Target.Root})
			}
			return resolvedImage{src: src, path: path}
		}, func(x, y resolvedImage) bool {
			return x.src == y.src && x.path == y.path
		})
		ui.Dynamic(func() {
			now := img.Get()
			if now.src == nil {
				return
			}
			w, h := fitChatImage(now.src, assistantImageMaxW, assistantImageMaxH)
			a.previewableImage(now.src, "image preview "+now.path, func() {
				ui.Image(func() ui.ImageSource { return now.src }).Fit(ui.Contain).Style(s.Width(w), s.Height(h), s.Radius(radius)).
					Label("image " + now.path).Tooltip(now.path)
			})
		})
	}
}

// renderAssistantImageGroup renders 2+ assistant images as one capped
// adaptive block (see chatImageGroupRects). Cells crop with Cover; clicking
// a cell opens the existing single-image preview, and the +N cell expands
// the group in place instead.
func (a *App) renderAssistantImageGroup(item ChatItem, origin chatFileOrigin, dests []string, radius float32) {
	n := len(dests)
	width := float32(chatImageGroupMaxWidth)
	if cw := a.chatColumnWidth(); cw > 0 && cw < width {
		width = cw
	}
	if a.activeBotChat() != nil {
		if bw := a.botBubbleMaxWidth(); bw > 0 && bw < width {
			width = bw
		}
	}
	key := "imggrp:as:" + item.ID
	if item.ID == "" && n > 0 {
		key += ":" + dests[0]
	}
	var open *ui.Signal[bool]
	if n > 4 {
		open = a.foldSignal(key, toolFoldImageGroup)
	}
	render := func(expanded bool) {
		rects, h := chatImageGroupRects(n, width, expanded)
		ui.Column().Style(s.Gap(jui.Space4)).Children(func() {
			ui.Box().Style(s.Position(s.Relative), s.Width(width), s.Height(h)).Children(func() {
				for _, r := range rects {
					a.assistantImageCell(item, origin, dests, r, radius, key, open)
				}
			})
			if n > 4 {
				if expanded {
					a.chatImageGroupToggleRow(key, open, "收起")
				} else {
					a.chatImageGroupToggleRow(key, open, fmt.Sprintf("展开全部 · 共 %d 张", n))
				}
			}
		})
	}
	if open != nil {
		ui.Dynamic(func() { render(open.Get()) })
	} else {
		render(false)
	}
}

func (a *App) assistantImageCell(item ChatItem, origin chatFileOrigin, dests []string, r chatImageRect, radius float32, key string, open *ui.Signal[bool]) {
	type resolvedImage struct {
		src  ui.ImageSource
		path string
	}
	dest, index := dests[r.Index], r.Index
	cell := ui.Box().Style(
		s.Position(s.Absolute), s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H),
		s.Radius(radius), s.Overflow(s.Clip),
	).Label("assistant image cell " + dest)
	if origin.Err != "" {
		cell.Style(s.Background(s.Palette.SurfaceHover), s.Align(s.Center), s.Justify(s.Center))
		cell.Children(func() {
			ui.Icon(jui.IconImage).Style(s.FontSize(20), s.TextColor(s.Palette.TextMuted)).Label("image " + dest).Tooltip(dest)
			if r.More > 0 {
				chatImageMoreOverlay(r.More)
			}
		})
		if r.More > 0 {
			cell.OnClick(func() { a.setChatImageGroupOpen(key, open, true) })
		}
		return
	}
	img := a.selectChatImage(func() resolvedImage {
		var src ui.ImageSource
		var path string
		switch {
		case isRemoteFilesTarget(origin.Target):
			src, path = a.loadHostChatImage(item, dest, index)
		case origin.Target.On != "":
			src, path = a.loadMachineChatImage(dest, origin)
		default:
			src, path = a.loadChatImageDest(dest, []string{origin.Target.Root})
		}
		return resolvedImage{src: src, path: path}
	}, func(x, y resolvedImage) bool {
		return x.src == y.src && x.path == y.path
	})
	cell.Children(func() {
		ui.Dynamic(func() {
			now := img.Get()
			if now.src == nil {
				// Keep the grid shape while loading (or failed): a fixed-size
				// placeholder beats cells popping in and reflowing the group.
				ui.Box().Style(s.Width(r.W), s.Height(r.H), s.Radius(radius), s.Background(s.Palette.SurfaceHover), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Icon(jui.IconImage).Style(s.FontSize(18), s.TextColor(s.Palette.TextMuted)).Label("image loading " + dest).Tooltip(dest)
				})
				if r.More > 0 {
					chatImageMoreOverlay(r.More)
				}
				return
			}
			ui.Image(func() ui.ImageSource { return now.src }).Fit(ui.Cover).
				Style(s.Width(r.W), s.Height(r.H), s.Radius(radius)).
				Label("image " + now.path).Tooltip(now.path)
			if r.More > 0 {
				chatImageMoreOverlay(r.More)
			}
		})
	})
	if r.More > 0 {
		cell.OnClick(func() { a.setChatImageGroupOpen(key, open, true) })
	} else {
		cell.OnClick(func() {
			now := img.Get()
			if now.src != nil {
				a.openImagePreviewAt(now.src, "image preview "+now.path, cell.Bounds())
			}
		})
	}
}

func (a *App) loadMachineChatImage(dest string, origin chatFileOrigin) (ui.ImageSource, string) {
	paths := imageLinkCandidates(dest, []string{origin.Target.Root})
	client := a.filesClient()
	if len(paths) == 0 || client == nil {
		return nil, ""
	}
	on, path := origin.Target.On, paths[0]
	key := imageLinkCacheKey(on, path)
	return a.loadRemoteChatImage(key, path, func(ctx context.Context) ([]byte, string) {
		return readRemoteImage(ctx, client, on, path)
	})
}

func (a *App) loadHostChatImage(item ChatItem, dest string, index int) (ui.ImageSource, string) {
	c, l, itemID := a.active(), a.remoteChatLink(), remoteWireItemID(item)
	if c == nil || l == nil || itemID == "" {
		return nil, ""
	}
	chatID, key := c.meta.ID, hostChatImageKey(c.meta.HostID, c.meta.ID, itemID, index)
	return a.loadRemoteChatImage(key, dest, func(ctx context.Context) ([]byte, string) {
		return fetchHostChatImage(ctx, l, chatID, itemID, index)
	})
}

func remoteWireItemID(row ChatItem) string {
	if row.DocID != "" {
		return row.DocID
	}
	return strings.TrimPrefix(row.ID, remoteRowPrefix)
}

func hostChatImageKey(hostID, chatID, itemID string, index int) string {
	return "host:" + hostID + "\x00" + chatID + "\x00" + itemID + "\x00" + strconv.Itoa(index)
}

func (a *App) loadRemoteChatImage(key, path string, fetch func(context.Context) ([]byte, string)) (ui.ImageSource, string) {
	if e, ok := a.chatImageCache[key]; ok {
		switch {
		case e.err == nil && e.src != nil:
			a.touchChatImageCache(key)
			return e.src, path
		case errors.Is(e.err, errImagePixels):
			return nil, ""
		case time.Since(e.at) < remoteImageRetryDelay:
			return nil, ""
		}
	}
	a.startRemoteChatImageLoad(key, path, fetch)
	return nil, ""
}

func (a *App) toolImage(item ChatItem) {
	origin := a.messageFileOrigin(item)
	if origin.Err != "" || origin.Target.On != "" {
		return
	}
	path := firstToolImagePath(item)
	if path == "" {
		return
	}
	img := a.selectChatImage(func() ui.ImageSource { return a.loadChatImage(path) }, func(x, y ui.ImageSource) bool { return x == y })
	// NoShrink keeps fixed-width cells intact inside the steps filmstrip.
	ui.Box().Style(s.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			src := img.Get()
			if src == nil {
				return
			}
			w, h := fitChatImage(src, toolImageMaxW, toolImageMaxH)
			a.previewableImage(src, "image preview "+path, func() {
				ui.Image(func() ui.ImageSource { return src }).Fit(ui.Contain).Style(s.Width(w), s.Height(h), s.Radius(jui.RadiusXS)).
					Label("tool image " + path).Tooltip(path)
			})
		})
	})
}
