package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func SettingsPath() string {
	if p := os.Getenv("JIJM_SETTINGS"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "jijm", "settings.json")
}

func MobilePath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_MOBILE")); p != "" {
		return p
	}
	settings := SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "mobile.json")
}

func LocalDocsDir() string {
	if dir := strings.TrimSpace(os.Getenv("JIJM_DOCS")); dir != "" {
		return dir
	}
	if path := SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "docs")
	}
	return ""
}

func WorkflowDir() (string, error) {
	return workflowDirForDocs(LocalDocsDir())
}

func WorkflowDirForDocs(dir string) (string, error) {
	return workflowDirForDocs(dir)
}

func workflowDirForDocs(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("local document directory unavailable")
	}
	return filepath.Abs(filepath.Join(dir, "workflows"))
}

func LocalDocsHostKind() string {
	if runtime.GOOS == "darwin" {
		return "macos"
	}
	return "linux"
}

func LocalHostname() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "local"
	}
	return name
}
