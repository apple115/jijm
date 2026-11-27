package mobilehost

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/remote"
)

var chatFileSearchIgnored = map[string]bool{
	".git": true, "node_modules": true, "vendor": true,
	".venv": true, "dist": true, "build": true,
}

// LoadChatFile resolves and reads a file, directory, or image reference from a
// chat message against origin. Only local origins are served directly; remote
// targets return remote.ErrUnsupported.
func LoadChatFile(origin core.ChatFileOrigin, refPath string) (remote.ChatFileResult, error) {
	if origin.Err != "" || strings.TrimSpace(origin.Target.On) != "" {
		return remote.ChatFileResult{}, remote.ErrUnsupported
	}
	raw := strings.TrimSpace(refPath)
	if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, "\x00\r\n\t") {
		return remote.ChatFileResult{}, remote.ErrFileInvalid
	}
	if len(raw) >= len("file://") && strings.EqualFold(raw[:len("file://")], "file://") {
		parsed, _, ok := core.ParseFileURL(raw)
		if !ok {
			return remote.ChatFileResult{}, remote.ErrFileInvalid
		}
		raw = parsed
	}
	if strings.Contains(raw, "://") || strings.HasPrefix(raw, "//") {
		return remote.ChatFileResult{}, remote.ErrFileInvalid
	}

	dirHint := strings.HasSuffix(raw, "/")
	if raw == "~" || (strings.HasPrefix(raw, "~") && !strings.HasPrefix(raw, "~/")) {
		return remote.ChatFileResult{}, remote.ErrFileInvalid
	}
	if strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return remote.ChatFileResult{}, errors.New("无法解析用户主目录")
		}
		raw = filepath.Join(home, filepath.FromSlash(raw[2:]))
	}

	clean := filepath.Clean(filepath.FromSlash(raw))
	if clean == "" || clean == "." || clean == ".." {
		return remote.ChatFileResult{}, remote.ErrFileInvalid
	}

	var rootClean string
	if filepath.IsAbs(origin.Target.Root) {
		rootClean = filepath.Clean(origin.Target.Root)
	}

	isAbs := filepath.IsAbs(clean)
	var abs string
	if isAbs {
		abs = clean
	} else {
		if rootClean == "" {
			return remote.ChatFileResult{}, errors.New("无法确定文件所在目录")
		}
		abs = filepath.Clean(filepath.Join(rootClean, clean))
	}

	info, err := os.Stat(abs)
	var notice string
	if err != nil {
		if os.IsNotExist(err) && !isAbs && !dirHint && rootClean != "" && chatFilePathWithin(rootClean, abs) {
			slashClean := filepath.ToSlash(clean)
			hits := findChatFileSuffix(rootClean, slashClean)
			switch len(hits) {
			case 0:
				return remote.ChatFileResult{}, errors.New("文件不存在")
			case 1:
				abs = filepath.Join(rootClean, filepath.FromSlash(hits[0]))
				notice = "精确路径不存在，已匹配到 " + hits[0]
				info, err = os.Stat(abs)
				if err != nil {
					return remote.ChatFileResult{}, chatFileReadError(err)
				}
			default:
				return remote.ChatFileResult{
					Path:       slashClean,
					Candidates: hits,
					Notice:     fmt.Sprintf("精确路径不存在，找到 %d 个匹配", len(hits)),
				}, nil
			}
		} else {
			return remote.ChatFileResult{}, chatFileReadError(err)
		}
	}

	displayPath := chatFileDisplayPath(abs, rootClean)
	if dirHint && !info.IsDir() {
		return remote.ChatFileResult{}, errors.New("路径不是目录")
	}
	if info.IsDir() {
		return loadChatDir(abs, rootClean, displayPath, notice)
	}
	if !info.Mode().IsRegular() {
		return remote.ChatFileResult{}, errors.New("仅支持普通文件")
	}

	if _, isImg := core.ImageMIME(abs); isImg {
		return loadChatImageFile(abs, displayPath, info.Size(), notice)
	}
	return loadChatTextFile(abs, displayPath, info.Size(), notice)
}

func chatFileReadError(err error) error {
	switch {
	case os.IsNotExist(err):
		return errors.New("文件不存在")
	case os.IsPermission(err):
		return errors.New("没有访问权限")
	default:
		return err
	}
}

func chatFilePathWithin(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func chatFileDisplayPath(abs, root string) string {
	if root != "" && chatFilePathWithin(root, abs) {
		rel, err := filepath.Rel(root, abs)
		if err == nil {
			if rel == "." {
				return ""
			}
			return filepath.ToSlash(rel)
		}
	}
	return abs
}

func loadChatDir(abs, rootClean, displayPath, notice string) (remote.ChatFileResult, error) {
	rawEntries, err := os.ReadDir(abs)
	if err != nil {
		return remote.ChatFileResult{}, chatFileReadError(err)
	}
	entries := make([]host.FileEntry, 0, min(len(rawEntries), host.MaxFilesListEntries))
	for _, entry := range rawEntries {
		name := entry.Name()
		childAbs := filepath.Join(abs, name)
		isDir := entry.IsDir()
		var size int64
		if !isDir {
			if info, statErr := os.Stat(childAbs); statErr == nil {
				isDir = info.IsDir()
				if !isDir {
					size = info.Size()
				}
			}
		}
		entryPath := chatFileDisplayPath(childAbs, rootClean)
		if entryPath == "" {
			entryPath = childAbs
		}
		entries = append(entries, host.FileEntry{
			Name: name,
			Path: entryPath,
			Dir:  isDir,
			Size: size,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	truncated := false
	if len(entries) > host.MaxFilesListEntries {
		entries = entries[:host.MaxFilesListEntries]
		truncated = true
	}
	return remote.ChatFileResult{
		Path:      displayPath,
		Dir:       true,
		Entries:   entries,
		Truncated: truncated,
		Notice:    notice,
	}, nil
}

func loadChatImageFile(abs, displayPath string, size int64, notice string) (remote.ChatFileResult, error) {
	f, err := os.Open(abs)
	if err != nil {
		return remote.ChatFileResult{}, chatFileReadError(err)
	}
	defer f.Close()
	if handleInfo, statErr := f.Stat(); statErr == nil {
		if !handleInfo.Mode().IsRegular() {
			return remote.ChatFileResult{}, errors.New("仅支持普通文件")
		}
		size = handleInfo.Size()
	}
	if size > core.MaxImageBytes {
		return remote.ChatFileResult{
			Path:   displayPath,
			Size:   size,
			Binary: true,
			Notice: notice,
		}, nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, core.MaxImageBytes+1))
	if err != nil {
		return remote.ChatFileResult{}, chatFileReadError(err)
	}
	if len(raw) > core.MaxImageBytes {
		return remote.ChatFileResult{
			Path:   displayPath,
			Size:   size,
			Binary: true,
			Notice: notice,
		}, nil
	}
	mt, w, h, data, err := host.NormalizeWireImage(raw, remote.MaxChatImageBytes)
	if err != nil {
		return remote.ChatFileResult{
			Path:   displayPath,
			Size:   size,
			Binary: true,
			Notice: notice,
		}, nil
	}
	return remote.ChatFileResult{
		Path:           displayPath,
		Size:           size,
		Binary:         true,
		ImageMediaType: mt,
		ImageWidth:     w,
		ImageHeight:    h,
		ImageData:      data,
		Notice:         notice,
	}, nil
}

func loadChatTextFile(abs, displayPath string, size int64, notice string) (remote.ChatFileResult, error) {
	f, err := os.Open(abs)
	if err != nil {
		return remote.ChatFileResult{}, chatFileReadError(err)
	}
	defer f.Close()
	if handleInfo, statErr := f.Stat(); statErr == nil {
		if !handleInfo.Mode().IsRegular() {
			return remote.ChatFileResult{}, errors.New("仅支持普通文件")
		}
		size = handleInfo.Size()
	}
	limit := int64(host.MaxFilesReadBytes)
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return remote.ChatFileResult{}, chatFileReadError(err)
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	sample := data
	if len(sample) > host.FilesBinarySampleBytes {
		sample = sample[:host.FilesBinarySampleBytes]
	}
	if bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample) {
		return remote.ChatFileResult{
			Path:      displayPath,
			Size:      size,
			Binary:    true,
			Truncated: truncated,
			Notice:    notice,
		}, nil
	}
	if truncated {
		data = trimPartialUTF8(data)
	}
	return remote.ChatFileResult{
		Path:      displayPath,
		Size:      size,
		Truncated: truncated,
		Text:      string(data),
		Notice:    notice,
	}, nil
}

func trimPartialUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	cut := len(data)
	for cut > 0 && !utf8.RuneStart(data[cut-1]) {
		cut--
	}
	if cut > 0 && !utf8.Valid(data[:cut]) {
		// If the leading byte at cut-1 starts a multi-byte rune that was split,
		// drop it as well.
		if !utf8.FullRune(data[cut-1:]) {
			cut--
		}
	}
	return data[:cut]
}

func findChatFileSuffix(root, query string) []string {
	needle := strings.Trim(filepath.ToSlash(query), "/")
	if needle == "" {
		return nil
	}
	deadline := time.Now().Add(host.FilesSearchDeadline)
	pending := []string{root}
	var hits []string
	scanned := 0
	for len(pending) > 0 {
		base := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		var children []string
		for _, entry := range entries {
			scanned++
			if scanned > host.FilesSearchScanLimit || time.Now().After(deadline) {
				sort.Strings(hits)
				return hits
			}
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			full := filepath.Join(base, name)
			if entry.IsDir() {
				if !chatFileSearchIgnored[name] {
					children = append(children, full)
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			rel, err := filepath.Rel(root, full)
			if err != nil {
				continue
			}
			rel = filepath.ToSlash(rel)
			if strings.HasSuffix("/"+rel, "/"+needle) {
				hits = append(hits, rel)
				if len(hits) >= host.FilesSearchMaxLimit {
					sort.Strings(hits)
					return hits
				}
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(children)))
		pending = append(pending, children...)
	}
	sort.Strings(hits)
	return hits
}
