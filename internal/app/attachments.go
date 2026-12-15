package app

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

var (
	errAttachmentCount = fmt.Errorf("一次最多添加 %d 个文件", remote.MaxChatAttachments)
	errAttachmentLarge = fmt.Errorf("单个文件不能超过 %d MiB", remote.MaxBlobBytes>>20)
	errAttachmentEmpty = errors.New("不能添加空文件")
)

type attachmentLoad struct {
	name      string
	mediaType string
	size      int64
	blobID    string
	data      []byte
	err       error
}

// pickAttachmentPaths is the native file dialog. It accepts every file type
// because Jijm stores the original bytes and leaves reading to the AI.
var pickAttachmentPaths = func(win *mygo.Window) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:   win,
		Title:    "选择文件",
		Multiple: true,
	})
}

func readAttachmentPath(path string) attachmentLoad {
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err != nil {
		return attachmentLoad{name: name, err: err}
	}
	if !info.Mode().IsRegular() {
		return attachmentLoad{name: name, err: errors.New("仅支持普通文件")}
	}
	if info.Size() > remote.MaxBlobBytes {
		return attachmentLoad{name: name, err: errAttachmentLarge}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return attachmentLoad{name: name, err: err}
	}
	if len(data) == 0 {
		return attachmentLoad{name: name, err: errAttachmentEmpty}
	}
	mediaType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if parsed, _, err := mime.ParseMediaType(mediaType); err == nil {
		mediaType = parsed
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return attachmentLoad{
		name:      name,
		mediaType: mediaType,
		size:      int64(len(data)),
		blobID:    blobstore.ID(data),
		data:      data,
	}
}

func prepareAttachmentPaths(paths []string, maxAdd int) []attachmentLoad {
	maxAdd = max(0, maxAdd)
	loads := make([]attachmentLoad, 0, len(paths))
	for i, path := range paths {
		if i >= maxAdd {
			loads = append(loads, attachmentLoad{name: filepath.Base(path), err: errAttachmentCount})
			continue
		}
		loads = append(loads, readAttachmentPath(path))
	}
	return loads
}

func (a *App) pickAttachments() {
	win := a.win
	if win == nil {
		return
	}
	a.pickAttachmentsFor(a.activeChatID, win)
}

func (a *App) pickAttachmentsFor(chatID string, win *mygo.Window) {
	maxAdd := max(0, remote.MaxChatAttachments-len(a.draftAttachments))
	go func() {
		paths, err := pickAttachmentPaths(win)
		if err != nil {
			a.submit(func() { a.notify("选择文件失败："+err.Error(), true) })
			return
		}
		if len(paths) == 0 {
			return
		}
		loads := prepareAttachmentPaths(paths, maxAdd)
		a.submit(func() { a.installPickedAttachments(chatID, loads) })
	}()
}

func (a *App) installPickedAttachments(chatID string, loads []attachmentLoad) {
	if a.activeChatID != chatID {
		a.notify("已切换会话，所选文件未添加", false)
		return
	}
	a.installAttachmentLoads(loads)
}

func (a *App) addAttachmentPaths(paths []string) {
	maxAdd := max(0, remote.MaxChatAttachments-len(a.draftAttachments))
	a.installAttachmentLoads(prepareAttachmentPaths(paths, maxAdd))
}

func (a *App) installAttachmentLoads(loads []attachmentLoad) {
	c := a.active()
	a.syncDraftAttachmentKeys()
	notifiedCount := false
	for _, load := range loads {
		if load.err == errAttachmentCount {
			if !notifiedCount {
				a.notify(errAttachmentCount.Error(), true)
				notifiedCount = true
			}
			continue
		}
		if load.err != nil {
			msg := load.err.Error()
			if load.err == errAttachmentLarge {
				msg = errAttachmentLarge.Error()
			}
			a.notify(load.name+"："+msg, true)
			continue
		}
		if len(a.draftAttachments) >= remote.MaxChatAttachments {
			if !notifiedCount {
				a.notify(errAttachmentCount.Error(), true)
				notifiedCount = true
			}
			continue
		}
		a.draftAttachments = append(a.draftAttachments, ChatAttachment{
			Name:      load.name,
			MediaType: load.mediaType,
			Size:      load.size,
			BlobID:    load.blobID,
			Data:      load.data,
		})
		a.draftAttachmentKeys = append(a.draftAttachmentKeys, a.nextDraftKey())
	}
	if c != nil {
		c.attachments = a.draftAttachments
	}
	a.publishUI()
}

func (a *App) syncDraftAttachmentKeys() {
	n := len(a.draftAttachments)
	if n == 0 {
		a.draftAttachmentKeys = nil
		return
	}
	if len(a.draftAttachmentKeys) > n {
		a.draftAttachmentKeys = a.draftAttachmentKeys[:n]
		return
	}
	for len(a.draftAttachmentKeys) < n {
		a.draftAttachmentKeys = append(a.draftAttachmentKeys, a.nextDraftKey())
	}
}

func (a *App) removeDraftAttachment(i int) {
	if i < 0 || i >= len(a.draftAttachments) {
		return
	}
	a.syncDraftAttachmentKeys()
	a.draftAttachments = append(a.draftAttachments[:i], a.draftAttachments[i+1:]...)
	a.draftAttachmentKeys = append(a.draftAttachmentKeys[:i], a.draftAttachmentKeys[i+1:]...)
	if c := a.active(); c != nil {
		c.attachments = a.draftAttachments
	}
	a.publishUI()
}

func attachmentSizeLabel(size int64) string {
	switch {
	case size >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(size)/(1<<20))
	case size >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(size)/(1<<10))
	default:
		return fmt.Sprintf("%d B", size)
	}
}

func sanitizeDownloadName(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	name := filepath.Base(raw)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, name)
	name = strings.Trim(strings.TrimSpace(name), ".")
	if name == "" {
		return "attachment"
	}
	return name
}

func (a *App) openChatAttachment(item ChatItem, index int) {
	if index < 0 || index >= len(item.Attachments) {
		return
	}
	attachment := item.Attachments[index]
	if !remote.ValidBlobID(attachment.BlobID) {
		a.notify("附件地址无效", true)
		return
	}
	c := a.active()
	var link *remoteChatLink
	if c != nil {
		link = a.remoteChatLinkForHost(a.chatHostID(c))
	}
	go func() {
		var data []byte
		if a.localDocs != nil {
			if local, missing, err := readChatBlobBytes(a.localDocs, attachment.BlobID); !missing && err == nil {
				data = local
			}
		}
		if len(data) == 0 {
			if link == nil {
				a.submit(func() { a.notify("host 未连接，无法打开附件", true) })
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			fetched, err := fetchAttachmentBlob(ctx, link, attachment.BlobID)
			if err != nil {
				a.submit(func() { a.notify("读取附件失败："+err.Error(), true) })
				return
			}
			data = fetched
		}
		dir := filepath.Join(os.TempDir(), "jijm-attachments")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			a.submit(func() { a.notify("打开附件失败："+err.Error(), true) })
			return
		}
		dest := filepath.Join(dir, attachment.BlobID[:12]+"-"+sanitizeDownloadName(attachment.Name))
		if err := os.WriteFile(dest, data, 0o600); err != nil {
			a.submit(func() { a.notify("打开附件失败："+err.Error(), true) })
			return
		}
		if err := openLocalPath(dest); err != nil {
			a.submit(func() { a.notify("打开附件失败："+err.Error(), true) })
		}
	}()
}

func fetchAttachmentBlob(ctx context.Context, link *remoteChatLink, blobID string) ([]byte, error) {
	var out []byte
	var offset int64
	for {
		var page remote.BlobGetResult
		err := link.Call(ctx, "blob.get", map[string]any{
			"id":     blobID,
			"offset": offset,
			"max":    remote.MaxBlobGetBytes,
		}, &page)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if int64(len(out)) > remote.MaxBlobBytes {
			return nil, errors.New("附件超过大小限制")
		}
		if page.EOF {
			return out, nil
		}
		if page.Next <= offset {
			return nil, errors.New("附件分页没有前进")
		}
		offset = page.Next
	}
}
