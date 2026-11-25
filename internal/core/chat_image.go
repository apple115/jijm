package core

import (
	"path/filepath"
	"regexp"
	"strings"
)

const (
	MaxMessageImages = 8
	MaxImageBytes    = 5 << 20
	MaxImagePixels   = 40 << 20
)

var markdownImageRE = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

func MarkdownImageDestinations(text string) []string {
	out := make([]string, 0, 2)
	for _, match := range markdownImageRE.FindAllStringSubmatch(text, -1) {
		dest := parseMarkdownImageDestination(match[1])
		lower := strings.ToLower(dest)
		if dest == "" || strings.HasPrefix(dest, "#") || strings.Contains(lower, "://") || strings.HasPrefix(lower, "data:") {
			continue
		}
		if _, ok := ImageMIME(dest); !ok {
			continue
		}
		out = append(out, dest)
		if len(out) >= MaxMessageImages {
			break
		}
	}
	return out
}

func parseMarkdownImageDestination(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "<") {
		if end := strings.IndexByte(raw, '>'); end > 0 {
			return strings.TrimSpace(raw[1:end])
		}
	}
	if i := strings.IndexAny(raw, " \t"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

func ImageMIME(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	}
	return "", false
}

type ChatImage struct {
	Name        string
	MediaType   string
	Data        []byte
	Source      any
	Placeholder bool
	BlobID      string
}
