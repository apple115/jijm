package app

import (
	"os"
	"path/filepath"
	"strings"
)

func (a *App) githubReposDir() string {
	if p := strings.TrimSpace(a.cfg.GitHubReposDir); p != "" {
		return filepath.Clean(p)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Develop")
}

func isGitCheckout(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}
