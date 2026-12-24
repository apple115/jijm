package fileutil

import (
	"os"
	"path/filepath"
)

func ResolveImagePath(dest string, dirs []string) (string, bool) {
	var candidates []string
	if filepath.IsAbs(dest) {
		candidates = []string{filepath.Clean(dest)}
	} else {
		for _, dir := range dirs {
			if dir != "" {
				candidates = append(candidates, filepath.Join(dir, filepath.FromSlash(dest)))
			}
		}
	}
	for _, path := range candidates {
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return path, true
		}
	}
	return "", false
}
