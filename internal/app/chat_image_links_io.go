package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// The Markdown parser already removed angle brackets and an optional title.
// Do not split its destination at spaces: they may be part of the filename.
func imageLinkPath(dest string) (string, bool) {
	if strings.HasPrefix(dest, "<") && strings.HasSuffix(dest, ">") {
		dest = dest[1 : len(dest)-1]
	}
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") || strings.ContainsRune(dest, 0) {
		return "", false
	}
	if len(dest) >= len("file://") && strings.EqualFold(dest[:len("file://")], "file://") {
		path, _, ok := parseFileURL(dest)
		if !ok {
			return "", false
		}
		_, isImg := imageMime(path)
		return path, isImg
	}
	parsed, err := url.Parse(dest)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return "", false
	}
	path := parsed.Path
	if strings.HasPrefix(path, "~") && !strings.HasPrefix(path, "~/") {
		return "", false
	}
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
	if origin.ChatID != a.activeChatID {
		return
	}
	if origin.Err != "" {
		a.notify(strings.ReplaceAll(origin.Err, "文件", "图片"), true)
		return
	}
	if isRemoteFilesTarget(origin.Target) {
		a.openPairedRemoteChatImageLink(dest, origin)
		return
	}
	if len(dest) >= len("file://") && strings.EqualFold(dest[:len("file://")], "file://") {
		p, _, ok := parseFileURL(dest)
		if !ok {
			a.notify(dest+"：无效的文件链接", true)
			return
		}
		dest = p
	}
	if strings.HasPrefix(dest, "~/") {
		if origin.Target.On != "" {
			a.notify("无法在远程机器解析 ~ 路径", true)
			return
		}
		expanded, ok := a.expandLocalHome(dest)
		if !ok {
			a.notify("无法解析用户主目录", true)
			return
		}
		dest = expanded
	}
	dirs, on := []string{origin.Target.Root}, origin.Target.On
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
	a.bindBool(&a.imagePreview.open).Set(true)
	a.publishUI()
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
				size, mod, statErr := chatImageStatInfo(path)
				if statErr != nil {
					entry.err = statErr
					if errors.Is(statErr, errImageLarge) {
						break
					}
					continue
				}
				if previous.src != nil && previous.size == size && previous.modTime.Equal(mod) {
					entry = previous
				} else {
					entry = decodeChatImage(path, size, mod)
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
					a.bindBool(&p.open).Set(false)
					a.publishUI()
				}
				return
			}
			if entry.err != nil {
				p.open = false
				a.bindBool(&p.open).Set(false)
				a.notify(fmt.Sprintf("%s：%s", dest, chatImageErrReason(entry.err, on != "")), true)
				a.publishUI()
				return
			}
			a.putChatImageCache(imageLinkCacheKey(on, path), entry)
			p.src, p.loading, p.label = entry.src, false, "image preview "+path
			a.publishUI()
		})
	}()
}

func (a *App) openPairedRemoteChatImageLink(dest string, origin chatFileOrigin) {
	panelTarget, ok := a.remoteFilesPanelTarget()
	if !ok || panelTarget.link == nil || panelTarget.link.State() != remoteChatOnline ||
		remoteFilesTarget(panelTarget) != origin.Target {
		// The preview overlay has no place for a reason: without a picture
		// it renders nothing. Refuse in the Files panel's error state,
		// like a file link, instead of a global notice.
		a.showRemoteChatLinkHostOffline(origin.Target)
		return
	}
	project, hasProject := a.projectByID(origin.ProjectID)
	filesDomain := a.remoteHost(panelTarget).Files()
	ref := host.ProjectRef{ProjectID: panelTarget.projectID, Machine: panelTarget.host}
	link := panelTarget.link

	request := a.imagePreview.request + 1
	a.imagePreview = imagePreviewState{open: true, loading: true, label: "image preview " + dest, request: request, zoom: 1}
	a.bindBool(&a.imagePreview.open).Set(true)
	a.publishUI()
	chatID, epoch := a.activeChatID, a.chatFileEpoch
	chatProject, _ := a.chatProject()
	cacheKey := imageLinkCacheKey(origin.Target.Key, dest)
	previous, hasCached := a.chatImageCache[cacheKey]
	if a.chatImageSem == nil {
		a.chatImageSem = make(chan struct{}, chatImageDecodeWorkers)
	}
	sem := a.chatImageSem
	go func() {
		sem <- struct{}{}
		var entry chatImageEntry
		displayPath := dest
		if hasCached && previous.src != nil && time.Since(previous.at) < imageRetryDelay {
			entry = previous
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			var res remote.ChatFileResult
			err := link.Call(ctx, "chat.file", map[string]any{"chat_id": origin.ChatID, "path": dest}, &res)
			entry = chatImageEntry{at: time.Now()}
			if err == nil {
				if len(res.ImageData) > 0 {
					if res.Path != "" {
						displayPath = res.Path
					}
					entry.src, entry.err = decodePicture(res.ImageData)
					entry.bytes = chatImageEntryBytes(res.ImageData, entry.src)
				} else if res.Size > core.MaxImageBytes {
					entry.err = errImageLarge
				} else {
					entry.err = errors.New("无法预览此图片")
				}
			} else {
				var protoErr *remote.ProtocolError
				if errors.As(err, &protoErr) && protoErr.Code == "unsupported" {
					if !hasProject {
						entry.err = errors.New("无法预览此图片")
					} else if rel, relOK := remoteChatFileRel(project.Path, dest); !relOK {
						entry.err = errors.New("图片在项目外，无法在 host 上打开")
					} else {
						readRes, readErr := filesDomain.Read(ctx, ref, rel)
						if readErr != nil {
							entry.err = readErr
						} else if len(readRes.Data) > 0 {
							if readRes.Path != "" {
								displayPath = readRes.Path
							}
							entry.src, entry.err = decodePicture(readRes.Data)
							entry.bytes = chatImageEntryBytes(readRes.Data, entry.src)
						} else {
							entry.err = errors.New("无法预览此图片")
						}
					}
				} else {
					entry.err = err
				}
			}
			cancel()
		}
		<-sem
		a.submit(func() {
			current, _ := a.chatProject()
			p := &a.imagePreview
			if !p.open || p.request != request || a.activeChatID != chatID || a.chatFileEpoch != epoch || !sameProjectFields(current, chatProject) {
				if p.request == request {
					p.open = false
				}
				return
			}
			if entry.err != nil {
				p.open = false
				a.notify(fmt.Sprintf("%s：%s", dest, chatImageErrReason(entry.err, true)), true)
				return
			}
			a.putChatImageCache(cacheKey, entry)
			p.src, p.loading, p.label = entry.src, false, "image preview "+displayPath
		})
	}()
}
