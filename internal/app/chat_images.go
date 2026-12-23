package app

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"
)

const (
	// A message picture fits this box; a smaller one keeps its size so a
	// thumbnail never takes over the conversation.
	assistantImageMaxW = 320
	assistantImageMaxH = 240
	// A tool row shows a smaller proof that the file it touched exists.
	toolImageMaxW = 160
	toolImageMaxH = 120

	// toolImageScanBytes limits the tool text searched for a path. Tool
	// summaries can hold whole files; a path at the top is the one meant.
	toolImageScanBytes = 8 << 10
	// imageRetryDelay is how long a failed decode is remembered. A worker
	// writes the file before it mentions it, but a streaming reply can
	// name a picture mid-write; the next frames retry once it settles.
	imageRetryDelay       = time.Second
	chatImageStatTTL      = 2 * time.Second
	remoteImageRetryDelay = 5 * time.Second

	// chatImageCacheMaxEntries and chatImageCacheMaxBytes bound the
	// decoded pictures kept for chat views. A long conversation can name
	// many files; without eviction the cache only ever grows. The byte
	// budget counts decoded pixels too, not only the files.
	chatImageCacheMaxEntries = 64
	chatImageCacheMaxBytes   = 128 << 20

	// chatImageDecodeWorkers bounds decodes that run at once. Scrolling a
	// conversation can name dozens of pictures in one frame; decoding all
	// of them together would spike both CPU and memory.
	chatImageDecodeWorkers = 3
)

// absoluteImagePathRE finds the first absolute path with an image
// extension in tool text.
var absoluteImagePathRE = regexp.MustCompile(`(?i)/[^\s"'<>|;:,()\[\]{}]+\.(?:png|jpe?g|gif|webp)`)

// chatImageEntry is one decoded picture cached on the UI thread. size and
// modTime detect a rewritten file without decoding it again. bytes is what
// the entry costs in the LRU budget; a failed entry holds no picture.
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

// chatImageDirs returns the directories a relative image path resolves
// against, and whether the chat belongs to a remote project. Only the
// active chat's own runs contribute a cwd: a run the sidebar happens to
// have selected can belong to another chat, and its directory must not
// decide what this conversation's picture names. The project and the shell
// cwd follow. A remote project never loads: its files are not on this
// machine.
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
	// The selected run's cwd is the most likely workspace when it serves
	// this chat; every other run routed here follows in list order.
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

// runServesChat reports whether a run's files are this chat's files. A
// labelled run must name the chat. An unlabelled one is this chat's only
// before the chat document loads, or when its project label names the
// chat's project. Remote runs never contribute: their paths are not on
// this machine.
func runServesChat(r Run, chatID string, project Project, hasProject, includeUnlabelled bool) bool {
	if strings.TrimSpace(r.Host) != "" {
		return false
	}
	if r.ChatID != "" {
		return r.ChatID == chatID
	}
	return includeUnlabelled || (hasProject && r.Project == project.ID)
}

// firstToolImagePath returns the first absolute image path in a tool row,
// searching the command before its result. Only the head of each text is
// scanned so a large tool result costs nothing.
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

// loadChatImage returns a cached picture, or nil while it is missing or
// being decoded. The view calls it on the UI thread, so it never reads or
// decodes pixel data: a miss starts one background load and the result
// lands in the cache through submit. A failed decode is retried after
// imageRetryDelay; a picture over the pixel limit is not, because its
// header will not change.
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

// releaseChatImageCaches empties both decoded picture caches when the shown
// chat changes. The byte budgets alone would let pictures from every visited
// chat accumulate; releasing on a switch gives the memory back deterministically.
// The failure throttle is kept: a broken file stays broken across a switch.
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

// decodeChatImage reads and decodes one file. It runs off the UI thread.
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

// chatImageEntryBytes is what an entry costs the cache: the compressed
// file the bitmap keeps to decode again, plus the RGBA pixels it decoded
// to, four bytes each. Charging only the file would let a 5 MB picture
// that expands to 160 MB of pixels count as 5 MB.
func chatImageEntryBytes(data []byte, src ui.ImageSource) int {
	w, h := ui.ImageSize(src)
	if w <= 0 || h <= 0 {
		return len(data)
	}
	return len(data) + int(w)*int(h)*4
}

// putChatImageCache installs one entry and evicts the least recently used
// ones until both the entry count and the byte budget fit. Eviction only
// drops the cache's reference: a picture a frame still draws keeps its
// bitmap alive, and nothing here frees pixels under it.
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

// chatImageByteBudget is chatImageCacheMaxBytes, unless a test lowered it
// to exercise eviction without allocating huge pictures.
func (a *App) chatImageByteBudget() int {
	if a.chatImageBudget > 0 {
		return a.chatImageBudget
	}
	return chatImageCacheMaxBytes
}

// touchChatImageCache marks path as the most recently used picture.
func (a *App) touchChatImageCache(path string) {
	a.removeChatImageOrder(path)
	a.chatImageOrder = append(a.chatImageOrder, path)
}

// removeChatImageOrder drops path from the LRU list, keeping the rest in
// order.
func (a *App) removeChatImageOrder(path string) {
	for i, p := range a.chatImageOrder {
		if p == path {
			a.chatImageOrder = append(a.chatImageOrder[:i], a.chatImageOrder[i+1:]...)
			return
		}
	}
}

// fitChatImage shrinks a picture into a box without enlarging it, so the
// aspect ratio never changes.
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

// selectChatImage follows the decoded picture cache, not the window's
// per-frame UI revision: resolving a picture only has work to do when a
// load, eviction or file recheck changed the cache.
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

// assistantImages draws the pictures a reply names below its Markdown,
// reading them from the machine the reply ran on. A path that does not
// resolve leaves nothing behind; a row whose workspace is unknown keeps a
// glyph instead of guessing a machine.
func (a *App) assistantImages(item ChatItem, origin chatFileOrigin, radius float32) {
	dests := a.partsForItem(item).imageDests()
	if len(dests) == 0 {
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

// toolImage draws the picture a tool row names, below the row. It is
// silent when the path does not exist or does not decode.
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
}
