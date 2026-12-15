package app

import (
	"errors"
	"fmt"
	"os"

	"jijm/internal/blobstore"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/remote"
)

const (
	// maxImageBytes bounds the original file read from disk or the clipboard;
	// the composer then compresses the attachment into its host upload budget.
	// maxImagesBytes bounds a blob-capable composer and the local image files a
	// bot reply may attach.
	maxImageBytes  = core.MaxImageBytes
	maxImagesBytes = 10 << 20
	// maxImagePixels bounds the decoded size of one picture. A 20000×20000
	// PNG compresses to about 100 KB but decodes to roughly 1.6 GB, so the
	// byte limit alone cannot protect the process.
	maxImagePixels = core.MaxImagePixels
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
	chatBlobImageCacheMaxBytes   = 32 << 20
)

var (
	errImageType   = errors.New("只支持 PNG、JPEG、GIF 和 WebP")
	errImageLarge  = errors.New("单张图片不能超过 5 MB")
	errImagePixels = errors.New("图片尺寸过大")
	errImagesFull  = errors.New("图片压缩后仍超过大小限制，请移除部分后再添加")
	errImageCount  = errors.New("一次最多添加 4 张图片")
)

// draftImagesFull is the person-facing refusal for one composer's byte limit.
func draftImagesFull(limit int) error {
	if limit >= 1<<20 && limit%(1<<20) == 0 {
		return fmt.Errorf("图片合计不能超过 %d MB，请移除部分后再添加", limit>>20)
	}
	return fmt.Errorf("图片合计不能超过 %d KB，请移除部分后再添加", limit>>10)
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
	case errors.Is(err, errImagesFull):
		return errImagesFull.Error()
	}
	return "无法读取图片"
}

// claudeImage is the wire form the sidecar turns into a Messages API block.
func claudeImage(img ChatImage) claude.Image {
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
		out = append(out, claudeImage(img))
	}
	return out
}

func totalImageBytes(images []ChatImage) int {
	total := 0
	for _, img := range images {
		total += len(img.Data)
	}
	return total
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

func readImageFileBytes(path string) (data []byte, mime string, err error) {
	mime, ok := imageMime(path)
	if !ok {
		return nil, "", errImageType
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return nil, mime, errors.New("无法读取图片")
	}
	if info.Size() > maxImageBytes {
		return nil, mime, errImageLarge
	}
	data, err = os.ReadFile(path)
	if err != nil {
		return nil, mime, errors.New("无法读取图片")
	}
	if len(data) > maxImageBytes {
		return nil, mime, errImageLarge
	}
	return data, mime, nil
}

func readChatBlobBytes(svc localDocsAPI, blobID string) (data []byte, missing bool, err error) {
	data, _, eof, err := svc.BlobRange(blobID, 0, remote.MaxBlobBytes)
	switch {
	case errors.Is(err, blobstore.ErrNotFound):
		return nil, true, nil
	case err != nil:
		return nil, true, nil
	case !eof:
		return nil, false, errImageLarge
	}
	return data, false, nil
}

func maxDraftChatImages() int { return remote.MaxChatImages }

func legacyChatUploadBytes() int { return remote.MaxChatUploadBytes }
