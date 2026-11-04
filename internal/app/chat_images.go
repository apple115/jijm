package app

import (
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
)

// markdownImageRE matches ![alt](destination). The destination is parsed
// separately so <path with spaces> and an optional title still work.
var markdownImageRE = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

// absoluteImagePathRE finds the first absolute path with an image
// extension in tool text.
var absoluteImagePathRE = regexp.MustCompile(`(?i)/[^\s"'<>|;:,()\[\]{}]+\.(?:png|jpe?g|gif|webp)`)

// chatImageEntry is one decoded picture cached on the UI thread. size and
// modTime detect a rewritten file without decoding it again.
type chatImageEntry struct {
	src     ui.ImageSource
	size    int64
	modTime time.Time
	failed  bool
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
// against, and whether the chat belongs to a remote project. The selected
// run's cwd comes first because that is where its worker writes; the
// project and the shell cwd follow. A remote project never loads: its
// files are not on this machine.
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
	if p, ok := a.chatProject(); ok && strings.TrimSpace(p.Machine) != "" {
		return nil, true
	}
	if r, ok := a.selected(); ok && strings.TrimSpace(r.Host) == "" {
		add(r.Cwd)
	}
	if p, ok := a.chatProject(); ok {
		add(p.Path)
	}
	if len(dirs) == 0 {
		add(a.cwd)
	}
	return dirs, false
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

// loadChatImage decodes a file for display, or returns nil when it is not
// a picture, too large or unreadable. A decoded picture is cached until
// the file changes; a failed decode is retried after imageRetryDelay.
func (a *App) loadChatImage(path string) ui.ImageSource {
	if _, ok := imageMime(path); !ok {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > maxImageBytes {
		return nil
	}
	if a.chatImageCache == nil {
		a.chatImageCache = make(map[string]chatImageEntry)
	}
	if e, ok := a.chatImageCache[path]; ok {
		if e.size == info.Size() && e.modTime.Equal(info.ModTime()) {
			if !e.failed || time.Since(e.at) < imageRetryDelay {
				return e.src
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > maxImageBytes {
		a.chatImageCache[path] = chatImageEntry{
			size: info.Size(), modTime: info.ModTime(), failed: true, at: time.Now(),
		}
		return nil
	}
	src, err := ui.DecodeImage(data)
	if err != nil {
		a.chatImageCache[path] = chatImageEntry{
			size: info.Size(), modTime: info.ModTime(), failed: true, at: time.Now(),
		}
		return nil
	}
	a.chatImageCache[path] = chatImageEntry{
		src: src, size: info.Size(), modTime: info.ModTime(),
	}
	return src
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
		ui.Image(c, src).Width(w).Height(h).Fit(ui.Contain).Radius(6).
			Label("image " + path).Tooltip(path)
	}
}

// toolImage draws the picture a tool row names, below the row. It is
// silent when the path does not exist or does not decode.
func (a *App) toolImage(c *ui.Context, item ChatItem) {
	path := firstToolImagePath(item)
	if path == "" {
		return
	}
	src := a.loadChatImage(path)
	if src == nil {
		return
	}
	w, h := fitChatImage(src, toolImageMaxW, toolImageMaxH)
	ui.Image(c, src).Width(w).Height(h).Fit(ui.Contain).Radius(4).
		Label("tool image " + path).Tooltip(path)
}
