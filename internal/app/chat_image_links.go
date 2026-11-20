package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// chatMarkdown preserves Markdown's default links while routing file images
// to the app. Options live with this message so heading anchors still scroll.
func (a *App) chatMarkdown(c *ui.Context, text string) {
	a.chatMarkdownFor(c, text, a.chatFileOriginFor(a.active()))
}

func (a *App) chatMarkdownFor(c *ui.Context, text string, origin chatFileOrigin) {
	a.chatMarkdownForItem(c, text, origin, "")
}

// chatMarkdownForItem renders one message's Markdown. itemID names the row in
// the diagram cache, so the same block keeps its page across frames; the
// older entry point leaves it empty for callers without a row identity.
func (a *App) chatMarkdownForItem(c *ui.Context, text string, origin chatFileOrigin, itemID string) {
	box := ui.Column(c).FillWidth()
	o := ui.Local(box, "image links", func() markdown.Options {
		return markdown.Options{Theme: &markdown.Theme{
			FontSize: textSize(textBody, 0),
			CodeFont: "monospace",
			CodeSize: markdownCodeSize(textSize(textBody, 0)),
		}}
	})
	o.Theme.Font = a.fontFamily(fontBody)
	o.Code = map[string]func(*ui.Context, *markdown.CodeBlockView){
		"mermaid": func(c *ui.Context, b *markdown.CodeBlockView) {
			a.chatDiagram(c, b, origin, itemID)
		},
	}
	o.LinkMenu = func(m *ui.Menu, dest string) {
		if a.chatPreviewMenu(m, dest, origin.chatID) {
			a.openRemotePreview(origin.chatID, dest)
			return
		}
		if m.Item("复制链接").Chosen() {
			c.WriteClipboard(dest)
		}
	}
	o.OnLink = func(dest string) {
		if path, ok := imageLinkPath(dest); ok {
			a.openChatImageLinkFrom(path, origin)
		} else if ref, ok := chatFileDestination(dest); ok {
			if _, image := imageMime(ref.path); image {
				a.openChatImageLinkFrom(ref.path, origin)
			} else {
				a.openChatFile(origin, ref, nil)
			}
		} else if strings.HasPrefix(dest, "#") {
			o.Anchor = dest
			o.AnchorVersion++
		} else if ui.SafeToOpen(dest) {
			c.OpenURL(dest)
		}
	}
	box.Children(func() { markdown.View(c, text, o) })
}

// The Markdown parser already removed angle brackets and an optional title.
// Do not split its destination at spaces: they may be part of the filename.
func imageLinkPath(dest string) (string, bool) {
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = dest[1 : len(dest)-1]
	}
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") || strings.ContainsRune(dest, 0) {
		return "", false
	}
	parsed, err := url.Parse(dest)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "", false
	}
	path := parsed.Path
	_, ok := imageMime(path)
	return path, ok
}

// imageLinkTarget captures the chat's origin before any I/O. An unresolved
// project must never silently become a local project with the same path.
func (a *App) imageLinkTarget() (dirs []string, on string, err error) {
	if c := a.active(); c != nil && c.meta.ProjectID != "" {
		if _, ok := a.projectByID(c.meta.ProjectID); !ok {
			return nil, "", errors.New("会话项目尚未加载，无法确定图片所在机器")
		}
	}
	if p, ok := a.chatProject(); ok && strings.TrimSpace(p.Machine) != "" {
		return []string{p.Path}, p.Machine, nil
	}
	// A chat without a project can still own a remote run. Never interpret
	// that run's absolute paths on this machine.
	if _, ok := a.chatProject(); !ok {
		chatID := a.activeChatID
		for _, r := range a.runs {
			if r.ChatID == chatID && r.Host != "" {
				return []string{r.Cwd}, r.Host, nil
			}
		}
	}
	dirs, _ = a.chatImageDirs()
	return dirs, "", nil
}

func imageLinkCandidates(dest string, dirs []string) []string {
	if filepath.IsAbs(dest) {
		return []string{filepath.Clean(dest)}
	}
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if filepath.IsAbs(dir) {
			paths = append(paths, filepath.Join(dir, filepath.FromSlash(dest)))
		}
	}
	return paths
}

func imageLinkCacheKey(on, path string) string {
	if on == "" {
		return path
	}
	return "remote:" + on + "\x00" + path
}

// openChatImageLink opens a loading overlay immediately, then resolves, stats,
// reads and decodes in the existing bounded decode pool. No UI objects cross
// goroutines. Closing, another picture, or a chat/project switch drops replies.
func (a *App) openChatImageLink(dest string) {
	a.openChatImageLinkFrom(dest, a.chatFileOriginFor(a.active()))
}

func (a *App) openChatImageLinkFrom(dest string, origin chatFileOrigin) {
	if origin.chatID != a.activeChatID {
		return
	}
	if origin.err != "" {
		a.notify(strings.ReplaceAll(origin.err, "文件", "图片"), true)
		return
	}
	dirs, on := []string{origin.target.root}, origin.target.on
	client := a.filesClient()
	if on != "" && client == nil {
		a.notify(on+"：尚未连接，无法读取远程图片", true)
		return
	}
	paths := imageLinkCandidates(dest, dirs)
	if len(paths) == 0 {
		a.notify(dest+"：无法确定图片所在目录", true)
		return
	}
	request := a.imagePreview.request + 1
	a.imagePreview = imagePreviewState{open: true, loading: true, label: "image preview " + dest, request: request, zoom: 1}
	chatID, epoch := a.activeChatID, a.chatFileEpoch
	project, _ := a.chatProject()
	cached := make(map[string]chatImageEntry, len(paths))
	for _, path := range paths {
		key := imageLinkCacheKey(on, path)
		if e, ok := a.chatImageCache[key]; ok {
			cached[key] = e
		}
	}
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	go func() {
		sem <- struct{}{}
		var entry chatImageEntry
		var path string
		for _, candidate := range paths {
			path = candidate
			key := imageLinkCacheKey(on, path)
			previous := cached[key]
			if on == "" {
				info, statErr := os.Stat(path)
				if statErr != nil {
					entry.err = statErr
					continue
				}
				if info.IsDir() {
					entry.err = errors.New("图片路径是目录")
					continue
				}
				if info.Size() > maxImageBytes {
					entry.err = errImageLarge
					break
				}
				if previous.src != nil && previous.size == info.Size() && previous.modTime.Equal(info.ModTime()) {
					entry = previous
				} else {
					entry = decodeChatImage(path, info.Size(), info.ModTime())
				}
			} else if previous.src != nil && time.Since(previous.at) < imageRetryDelay {
				entry = previous
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				data, failure := readRemoteImage(ctx, client, on, path)
				cancel()
				entry = chatImageEntry{at: time.Now()}
				if failure != "" {
					entry.err = errors.New(failure)
				} else {
					entry.src, entry.err = decodePicture(data)
					entry.bytes = chatImageEntryBytes(data, entry.src)
				}
			}
			break
		}
		<-sem
		a.submit(func() {
			current, _ := a.chatProject()
			p := &a.imagePreview
			if !p.open || p.request != request || a.activeChatID != chatID || a.chatFileEpoch != epoch || !sameProjectFields(current, project) {
				if p.request == request {
					p.open = false
				}
				return
			}
			if entry.err != nil {
				p.open = false
				reason := "无法解码图片"
				switch {
				case errors.Is(entry.err, os.ErrNotExist):
					reason = "图片不存在"
				case errors.Is(entry.err, os.ErrPermission):
					reason = "没有读取图片的权限"
				case on != "", errors.Is(entry.err, errImageLarge), errors.Is(entry.err, errImagePixels):
					reason = entry.err.Error()
				}
				a.notify(fmt.Sprintf("%s：%s", dest, reason), true)
				return
			}
			a.putChatImageCache(imageLinkCacheKey(on, path), entry)
			p.src, p.loading, p.label = entry.src, false, "image preview "+path
		})
	}()
}
