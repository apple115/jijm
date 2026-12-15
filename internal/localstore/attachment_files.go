package localstore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PrepareAttachmentDirectory creates the hidden directory where the host
// materializes original attachments for the engine to read. When root is a
// Git checkout, .jijm/ is added to its local exclude file so those files never
// dirty the person's working tree.
func PrepareAttachmentDirectory(root, chatSegment string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" || chatSegment == "" {
		return "", fmt.Errorf("attachment directory needs a project root and chat id")
	}
	excludeAttachmentDirectory(root)
	dir := filepath.Join(root, ".jijm", "attachments", chatSegment)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func excludeAttachmentDirectory(root string) {
	gitPath := filepath.Join(root, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return
	}
	gitDir := gitPath
	if !info.IsDir() {
		raw, err := os.ReadFile(gitPath)
		if err != nil {
			return
		}
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "gitdir:"))
		if line == "" {
			return
		}
		if !filepath.IsAbs(line) {
			line = filepath.Join(root, line)
		}
		gitDir = line
	}
	excludePath := filepath.Join(gitDir, "info", "exclude")
	raw, err := os.ReadFile(excludePath)
	if err != nil {
		return
	}
	text := string(raw)
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == ".jijm/" {
			return
		}
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	text += "# jijm chat attachments\n.jijm/\n"
	_ = os.WriteFile(excludePath, []byte(text), 0o644)
}
