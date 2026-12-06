package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"jijm/internal/core/bottools"
)

const botMaxImagePaths = 8

func normalizeBotImagePaths(raw []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, path := range raw {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	if len(out) > botMaxImagePaths {
		return nil, fmt.Errorf("%w: images accepts at most %d paths, got %d",
			bottools.ErrPolicy, botMaxImagePaths, len(out))
	}
	return out, nil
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
