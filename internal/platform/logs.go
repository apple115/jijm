package platform

import (
	"os"
	"path/filepath"
	"runtime"
)

// LogDir is the per-app log directory: ~/Library/Logs/<name> on macOS,
// <config>/<name>/logs elsewhere.
func LogDir(name string) (string, error) {
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Logs", name), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name, "logs"), nil
}
