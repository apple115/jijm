package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const botToolMaxImages = 8

func botToolNeedsImages(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case BotOpChatNew, BotOpChatSend:
		return true
	}
	return false
}

func botToolImagePaths(op string, raw json.RawMessage) ([]string, error) {
	if !botToolNeedsImages(op) {
		return nil, nil
	}
	var args struct {
		Images []string `json:"images"`
	}
	if err := decodeBotToolArgs(raw, &args); err != nil {
		return nil, err
	}
	return normalizeBotImagePaths(args.Images)
}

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
	if len(out) > botToolMaxImages {
		return nil, fmt.Errorf("%w: images accepts at most %d paths, got %d",
			ErrBotToolPolicy, botToolMaxImages, len(out))
	}
	return out, nil
}

func preloadBotToolImages(op string, raw json.RawMessage) ([]ChatImage, error) {
	paths, err := botToolImagePaths(op, raw)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	return readBotToolImages(paths)
}

func readBotToolImages(paths []string) ([]ChatImage, error) {
	images := make([]ChatImage, 0, len(paths))
	total := 0
	for i, path := range paths {
		img, reason := botImageFile(path)
		if reason != "" {
			return nil, fmt.Errorf("%w: images[%d] %q %s",
				ErrBotToolPolicy, i, path, reason)
		}
		if total+len(img.Data) > maxImagesBytes {
			return nil, fmt.Errorf("%w: images total %d bytes, over the %d MB limit",
				ErrBotToolPolicy, total+len(img.Data), maxImagesBytes>>20)
		}
		total += len(img.Data)
		images = append(images, img)
	}
	return images, nil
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
		return ChatImage{}, botToolImageReason(load.err)
	}
	return ChatImage{
		Name:      load.name,
		MediaType: load.mime,
		Data:      load.data,
		Source:    load.src,
	}, ""
}

func botToolImageReason(err error) string {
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
