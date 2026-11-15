package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	// A message picture fits this box; a smaller one keeps its size so a
	// thumbnail never takes over the conversation.
	assistantImageMaxW = 320
	assistantImageMaxH = 240
	// A tool row shows a smaller proof that the file it touched exists.
	toolImageMaxW = 160
	toolImageMaxH = 120

	// maxMessageImages bounds one reply. A message may mention many files;
	// decoding all of them on the UI thread is not worth it.
	maxMessageImages = 8
	// toolImageScanBytes limits the tool text searched for a path. Tool
	// summaries can hold whole files; a path at the top is the one meant.
	toolImageScanBytes = 8 << 10
	// imageRetryDelay is how long a failed decode is remembered. A worker
	// writes the file before it mentions it, but a streaming reply can
	// name a picture mid-write; the next frames retry once it settles.
	imageRetryDelay = time.Second

	// chatImageCacheMaxEntries and chatImageCacheMaxBytes bound the
	// decoded pictures kept for chat views. A long conversation can name
	// many files; without eviction the cache only ever grows. The byte
	// budget counts decoded pixels too, not only the files.
	chatImageCacheMaxEntries = 64
	chatImageCacheMaxBytes   = 64 << 20

	// chatImageDecodeWorkers bounds decodes that run at once. Scrolling a
	// conversation can name dozens of pictures in one frame; decoding all
	// of them together would spike both CPU and memory.
	chatImageDecodeWorkers = 3
)

// markdownImageRE matches ![alt](destination). The destination is parsed
// separately so <path with spaces> and an optional title still work.
var markdownImageRE = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

// absoluteImagePathRE finds the first absolute path with an image
// extension in tool text.
var absoluteImagePathRE = regexp.MustCompile(`(?i)/[^\s"'<>|;:,()\[\]{}]+\.(?:png|jpe?g|gif|webp)`)

// chatImageEntry is one decoded picture cached on the UI thread. size and
// modTime detect a rewritten file without decoding it again. bytes is what
// the entry costs in the LRU budget; a failed entry holds no picture.
type chatImageEntry struct {
	src     ui.ImageSource
	size    int64
	modTime time.Time
	err     error
	bytes   int
	at      time.Time
}

// markdownImageDest returns the local-image destinations a message names,
// in order, skipping web and data addresses.
func markdownImageDest(text string) []string {
	out := make([]string, 0, 2)
	for _, m := range markdownImageRE.FindAllStringSubmatch(text, -1) {
		dest := parseMarkdownDest(m[1])
		if !imageDest(dest) {
			continue
		}
		out = append(out, dest)
		if len(out) >= maxMessageImages {
			break
		}
	}
	return out
}

// parseMarkdownDest takes the address out of a Markdown image's
// parenthesized part: "<a b.png>" or "a.png \"title\"".
func parseMarkdownDest(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "<") {
		if end := strings.IndexByte(raw, '>'); end > 0 {
			return strings.TrimSpace(raw[1:end])
		}
	}
	if i := strings.IndexAny(raw, " \t"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

// imageDest reports whether dest is a local file address with an image
// extension. Addresses with a scheme are never read from this machine.
func imageDest(dest string) bool {
	if dest == "" || strings.HasPrefix(dest, "#") {
		return false
	}
	low := strings.ToLower(dest)
	if strings.Contains(low, "://") || strings.HasPrefix(low, "data:") {
		return false
	}
	_, ok := imageMime(dest)
	return ok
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

// resolveChatImagePath resolves a Markdown destination against dirs and
// returns the first existing file. An absolute path is used as written.
func resolveChatImagePath(dest string, dirs []string) (string, bool) {
	var candidates []string
	if filepath.IsAbs(dest) {
		candidates = []string{filepath.Clean(dest)}
	} else {
		for _, dir := range dirs {
			if dir != "" {
				candidates = append(candidates, filepath.Join(dir, filepath.FromSlash(dest)))
			}
		}
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return path, true
		}
	}
	return "", false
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
func (a *App) loadChatImage(path string) ui.ImageSource {
	if _, ok := imageMime(path); !ok {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxImageBytes {
		return nil
	}
	if e, ok := a.chatImageCache[path]; ok {
		if e.size == info.Size() && e.modTime.Equal(info.ModTime()) {
			switch {
			case e.err == nil:
				a.touchChatImageCache(path)
				return e.src
			case errors.Is(e.err, errImagePixels):
				return nil
			case time.Since(e.at) < imageRetryDelay:
				return nil
			}
		}
	}
	a.startChatImageLoad(path, info.Size(), info.ModTime())
	return nil
}

// startChatImageLoad reads and decodes one file off the UI thread. One
// load per path is enough while it is in flight; the cache write happens
// on the UI thread, where ChatImage.Source may be handed to the view.
// The path stays in chatImageLoading while it waits for a decode slot, so
// a frame that draws the same picture again does not queue it twice.
func (a *App) startChatImageLoad(path string, size int64, mod time.Time) {
	if a.chatImageLoading[path] {
		return
	}
	if a.chatImageLoading == nil {
		a.chatImageLoading = make(map[string]bool)
	}
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	a.chatImageLoading[path] = true
	gen := a.chatImageGen
	go func() {
		sem <- struct{}{}
		entry := decodeChatImage(path, size, mod)
		<-sem
		a.submit(func() { a.installChatImageLoad(path, gen, entry) })
	}()
}

// installChatImageLoad lands one background decode on the UI thread. A
// release that happened while the decode ran (a chat switch) invalidates it:
// the result is dropped and the new chat's frames ask for their own paths.
func (a *App) installChatImageLoad(path string, gen uint64, entry chatImageEntry) {
	if gen != a.chatImageGen {
		return
	}
	delete(a.chatImageLoading, path)
	a.putChatImageCache(path, entry)
	if errors.Is(entry.err, errImagePixels) {
		a.notify(filepath.Base(path)+"："+errImagePixels.Error(), true)
	}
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
}

// decodeChatImage reads and decodes one file. It runs off the UI thread.
func decodeChatImage(path string, size int64, mod time.Time) chatImageEntry {
	entry := chatImageEntry{size: size, modTime: mod, at: time.Now()}
	file, err := os.Open(path)
	if err != nil {
		entry.err = err
		return entry
	}
	defer file.Close()
	// The file may grow after stat; cap the read itself before decoding.
	data, err := io.ReadAll(io.LimitReader(file, maxImageBytes+1))
	if err != nil {
		entry.err = err
		return entry
	}
	if len(data) > maxImageBytes {
		entry.err = errImageLarge
		return entry
	}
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

// assistantImages draws the pictures a reply names below its Markdown. A
// path that does not resolve leaves nothing behind. A remote project shows
// only a glyph and the path, since the file is not on this machine.
func (a *App) assistantImages(c *ui.Context, text string, dirs []string, remote bool) {
	t := c.Theme()
	for _, dest := range markdownImageDest(text) {
		if remote {
			ui.Icon(c, iconImage).FontSize(20).TextColor(t.TextMuted).
				Label("image " + dest).Tooltip(dest)
			continue
		}
		path, ok := resolveChatImagePath(dest, dirs)
		if !ok {
			continue
		}
		src := a.loadChatImage(path)
		if src == nil {
			continue
		}
		w, h := fitChatImage(src, assistantImageMaxW, assistantImageMaxH)
		a.previewableImage(c, src, "image preview "+path, func() {
			ui.Image(c, src).Width(w).Height(h).Fit(ui.Contain).Radius(6).
				Label("image " + path).Tooltip(path)
		})
	}
}

// toolImage draws the picture a tool row names, below the row. It is
// silent when the path does not exist or does not decode.
func (a *App) toolImage(c *ui.Context, item ChatItem) {
	origin := a.messageFileOrigin(item)
	a.chatFileRows(c, origin, completedChatFiles(item))
	if origin.err != "" || origin.target.on != "" {
		return
	}
	path := firstToolImagePath(item)
	if path == "" {
		return
	}
	src := a.loadChatImage(path)
	if src == nil {
		return
	}
	w, h := fitChatImage(src, toolImageMaxW, toolImageMaxH)
	a.previewableImage(c, src, "image preview "+path, func() {
		ui.Image(c, src).Width(w).Height(h).Fit(ui.Contain).Radius(4).
			Label("tool image " + path).Tooltip(path)
	})
}
