package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"jijm/internal/core/bottools"
)

const botMaxImagePaths = bottools.MaxImages

func normalizeBotImagePaths(raw []string) ([]string, error) {
	return bottools.NormalizeImagePaths(raw)
}

func botImageFile(path string) (ChatImage, string) {
	if !filepath.IsAbs(path) {
		return ChatImage{}, "must be an absolute path"
	}
	info, err := os.Stat(path)
	if err != nil {
		reason := err.Error()
		if pathErr, ok := err.(*os.PathError); ok && pathErr.Err != nil {
			reason = pathErr.Err.Error()
		}
		return ChatImage{}, "cannot be read: " + reason
	}
	if info.IsDir() {
		return ChatImage{}, "is a directory, not a file"
	}
	load := readImagePath(path)
	if load.err != nil {
		return ChatImage{}, botImageRejectReason(load.err)
	}
	return ChatImage{
		Name:      load.name,
		MediaType: load.mime,
		Data:      load.data,
		Source:    load.src,
	}, ""
}

func botImageRejectReason(err error) string {
	switch {
	case errors.Is(err, errImageType):
		return "not a supported image; use PNG, JPEG, GIF or WebP"
	case errors.Is(err, errImageLarge):
		return fmt.Sprintf("larger than %d MB", maxImageBytes>>20)
	case errors.Is(err, errImagePixels):
		return "image dimensions are too large"
	}
	return "could not be decoded as an image: " + err.Error()
}
