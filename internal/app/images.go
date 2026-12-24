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
	maxImageBytes  = core.MaxImageBytes
	maxImagesBytes = 10 << 20

	maxImagePixels = core.MaxImagePixels

	messageImageMaxW = 240
	messageImageMaxH = 180

	imageChipPixels = 40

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

func draftImagesFull(limit int) error {
	if limit >= 1<<20 && limit%(1<<20) == 0 {
		return fmt.Errorf("图片合计不能超过 %d MB，请移除部分后再添加", limit>>20)
	}
	return fmt.Errorf("图片合计不能超过 %d KB，请移除部分后再添加", limit>>10)
}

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

func claudeImage(img ChatImage) claude.Image {
	return claude.Image{MediaType: img.MediaType, Data: img.Data}
}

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
