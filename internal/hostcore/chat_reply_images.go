package hostcore

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
	"jijm/internal/remote"
)

// normalizeAssistantImages is the chat encapsulation boundary for pictures:
// an engine reply becomes a chat item here, so whatever form the engine
// referred to a local picture in — Markdown, a bare path, a link, or a
// loopback page it assembled — the stored text carries the picture inline
// and every client renders the same message. The engine is never told.
func (r *ChatRuntime) normalizeAssistantImages(c *runtimeSession, text string) string {
	if c == nil {
		return r.expandLoopbackPageImages(text)
	}
	roots := r.assistantImageRoots(c.meta)
	resolve := func(dest string) (string, bool) {
		path, ok := fileutil.ResolveImagePath(dest, roots)
		if !ok {
			return "", false
		}
		if _, ok := core.ImageMIME(path); !ok {
			return "", false
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || info.Size() > core.MaxImageBytes {
			return "", false
		}
		return path, true
	}
	out := core.NormalizeAssistantImageRefs(text, resolve)
	if len(core.MarkdownImageDestinations(out)) == 0 {
		out = r.expandLoopbackPageImages(out)
	}
	return out
}

func (r *ChatRuntime) assistantImageRoots(meta core.Chat) []string {
	origin := r.fileOrigin(meta)
	var roots []string
	if origin.Err == "" && strings.TrimSpace(origin.Target.Root) != "" {
		roots = append(roots, origin.Target.Root)
	}
	if cwd := strings.TrimSpace(r.cfg.Cwd); cwd != "" {
		roots = append(roots, cwd)
	}
	return roots
}

var (
	loopbackURLRE = regexp.MustCompile(`https?://(?:127\.0\.0\.1|localhost)(?::\d+)?[^\s()<>\[\]"']*`)
	imgTagRE      = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	imgSrcRE      = regexp.MustCompile(`(?i)\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	imgAltRE      = regexp.MustCompile(`(?i)\balt\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
)

const (
	loopbackPageLimit = 1 << 20
	loopbackFetchWait = 2 * time.Second
)

// expandLoopbackPageImages replaces a loopback page link in a reply with the
// pictures the page shows, downloaded into the chat image cache. It only
// ever talks to this machine's own loopback HTTP, with tight bounds, and
// leaves the text untouched whenever anything does not check out.
func (r *ChatRuntime) expandLoopbackPageImages(text string) string {
	matches := loopbackURLRE.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	dir := r.chatImageCacheDir()
	if dir == "" {
		return text
	}
	client := &http.Client{Timeout: loopbackFetchWait}
	var out strings.Builder
	pos, embedded := 0, 0
	for _, m := range matches {
		if embedded >= core.MaxMessageImages {
			break
		}
		rawURL := trimURLTail(text[m[0]:m[1]])
		paras, ok := r.loopbackPagePictures(client, rawURL, dir, core.MaxMessageImages-embedded)
		if !ok || len(paras) == 0 {
			continue
		}
		out.WriteString(text[pos:m[0]])
		out.WriteString(strings.Join(paras, "\n\n"))
		pos = m[0] + len(rawURL)
		embedded += len(paras)
	}
	if embedded == 0 {
		return text
	}
	out.WriteString(text[pos:])
	return out.String()
}

func trimURLTail(raw string) string {
	return strings.TrimRight(raw, ".,;:!?，。；：！？）】")
}

func (r *ChatRuntime) loopbackPagePictures(client *http.Client, rawURL, dir string, budget int) ([]string, bool) {
	page, err := url.Parse(rawURL)
	if err != nil || !isLoopbackHost(page.Hostname()) {
		return nil, false
	}
	body, err := fetchLoopback(client, page.String(), loopbackPageLimit)
	if err != nil {
		return nil, false
	}
	var paras []string
	for _, tag := range imgTagRE.FindAllString(string(body), -1) {
		if len(paras) >= budget {
			break
		}
		src := attrValue(imgSrcRE, tag)
		if src == "" {
			continue
		}
		ref, err := url.Parse(src)
		if err != nil {
			continue
		}
		imgURL := page.ResolveReference(ref)
		if !isLoopbackHost(imgURL.Hostname()) || (imgURL.Scheme != "http" && imgURL.Scheme != "https") {
			continue
		}
		raw, err := fetchLoopback(client, imgURL.String(), core.MaxImageBytes)
		if err != nil || len(raw) > core.MaxImageBytes {
			continue
		}
		mediaType, _, _, data, err := model.NormalizeWireImage(raw, remote.MaxChatImageBytes)
		if err != nil {
			continue
		}
		path, err := saveChatImageCache(dir, data, mediaType)
		if err != nil {
			continue
		}
		alt := attrValue(imgAltRE, tag)
		if strings.TrimSpace(alt) == "" {
			alt = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		paras = append(paras, "!["+sanitizeImageAlt(alt)+"]("+path+")")
	}
	return paras, len(paras) > 0
}

func fetchLoopback(client *http.Client, raw string, limit int64) ([]byte, error) {
	resp, err := client.Get(raw)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errLoopbackStatus
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit+1))
}

var errLoopbackStatus = &loopbackError{"loopback fetch status"}

type loopbackError struct{ msg string }

func (e *loopbackError) Error() string { return e.msg }

func isLoopbackHost(hostname string) bool {
	switch strings.ToLower(strings.TrimSpace(hostname)) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func attrValue(re *regexp.Regexp, tag string) string {
	m := re.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	for _, group := range m[1:] {
		if group != "" {
			return group
		}
	}
	return ""
}

func sanitizeImageAlt(alt string) string {
	alt = strings.NewReplacer("[", "", "]", "", "\n", " ", "\r", " ").Replace(strings.TrimSpace(alt))
	if alt == "" {
		return "image"
	}
	return alt
}

func saveChatImageCache(dir string, data []byte, mediaType string) (string, error) {
	ext := ".png"
	switch mediaType {
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	}
	sum := sha256.Sum256(data)
	path := filepath.Join(dir, hex.EncodeToString(sum[:8])+ext)
	if fileutil.FileExists(path) {
		return path, nil
	}
	if err := fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{DirPerm: 0o700}); err != nil {
		return "", err
	}
	return path, nil
}

func (r *ChatRuntime) chatImageCacheDir() string {
	settings := strings.TrimSpace(r.cfg.Settings)
	if settings == "" {
		settings = core.SettingsPath()
	}
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "chat-images")
}
