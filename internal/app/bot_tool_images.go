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
	seen := make(map[string]bool, len(args.Images))
	out := make([]string, 0, len(args.Images))
	for _, path := range args.Images {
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
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("%w: images[%d] %q must be an absolute path",
				ErrBotToolPolicy, i, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("%w: images[%d] %q cannot be read: %v",
				ErrBotToolPolicy, i, path, err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%w: images[%d] %q is a directory, not a file",
				ErrBotToolPolicy, i, path)
		}
		load := readImagePath(path)
		if load.err != nil {
			return nil, fmt.Errorf("%w: images[%d] %q: %s",
				ErrBotToolPolicy, i, path, botToolImageReason(load.err))
		}
		if total+len(load.data) > maxImagesBytes {
			return nil, fmt.Errorf("%w: images total %d bytes, over the %d MB limit",
				ErrBotToolPolicy, total+len(load.data), maxImagesBytes>>20)
		}
		total += len(load.data)
		images = append(images, ChatImage{
			Name:      load.name,
			MediaType: load.mime,
			Data:      load.data,
			Source:    load.src,
		})
	}
	return images, nil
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
