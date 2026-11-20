package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// botToolMaxImages is the sidecar schema's image bound, enforced again here:
// a model can send more than the schema allows.
const botToolMaxImages = 8

// botToolNeedsImages reports whether op carries the optional images field.
func botToolNeedsImages(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case BotOpChatNew, BotOpChatSend:
		return true
	}
	return false
}

// botToolImagePaths decodes only the optional images list of an image-carrying
// tool. It is cheap (JSON decoding and no file I/O), so a dispatch can call it
// on the UI thread to learn whether the call needs a background read. Blank
// entries are dropped, repeats are removed in the caller's order, and the
// schema's count bound is enforced before any file is touched.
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

// preloadBotToolImages validates and reads every image an image-carrying call
// names. It performs file I/O and picture decoding, so the dispatch runs it off
// the UI thread and only the finished ChatImages reach handleBotToolImages.
func preloadBotToolImages(op string, raw json.RawMessage) ([]ChatImage, error) {
	paths, err := botToolImagePaths(op, raw)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	return readBotToolImages(paths)
}

// readBotToolImages reads one call's pictures in order. Every rejection is a
// whole-call ErrBotToolPolicy with the offending index and path, carrying the
// same per-image and total bounds as the composer.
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

// botToolImageReason turns a readImagePath rejection into a reason the model
// can act on. The composer's person-facing Chinese text stays in the UI.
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
