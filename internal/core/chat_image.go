package core

import (
	"jijm/internal/model"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	MaxMessageImages = 8
	MaxImageBytes    = 5 << 20
	MaxImagePixels   = model.MaxImagePixels
)

var markdownImageRE = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)

// ParseFileURL unwraps a local file:// URL into its decoded absolute filesystem
// path and optional fragment. Remote hosts (other than localhost), query
// strings, userinfo, control characters, and non-absolute paths are rejected.
func ParseFileURL(raw string) (path, fragment string, ok bool) {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if len(s) < len("file://") || !strings.EqualFold(s[:len("file://")], "file://") {
		return "", "", false
	}
	if strings.ContainsAny(s, "\x00\r\n\t") {
		return "", "", false
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "file") || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery {
		return "", "", false
	}
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		return "", "", false
	}
	if !strings.HasPrefix(u.Path, "/") ||
		strings.ContainsAny(u.Path, "\x00\r\n\t") ||
		strings.ContainsAny(u.Fragment, "\x00\r\n\t") {
		return "", "", false
	}
	return u.Path, u.Fragment, true
}

func MarkdownImageDestinations(text string) []string {
	out := make([]string, 0, 2)
	for _, match := range markdownImageRE.FindAllStringSubmatch(text, -1) {
		dest := parseMarkdownImageDestination(match[1])
		lower := strings.ToLower(dest)
		if strings.HasPrefix(lower, "file://") {
			path, _, ok := ParseFileURL(dest)
			if !ok {
				continue
			}
			dest = path
			lower = strings.ToLower(dest)
		}
		if dest == "" || strings.HasPrefix(dest, "#") || strings.Contains(lower, "://") || strings.HasPrefix(lower, "data:") {
			continue
		}
		if _, ok := ImageMIME(dest); !ok {
			continue
		}
		out = append(out, dest)
		if len(out) >= MaxMessageImages {
			return out
		}
	}

	// Append standalone paths after explicit images: chat.image addresses
	// the latter by index, including on clients that only know Markdown.
	var fence string
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, " \t\r\n")
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimLeft(line, " ")
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			continue
		}
		if !filepath.IsAbs(line) || strings.HasPrefix(line, "//") || strings.ContainsAny(line, "\x00\t\r") {
			continue
		}
		if _, ok := ImageMIME(line); ok && !slices.Contains(out, line) {
			out = append(out, line)
			if len(out) == MaxMessageImages {
				break
			}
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

// ChatAttachment is one non-image file attached to a person's message. The
// original bytes live in the blob store and are materialized to a host file
// so the engine can read them itself; Jijm never parses the contents.
type ChatAttachment struct {
	Name        string
	MediaType   string
	Size        int64
	BlobID      string
	Data        []byte
	Placeholder bool
}
