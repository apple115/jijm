package fileutil

import (
	"os"
	"path/filepath"
	"strings"
)

// PathWithin reports whether target is root or lies below it lexically.
// Callers that need symlink-aware containment must resolve both paths first.
func PathWithin(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// IsDir reports whether path exists and is a directory. It keeps the stat
// behind the L2 filesystem adapter so UI code does not call os.Stat directly.
func IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// FileExists reports whether path exists and is not a directory.
func FileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
