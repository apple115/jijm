package fsutil

import (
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
